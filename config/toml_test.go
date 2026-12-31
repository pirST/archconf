package config

import (
	"bytes"
	"context"
	"math"
	"os"
	"strings"
	"testing"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/pirST/archconf"
)

func runConfigCaptured(t *testing.T) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut})
	return out.String(), err
}

func runTOMLEntries(t *testing.T, content string, entries ...entry) (string, bool, error) {
	t.Helper()
	return applyTOML(content, entries)
}

func TestTOMLNewFileAndPositions(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("new.toml")
	TOML(path).
		Ensure("root", "r", AtEnd()).
		Section("editor").
		Ensure("tab_width", 4, AtEnd()).
		Ensure("theme", "dark", AtBeginning()).
		Section("tool", "settings").Ensure("enabled", true, AtEnd())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := "root = 'r'\n[editor]\ntheme = 'dark'\ntab_width = 4\n[tool.settings]\nenabled = true\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%q\nwant:\n%q", got, want)
	}

	resetConfigQueue(t)
	TOML(path).
		Ensure("root", "r", AtEnd()).
		Section("editor").
		Ensure("tab_width", 4, AtEnd()).
		Ensure("theme", "dark", AtBeginning()).
		Section("tool", "settings").Ensure("enabled", true, AtEnd())
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("second Run() error: %v", err)
	}
	if !strings.Contains(out.String(), "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second stdout = %q", out.String())
	}
}

func TestTOMLUpdateInsertAndComments(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("edit.toml")
	writeTestFile(t, path, `# header
top = 1 # inline

[a]
x = "old" # keep
y = 2
`)
	TOML(path).
		Ensure("root_before", "v", AtBeginning()).
		Ensure("root_after", 9, AtEnd()).
		Section("a").
		Ensure("x", "new", AtEnd()).
		Ensure("z", 3, AtBeginning()).
		Ensure("last", "v", AtEnd())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := `# header
root_before = 'v'
top = 1 # inline
root_after = 9

[a]
z = 3
x = 'new' # keep
y = 2
last = 'v'
`
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%q\nwant:\n%q", got, want)
	}
}

func TestTOMLNewTablePositions(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("tables.toml")
	writeTestFile(t, path, "# header\n[a]\nx = 1\n")
	TOML(path).
		Section("first").Ensure("a", 1, SectionAtBeginning()).
		Section("last").Ensure("b", 2, SectionAtEnd())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := "# header\n[first]\na = 1\n[a]\nx = 1\n[last]\nb = 2\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
}

func TestTOMLImplicitAndDottedTables(t *testing.T) {
	t.Run("dotted key", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("dotted.toml")
		writeTestFile(t, path, "a.b = 1\n")
		TOML(path).Section("a").Ensure("c", 2, AtEnd())
		if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "a.b = 1\na.c = 2\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})

	t.Run("dotted key in table", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("dotted-table.toml")
		writeTestFile(t, path, "[x]\na.b = 1\n")
		TOML(path).Section("x", "a").Ensure("c", 2, AtEnd())
		if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "[x]\na.b = 1\na.c = 2\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})

	t.Run("implicit super table", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("super.toml")
		writeTestFile(t, path, "[a.b]\nx = 1\n")
		TOML(path).Section("a").Ensure("y", 2, AtEnd())
		if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "[a.b]\nx = 1\n[a]\ny = 2\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})
}

func TestTOMLOnlyIfMissingRequireSectionAndQuoting(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("opts.toml")
	writeTestFile(t, path, "[a]\nkey = 'old'\n")
	TOML(path).
		Section("a").Ensure("key", "new", OnlyIfMissing()).
		Section("a").Ensure("added", []any{1, 2}, AtEnd())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := "[a]\nkey = 'old'\nadded = [1, 2]\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}

	resetConfigQueue(t)
	TOML(path).Section("missing").Ensure("k", "v", RequireSection())
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "RequireSection") {
		t.Fatalf("Run() error = %v, want RequireSection", err)
	}

	resetConfigQueue(t)
	qpath := ct.path("quote.toml")
	TOML(qpath).Section("a.b").Ensure("x.y", 1)
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("quoted Run() error: %v", err)
	}
	qwant := "['a.b']\n'x.y' = 1\n"
	if got := readTestFile(t, qpath); got != qwant {
		t.Fatalf("quoted file = %q, want %q", got, qwant)
	}
}

func TestTOMLValidationAndUnsupported(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("bad.toml")

	t.Run("map value", func(t *testing.T) {
		resetConfigQueue(t)
		TOML(path).Ensure("tbl", map[string]any{"x": 1})
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "cannot be tables/maps") {
			t.Fatalf("Run() error = %v", err)
		}
	})
	t.Run("array table", func(t *testing.T) {
		resetConfigQueue(t)
		writeTestFile(t, path, "[[items]]\nname = 'a'\n")
		TOML(path).Section("items").Ensure("x", 1)
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "array-of-tables") {
			t.Fatalf("Run() error = %v", err)
		}
	})
	t.Run("invalid existing", func(t *testing.T) {
		resetConfigQueue(t)
		writeTestFile(t, path, "[a\nx = 1\n")
		TOML(path).Ensure("x", 1)
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "parsing TOML") {
			t.Fatalf("Run() error = %v", err)
		}
	})
}

