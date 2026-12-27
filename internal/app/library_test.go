package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

type runRootCall struct {
	name   string
	args   []string
	stdout io.Writer
	stderr io.Writer
}

type ensureHooks struct {
	be       *fakeBackend
	runCalls []runRootCall
	runErr   error
	runFn    func(ctx context.Context, name string, args []string, stdout, stderr io.Writer) error
}

func useEnsureHooks(t *testing.T, be *fakeBackend, euidValue int) *ensureHooks {
	t.Helper()
	h := &ensureHooks{be: be}
	oldOpen, oldEuid, oldRunRoot := openBackend, euid, runRoot
	t.Cleanup(func() { openBackend, euid, runRoot = oldOpen, oldEuid, oldRunRoot })

	openBackend = func(io.Writer) (backend, error) { return be, nil }
	euid = func() int { return euidValue }
	runRoot = func(ctx context.Context, name string, args []string, stdout, stderr io.Writer) error {
		h.runCalls = append(h.runCalls, runRootCall{
			name: name, args: append([]string(nil), args...), stdout: stdout, stderr: stderr,
		})
		if h.runFn != nil {
			return h.runFn(ctx, name, args, stdout, stderr)
		}
		return h.runErr
	}
	return h
}

func TestEnsureRootUsesLibalpm(t *testing.T) {
	be := &fakeBackend{plan: testPlan()}
	h := useEnsureHooks(t, be, 0)
	var out, errOut bytes.Buffer

	if err := Ensure(context.Background(), "firefox", &out, &errOut); err != nil {
		t.Fatalf("Ensure() error: %v", err)
	}
	if !be.installed {
		t.Fatal("root install did not call libalpm Install")
	}
	if !be.closed {
		t.Fatal("backend was not closed")
	}
	if len(h.runCalls) != 0 {
		t.Fatalf("root install ran pacman: %v", h.runCalls)
	}
}

func TestEnsureNonRootUsesPacman(t *testing.T) {
	be := &fakeBackend{plan: testPlan()}
	h := useEnsureHooks(t, be, 1000)
	var out, errOut bytes.Buffer

	if err := Ensure(context.Background(), "firefox", &out, &errOut); err != nil {
		t.Fatalf("Ensure() error: %v", err)
	}
	if be.installed {
		t.Fatal("non-root install must not run the libalpm transaction")
	}
	if !be.closed {
		t.Fatal("read-only backend was not closed before pacman")
	}
	if len(h.runCalls) != 1 {
		t.Fatalf("pacman calls = %v, want 1", h.runCalls)
	}
	call := h.runCalls[0]
	if call.name != "pacman" {
		t.Fatalf("command = %q, want pacman", call.name)
	}
	if got, want := strings.Join(call.args, " "), "-S --noconfirm --needed firefox cairo glibc"; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
	if call.stdout != &out || call.stderr != &errOut {
		t.Fatal("pacman did not receive the configured writers")
	}
}

func TestEnsureEmptyPlanIsNoOp(t *testing.T) {
	be := &fakeBackend{plan: &plan{}}
	h := useEnsureHooks(t, be, 1000)
	var out, errOut bytes.Buffer

	if err := Ensure(context.Background(), "firefox", &out, &errOut); err != nil {
		t.Fatalf("Ensure() error: %v", err)
	}
	if len(h.runCalls) != 0 {
		t.Fatalf("empty plan ran pacman: %v", h.runCalls)
	}
	if be.installed {
		t.Fatal("empty plan installed something")
	}
	if !be.closed {
		t.Fatal("backend was not closed")
	}
}

func TestEnsurePlanError(t *testing.T) {
	be := &fakeBackend{planErr: errors.New("cannot resolve")}
	h := useEnsureHooks(t, be, 1000)
	var out, errOut bytes.Buffer

	if err := Ensure(context.Background(), "firefox", &out, &errOut); err == nil || !strings.Contains(err.Error(), "cannot resolve") {
		t.Fatalf("Ensure() error = %v, want plan error", err)
	}
	if len(h.runCalls) != 0 {
		t.Fatalf("failed plan ran pacman: %v", h.runCalls)
	}
	if !be.closed {
		t.Fatal("backend was not closed after a plan error")
	}
}

func TestEnsurePacmanFailureIsReturned(t *testing.T) {
	be := &fakeBackend{plan: testPlan()}
	h := useEnsureHooks(t, be, 1000)
	h.runErr = errors.New("pacman failed")
	var out, errOut bytes.Buffer

	if err := Ensure(context.Background(), "firefox", &out, &errOut); !errors.Is(err, h.runErr) {
		t.Fatalf("Ensure() error = %v, want pacman failure", err)
	}
}

func TestEnsureCanceledContext(t *testing.T) {
	be := &fakeBackend{plan: testPlan()}
	h := useEnsureHooks(t, be, 1000)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := Ensure(ctx, "firefox", nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Ensure() error = %v, want context.Canceled", err)
	}
	if len(h.runCalls) != 0 || be.closed {
		t.Fatalf("canceled Ensure touched the backend: runCalls=%v closed=%v", h.runCalls, be.closed)
	}
}

func TestEnsureRepeatedCallDoesNoWorkWhenAlreadyInstalled(t *testing.T) {
	be := &fakeBackend{plan: testPlan()}
	h := useEnsureHooks(t, be, 1000)
	var out, errOut bytes.Buffer

	if err := Ensure(context.Background(), "firefox", &out, &errOut); err != nil {
		t.Fatalf("first Ensure() error: %v", err)
	}
	if got := len(h.runCalls); got != 1 {
		t.Fatalf("pacman calls after first Ensure = %d, want 1", got)
	}

	// Simulate the package being installed at the repository version: the
	// next plan is empty.
	be.plan = &plan{}
	if err := Ensure(context.Background(), "firefox", &out, &errOut); err != nil {
		t.Fatalf("second Ensure() error: %v", err)
	}
	if got := len(h.runCalls); got != 1 {
		t.Fatalf("second Ensure() ran pacman again: calls = %d", got)
	}
}
