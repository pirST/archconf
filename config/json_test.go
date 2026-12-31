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

func TestJSONArrayIndicesAndNestedPaths(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("arrays.json")
	writeTestFile(t, path, `{
  "servers": [
    {
      "host": "a",
      "port": 1,
      "limits": {
        "max": 10
      }
    },
    {
      "host": "b"
    }
  ],
  "args": ["x"]
}
`)
	JSON(path).
		Section("servers").Index(0).Ensure("port", 2).
		Section("servers").Index(0).Child("limits").Ensure("max", 20).
		Section("servers").Index(1).Ensure("port", 3).
		Section("servers").Index(2).Ensure("host", "c").
		Section("args").Index(1).EnsureValue("y")
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := `{
  "servers": [
    {
      "host": "a",
      "port": 2,
      "limits": {
        "max": 20
      }
    },
    {
      "host": "b",
      "port": 3
    },
    {
      "host": "c"
    }
  ],
  "args": ["x","y"]
}
`
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}

	resetConfigQueue(t)
	JSON(path).
		Section("servers").Index(0).Ensure("port", 2).
		Section("servers").Index(0).Child("limits").Ensure("max", 20).
		Section("servers").Index(1).Ensure("port", 3).
		Section("servers").Index(2).Ensure("host", "c").
		Section("args").Index(1).EnsureValue("y")
	var out bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("second Run() error: %v", err)
	}
	if !strings.Contains(out.String(), "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second run was not idempotent:\n%s", out.String())
	}
}

func TestJSONEnsureValueWholeArrayAndOnlyIfMissing(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("array-value.json")
	writeTestFile(t, path, "{\n  \"args\": [\"a\", \"b\"]\n}\n")
	JSON(path).
		Section("args").EnsureValue([]any{"c", "d"}).
		Section("args").Index(0).EnsureValue("z", OnlyIfMissing())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := "{\n  \"args\": [\n    \"c\",\n    \"d\"\n  ]\n}\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}
}

func TestJSONRemoveOperations(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("remove.json")
	writeTestFile(t, path, `{
  "keep": 1,
  "legacy": {
    "x": 1
  },
  "args": ["a", "b", "a", "c"],
  "obj": {
    "remove_me": true,
    "stay": 2
  }
}
`)
	JSON(path).
		Section("legacy").Remove().
		Section("obj").Remove("remove_me").
		Section("args").RemoveValue("a").
		Section("args").Truncate(1)
	var out bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := `{
  "keep": 1,
  "args": ["b"],
  "obj": {
    "stay": 2
  }
}
`
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}
	for _, s := range []string{"remove 4 entries in " + path, "remove legacy", "remove obj.remove_me", `remove "a" from args`, "truncate args to 1"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("stdout missing %q:\n%s", s, out.String())
		}
	}

	resetConfigQueue(t)
	JSON(path).
		Section("legacy").Remove().
		Section("obj").Remove("remove_me").
		Section("args").RemoveValue("a").
		Section("args").Truncate(1)
	out.Reset()
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("second Run() error: %v", err)
	}
	if !strings.Contains(out.String(), "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second run was not idempotent:\n%s", out.String())
	}
}

func TestJSONRemovalAndArrayValidation(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("bad-ops.json")
	writeTestFile(t, path, "{\n  \"args\": [1, 2]\n}\n")

	cases := []struct {
		name string
		set  func()
		want string
	}{
		{"remove by index", func() { JSON(path).Section("args").Index(0).Remove() }, "positional"},
		{"remove multiple keys", func() { JSON(path).Remove("a", "b") }, "at most one key"},
		{"ensure value root", func() { JSON(path).EnsureValue(1) }, "requires a target path"},
		{"truncate negative", func() { JSON(path).Section("args").Truncate(-1) }, "non-negative"},
		{"remove root", func() { JSON(path).Remove() }, "file root"},
		{"negative index", func() { JSON(path).Index(-1).Ensure("a", 1) }, "non-negative"},
		{"ensure and remove same key", func() {
			JSON(path).Ensure("a", 1)
			JSON(path).Remove("a")
		}, "duplicate entry"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetConfigQueue(t)
			tc.set()
			err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Run() error = %v, want %q", err, tc.want)
			}
		})
	}

	resetConfigQueue(t)
	JSON(path).Section("missing").EnsureValue(1, RequireSection())
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "RequireSection") {
		t.Fatalf("RequireSection error = %v", err)
	}

	resetConfigQueue(t)
	writeTestFile(t, path, "{\n  \"scalar\": 1\n}\n")
	JSON(path).Section("scalar").Truncate(1)
	err = archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "not an array") {
		t.Fatalf("Truncate non-array error = %v", err)
	}
}
