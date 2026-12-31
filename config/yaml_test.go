package config

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/pirST/archconf"
	"gopkg.in/yaml.v3"
)

func decodeYAML(t *testing.T, content string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := yaml.Unmarshal([]byte(content), &out); err != nil {
		t.Fatalf("invalid YAML %q: %v", content, err)
	}
	return out
}

func TestYAMLNewFileAndPositions(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("new.yaml")
	YAML(path).
		Ensure("root", "r", AtEnd()).
		Section("editor").
		Ensure("tab_width", 4, AtEnd()).
		Ensure("theme", "dark", AtBeginning()).
		Section("tool", "settings").Ensure("enabled", true, AtEnd())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := "root: r\neditor:\n  theme: dark\n  tab_width: 4\ntool:\n  settings:\n    enabled: true\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%q\nwant:\n%q", got, want)
	}
	got := decodeYAML(t, readTestFile(t, path))
	if got["root"] != "r" {
		t.Fatalf("decoded root = %#v", got["root"])
	}

	resetConfigQueue(t)
	YAML(path).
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

func TestYAMLUpdateInsertAndComments(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("edit.yaml")
	writeTestFile(t, path, `# header
a: 1
obj:
  # x comment
  x: old # inline
  y: 2
`)
	YAML(path).
		Ensure("b", 2, AtBeginning()).
		Ensure("c", 3, AtEnd()).
		Section("obj").
		Ensure("x", "new", AtEnd()).
		Ensure("z", 4, AtBeginning()).
		Ensure("last", 5, AtEnd())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	got := readTestFile(t, path)
	for _, want := range []string{"# header", "# x comment", "# inline", "x: new", "y: 2", "z: 4", "last: 5"} {
		if !strings.Contains(got, want) {
			t.Errorf("file missing %q:\n%s", want, got)
		}
	}
	// Key order: b before a before c; z before x before y before last.
	order := []string{"b:", "a:", "obj:", "z:", "x:", "y:", "last:", "c:"}
	last := -1
	for _, item := range order {
		idx := strings.Index(got, item)
		if idx < 0 || idx < last {
			t.Fatalf("key order broken at %q:\n%s", item, got)
		}
		last = idx
	}
	// Semantics via YAML parser.
	var decoded map[string]any
	if err := yaml.Unmarshal([]byte(got), &decoded); err != nil {
		t.Fatalf("result is not valid YAML: %v\n%s", err, got)
	}
	objMap, ok := decoded["obj"].(map[string]any)
	if !ok || objMap["x"] != "new" || objMap["z"] != 4 || objMap["last"] != 5 {
		t.Fatalf("decoded = %#v", decoded)
	}
}

func TestYAMLNewSectionPositions(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("sections.yaml")
	writeTestFile(t, path, "a: 1\n")
	YAML(path).
		Section("first").Ensure("x", 1, SectionAtBeginning()).
		Section("last").Ensure("y", 2, SectionAtEnd())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	got := readTestFile(t, path)
	if !(strings.Index(got, "first:") < strings.Index(got, "a:") && strings.Index(got, "a:") < strings.Index(got, "last:")) {
		t.Fatalf("section order wrong:\n%s", got)
	}
}

func TestYAMLNewSectionAtBeginning(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("section-begin.yaml")
	writeTestFile(t, path, "a: 1\n")
	YAML(path).Section("first").Ensure("x", 2, SectionAtBeginning())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := "first:\n  x: 2\na: 1\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
}