func TestTOMLArrayOfTablesEnsureByIndex(t *testing.T) {
	t.Run("update insert append and idempotency", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("aot.toml")
		writeTestFile(t, path, "# servers\n[[servers]]\nhost = 'a'\nport = 1 # keep port\n\n[[servers]]\nhost = 'b'\n")
		declare := func() {
			TOML(path).
				Section("servers").Index(0).Ensure("port", 8080).
				Section("servers").Index(1).Ensure("port", 9090, AtEnd()).
				Section("servers").Index(2).Ensure("host", "c").
				Section("servers").Index(0).Ensure("host", "zzz", OnlyIfMissing())
		}
		declare()
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if !strings.Contains(out, "ensure 4 entries in "+path) {
			t.Fatalf("stdout = %q", out)
		}
		want := "# servers\n[[servers]]\nhost = 'a'\nport = 8080 # keep port\n\n[[servers]]\nhost = 'b'\nport = 9090\n[[servers]]\nhost = 'c'\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}

		resetConfigQueue(t)
		declare()
		out, err = runConfigCaptured(t)
		if err != nil {
			t.Fatalf("second Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("second run was not idempotent:\n%s", out)
		}
		if got := readTestFile(t, path); got != want {
			t.Fatalf("second file:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("nested table under array element", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("aot-nested.toml")
		writeTestFile(t, path, "[[servers]]\nhost = 'a'\n\n[[servers]]\nhost = 'b'\n")
		declare := func() {
			TOML(path).
				Section("servers").Index(0).Child("limits").Ensure("port", 8080).
				Section("servers").Index(1).Child("limits").Ensure("port", 9090, SectionAtEnd())
		}
		declare()
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "[[servers]]\nhost = 'a'\n\n[servers.limits]\nport = 8080\n[[servers]]\nhost = 'b'\n[servers.limits]\nport = 9090\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		// The nested tables must be attached to the right array elements.
		var parsed map[string]any
		if err := toml.Unmarshal([]byte(readTestFile(t, path)), &parsed); err != nil {
			t.Fatalf("resulting TOML is invalid: %v", err)
		}
		resetConfigQueue(t)
		declare()
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("second Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("second run was not idempotent:\n%s", out)
		}
	})

	t.Run("positions within block and section positions", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("aot-pos.toml")
		writeTestFile(t, path, "[[servers]]\nhost = 'a'\nport = 1\n")
		TOML(path).
			Section("servers").Index(0).Ensure("first", 0, AtBeginning()).
			Section("servers").Index(0).Child("limits").Ensure("tls", true, SectionAtBeginning())
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "[[servers]]\nfirst = 0\nhost = 'a'\nport = 1\n[servers.limits]\ntls = true\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("SectionAtBeginning does not reorder new array elements", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("aot-append-begin.toml")
		writeTestFile(t, path, "[[servers]]\nhost = 'a'\n[other]\nx = 1\n")
		TOML(path).Section("servers").Index(1).Ensure("host", "b", SectionAtBeginning())
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		// New elements are appended so existing element indices remain stable.
		want := "[[servers]]\nhost = 'a'\n[other]\nx = 1\n[[servers]]\nhost = 'b'\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		var parsed map[string]any
		if err := toml.Unmarshal([]byte(want), &parsed); err != nil {
			t.Fatalf("expected result is invalid TOML: %v", err)
		}
	})

	t.Run("RequireSection and out of range", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("aot-err.toml")
		const initial = "[[servers]]\nhost = 'a'\n"
		writeTestFile(t, path, initial)
		runErr := func(declare func()) error {
			resetConfigQueue(t)
			declare()
			_, err := runConfigCaptured(t)
			return err
		}
		if err := runErr(func() {
			TOML(path).Section("servers").Index(1).Ensure("host", "b", RequireSection())
		}); err == nil || !strings.Contains(err.Error(), "RequireSection") {
			t.Fatalf("missing element error = %v", err)
		}
		if err := runErr(func() {
			TOML(path).Section("servers").Index(3).Ensure("host", "b")
		}); err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Fatalf("out of range error = %v", err)
		}
		if err := runErr(func() {
			TOML(path).Section("servers").Index(0).Child("limits").Ensure("port", 1, RequireSection())
		}); err == nil || !strings.Contains(err.Error(), "RequireSection") {
			t.Fatalf("missing nested table error = %v", err)
		}
		if got := readTestFile(t, path); got != initial {
			t.Fatalf("failed runs modified the file: %q", got)
		}
		// An existing element satisfies RequireSection.
		resetConfigQueue(t)
		TOML(path).Section("servers").Index(0).Ensure("port", 80, RequireSection())
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("existing element with RequireSection: %v", err)
		}
		if got, want := readTestFile(t, path), "[[servers]]\nhost = 'a'\nport = 80\n"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})

	t.Run("creation from empty", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("aot-new.toml")
		nested := ct.path("aot-new-nested.toml")
		TOML(path).
			Section("servers").Index(0).Ensure("host", "x").
			Section("servers").Index(1).Child("limits").Ensure("port", 8080)
		TOML(nested).Section("a").Index(0).Child("b").Index(0).Ensure("k", 1)
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "[[servers]]\nhost = 'x'\n[[servers]]\n[servers.limits]\nport = 8080\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		wantNested := "[[a]]\n[[a.b]]\nk = 1\n"
		if got := readTestFile(t, nested); got != wantNested {
			t.Fatalf("nested file:\n%q\nwant:\n%q", got, wantNested)
		}

		resetConfigQueue(t)
		bad := ct.path("aot-bad-new.toml")
		TOML(bad).Section("servers").Index(1).Ensure("host", "x")
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "only index 0") {
			t.Fatalf("creation at index 1 error = %v", err)
		}
		if _, statErr := os.Stat(bad); !os.IsNotExist(statErr) {
			t.Fatalf("failed creation produced a file: %v", statErr)
		}
	})

	t.Run("nested arrays of tables", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("aot-levels.toml")
		writeTestFile(t, path, "[[fruits]]\nname = 'apple'\n[[fruits.varieties]]\nname = 'red'\n[[fruits]]\nname = 'banana'\n[[fruits.varieties]]\nname = 'yellow'\n")
		declare := func() {
			TOML(path).
				Section("fruits").Index(0).Child("varieties").Index(0).Ensure("name", "green").
				Section("fruits").Index(0).Child("varieties").Index(1).Ensure("name", "sweet").
				Section("fruits").Index(1).Ensure("port", 80).
				Section("fruits").Index(1).Child("varieties").Index(0).Ensure("name", "ripe")
		}
		declare()
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "[[fruits]]\nname = 'apple'\n[[fruits.varieties]]\nname = 'green'\n[[fruits.varieties]]\nname = 'sweet'\n[[fruits]]\nname = 'banana'\nport = 80\n[[fruits.varieties]]\nname = 'ripe'\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		var parsed map[string]any
		if err := toml.Unmarshal([]byte(want), &parsed); err != nil {
			t.Fatalf("expected result is invalid TOML: %v", err)
		}
		resetConfigQueue(t)
		declare()
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("second Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("second run was not idempotent:\n%s", out)
		}

		resetConfigQueue(t)
		TOML(path).Section("fruits").Index(0).Child("varieties").Index(5).Ensure("name", "x")
		err = archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Fatalf("nested out of range error = %v", err)
		}
	})
}

