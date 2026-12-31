package config

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/pirST/archconf"
)

func runJSONCTest(t *testing.T) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut})
	return out.String(), err
}

func TestJSONCCommentsAndTrailingCommas(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("app.jsonc")
	writeTestFile(t, path, `// header comment
{
  // before a
  "a": 1, // after a
  "obj": {
    "x": "old", /* inline */
  },
}
`)
	JSONC(path).
		Ensure("b", 2, AtEnd()).
		Section("obj").Ensure("x", "new", AtEnd())
	out, err := runJSONCTest(t)
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := `// header comment
{
  // before a
  "a": 1, // after a
  "obj": {
    "x": "new", /* inline */
  },
  "b": 2,
}
`
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}
	for _, s := range []string{"Configuration file (JSONC):", "ensure 2 entries in " + path, `obj.x = "new"`, `b = 2`} {
		if !strings.Contains(out, s) {
			t.Errorf("stdout missing %q:\n%s", s, out)
		}
	}

	resetConfigQueue(t)
	JSONC(path).
		Ensure("b", 2, AtEnd()).
		Section("obj").Ensure("x", "new", AtEnd())
	out, err = runJSONCTest(t)
	if err != nil {
		t.Fatalf("second Run() error: %v", err)
	}
	if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second run was not idempotent:\n%s", out)
	}
	if got := readTestFile(t, path); got != want {
		t.Fatalf("second run changed file:\n%s", got)
	}
}

func TestJSONCCommentsInsideStringsAreNotComments(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("strings.jsonc")
	writeTestFile(t, path, "{\n  \"url\": \"https://example.com/a//b\", // real comment\n  \"pattern\": \"/* not a comment */\"\n}\n")
	JSONC(path).
		Ensure("url", "https://example.org/x//y").
		Ensure("extra", true, AtEnd())
	if _, err := runJSONCTest(t); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := "{\n  \"url\": \"https://example.org/x//y\", // real comment\n  \"pattern\": \"/* not a comment */\",\n  \"extra\": true\n}\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}
}

func TestJSONCArrayTrailingCommaOperations(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("args.jsonc")
	writeTestFile(t, path, "{\n  \"args\": [\n    \"--verbose\",\n    \"--debug\",\n  ],\n}\n")
	JSONC(path).Section("args").Index(2).EnsureValue("--new")
	if _, err := runJSONCTest(t); err != nil {
		t.Fatalf("append Run() error: %v", err)
	}
	want := "{\n  \"args\": [\n    \"--verbose\",\n    \"--debug\",\n    \"--new\",\n  ],\n}\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("append file:\n%s\nwant:\n%s", got, want)
	}

	resetConfigQueue(t)
	JSONC(path).Section("args").RemoveValue("--debug")
	if _, err := runJSONCTest(t); err != nil {
		t.Fatalf("RemoveValue Run() error: %v", err)
	}
	want = "{\n  \"args\": [\n    \"--verbose\",\n    \"--new\",\n  ],\n}\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("RemoveValue file:\n%s\nwant:\n%s", got, want)
	}

	resetConfigQueue(t)
	JSONC(path).Section("args").Truncate(1)
	if _, err := runJSONCTest(t); err != nil {
		t.Fatalf("Truncate Run() error: %v", err)
	}
	want = "{\n  \"args\": [\n    \"--verbose\",\n  ],\n}\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("Truncate file:\n%s\nwant:\n%s", got, want)
	}

	resetConfigQueue(t)
	JSONC(path).
		Section("args").Index(0).EnsureValue("--verbose").
		Section("args").RemoveValue("--debug").
		Section("args").Truncate(1)
	out, err := runJSONCTest(t)
	if err != nil {
		t.Fatalf("idempotent Run() error: %v", err)
	}
	if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
		t.Fatalf("final run was not idempotent:\n%s", out)
	}
}

func TestJSONCNewFileAndPlan(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("new.jsonc")
	JSONC(path).Section("list").Index(0).EnsureValue("x")
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{DryRun: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("dry-run Run() error: %v", err)
	}
	if _, err := os.ReadFile(path); err == nil {
		t.Fatalf("dry-run created %s", path)
	}
	for _, s := range []string{"Configuration file (JSONC):", "list[0] = \"x\"", "Dry run: no changes were applied."} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("dry-run stdout missing %q:\n%s", s, out.String())
		}
	}
	resetConfigQueue(t)
	JSONC(path).Section("list").Index(0).EnsureValue("x")
	if _, err := runJSONCTest(t); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := "{\n  \"list\": [\n    \"x\"\n  ]\n}\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}

	resetConfigQueue(t)
	JSONC(path).Section("list").Index(3).EnsureValue("y")
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("Run() error = %v, want out-of-range error", err)
	}
}