func TestYAMLOnlyIfMissingRequireSectionAndComposite(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("opts.yaml")
	writeTestFile(t, path, "a:\n  key: old\n")
	YAML(path).
		Section("a").Ensure("key", "new", OnlyIfMissing()).
		Section("a").Ensure("obj", map[string]any{"x": 1}, AtEnd()).
		Section("a").Ensure("arr", []any{"one", "two"}, AtEnd())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	var decoded map[string]any
	if err := yaml.Unmarshal([]byte(readTestFile(t, path)), &decoded); err != nil {
		t.Fatalf("invalid YAML: %v", err)
	}
	a := decoded["a"].(map[string]any)
	if a["key"] != "old" {
		t.Fatalf("OnlyIfMissing changed key: %#v", a)
	}
	if _, ok := a["obj"].(map[string]any); !ok {
		t.Fatalf("obj = %#v", a["obj"])
	}
	if arr, ok := a["arr"].([]any); !ok || len(arr) != 2 {
		t.Fatalf("arr = %#v", a["arr"])
	}

	resetConfigQueue(t)
	YAML(path).Section("missing").Ensure("k", "v", RequireSection())
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "RequireSection") {
		t.Fatalf("Run() error = %v, want RequireSection", err)
	}
}

func TestYAMLValidation(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("bad.yaml")

	t.Run("invalid existing", func(t *testing.T) {
		resetConfigQueue(t)
		writeTestFile(t, path, "a: [1, 2\n")
		YAML(path).Ensure("b", 1)
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "parsing YAML") {
			t.Fatalf("Run() error = %v", err)
		}
	})
	t.Run("top level scalar", func(t *testing.T) {
		resetConfigQueue(t)
		writeTestFile(t, path, "just a string\n")
		YAML(path).Ensure("b", 1)
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "top-level YAML") {
			t.Fatalf("Run() error = %v", err)
		}
	})
}

func runYAMLConfig(t *testing.T) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v\nstderr: %s", err, errOut.String())
	}
	return out.String()
}

func runYAMLConfigError(t *testing.T, want string) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut})
	if err == nil {
		t.Fatalf("Run() succeeded, want error containing %q\nstdout: %s", want, out.String())
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("Run() error = %v, want error containing %q", err, want)
	}
}

func assertYAMLNoChange(t *testing.T) {
	t.Helper()
	out := runYAMLConfig(t)
	if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
		t.Fatalf("run was not a no-op:\n%s", out)
	}
}

func assertYAMLDecoded(t *testing.T, path, want string) {
	t.Helper()
	got := readTestFile(t, path)
	var gotValue, wantValue any
	if err := yaml.Unmarshal([]byte(got), &gotValue); err != nil {
		t.Fatalf("invalid YAML in %s: %v\n%s", path, err, got)
	}
	if err := yaml.Unmarshal([]byte(want), &wantValue); err != nil {
		t.Fatalf("invalid expected YAML: %v", err)
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Fatalf("decoded YAML mismatch:\ngot:  %#v\nwant: %#v\nfile:\n%s", gotValue, wantValue, got)
	}
}

func TestYAMLSequenceIndices(t *testing.T) {
	t.Run("update append and idempotent", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("seq.yaml")
		writeTestFile(t, path, "args:\n  - one\n  - two\n")
		configure := func() {
			YAML(path).
				Section("args").Index(0).EnsureValue("ONE").
				Section("args").Index(1).EnsureValue("two").
				Section("args").Index(2).EnsureValue("three")
		}
		configure()
		runYAMLConfig(t)
		want := "args:\n  - ONE\n  - two\n  - three\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("only if missing", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("only.yaml")
		writeTestFile(t, path, "args:\n  - one\n  - two\n")
		configure := func() {
			YAML(path).
				Section("args").Index(0).EnsureValue("changed", OnlyIfMissing()).
				Section("args").Index(2).EnsureValue("three", OnlyIfMissing())
		}
		configure()
		runYAMLConfig(t)
		want := "args:\n  - one\n  - two\n  - three\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("index beyond length", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("beyond.yaml")
		writeTestFile(t, path, "args:\n  - one\n  - two\n")
		YAML(path).Section("args").Index(3).EnsureValue("four")
		runYAMLConfigError(t, "cannot access index 3")
		if got, want := readTestFile(t, path), "args:\n  - one\n  - two\n"; got != want {
			t.Fatalf("file changed after error: %q", got)
		}
	})
}