func TestTOMLStandardArrayEnsureValue(t *testing.T) {
	t.Run("replace append only-if-missing and idempotency", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("args.toml")
		writeTestFile(t, path, "args = ['--verbose', '--debug']\n")
		TOML(path).
			Section("args").Index(0).EnsureValue("--quiet").
			Section("args").Index(2).EnsureValue("--new")
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "args = ['--quiet', '--debug', '--new']\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}

		resetConfigQueue(t)
		TOML(path).
			Section("args").Index(0).EnsureValue("--changed", OnlyIfMissing()).
			Section("args").Index(1).EnsureValue("--debug")
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("second Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("second run was not idempotent:\n%s", out)
		}
		if got := readTestFile(t, path); got != want {
			t.Fatalf("second file = %q, want %q", got, want)
		}
	})

	t.Run("RequireSection out of range and non-array", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("args-err.toml")
		writeTestFile(t, path, "args = ['a']\n")
		// An existing element is replaced even with RequireSection.
		TOML(path).Section("args").Index(0).EnsureValue("z", RequireSection())
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("existing element with RequireSection: %v", err)
		}
		if got, want := readTestFile(t, path), "args = ['z']\n"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}

		resetConfigQueue(t)
		TOML(path).Section("args").Index(1).EnsureValue("b", RequireSection())
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "RequireSection") {
			t.Fatalf("append with RequireSection error = %v", err)
		}

		resetConfigQueue(t)
		TOML(path).Section("args").Index(3).EnsureValue("x")
		err = archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Fatalf("out of range error = %v", err)
		}
		if got, want := readTestFile(t, path), "args = ['z']\n"; got != want {
			t.Fatalf("failed runs modified the file: %q", got)
		}

		resetConfigQueue(t)
		writeTestFile(t, path, "count = 1\n")
		TOML(path).Section("count").Index(0).EnsureValue(2)
		err = archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "not an array") {
			t.Fatalf("non-array error = %v", err)
		}
		if got, want := readTestFile(t, path), "count = 1\n"; got != want {
			t.Fatalf("non-array run modified the file: %q", got)
		}
	})

	t.Run("whole array via key", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("args-key.toml")
		TOML(path).Section("args").EnsureValue([]string{"x", "y"})
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if got, want := readTestFile(t, path), "args = ['x', 'y']\n"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}

		resetConfigQueue(t)
		TOML(path).Section("args").EnsureValue([]string{"x", "y"})
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("second Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("second run was not idempotent:\n%s", out)
		}

		resetConfigQueue(t)
		writeTestFile(t, path, "args = ['a']\n")
		TOML(path).Section("args").EnsureValue([]string{"x", "y"})
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("replace Run() error: %v", err)
		}
		if got, want := readTestFile(t, path), "args = ['x', 'y']\n"; got != want {
			t.Fatalf("replaced file = %q, want %q", got, want)
		}

		resetConfigQueue(t)
		TOML(path).Section("missing").EnsureValue([]string{"x"}, RequireSection())
		err = archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "RequireSection") {
			t.Fatalf("EnsureValue key with RequireSection error = %v", err)
		}
	})

	t.Run("nested arrays", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("matrix.toml")
		writeTestFile(t, path, "matrix = [[1, 2], [3, 4]]\n")
		declare := func() {
			TOML(path).
				Section("matrix").Index(0).Index(2).EnsureValue(5).
				Section("matrix").Index(1).Index(0).EnsureValue(9).
				Section("matrix").Index(1).EnsureValue([]any{9, 4})
		}
		declare()
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "matrix = [[1, 2, 5], [9, 4]]\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}

		resetConfigQueue(t)
		declare()
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("second Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("second run was not idempotent:\n%s", out)
		}

		resetConfigQueue(t)
		TOML(path).Section("matrix").Index(2).Index(0).EnsureValue(1)
		err = archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Fatalf("nested out of range error = %v", err)
		}
		if got := readTestFile(t, path); got != want {
			t.Fatalf("failed run modified the file: %q", got)
		}
	})

	t.Run("creation", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("args-new.toml")
		declare := func() {
			TOML(path).
				Section("args").Index(0).EnsureValue("x").
				Section("a").Index(0).Child("args").Index(0).EnsureValue("y").
				Section("matrix").Index(0).Index(0).EnsureValue(1)
		}
		declare()
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "args = ['x']\nmatrix = [[1]]\n[[a]]\nargs = ['y']\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}

		resetConfigQueue(t)
		declare()
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("second Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("second run was not idempotent:\n%s", out)
		}

		resetConfigQueue(t)
		bad := ct.path("args-bad-new.toml")
		TOML(bad).Section("args").Index(1).EnsureValue("x")
		err = archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "only index 0") {
			t.Fatalf("creation at index 1 error = %v", err)
		}
		if _, statErr := os.Stat(bad); !os.IsNotExist(statErr) {
			t.Fatalf("failed creation produced a file: %v", statErr)
		}
	})

	t.Run("arrays of inline tables", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("inline-arr.toml")
		writeTestFile(t, path, "arr = [{x = 1}, {x = 2}]\n")
		TOML(path).Section("arr").Index(0).EnsureValue("replaced")
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "arr = ['replaced', {x = 2}]\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}

		resetConfigQueue(t)
		TOML(path).Section("arr").Index(0).EnsureValue("replaced")
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("second Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("second run was not idempotent:\n%s", out)
		}

		resetConfigQueue(t)
		TOML(path).Section("arr").Index(1).Ensure("x", 3)
		err = archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "inline table") || !strings.Contains(err.Error(), "not a table") {
			t.Fatalf("inline table edit error = %v", err)
		}
		if got, want := readTestFile(t, path), "arr = ['replaced', {x = 2}]\n"; got != want {
			t.Fatalf("failed inline run modified the file: %q", got)
		}
	})
}

