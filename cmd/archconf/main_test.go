package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestHelp(t *testing.T) {
	for _, arg := range []string{"-h", "--help", "help"} {
		var out, errOut bytes.Buffer
		if code := run([]string{arg}, nil, &out, &errOut); code != 0 {
			t.Fatalf("%s: exit code = %d, want 0", arg, code)
		}
		if !strings.Contains(out.String(), "app") || !strings.Contains(out.String(), "aur") {
			t.Fatalf("%s: stdout = %q", arg, out.String())
		}
	}
}

func TestVersion(t *testing.T) {
	for _, arg := range []string{"-V", "--version", "version"} {
		var out, errOut bytes.Buffer
		if code := run([]string{arg}, nil, &out, &errOut); code != 0 {
			t.Fatalf("%s: exit code = %d, want 0", arg, code)
		}
		if got := strings.TrimSpace(out.String()); got != "archconf "+version {
			t.Fatalf("%s: stdout = %q", arg, got)
		}
	}
}

func TestNoArgs(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(nil, nil, &out, &errOut); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "Usage:") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestUnknownModule(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"nope"}, nil, &out, &errOut); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "unknown module") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestAppModuleDispatch(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"app", "--help"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if !strings.Contains(out.String(), "archconf app install") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestAurModuleDispatch(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"aur", "--help"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if !strings.Contains(out.String(), "archconf aur install") {
		t.Fatalf("stdout = %q", out.String())
	}
}