func TestYAMLObjectArrays(t *testing.T) {
	t.Run("update nested keys and append in existing file", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("servers.yaml")
		writeTestFile(t, path, "servers:\n  - host: a\n    port: 1\n  - host: old\n    port: 2\n")
		configure := func() {
			YAML(path).
				Section("servers").Index(1).Ensure("host", "new").
				Section("servers").Index(1).Ensure("port", 2).
				Section("servers").Index(0).Child("limits").Ensure("port", 8080).
				Section("servers").Index(2).Ensure("host", "c")
		}
		configure()
		runYAMLConfig(t)
		want := "servers:\n" +
			"  - host: a\n" +
			"    port: 1\n" +
			"    limits:\n" +
			"      port: 8080\n" +
			"  - host: new\n" +
			"    port: 2\n" +
			"  - host: c\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("create from empty file", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("empty-servers.yaml")
		writeTestFile(t, path, "")
		YAML(path).
			Section("servers").Index(0).Ensure("host", "x").
			Section("servers").Index(1).Ensure("host", "z")
		runYAMLConfig(t)
		want := "servers:\n  - host: x\n  - host: z\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		assertYAMLDecoded(t, path, want)
	})

	t.Run("create missing container in existing file", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("existing.yaml")
		writeTestFile(t, path, "a: 1\n")
		YAML(path).
			Section("servers").Index(0).Ensure("host", "x").
			Section("deep", "more").Index(0).Child("limit").Ensure("max", 3)
		runYAMLConfig(t)
		want := "a: 1\n" +
			"servers:\n" +
			"  - host: x\n" +
			"deep:\n" +
			"  more:\n" +
			"    - limit:\n" +
			"        max: 3\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		assertYAMLDecoded(t, path, want)
	})

	t.Run("new nested sequences only create index zero", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("matrix.yaml")
		writeTestFile(t, path, "")
		YAML(path).Section("matrix").Index(0).Index(0).Ensure("v", 1)
		runYAMLConfig(t)
		want := "matrix:\n  - - v: 1\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		assertYAMLDecoded(t, path, want)
	})
}

func TestYAMLEnsureValue(t *testing.T) {
	t.Run("key path replaces whole array and preserves comments", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("whole.yaml")
		writeTestFile(t, path, "# config\nargs: # list\n  - a\n  - b\nlegacy: keep\n")
		configure := func() {
			YAML(path).
				Section("args").EnsureValue([]any{"x", "z"}).
				Section("legacy").EnsureValue("keep")
		}
		configure()
		runYAMLConfig(t)
		want := "# config\nargs: # list\n  - x\n  - z\nlegacy: keep\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("key path inserts missing key with position", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("insert.yaml")
		writeTestFile(t, path, "a: 1\n")
		YAML(path).Section("args").EnsureValue([]any{"x", "z"}, AtBeginning())
		runYAMLConfig(t)
		want := "args:\n  - x\n  - z\na: 1\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("key path under existing section", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("under.yaml")
		writeTestFile(t, path, "obj:\n  x: 1\n")
		YAML(path).Section("obj", "new").EnsureValue(2)
		runYAMLConfig(t)
		want := "obj:\n  x: 1\n  new: 2\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
	})

	t.Run("index path updates equal value and appends", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("index.yaml")
		writeTestFile(t, path, "args:\n  - a\n  - b\n")
		configure := func() {
			YAML(path).
				Section("args").Index(0).EnsureValue("A").
				Section("args").Index(1).EnsureValue("b").
				Section("args").Index(2).EnsureValue("c")
		}
		configure()
		runYAMLConfig(t)
		want := "args:\n  - A\n  - b\n  - c\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("index path only if missing", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("index-only.yaml")
		writeTestFile(t, path, "args:\n  - a\n  - b\n")
		configure := func() {
			YAML(path).
				Section("args").Index(0).EnsureValue("changed", OnlyIfMissing()).
				Section("args").Index(2).EnsureValue("c", OnlyIfMissing())
		}
		configure()
		runYAMLConfig(t)
		want := "args:\n  - a\n  - b\n  - c\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("index path creates nested container from empty file", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("index-nested.yaml")
		writeTestFile(t, path, "")
		configure := func() {
			YAML(path).Section("a", "b").Index(0).EnsureValue(1)
		}
		configure()
		runYAMLConfig(t)
		want := "a:\n  b:\n    - 1\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})
}

