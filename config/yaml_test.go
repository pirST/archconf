package config

import (
	"bytes"
	"context"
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
