package config

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/pirST/archconf"
)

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