func TestYAMLRemove(t *testing.T) {
	t.Run("remove keys and a section", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove.yaml")
		writeTestFile(t, path, "# keep header\na: 1\n# remove b\nb: 2 # inline b\nsection:\n  x: 1\n  y: 2\nlegacy:\n  keep: true\nkeep: true\n")
		configure := func() {
			YAML(path).
				Remove("b").
				Section("section").Remove("x").
				Section("section").Remove("missing").
				Section("legacy").Remove()
		}
		configure()
		runYAMLConfig(t)
		want := "# keep header\na: 1\nsection:\n  y: 2\nkeep: true\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("remove section drops its comments only", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove-section.yaml")
		writeTestFile(t, path, "a: 1\n# drop me\nlegacy: # inline legacy\n  x: 1\nb: 2\n")
		configure := func() {
			YAML(path).Section("legacy").Remove()
		}
		configure()
		runYAMLConfig(t)
		want := "a: 1\nb: 2\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("remove key inside indexed object", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove-indexed.yaml")
		writeTestFile(t, path, "servers:\n  - host: a\n    port: 1\n    note: keep\n  - host: b\n    port: 2\n")
		configure := func() {
			YAML(path).
				Section("servers").Index(0).Remove("port").
				Section("servers").Index(1).Remove("missing")
		}
		configure()
		runYAMLConfig(t)
		want := "servers:\n  - host: a\n    note: keep\n  - host: b\n    port: 2\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("remove missing entries is a no-op", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove-missing.yaml")
		content := "a: 1\nsection:\n  x: 1\n"
		writeTestFile(t, path, content)
		YAML(path).
			Remove("missing").
			Section("section").Remove("missing").
			Section("missing").Remove("x")
		assertYAMLNoChange(t)
		if got := readTestFile(t, path); got != content {
			t.Fatalf("file changed: %q", got)
		}

		resetConfigQueue(t)
		YAML(path).Section("missing").Remove()
		assertYAMLNoChange(t)
		if got := readTestFile(t, path); got != content {
			t.Fatalf("file changed after removing a missing section: %q", got)
		}
	})
}

func TestYAMLRemoveValue(t *testing.T) {
	t.Run("removes all occurrences and keeps other comments", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove-value.yaml")
		writeTestFile(t, path, "# args\nargs:\n  # first\n  - --debug\n  # second\n  - --verbose\n  - --debug # inline debug\n  - --debug\nother: 1\n")
		configure := func() {
			YAML(path).Section("args").RemoveValue("--debug")
		}
		configure()
		runYAMLConfig(t)
		want := "# args\nargs:\n  # second\n  - --verbose\nother: 1\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("absent value and missing target are no-ops", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove-value-noop.yaml")
		content := "args:\n  - a\n  - b\n"
		writeTestFile(t, path, content)
		YAML(path).
			Section("args").RemoveValue("c").
			Section("missing").RemoveValue("x")
		assertYAMLNoChange(t)
		if got := readTestFile(t, path); got != content {
			t.Fatalf("file changed: %q", got)
		}
	})

	t.Run("indexed sequence targets", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove-value-indexed.yaml")
		writeTestFile(t, path, "groups:\n  - - a\n    - b\n  - - b\n    - c\n")
		configure := func() {
			YAML(path).
				Section("groups").Index(0).RemoveValue("b").
				Section("groups").Index(1).RemoveValue("b")
		}
		configure()
		runYAMLConfig(t)
		want := "groups:\n  - - a\n  - - c\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		assertYAMLDecoded(t, path, want)
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("removes equal mapping elements", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("remove-value-maps.yaml")
		writeTestFile(t, path, "servers:\n  - host: a\n    port: 1\n  - host: b\n    port: 2\n")
		configure := func() {
			YAML(path).Section("servers").RemoveValue(map[string]any{"host": "a", "port": 1})
		}
		configure()
		runYAMLConfig(t)
		want := "servers:\n  - host: b\n    port: 2\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("non-sequence target", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			content string
			path    []string
		}{
			{"scalar", "a: 1\n", []string{"a"}},
			{"mapping", "obj:\n  x: 1\n", []string{"obj"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ct := setupConfigTest(t)
				path := ct.path("remove-value-bad.yaml")
				writeTestFile(t, path, tc.content)
				YAML(path).Section(tc.path...).RemoveValue("x")
				runYAMLConfigError(t, "not a sequence")
				if got := readTestFile(t, path); got != tc.content {
					t.Fatalf("file changed after error: %q", got)
				}
			})
		}
	})
}