func TestTOMLRemoveKeysAndTables(t *testing.T) {
	t.Run("keys in root table dotted and multiline", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("rm-keys.toml")
		writeTestFile(t, path, "# top comment\ntop = 1 # keep inline\na.b = 2\n[t]\nx = 1 # x comment\ny = 2\nz.w = 3\n")
		declare := func() {
			TOML(path).
				Remove("top").
				Section("t").Remove("y").
				Section("a").Remove("b").
				Section("t", "z").Remove("w")
		}
		declare()
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if !strings.Contains(out, "remove 4 entries in "+path) {
			t.Fatalf("stdout = %q", out)
		}
		want := "# top comment\n[t]\nx = 1 # x comment\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}

		resetConfigQueue(t)
		declare()
		out, err = runConfigCaptured(t)
		if err != nil {
			t.Fatalf("second Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("second run was not idempotent:\n%s", out)
		}
		if got := readTestFile(t, path); got != want {
			t.Fatalf("second file:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("multiline value", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("rm-multi.toml")
		writeTestFile(t, path, "keep = 1\narr = [\n  1,\n  2,\n] # arr comment\ngone = 'x' # inline\n")
		TOML(path).Remove("arr").Remove("gone")
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if got, want := readTestFile(t, path), "keep = 1\n"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})

	t.Run("table with subtables", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("rm-table.toml")
		writeTestFile(t, path, "# header\nkeep = 1\n\n[legacy]\nx = 1 # x\n[legacy.sub]\ny = 2\n\n[other]\nz = 3\n")
		declare := func() { TOML(path).Section("legacy").Remove() }
		declare()
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "# header\nkeep = 1\n\n[other]\nz = 3\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}

		resetConfigQueue(t)
		declare()
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("second Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("second run was not idempotent:\n%s", out)
		}
	})

	t.Run("explicit table removed via Remove(key)", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("rm-table-key.toml")
		writeTestFile(t, path, "keep = 1\n[a]\nx = 1\n[a.b]\ny = 2\n")
		TOML(path).Remove("a")
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if got, want := readTestFile(t, path), "keep = 1\n"; got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("array of tables and implicit super table", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("rm-aot.toml")
		writeTestFile(t, path, "[[servers]]\nhost = 'a'\n[servers.limits]\nport = 1\n[[servers]]\nhost = 'b'\n\n[keep]\nx = 1\n")
		declare := func() { TOML(path).Section("servers").Remove() }
		declare()
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if got, want := readTestFile(t, path), "[keep]\nx = 1\n"; got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}

		resetConfigQueue(t)
		declare()
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("second Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("second run was not idempotent:\n%s", out)
		}

		resetConfigQueue(t)
		implicit := ct.path("rm-implicit.toml")
		writeTestFile(t, implicit, "keep = 0\n\n[a.b]\nx = 1\n")
		TOML(implicit).Section("a").Remove()
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("implicit Run() error: %v", err)
		}
		if got, want := readTestFile(t, implicit), "keep = 0\n"; got != want {
			t.Fatalf("implicit file:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("keys and tables inside array elements", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("rm-aot-key.toml")
		writeTestFile(t, path, "[[servers]]\nhost = 'a'\nport = 1\n[[servers]]\nhost = 'b'\nport = 2\n")
		declare := func() {
			TOML(path).
				Section("servers").Index(1).Remove("port").
				Section("servers").Index(0).Remove("missing").
				Section("servers").Index(5).Remove("host")
		}
		declare()
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "[[servers]]\nhost = 'a'\nport = 1\n[[servers]]\nhost = 'b'\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		resetConfigQueue(t)
		declare()
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("second Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("second run was not idempotent:\n%s", out)
		}

		resetConfigQueue(t)
		sub := ct.path("rm-aot-table.toml")
		writeTestFile(t, sub, "[[servers]]\nhost = 'a'\n[servers.limits]\nport = 1\n[[servers]]\nhost = 'b'\n[servers.limits]\nport = 2\n")
		TOML(sub).Section("servers").Index(0).Child("limits").Remove()
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("nested table Run() error: %v", err)
		}
		wantSub := "[[servers]]\nhost = 'a'\n[[servers]]\nhost = 'b'\n[servers.limits]\nport = 2\n"
		if got := readTestFile(t, sub); got != wantSub {
			t.Fatalf("nested table file:\n%q\nwant:\n%q", got, wantSub)
		}
	})

	t.Run("RequireSection semantics via handler", func(t *testing.T) {
		content := "[a]\nx = 1\n"
		opts := entryOptions{requireSection: true}
		if _, _, err := runTOMLEntries(t, content, entry{path: []pathSegment{tomlKeySeg("missing")}, op: opRemove, opts: opts}); err == nil || !strings.Contains(err.Error(), "RequireSection") {
			t.Fatalf("Remove() on missing target error = %v", err)
		}
		if _, _, err := runTOMLEntries(t, content, entry{path: []pathSegment{tomlKeySeg("missing"), tomlKeySeg("k")}, op: opRemove, key: "k", opts: opts}); err == nil || !strings.Contains(err.Error(), "RequireSection") {
			t.Fatalf("Remove(key) with missing parent error = %v", err)
		}
		// A missing key under an existing parent is a no-op even with RequireSection.
		updated, changed, err := runTOMLEntries(t, content, entry{path: []pathSegment{tomlKeySeg("a"), tomlKeySeg("nope")}, op: opRemove, key: "nope", opts: opts})
		if err != nil || changed || updated != content {
			t.Fatalf("Remove(missing key) = (%q, %v, %v), want unchanged no-op", updated, changed, err)
		}
		// Removing an existing target with RequireSection succeeds.
		updated, changed, err = runTOMLEntries(t, content, entry{path: []pathSegment{tomlKeySeg("a"), tomlKeySeg("x")}, op: opRemove, key: "x", opts: opts})
		if err != nil || !changed || updated != "[a]\n" {
			t.Fatalf("Remove(x) = (%q, %v, %v), want [a]\\n", updated, changed, err)
		}
		updated, changed, err = runTOMLEntries(t, content, entry{path: []pathSegment{tomlKeySeg("a")}, op: opRemove, opts: opts})
		if err != nil || !changed || updated != "" {
			t.Fatalf("Remove(table) = (%q, %v, %v), want empty", updated, changed, err)
		}
	})
}

