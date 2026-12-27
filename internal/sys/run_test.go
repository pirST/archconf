package sys

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeScript(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("writing fake %s: %v", name, err)
	}
}

func useEuid(t *testing.T, value int) {
	t.Helper()
	old := euid
	t.Cleanup(func() { euid = old })
	euid = func() int { return value }
}

func TestRunRootAsRootRunsCommandDirectly(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "tool", `printf 'tool:%s' "$*"`)
	t.Setenv("PATH", dir)
	useEuid(t, 0)

	var out, errOut bytes.Buffer
	if err := RunRoot(context.Background(), "tool", []string{"a", "b"}, &out, &errOut); err != nil {
		t.Fatalf("RunRoot() error: %v", err)
	}
	if got, want := out.String(), "tool:a b"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}

func TestRunRootNonRootUsesSudoWithAbsoluteTool(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "tool", `printf 'tool:%s' "$*"`)
	writeScript(t, dir, "sudo", `printf 'sudo:%s' "$*"`)
	t.Setenv("PATH", dir)
	useEuid(t, 1000)

	var out, errOut bytes.Buffer
	if err := RunRoot(context.Background(), "tool", []string{"a", "b"}, &out, &errOut); err != nil {
		t.Fatalf("RunRoot() error: %v", err)
	}
	want := "sudo:-- " + filepath.Join(dir, "tool") + " a b"
	if got := out.String(); got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}

func TestRunRootReturnsExitCode(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "tool", `exit 7`)
	t.Setenv("PATH", dir)
	useEuid(t, 0)

	err := RunRoot(context.Background(), "tool", nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "exited with code 7") {
		t.Fatalf("RunRoot() error = %v, want exit code 7", err)
	}
}

func TestRunRootMissingCommand(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	useEuid(t, 0)

	if err := RunRoot(context.Background(), "tool", nil, nil, nil); err == nil || !strings.Contains(err.Error(), "tool not found") {
		t.Fatalf("RunRoot() error = %v, want not found", err)
	}
}

func TestRunRootNonRootRequiresSudo(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "tool", `exit 0`)
	t.Setenv("PATH", dir)
	useEuid(t, 1000)

	if err := RunRoot(context.Background(), "tool", nil, nil, nil); err == nil || !strings.Contains(err.Error(), "sudo not found") {
		t.Fatalf("RunRoot() error = %v, want missing sudo", err)
	}
}

func TestRunRootCanceledContext(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "tool", `sleep 5`)
	t.Setenv("PATH", dir)
	useEuid(t, 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := RunRoot(ctx, "tool", nil, nil, nil); err == nil {
		t.Fatal("RunRoot() error = nil, want context.Canceled")
	}
}