func TestYAMLTruncate(t *testing.T) {
	t.Run("removes tail and is idempotent", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("truncate.yaml")
		writeTestFile(t, path, "# args\nargs:\n  # one\n  - one\n  - two # inline two\n  - three\nother: 1\n")
		configure := func() {
			YAML(path).Section("args").Truncate(2)
		}
		configure()
		runYAMLConfig(t)
		want := "# args\nargs:\n  # one\n  - one\n  - two # inline two\nother: 1\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("no-op when sequence is already short enough", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("truncate-noop.yaml")
		content := "args:\n  - a\n  - b\n"
		writeTestFile(t, path, content)
		YAML(path).Section("args").Truncate(5)
		assertYAMLNoChange(t)
		if got := readTestFile(t, path); got != content {
			t.Fatalf("file changed: %q", got)
		}

		resetConfigQueue(t)
		YAML(path).Section("args").Truncate(2)
		assertYAMLNoChange(t)
		if got := readTestFile(t, path); got != content {
			t.Fatalf("file changed: %q", got)
		}
	})

	t.Run("truncate to zero", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("truncate-zero.yaml")
		writeTestFile(t, path, "args:\n  - a\n  - b\n")
		configure := func() {
			YAML(path).Section("args").Truncate(0)
		}
		configure()
		runYAMLConfig(t)
		if got, want := readTestFile(t, path), "args: []\n"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("indexed sequence targets", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("truncate-indexed.yaml")
		writeTestFile(t, path, "groups:\n  - - a\n    - b\n    - c\n  - - d\n    - e\n")
		configure := func() {
			YAML(path).
				Section("groups").Index(0).Truncate(2).
				Section("groups").Index(1).Truncate(1)
		}
		configure()
		runYAMLConfig(t)
		want := "groups:\n  - - a\n    - b\n  - - d\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		assertYAMLDecoded(t, path, want)
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("missing target is a no-op", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("truncate-missing.yaml")
		content := "args:\n  - a\n"
		writeTestFile(t, path, content)
		YAML(path).Section("missing").Truncate(1)
		assertYAMLNoChange(t)
		if got := readTestFile(t, path); got != content {
			t.Fatalf("file changed: %q", got)
		}
	})

	t.Run("non-sequence target", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			content string
			path    []string
		}{
			{"scalar", "a: 1\n", []string{"a"}},
			{"mapping", "obj:\n  x: 1\n", []string{"obj"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ct := setupConfigTest(t)
				path := ct.path("truncate-bad.yaml")
				writeTestFile(t, path, tc.content)
				YAML(path).Section(tc.path...).Truncate(1)
				runYAMLConfigError(t, "not a sequence")
				if got := readTestFile(t, path); got != tc.content {
					t.Fatalf("file changed after error: %q", got)
				}
			})
		}
	})
}