func TestTOMLRemoveValueAndTruncate(t *testing.T) {
	t.Run("standard arrays", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("trim.toml")
		writeTestFile(t, path, "# args\nargs = ['a', 'b', 'a', 'c'] # keep comment\nother = 1\n")
		declare := func() {
			TOML(path).
				Section("args").RemoveValue("a").
				Section("args").Truncate(1)
		}
		declare()
		var out, errOut bytes.Buffer
		if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "# args\nargs = ['b'] # keep comment\nother = 1\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		for _, s := range []string{`remove "a" from args`, "truncate args to 1"} {
			if !strings.Contains(out.String(), s) {
				t.Errorf("stdout missing %q:\n%s", s, out.String())
			}
		}

		resetConfigQueue(t)
		declare()
		out.Reset()
		if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
			t.Fatalf("second Run() error: %v", err)
		}
		if !strings.Contains(out.String(), "Nothing to do") {
			t.Fatalf("second run was not idempotent:\n%s", out.String())
		}

		resetConfigQueue(t)
		TOML(path).Section("args").RemoveValue("zzz").Section("args").Truncate(5)
		out.Reset()
		if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
			t.Fatalf("no-op Run() error: %v", err)
		}
		if !strings.Contains(out.String(), "Nothing to do") {
			t.Fatalf("satisfied operation was not a no-op:\n%s", out.String())
		}
		if got := readTestFile(t, path); got != want {
			t.Fatalf("no-op file = %q, want %q", got, want)
		}
	})

	t.Run("comments inside array normalized", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("trim-comments.toml")
		writeTestFile(t, path, "args = [\n  'a', # first\n  'b',\n] # trailing\n")
		TOML(path).Section("args").RemoveValue("b")
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "args = ['a'] # trailing\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})

	t.Run("missing and non-array", func(t *testing.T) {
		ct := setupConfigTest(t)
		missingPath := ct.path("trim-missing.toml")
		TOML(missingPath).
			Section("args").RemoveValue("x").
			Section("args").Truncate(1)
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("missing Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("missing stdout = %q", out)
		}
		if _, statErr := os.Stat(missingPath); !os.IsNotExist(statErr) {
			t.Fatalf("no-op removal created the file: %v", statErr)
		}
		if _, _, err := runTOMLEntries(t, "", entry{path: []pathSegment{tomlKeySeg("args")}, op: opRemoveValue, value: "x", opts: entryOptions{requireSection: true}}); err == nil || !strings.Contains(err.Error(), "RequireSection") {
			t.Fatalf("RemoveValue with RequireSection error = %v", err)
		}
		if _, _, err := runTOMLEntries(t, "", entry{path: []pathSegment{tomlKeySeg("args")}, op: opTruncate, value: 1, opts: entryOptions{requireSection: true}}); err == nil || !strings.Contains(err.Error(), "RequireSection") {
			t.Fatalf("Truncate with RequireSection error = %v", err)
		}

		resetConfigQueue(t)
		path := ct.path("trim-bad.toml")
		writeTestFile(t, path, "count = 1\n")
		TOML(path).Section("count").RemoveValue(1)
		err = archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "not an array") {
			t.Fatalf("RemoveValue on scalar error = %v", err)
		}

		resetConfigQueue(t)
		writeTestFile(t, path, "count = 1\n")
		TOML(path).Section("count").Truncate(1)
		err = archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "not an array") {
			t.Fatalf("Truncate on scalar error = %v", err)
		}

		resetConfigQueue(t)
		writeTestFile(t, path, "[a]\nx = 1\n")
		TOML(path).Section("a").RemoveValue(1)
		err = archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "not an array") {
			t.Fatalf("RemoveValue on table error = %v", err)
		}
	})

	t.Run("array of tables truncate and unsupported RemoveValue", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("trim-aot.toml")
		writeTestFile(t, path, "[[servers]]\nhost = 'a'\n[servers.limits]\nport = 1\n[[servers]]\nhost = 'b'\n[servers.limits]\nport = 2\n[[servers]]\nhost = 'c'\n")
		TOML(path).Section("servers").RemoveValue("a")
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "not supported") || !strings.Contains(err.Error(), "array-of-tables") {
			t.Fatalf("RemoveValue on array-of-tables error = %v", err)
		}
		if got := readTestFile(t, path); !strings.HasPrefix(got, "[[servers]]\nhost = 'a'\n") {
			t.Fatalf("failed RemoveValue modified the file: %q", got)
		}

		resetConfigQueue(t)
		TOML(path).Section("servers").Truncate(1)
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Truncate Run() error: %v", err)
		}
		want := "[[servers]]\nhost = 'a'\n[servers.limits]\nport = 1\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}

		resetConfigQueue(t)
		TOML(path).Section("servers").Truncate(1)
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("second Truncate Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("second truncate was not idempotent:\n%s", out)
		}

		resetConfigQueue(t)
		zero := ct.path("trim-aot-zero.toml")
		writeTestFile(t, zero, "root = 1\n[[servers]]\nhost = 'a'\n")
		TOML(zero).Section("servers").Truncate(0)
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Truncate(0) Run() error: %v", err)
		}
		if got, want := readTestFile(t, zero), "root = 1\n"; got != want {
			t.Fatalf("Truncate(0) file:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("arrays inside array elements and tables", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("trim-inside.toml")
		writeTestFile(t, path, "[[servers]]\nhost = 'a'\nports = [80, 443, 8080]\n[t]\nargs = ['x', 'y', 'x']\n")
		TOML(path).
			Section("servers").Index(0).Child("ports").RemoveValue(443).
			Section("servers").Index(0).Child("ports").Truncate(1).
			Section("t", "args").RemoveValue("x")
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "[[servers]]\nhost = 'a'\nports = [80]\n[t]\nargs = ['y']\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}

		resetConfigQueue(t)
		nested := ct.path("trim-nested.toml")
		writeTestFile(t, nested, "matrix = [[1, 2], [3, 4]]\n")
		TOML(nested).Section("matrix").Index(0).Truncate(1)
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("nested Run() error: %v", err)
		}
		if got, want := readTestFile(t, nested), "matrix = [[1], [3, 4]]\n"; got != want {
			t.Fatalf("nested file = %q, want %q", got, want)
		}
	})
}