func TestJSONCCommentedEmptyContainers(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("empty.jsonc")
	writeTestFile(t, path, `{
  // keep me
  "obj": {
    // empty object
  },
  "arr": [
    // empty array
  ]
}
`)
	JSONC(path).
		Section("obj").Ensure("x", 1).
		Section("arr").Index(0).EnsureValue("y")
	if _, err := runJSONCTest(t); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := `{
  // keep me
  "obj": {
    // empty object
    "x": 1
  },
  "arr": [
    // empty array
    "y"
  ]
}
`
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}
	resetConfigQueue(t)
	JSONC(path).
		Section("obj").Ensure("x", 1).
		Section("arr").Index(0).EnsureValue("y")
	out, err := runJSONCTest(t)
	if err != nil {
		t.Fatalf("second Run() error: %v", err)
	}
	if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second run was not idempotent:\n%s", out)
	}
}

func TestJSONCCompactTrailingCommas(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("compact.jsonc")
	writeTestFile(t, path, `{"args": ["a",], "obj": {"x": 1,},}`)
	JSONC(path).
		Ensure("new", 2, AtEnd()).
		Section("args").Index(1).EnsureValue("b")
	if _, err := runJSONCTest(t); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := `{"args": ["a","b",], "obj": {"x": 1,},"new": 2,}`
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
}

func TestJSONCCommentOnlyFile(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("comments-only.jsonc")
	writeTestFile(t, path, "// just a header\n")
	JSONC(path).Ensure("a", 1)
	if _, err := runJSONCTest(t); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := "// just a header\n{\n  \"a\": 1\n}\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}
	resetConfigQueue(t)
	JSONC(path).Ensure("a", 1)
	out, err := runJSONCTest(t)
	if err != nil {
		t.Fatalf("second Run() error: %v", err)
	}
	if !strings.Contains(out, "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second run was not idempotent:\n%s", out)
	}

	other := ct.path("block-only.jsonc")
	writeTestFile(t, other, "/* c */")
	resetConfigQueue(t)
	JSONC(other).Ensure("b", 2)
	if _, err := runJSONCTest(t); err != nil {
		t.Fatalf("block Run() error: %v", err)
	}
	want = "/* c */\n{\n  \"b\": 2\n}\n"
	if got := readTestFile(t, other); got != want {
		t.Fatalf("block file:\n%s\nwant:\n%s", got, want)
	}
}

func TestJSONCRemoveKeepsSurroundingComments(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("remove.jsonc")
	writeTestFile(t, path, `{
  // keep a
  "a": 1, // a inline
  // remove b
  "b": 2,
  // keep c
  "c": 3
}
`)
	JSONC(path).Remove("b")
	if _, err := runJSONCTest(t); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := `{
  // keep a
  "a": 1, // a inline
  // remove b
  // keep c
  "c": 3
}
`
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}
}

func TestJSONCValidation(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("bad.jsonc")

	t.Run("invalid existing", func(t *testing.T) {
		resetConfigQueue(t)
		writeTestFile(t, path, `{"a": }`)
		JSONC(path).Ensure("b", 1)
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "invalid JSONC") {
			t.Fatalf("Run() error = %v, want invalid JSONC", err)
		}
		if got := readTestFile(t, path); got != `{"a": }` {
			t.Fatalf("invalid file was changed: %q", got)
		}
	})
	t.Run("top level array", func(t *testing.T) {
		resetConfigQueue(t)
		writeTestFile(t, path, `[1, 2]`)
		JSONC(path).Ensure("a", 1)
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "top-level") {
			t.Fatalf("Run() error = %v", err)
		}
	})
	t.Run("JSONC accepts strict JSON", func(t *testing.T) {
		resetConfigQueue(t)
		writeTestFile(t, path, `{"a": 1}`)
		JSONC(path).Ensure("b", 2)
		if _, err := runJSONCTest(t); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if got := readTestFile(t, path); got != `{"a": 1,"b": 2}` {
			t.Fatalf("file = %q", got)
		}
	})
	t.Run("JSON rejects trailing comma and comments", func(t *testing.T) {
		resetConfigQueue(t)
		writeTestFile(t, path, "{\n  \"a\": 1, // comment\n}\n")
		JSON(path).Ensure("b", 2)
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "invalid JSON") {
			t.Fatalf("Run() error = %v", err)
		}
	})
}