func TestYAMLReplacementPreservesCommentsAndAnchors(t *testing.T) {
	t.Run("mapping value preserves comments and anchor", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("anchor.yaml")
		writeTestFile(t, path, "# header\nhost: &h old # inline host\nother: *h\n")
		configure := func() {
			YAML(path).Ensure("host", "new")
		}
		configure()
		runYAMLConfig(t)
		want := "# header\nhost: &h new # inline host\nother: *h\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("sequence element preserves comments", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("seq-comments.yaml")
		writeTestFile(t, path, "args:\n  # first arg\n  - one # inline one\n  - two\n")
		configure := func() {
			YAML(path).Section("args").Index(0).EnsureValue("ONE")
		}
		configure()
		runYAMLConfig(t)
		want := "args:\n  # first arg\n  - ONE # inline one\n  - two\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})
}

func TestYAMLTypeMismatchAndIndexErrors(t *testing.T) {
	cases := []struct {
		name      string
		content   string
		configure func(path string)
		want      string
	}{
		{
			name:      "scalar parent for key",
			content:   "a: 1\n",
			configure: func(path string) { YAML(path).Section("a").Ensure("b", 2) },
			want:      "not a mapping",
		},
		{
			name:      "sequence parent for key",
			content:   "arr:\n  - one\n",
			configure: func(path string) { YAML(path).Section("arr").Ensure("key", 1) },
			want:      "not a mapping",
		},
		{
			name:      "mapping parent for index",
			content:   "arr:\n  key: 1\n",
			configure: func(path string) { YAML(path).Section("arr").Index(0).EnsureValue("x") },
			want:      "not a sequence",
		},
		{
			name:      "scalar parent for index",
			content:   "a: 1\n",
			configure: func(path string) { YAML(path).Section("a").Index(0).EnsureValue("x") },
			want:      "not a sequence",
		},
		{
			name:      "root is mapping not sequence",
			content:   "a: 1\n",
			configure: func(path string) { YAML(path).Index(0).EnsureValue("x") },
			want:      "not a sequence",
		},
		{
			name:      "index beyond sequence length",
			content:   "servers:\n  - host: a\n",
			configure: func(path string) { YAML(path).Section("servers").Index(2).Ensure("host", "c") },
			want:      "cannot create index 2",
		},
		{
			name:      "ensure value index beyond length",
			content:   "args:\n  - a\n",
			configure: func(path string) { YAML(path).Section("args").Index(2).EnsureValue("x") },
			want:      "cannot access index 2",
		},
		{
			name:      "new sequence index not zero",
			content:   "",
			configure: func(path string) { YAML(path).Section("args").Index(1).EnsureValue("x") },
			want:      "only index 0 can be created",
		},
		{
			name:      "new nested sequence index not zero",
			content:   "",
			configure: func(path string) { YAML(path).Section("matrix").Index(0).Index(1).EnsureValue("x") },
			want:      "only index 0 can be created",
		},
		{
			name:      "new sequence index not zero for ensure",
			content:   "",
			configure: func(path string) { YAML(path).Section("args").Index(1).Ensure("k", 1) },
			want:      "only index 0 can be created",
		},
		{
			name:      "new nested sequence index not zero for ensure",
			content:   "",
			configure: func(path string) { YAML(path).Section("matrix").Index(0).Index(1).Ensure("v", 1) },
			want:      "only index 0 can be created",
		},
		{
			name:      "remove parent is scalar",
			content:   "a: 1\n",
			configure: func(path string) { YAML(path).Section("a").Remove("b") },
			want:      "not a mapping",
		},
		{
			name:      "remove value non-sequence",
			content:   "a: 1\n",
			configure: func(path string) { YAML(path).Section("a").RemoveValue("x") },
			want:      "not a sequence",
		},
		{
			name:      "truncate non-sequence",
			content:   "a: 1\n",
			configure: func(path string) { YAML(path).Section("a").Truncate(1) },
			want:      "not a sequence",
		},
		{
			name:      "key under indexed scalar",
			content:   "arr:\n  - one\n",
			configure: func(path string) { YAML(path).Section("arr").Index(0).Ensure("host", "x") },
			want:      "not a mapping",
		},
		{
			name:      "index into mapping",
			content:   "arr:\n  key: 1\n",
			configure: func(path string) { YAML(path).Section("arr").Index(0).RemoveValue("x") },
			want:      "not a sequence",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct := setupConfigTest(t)
			path := ct.path("bad.yaml")
			writeTestFile(t, path, tc.content)
			tc.configure(path)
			runYAMLConfigError(t, tc.want)
			if got := readTestFile(t, path); got != tc.content {
				t.Fatalf("file changed after error: %q", got)
			}
		})
	}
}