func TestTOMLEmptyCommentOnlyAndCRLF(t *testing.T) {
	t.Run("empty file creation", func(t *testing.T) {
		ct := setupConfigTest(t)
		rootKey := ct.path("new-root-key.toml")
		aot := ct.path("new-aot.toml")
		nested := ct.path("new-nested.toml")
		args := ct.path("new-args.toml")
		matrix := ct.path("new-matrix.toml")
		table := ct.path("new-table.toml")
		TOML(rootKey).Ensure("root", 1)
		TOML(aot).Section("servers").Index(0).Ensure("host", "x")
		TOML(nested).Section("a").Index(0).Child("b").Index(0).Ensure("k", 1)
		TOML(args).Section("args").Index(0).EnsureValue("x")
		TOML(matrix).Section("matrix").Index(0).Index(0).EnsureValue(1)
		TOML(table).Section("a", "b").Ensure("k", 1)
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		for _, tc := range []struct {
			path string
			want string
		}{
			{rootKey, "root = 1\n"},
			{aot, "[[servers]]\nhost = 'x'\n"},
			{nested, "[[a]]\n[[a.b]]\nk = 1\n"},
			{args, "args = ['x']\n"},
			{matrix, "matrix = [[1]]\n"},
			{table, "[a.b]\nk = 1\n"},
		} {
			if got := readTestFile(t, tc.path); got != tc.want {
				t.Errorf("%s:\n%q\nwant:\n%q", tc.path, got, tc.want)
			}
		}
	})

	t.Run("empty file removals are no-ops", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("empty-remove.toml")
		TOML(path).
			Remove("x").
			Section("arr").RemoveValue("a").
			Section("arr").Truncate(1)
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("stdout = %q", out)
		}
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("empty removal created the file: %v", statErr)
		}
	})

	t.Run("empty file RequireSection via handler", func(t *testing.T) {
		opts := entryOptions{requireSection: true}
		// The root table exists, so Ensure with RequireSection creates a root key.
		updated, changed, err := runTOMLEntries(t, "", entry{path: []pathSegment{tomlKeySeg("root")}, op: opEnsure, key: "root", value: 1, opts: opts})
		if err != nil || !changed || updated != "root = 1\n" {
			t.Fatalf("Ensure root with RequireSection = (%q, %v, %v)", updated, changed, err)
		}
		// Any non-root parent is missing.
		if _, _, err := runTOMLEntries(t, "", entry{path: []pathSegment{tomlKeySeg("a"), tomlKeySeg("k")}, op: opEnsure, key: "k", value: 1, opts: opts}); err == nil || !strings.Contains(err.Error(), "RequireSection") {
			t.Fatalf("Ensure missing section error = %v", err)
		}
		if _, _, err := runTOMLEntries(t, "", entry{path: []pathSegment{tomlKeySeg("servers"), tomlIndexSeg(0), tomlKeySeg("host")}, op: opEnsure, key: "host", value: "x", opts: opts}); err == nil || !strings.Contains(err.Error(), "RequireSection") {
			t.Fatalf("Ensure missing array element error = %v", err)
		}
		if _, _, err := runTOMLEntries(t, "", entry{path: []pathSegment{tomlKeySeg("args")}, op: opEnsureValue, value: []string{"x"}, opts: opts}); err == nil || !strings.Contains(err.Error(), "RequireSection") {
			t.Fatalf("EnsureValue missing key error = %v", err)
		}
		if _, _, err := runTOMLEntries(t, "", entry{path: []pathSegment{tomlKeySeg("args"), tomlIndexSeg(0)}, op: opEnsureValue, value: "x", opts: opts}); err == nil || !strings.Contains(err.Error(), "RequireSection") {
			t.Fatalf("EnsureValue missing array element error = %v", err)
		}
		if _, _, err := runTOMLEntries(t, "", entry{path: []pathSegment{tomlKeySeg("args")}, op: opRemove, opts: opts}); err == nil || !strings.Contains(err.Error(), "RequireSection") {
			t.Fatalf("Remove missing target error = %v", err)
		}
	})

	t.Run("comment only file", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("comment-only.toml")
		writeTestFile(t, path, "# config\n")
		TOML(path).Ensure("root", 1).Section("servers").Index(0).Ensure("host", "x")
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "# config\nroot = 1\n[[servers]]\nhost = 'x'\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}

		resetConfigQueue(t)
		writeTestFile(t, path, "# config\n")
		TOML(path).Remove("x")
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("remove Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("comment-only removal was not a no-op:\n%s", out)
		}
		if got := readTestFile(t, path); got != "# config\n" {
			t.Fatalf("comment-only file changed: %q", got)
		}
	})

	t.Run("CRLF preserved", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("crlf.toml")
		writeTestFile(t, path, "[a]\r\nx = 1\r\n")
		TOML(path).Section("a").Ensure("y", 2, AtEnd())
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("insert Run() error: %v", err)
		}
		if got, want := readTestFile(t, path), "[a]\r\nx = 1\r\ny = 2\r\n"; got != want {
			t.Fatalf("crlf insert file = %q, want %q", got, want)
		}

		resetConfigQueue(t)
		TOML(path).Section("a").Remove("x")
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("remove Run() error: %v", err)
		}
		if got, want := readTestFile(t, path), "[a]\r\ny = 2\r\n"; got != want {
			t.Fatalf("crlf remove file = %q, want %q", got, want)
		}
	})
}

func TestTOMLUnsupportedLimitationsAndValidation(t *testing.T) {
	t.Run("standard arrays of inline tables", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("inline-limits.toml")
		const initial = "arr = [{x = 1}, {x = 2}]\n"
		writeTestFile(t, path, initial)
		runErr := func(declare func()) error {
			resetConfigQueue(t)
			writeTestFile(t, path, initial)
			declare()
			_, err := runConfigCaptured(t)
			return err
		}
		if err := runErr(func() { TOML(path).Section("arr").Ensure("x", 3) }); err == nil || !strings.Contains(err.Error(), "standard array") || !strings.Contains(err.Error(), "not a table") {
			t.Fatalf("Ensure into array error = %v", err)
		}
		if err := runErr(func() { TOML(path).Section("arr").Index(0).Ensure("x", 3) }); err == nil || !strings.Contains(err.Error(), "inline table") {
			t.Fatalf("Ensure into inline table error = %v", err)
		}
		if err := runErr(func() { TOML(path).Section("arr").Index(0).Remove("x") }); err == nil || !strings.Contains(err.Error(), "inline table") {
			t.Fatalf("Remove inside inline table error = %v", err)
		}
		if err := runErr(func() { TOML(path).Section("arr").Index(0).EnsureValue("ok") }); err != nil {
			t.Fatalf("EnsureValue on array element error = %v", err)
		}
	})

	t.Run("target kind conflicts and unsupported operations", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("conflicts.toml")
		runErr := func(content string, declare func()) error {
			resetConfigQueue(t)
			writeTestFile(t, path, content)
			declare()
			_, err := runConfigCaptured(t)
			return err
		}
		if err := runErr("[a]\nx = 1\n", func() { TOML(path).Ensure("a", 1) }); err == nil || !strings.Contains(err.Error(), "table, not a value") {
			t.Fatalf("Ensure over table error = %v", err)
		}
		if err := runErr("[[items]]\nname = 'a'\n", func() { TOML(path).Ensure("items", 1) }); err == nil || !strings.Contains(err.Error(), "array-of-tables") {
			t.Fatalf("Ensure over array-of-tables error = %v", err)
		}
		if err := runErr("a.b = 1\n", func() { TOML(path).Section("a", "b").Ensure("k", 1) }); err == nil || !strings.Contains(err.Error(), "value, not a table") {
			t.Fatalf("Ensure below value error = %v", err)
		}
		if err := runErr("[[servers]]\nhost = 'a'\n", func() { TOML(path).Section("servers").Index(0).EnsureValue("x") }); err == nil || !strings.Contains(err.Error(), "array-of-tables") || !strings.Contains(err.Error(), "not supported") {
			t.Fatalf("EnsureValue on array element error = %v", err)
		}
		if err := runErr("[[servers]]\nhost = 'a'\n", func() { TOML(path).Section("servers").EnsureValue([]string{"x"}) }); err == nil || !strings.Contains(err.Error(), "array-of-tables") {
			t.Fatalf("EnsureValue on array-of-tables error = %v", err)
		}
		if err := runErr("[editor]\nx = 1\n", func() { TOML(path).Section("editor").Index(0).Ensure("y", 2) }); err == nil || !strings.Contains(err.Error(), "not an array") {
			t.Fatalf("Index on table error = %v", err)
		}
		if err := runErr("arr = []\n", func() { TOML(path).Section("arr").Ensure("x", 1) }); err == nil || !strings.Contains(err.Error(), "standard array") {
			t.Fatalf("Ensure into empty array error = %v", err)
		}
	})

	t.Run("invalid input refused and no file changes", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("bad-remove.toml")
		const bad = "[a\nx = 1\n"
		writeTestFile(t, path, bad)
		TOML(path).Remove("x")
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "parsing TOML") {
			t.Fatalf("invalid existing file error = %v", err)
		}
		if got := readTestFile(t, path); got != bad {
			t.Fatalf("invalid file was changed: %q", got)
		}

		resetConfigQueue(t)
		TOML(path).EnsureValue(1)
		err = archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "requires a target path") {
			t.Fatalf("EnsureValue root error = %v", err)
		}

		resetConfigQueue(t)
		TOML(path).Section("arr").Index(-1).EnsureValue("x")
		err = archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "non-negative") {
			t.Fatalf("negative index error = %v", err)
		}

		resetConfigQueue(t)
		TOML(path).Section("arr").Index(0).Remove()
		err = archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "positional") {
			t.Fatalf("Remove by index error = %v", err)
		}
	})

	t.Run("dotted tables under array elements and implicit tables", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("aot-tables.toml")
		writeTestFile(t, path, "[[servers]]\nlimits.port = 1\n")
		TOML(path).Section("servers").Index(0).Child("limits").Ensure("host", "x")
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("dotted Run() error: %v", err)
		}
		want := "[[servers]]\nlimits.port = 1\nlimits.host = 'x'\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("dotted file:\n%q\nwant:\n%q", got, want)
		}

		resetConfigQueue(t)
		implicit := ct.path("aot-implicit.toml")
		writeTestFile(t, implicit, "[[servers]]\n[servers.limits.db]\nport = 1\n")
		TOML(implicit).Section("servers").Index(0).Child("limits").Ensure("host", "x")
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("implicit Run() error: %v", err)
		}
		wantImplicit := "[[servers]]\n[servers.limits.db]\nport = 1\n[servers.limits]\nhost = 'x'\n"
		if got := readTestFile(t, implicit); got != wantImplicit {
			t.Fatalf("implicit file:\n%q\nwant:\n%q", got, wantImplicit)
		}
		var parsed map[string]any
		if err := toml.Unmarshal([]byte(wantImplicit), &parsed); err != nil {
			t.Fatalf("expected implicit result is invalid TOML: %v", err)
		}
	})

	t.Run("section position for new table", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("new-table-pos.toml")
		writeTestFile(t, path, "[x]\na = 1\n")
		TOML(path).Section("a", "b").Ensure("c", 1, SectionAtBeginning())
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "[a.b]\nc = 1\n[x]\na = 1\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
	})
}

