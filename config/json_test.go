package config

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/pirST/archconf"
)

func TestJSONNewFileAndNestedSections(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("new.json")
	JSON(path).
		Ensure("root", "r", AtEnd()).
		Section("section", "nested").Ensure("key", []any{1, 2}, AtEnd())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := `{
  "root": "r",
  "section": {
    "nested": {
      "key": [
        1,
        2
      ]
    }
  }
}
`
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}
}

func TestJSONPositionsAndUpdates(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("edit.json")
	writeTestFile(t, path, `{
  "a": 1,
  "obj": {
    "x": "old",
    "y": 2
  }
}
`)
	JSON(path).
		Ensure("b", 2, AtBeginning()).
		Ensure("c", 3, AtEnd()).
		Section("obj").Ensure("x", "new", AtEnd()).
		Section("obj").Ensure("z", 4, AtBeginning())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := `{
  "b": 2,
  "a": 1,
  "obj": {
    "z": 4,
    "x": "new",
    "y": 2
  },
  "c": 3
}
`
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}
}

func TestJSONCompactAndMissingSection(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("compact.json")
	writeTestFile(t, path, `{"a":1,"b":{"x":1}}`)
	JSON(path).
		Ensure("first", 0, AtBeginning()).
		Section("b").Ensure("y", 2, AtEnd()).
		Section("n").Ensure("k", 3, AtEnd())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := `{"first":0,"a":1,"b":{"x":1,"y":2},"n":{"k":3}}`
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}

	// A second run must leave the file unchanged.
	resetConfigQueue(t)
	JSON(path).
		Ensure("first", 0, AtBeginning()).
		Section("b").Ensure("y", 2, AtEnd()).
		Section("n").Ensure("k", 3, AtEnd())
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("second Run() error: %v", err)
	}
	if !strings.Contains(out.String(), "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second stdout = %q", out.String())
	}
}

func TestJSONNewSectionAtBeginning(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("section-begin.json")
	writeTestFile(t, path, "{\n  \"a\": 1\n}\n")
	JSON(path).Section("first").Ensure("x", 2, SectionAtBeginning())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := `{
  "first": {
    "x": 2
  },
  "a": 1
}
`
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}
}

func TestJSONOnlyIfMissingRequireSectionAndCompositeValues(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("opts.json")
	writeTestFile(t, path, `{"a":{"key":"old"},"n":null}`+"\n")
	JSON(path).
		Section("a").Ensure("key", "new", OnlyIfMissing()).
		Section("a").Ensure("obj", map[string]any{"x": 1}, AtEnd()).
		Section("a").Ensure("arr", []any{true, nil}, AtEnd())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	got := readTestFile(t, path)
	if !strings.Contains(got, `"key":"old"`) || !strings.Contains(got, `"x":1`) || !strings.Contains(got, `true`) {
		t.Fatalf("file = %s", got)
	}

	resetConfigQueue(t)
	JSON(path).Section("missing").Ensure("k", "v", RequireSection())
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "RequireSection") {
		t.Fatalf("Run() error = %v, want RequireSection", err)
	}

	resetConfigQueue(t)
	JSON(path).Section("n").Ensure("k", "v")
	err = archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "not an object") {
		t.Fatalf("Run() error = %v, want not-an-object", err)
	}
}

func TestJSONValidation(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("bad.json")

	t.Run("duplicate", func(t *testing.T) {
		resetConfigQueue(t)
		JSON(path).Ensure("a", 1)
		JSON(path).Ensure("a", 2)
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "duplicate entry") {
			t.Fatalf("Run() error = %v", err)
		}
	})
	t.Run("unsupported value", func(t *testing.T) {
		resetConfigQueue(t)
		JSON(path).Ensure("a", make(chan int))
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "value") {
			t.Fatalf("Run() error = %v", err)
		}
	})
	t.Run("invalid existing json", func(t *testing.T) {
		resetConfigQueue(t)
		writeTestFile(t, path, `{"a": }`)
		JSON(path).Ensure("b", 1)
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "invalid JSON") && !strings.Contains(err.Error(), "unexpected") {
			t.Fatalf("Run() error = %v", err)
		}
		if got := readTestFile(t, path); got != `{"a": }` {
			t.Fatalf("invalid file was changed: %q", got)
		}
		_ = os.Remove(path)
	})
	t.Run("top level array", func(t *testing.T) {
		resetConfigQueue(t)
		writeTestFile(t, path, `[1, 2]`)
		JSON(path).Ensure("a", 1)
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "top-level") {
			t.Fatalf("Run() error = %v", err)
		}
	})
}