func TestYAMLEmptyContent(t *testing.T) {
	t.Run("ensure creates mapping from empty file", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("empty.yaml")
		writeTestFile(t, path, "")
		configure := func() {
			YAML(path).Ensure("root", "r")
		}
		configure()
		runYAMLConfig(t)
		if got, want := readTestFile(t, path), "root: r\n"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("ensure creates nested structure from whitespace-only file", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("whitespace.yaml")
		writeTestFile(t, path, "  \n\t\n")
		YAML(path).Section("a", "b").Ensure("c", 1)
		runYAMLConfig(t)
		if got, want := readTestFile(t, path), "a:\n  b:\n    c: 1\n"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})

	t.Run("ensure value creates sequence from empty file", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("empty-seq.yaml")
		writeTestFile(t, path, "")
		YAML(path).Section("args").Index(0).EnsureValue("x")
		runYAMLConfig(t)
		if got, want := readTestFile(t, path), "args:\n  - x\n"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})

	t.Run("removals are no-ops on whitespace content", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("empty-remove.yaml")
		content := "  \n"
		writeTestFile(t, path, content)
		YAML(path).
			Remove("a").
			Section("b").RemoveValue("x").
			Section("c").Truncate(1).
			Section("d").Remove("x").
			Section("e").Remove()
		assertYAMLNoChange(t)
		if got := readTestFile(t, path); got != content {
			t.Fatalf("file changed: %q", got)
		}
	})

	t.Run("root ensure with require section creates key", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("empty-require-root.yaml")
		writeTestFile(t, path, "")
		configure := func() {
			YAML(path).Ensure("k", "v", RequireSection())
		}
		configure()
		runYAMLConfig(t)
		if got, want := readTestFile(t, path), "k: v\n"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})
}

func TestYAMLRequireSection(t *testing.T) {
	t.Run("ensure creates final key under existing required section", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("require-ensure.yaml")
		writeTestFile(t, path, "obj:\n  x: 1\n")
		configure := func() {
			YAML(path).Section("obj").Ensure("new", 2, RequireSection())
		}
		configure()
		runYAMLConfig(t)
		want := "obj:\n  x: 1\n  new: 2\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file:\n%q\nwant:\n%q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("ensure errors on missing intermediate section", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("require-missing.yaml")
		content := "obj:\n  x: 1\n"
		writeTestFile(t, path, content)
		YAML(path).Section("obj", "sub").Ensure("k", 1, RequireSection())
		runYAMLConfigError(t, "RequireSection")
		if got := readTestFile(t, path); got != content {
			t.Fatalf("file changed after error: %q", got)
		}
	})

	t.Run("ensure errors on missing array element", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("require-array.yaml")
		content := "servers:\n  - host: a\n"
		writeTestFile(t, path, content)
		YAML(path).Section("servers").Index(1).Ensure("host", "b", RequireSection())
		runYAMLConfigError(t, "RequireSection")
		if got := readTestFile(t, path); got != content {
			t.Fatalf("file changed after error: %q", got)
		}
	})

	t.Run("ensure value key requires existing target", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("require-value.yaml")
		writeTestFile(t, path, "a: 1\n")
		configure := func() {
			YAML(path).Section("a").EnsureValue(2, RequireSection())
		}
		configure()
		runYAMLConfig(t)
		if got, want := readTestFile(t, path), "a: 2\n"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("ensure value key errors on missing target", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("require-value-missing.yaml")
		content := "a: 1\n"
		writeTestFile(t, path, content)
		YAML(path).Section("b").EnsureValue(2, RequireSection())
		runYAMLConfigError(t, "RequireSection")
		if got := readTestFile(t, path); got != content {
			t.Fatalf("file changed after error: %q", got)
		}
	})

	t.Run("ensure value key errors on missing intermediate", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("require-value-intermediate.yaml")
		content := "a:\n  x: 1\n"
		writeTestFile(t, path, content)
		YAML(path).Section("a", "b").EnsureValue(2, RequireSection())
		runYAMLConfigError(t, "RequireSection")
		if got := readTestFile(t, path); got != content {
			t.Fatalf("file changed after error: %q", got)
		}
	})

	t.Run("ensure value index requires existing element", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("require-index.yaml")
		writeTestFile(t, path, "args:\n  - a\n")
		configure := func() {
			YAML(path).Section("args").Index(0).EnsureValue("A", RequireSection())
		}
		configure()
		runYAMLConfig(t)
		if got, want := readTestFile(t, path), "args:\n  - A\n"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
		resetConfigQueue(t)
		configure()
		assertYAMLNoChange(t)
	})

	t.Run("ensure value index errors on append", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("require-index-append.yaml")
		content := "args:\n  - a\n"
		writeTestFile(t, path, content)
		YAML(path).Section("args").Index(1).EnsureValue("b", RequireSection())
		runYAMLConfigError(t, "RequireSection")
		if got := readTestFile(t, path); got != content {
			t.Fatalf("file changed after error: %q", got)
		}
	})

	t.Run("ensure value index errors on missing container", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("require-index-container.yaml")
		content := "a: 1\n"
		writeTestFile(t, path, content)
		YAML(path).Section("missing").Index(0).EnsureValue("b", RequireSection())
		runYAMLConfigError(t, "RequireSection")
		if got := readTestFile(t, path); got != content {
			t.Fatalf("file changed after error: %q", got)
		}
	})
}