func TestTOMLStandardArraySemanticComparison(t *testing.T) {
	t.Run("no rewrite when elements are semantically equal", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("semantic.toml")
		const initial = "args = [ 1 , 2 ] # odd spacing\n"
		writeTestFile(t, path, initial)
		TOML(path).
			Section("args").Index(0).EnsureValue(1).
			Section("args").Index(1).EnsureValue(2)
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("semantically equal values were rewritten:\n%s", out)
		}
		if got := readTestFile(t, path); got != initial {
			t.Fatalf("file = %q, want unchanged %q", got, initial)
		}
	})

	t.Run("RemoveValue compares elements semantically", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("semantic-remove.toml")
		writeTestFile(t, path, "matrix = [[1, 2], [1, 2], [3]]\n")
		TOML(path).Section("matrix").RemoveValue([]any{1, 2})
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if got, want := readTestFile(t, path), "matrix = [[3]]\n"; got != want {
			t.Fatalf("matrix file = %q, want %q", got, want)
		}

		resetConfigQueue(t)
		writeTestFile(t, path, "nums = [1, 2, 1, 3]\n")
		TOML(path).Section("nums").RemoveValue(1)
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("nums Run() error: %v", err)
		}
		if got, want := readTestFile(t, path), "nums = [2, 3]\n"; got != want {
			t.Fatalf("nums file = %q, want %q", got, want)
		}
	})

	t.Run("NaN elements are equal and remain idempotent", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("nan.toml")
		writeTestFile(t, path, "vals = [nan, 1]\n")
		TOML(path).Section("vals").Index(0).EnsureValue(math.NaN())
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("NaN element was rewritten:\n%s", out)
		}
	})

	t.Run("dotted array keys", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("dotted-array.toml")
		writeTestFile(t, path, "a.args = [1, 2, 1]\n")
		TOML(path).
			Section("a", "args").RemoveValue(1).
			Section("a", "args").Truncate(1)
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if got, want := readTestFile(t, path), "a.args = [2]\n"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}

		resetConfigQueue(t)
		TOML(path).Section("a", "args").Index(0).EnsureValue(5)
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("EnsureValue Run() error: %v", err)
		}
		if got, want := readTestFile(t, path), "a.args = [5]\n"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})

	t.Run("inline comment preserved on append", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("args-comment.toml")
		writeTestFile(t, path, "args = ['a'] # keep\n")
		TOML(path).Section("args").Index(1).EnsureValue("b")
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if got, want := readTestFile(t, path), "args = ['a', 'b'] # keep\n"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})
}