func TestYAMLRemovalRequireSection(t *testing.T) {
	cases := []struct {
		name        string
		content     string
		e           entry
		wantErr     string
		wantChanged bool
	}{
		{
			name:    "remove missing section requires section",
			content: "a: 1\n",
			e:       entry{path: []pathSegment{{key: "missing"}}, op: opRemove, opts: entryOptions{requireSection: true}},
			wantErr: "RequireSection",
		},
		{
			name:    "remove missing key requires parent section",
			content: "a: 1\n",
			e:       entry{path: []pathSegment{{key: "missing"}, {key: "x"}}, op: opRemove, key: "x", opts: entryOptions{requireSection: true}},
			wantErr: "RequireSection",
		},
		{
			name:        "remove missing key under existing section is a no-op",
			content:     "section:\n  x: 1\n",
			e:           entry{path: []pathSegment{{key: "section"}, {key: "missing"}}, op: opRemove, key: "missing", opts: entryOptions{requireSection: true}},
			wantChanged: false,
		},
		{
			name:    "remove value missing target requires section",
			content: "a: 1\n",
			e:       entry{path: []pathSegment{{key: "missing"}}, op: opRemoveValue, value: "x", opts: entryOptions{requireSection: true}},
			wantErr: "RequireSection",
		},
		{
			name:    "truncate missing target requires section",
			content: "a: 1\n",
			e:       entry{path: []pathSegment{{key: "missing"}}, op: opTruncate, value: 1, opts: entryOptions{requireSection: true}},
			wantErr: "RequireSection",
		},
		{
			name:    "remove value missing indexed target requires section",
			content: "args:\n  - a\n",
			e:       entry{path: []pathSegment{{key: "args"}, {index: 1, isIndex: true}}, op: opRemoveValue, value: "x", opts: entryOptions{requireSection: true}},
			wantErr: "RequireSection",
		},
		{
			name:        "empty content remove missing key is a no-op",
			content:     "",
			e:           entry{path: []pathSegment{{key: "a"}}, op: opRemove, key: "a", opts: entryOptions{requireSection: true}},
			wantChanged: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, changed, err := applyYAML(tc.content, []entry{tc.e})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("applyYAML() error = %v, want error containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("applyYAML() error: %v", err)
			}
			if changed != tc.wantChanged {
				t.Fatalf("applyYAML() changed = %v, want %v (result %q)", changed, tc.wantChanged, got)
			}
			if got != tc.content {
				t.Fatalf("applyYAML() content = %q, want unchanged %q", got, tc.content)
			}
		})
	}
}