func TestTOMLRemoveCommentsAndEmptyTables(t *testing.T) {
	t.Run("comments around a removed table are preserved", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("rm-comments.toml")
		writeTestFile(t, path, "# header\n\n[a]\nx = 1\n# comment for b\n[b]\ny = 2\n\n[b.sub]\nz = 3\n# trailing note\n")
		TOML(path).Section("b").Remove()
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "# header\n\n[a]\nx = 1\n# comment for b\n# trailing note\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		resetConfigQueue(t)
		TOML(path).Section("b").Remove()
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("second Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("second removal was not idempotent:\n%s", out)
		}
	})

	t.Run("keys inserted into an empty table", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("empty-table.toml")
		writeTestFile(t, path, "[a]\n[b]\nx = 1\n")
		TOML(path).
			Section("a").Ensure("first", 1, AtBeginning()).
			Section("a").Ensure("last", 2, AtEnd())
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "[a]\nfirst = 1\nlast = 2\n[b]\nx = 1\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("root key before tables with leading comment", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("root-before.toml")
		writeTestFile(t, path, "# header\n[a]\nx = 1\n")
		TOML(path).Ensure("root", 1, AtBeginning())
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "# header\nroot = 1\n[a]\nx = 1\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("inline table value removed as a whole", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("rm-inline.toml")
		writeTestFile(t, path, "[a]\nkeep = 1\nobj = {x = 1}\n")
		TOML(path).Section("a").Remove("obj")
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "[a]\nkeep = 1\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("RequireSection inside array elements via handler", func(t *testing.T) {
		content := "[[servers]]\nhost = 'a'\n"
		opts := entryOptions{requireSection: true}
		if _, _, err := runTOMLEntries(t, content, entry{path: []pathSegment{tomlKeySeg("servers"), tomlIndexSeg(5), tomlKeySeg("host")}, op: opRemove, key: "host", opts: opts}); err == nil || !strings.Contains(err.Error(), "RequireSection") {
			t.Fatalf("Remove inside missing element error = %v", err)
		}
		if _, _, err := runTOMLEntries(t, content, entry{path: []pathSegment{tomlKeySeg("servers"), tomlIndexSeg(5), tomlKeySeg("host")}, op: opRemove, key: "host"}); err != nil {
			t.Fatalf("Remove inside missing element without RequireSection error = %v", err)
		}
		// Missing key under an existing element is a no-op even with RequireSection.
		updated, changed, err := runTOMLEntries(t, content, entry{path: []pathSegment{tomlKeySeg("servers"), tomlIndexSeg(0), tomlKeySeg("nope")}, op: opRemove, key: "nope", opts: opts})
		if err != nil || changed || updated != content {
			t.Fatalf("Remove(missing key) in element = (%q, %v, %v)", updated, changed, err)
		}
		// Existing key inside an existing element is removed.
		updated, changed, err = runTOMLEntries(t, content, entry{path: []pathSegment{tomlKeySeg("servers"), tomlIndexSeg(0), tomlKeySeg("host")}, op: opRemove, key: "host", opts: opts})
		if err != nil || !changed || updated != "[[servers]]\n" {
			t.Fatalf("Remove(host) in element = (%q, %v, %v)", updated, changed, err)
		}
	})
}

func TestTOMLEmptyWhitespaceAndCreationExtras(t *testing.T) {
	t.Run("whitespace only", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("ws-remove.toml")
		writeTestFile(t, path, "  \n\t\n")
		TOML(path).Remove("x")
		out, err := runConfigCaptured(t)
		if err != nil {
			t.Fatalf("remove Run() error: %v", err)
		}
		if !strings.Contains(out, "Nothing to do") {
			t.Fatalf("whitespace-only removal was not a no-op:\n%s", out)
		}
		if got := readTestFile(t, path); got != "  \n\t\n" {
			t.Fatalf("whitespace-only file changed: %q", got)
		}

		resetConfigQueue(t)
		TOML(path).Ensure("root", 1)
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("ensure Run() error: %v", err)
		}
		if got, want := readTestFile(t, path), "root = 1\n"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})

	t.Run("Ensure creates array key and nested table on empty file", func(t *testing.T) {
		ct := setupConfigTest(t)
		arr := ct.path("ensure-array.toml")
		nested := ct.path("ensure-nested.toml")
		TOML(arr).Ensure("args", []string{"x", "y"})
		TOML(nested).Section("a").Index(0).Child("b").Ensure("k", 1)
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if got, want := readTestFile(t, arr), "args = ['x', 'y']\n"; got != want {
			t.Fatalf("array file = %q, want %q", got, want)
		}
		if got, want := readTestFile(t, nested), "[[a]]\n[a.b]\nk = 1\n"; got != want {
			t.Fatalf("nested file = %q, want %q", got, want)
		}
	})

	t.Run("inline tables in array values", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("inline-ensure.toml")
		TOML(path).
			Section("arr").EnsureValue([]any{map[string]any{"x": 1}, map[string]any{"y": 2}}).
			Section().
			Ensure("other", []any{map[string]any{"z": 3}})
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "arr = [{x = 1}, {y = 2}]\nother = [{z = 3}]\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
	})
}

func TestTOMLInlineTableInTableAndValueValidation(t *testing.T) {
	t.Run("inline table inside a table cannot be edited in place", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("inline-in-table.toml")
		const initial = "[a]\nobj = {x = 1}\n"
		writeTestFile(t, path, initial)
		TOML(path).Section("a", "obj").Ensure("y", 2)
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "inline table") || !strings.Contains(err.Error(), "not a table") {
			t.Fatalf("inline table edit error = %v", err)
		}
		if got := readTestFile(t, path); got != initial {
			t.Fatalf("failed run modified the file: %q", got)
		}

		// Replacing the whole inline table value with EnsureValue is allowed.
		resetConfigQueue(t)
		TOML(path).Section("a", "obj").EnsureValue("scalar")
		if _, err := runConfigCaptured(t); err != nil {
			t.Fatalf("EnsureValue on inline table error: %v", err)
		}
		if got, want := readTestFile(t, path), "[a]\nobj = 'scalar'\n"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})

	t.Run("map values are still rejected", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("map-value.toml")
		writeTestFile(t, path, "arr = [{x = 1}]\n")
		// RemoveValue cannot compare whole inline tables because maps are not TOML
		// values; only scalars and arrays can be passed as the search value.
		TOML(path).Section("arr").RemoveValue(map[string]any{"x": 1})
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "cannot be tables/maps") {
			t.Fatalf("RemoveValue map error = %v", err)
		}
		if got := readTestFile(t, path); got != "arr = [{x = 1}]\n" {
			t.Fatalf("file changed after invalid entry: %q", got)
		}
	})
}

func TestTOMLOnlyIfMissingExistingContainers(t *testing.T) {
	ct := setupConfigTest(t)
	tablePath := ct.path("oim-table.toml")
	writeTestFile(t, tablePath, "[a]\nx = 1\n")
	aotPath := ct.path("oim-aot.toml")
	writeTestFile(t, aotPath, "[[items]]\nname = 'a'\n")
	inlinePath := ct.path("oim-inline.toml")
	writeTestFile(t, inlinePath, "a = {x = 1}\n")
	TOML(tablePath).Ensure("a", 1, OnlyIfMissing())
	TOML(aotPath).Ensure("items", 1, OnlyIfMissing())
	TOML(inlinePath).Ensure("a", 1, OnlyIfMissing())
	out, err := runConfigCaptured(t)
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if !strings.Contains(out, "Nothing to do") {
		t.Fatalf("existing containers were modified:\n%s", out)
	}
	for _, tc := range []struct {
		path string
		want string
	}{
		{tablePath, "[a]\nx = 1\n"},
		{aotPath, "[[items]]\nname = 'a'\n"},
		{inlinePath, "a = {x = 1}\n"},
	} {
		if got := readTestFile(t, tc.path); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.path, got, tc.want)
		}
	}
}
