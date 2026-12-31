package archconf

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"time"

	"github.com/pirST/archconf/internal/acenv"
)

// HookFunc is a stage-bound callback. Callbacks are arbitrary Go code and are
// executed only while applying a plan, never during validation or planning.
type HookFunc func(context.Context) error

// Hook describes a stage-bound callback.
//
// Providers normally create hooks with NewHook and assign a stable ID. Root
// hooks must use RootHookID so their ID does not depend on registration order.
// Code in configuration files uses Always, OnStage and the
// PreInstall/PostInstall/Ensure methods of programs.Package.
type Hook struct {
	// ID identifies the hook when it is executed in an isolated root process.
	// Provider packages must set a stable, unique ID for their hooks.
	ID string
	// Name is shown in the plan and in error messages.
	Name string
	// Fn is the callback itself.
	Fn HookFunc
	// Root asks the runtime to execute the callback through sudo in an
	// isolated root process.
	Root bool
	// Condition, when set, is evaluated immediately before the callback is
	// run. Returning false skips the callback.
	Condition func(context.Context) (bool, error)
}

// Validate checks the hook fields.
func (h Hook) Validate() error {
	if h.ID == "" {
		return errors.New("hook has no ID")
	}
	if h.Name == "" {
		return fmt.Errorf("hook %q has no name", h.ID)
	}
	if h.Fn == nil {
		return fmt.Errorf("hook %q has no function", h.Name)
	}
	return nil
}

// HookOption customizes a hook.
type HookOption func(*Hook)

// WithRoot executes the callback through sudo in a separate root process.
//
// To locate the callback, the compiled configuration is started again as root
// and its main and package init functions run a second time, as root. Therefore
// main must be declarative and free of immediate side effects, and root hooks
// must be registered unconditionally with unique names. The hook is selected by
// its stable RootHookID.
//
// HOME, USER, LOGNAME, PWD, LANG, LC_* and XDG_* variables of the invoking user
// are forwarded explicitly; PATH and other variables are reset by sudo, and
// os.Geteuid() returns 0 in the root process.
func WithRoot() HookOption {
	return func(h *Hook) {
		h.Root = true
	}
}

// WithName overrides the hook name shown in the plan and in errors.
func WithName(name string) HookOption {
	return func(h *Hook) {
		h.Name = name
	}
}

// WithCondition skips the callback when cond returns false. The condition is
// evaluated only while applying, as the invoking user, before any root
// elevation. Errors from cond abort the update.
func WithCondition(cond func(context.Context) (bool, error)) HookOption {
	return func(h *Hook) {
		h.Condition = cond
	}
}

// NewHook constructs a hook. Provider packages set Hook.ID after calling
// NewHook; root hooks use RootHookID.
func NewHook(fn HookFunc, opts ...HookOption) Hook {
	h := Hook{Fn: fn}
	for _, opt := range opts {
		if opt != nil {
			opt(&h)
		}
	}
	return h
}

// RunHook executes a hook in the current process, or through sudo when the
// hook requires root. It is intended for provider packages implementing
// Resource.Apply; configuration code normally uses Always/OnStage or the
// programs package's PreInstall/PostInstall/Ensure methods.
func (e *Env) RunHook(ctx context.Context, h Hook) error {
	if err := h.Validate(); err != nil {
		return err
	}
	if e != nil && e.DryRun {
		return nil
	}
	if h.Condition != nil {
		ok, err := h.Condition(ctx)
		if err != nil {
			return fmt.Errorf("hook %q condition: %w", h.Name, err)
		}
		if !ok {
			return nil
		}
	}

	var err error
	if h.Root && euid() != 0 {
		err = runRootHook(ctx, h, e)
	} else {
		err = h.Fn(ctx)
	}
	if err != nil {
		return fmt.Errorf("hook %q: %w", h.Name, err)
	}
	return nil
}

// euid and runRootHook are variables so tests can replace the system-facing
// operations.
var (
	euid        = os.Geteuid
	runRootHook = defaultRunRootHook
)

// forwardedRootEnv lists the invoking user's environment variables that are
// forwarded explicitly to a root-hook process. PATH and loader variables are
// deliberately not forwarded; sudo's secure environment is kept for those.
var forwardedRootEnv = []string{
	"HOME",
	"USER",
	"LOGNAME",
	"PWD",
	"LANG",
	"LC_ALL",
	"LC_CTYPE",
	"XDG_CONFIG_HOME",
	"XDG_CACHE_HOME",
	"XDG_DATA_HOME",
	"XDG_STATE_HOME",
}

// RootHookID returns a stable identifier for a root hook. The ID depends on
// the hook scope, its name, and the identity of the callback function (function
// name, file and line), not on registration order. Adding or conditionally
// skipping unrelated hooks therefore does not change the ID of another root
// hook. Root hooks must have unique names; Run validates that.
func RootHookID(scope, name string, fn HookFunc) string {
	sum := sha256.Sum256([]byte(scope + "\x00" + name + "\x00" + hookFingerprint(fn)))
	return "root/" + hex.EncodeToString(sum[:12])
}

func hookFingerprint(fn HookFunc) string {
	if fn == nil {
		return "nil"
	}
	pc := reflect.ValueOf(fn).Pointer()
	f := runtime.FuncForPC(pc)
	if f == nil {
		return "unknown"
	}
	file, line := f.FileLine(pc)
	return fmt.Sprintf("%s\x00%s:%d", f.Name(), file, line)
}

// rootHookID returns the internal root-hook ID from the environment.
func rootHookID() (string, bool) {
	id := os.Getenv(acenv.RootHookID)
	return id, id != ""
}

// RootHookMode reports whether the current process was started by the runtime
// to execute a single root hook through sudo. Configuration code can use it to
// avoid running optional immediate work in a root-hook process. It does not
// make main/init side effects safe: those run before this check can prevent
// anything.
func RootHookMode() bool {
	_, ok := rootHookID()
	return ok
}

// executeRootHook runs the hook selected by id from the resources registered
// by the configuration's main function. It is called in the root process
// started by defaultRunRootHook.
func executeRootHook(ctx context.Context, id string, resources []Resource) error {
	if id == "" {
		return errors.New("empty root hook ID")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var matches []Hook
	for _, h := range hookSourceHooks(resources) {
		if h.ID == id {
			matches = append(matches, h)
		}
	}
	switch len(matches) {
	case 0:
		return fmt.Errorf("root hook %q is not registered; the configuration must register the same hooks in a fresh process", id)
	case 1:
	default:
		return fmt.Errorf("root hook %q is ambiguous: %d hooks share this ID", id, len(matches))
	}

	h := matches[0]
	if !h.Root {
		return fmt.Errorf("hook %q is not marked as requiring root", h.Name)
	}
	if h.Fn == nil {
		return fmt.Errorf("hook %q has no function", h.Name)
	}
	if err := h.Fn(ctx); err != nil {
		return fmt.Errorf("hook %q: %w", h.Name, err)
	}
	markRootHookComplete()
	return nil
}

// markRootHookComplete records that the selected root hook ran successfully.
// The parent process checks this marker so that a configuration which ignores
// an error from archconf.Run cannot make a failed root hook look successful.
func markRootHookComplete() {
	path := os.Getenv(acenv.RootHookResult)
	if path == "" {
		return
	}
	_ = os.WriteFile(path, []byte("ok\n"), 0o600)
}

func defaultRunRootHook(ctx context.Context, h Hook, env *Env) error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locating current executable: %w", err)
	}
	sudo, err := exec.LookPath("sudo")
	if err != nil {
		return errors.New("sudo not found in PATH; install sudo or run the update as a regular user with sudo available")
	}
	// Prefer a trusted absolute path for env(1): it is executed by sudo as
	// root, so it must not be resolved through the user's PATH.
	envBin := "/usr/bin/env"
	if _, err := os.Stat(envBin); err != nil {
		envBin, err = exec.LookPath("env")
		if err != nil {
			return errors.New("env not found; cannot start the root hook process")
		}
	}

	resultDir, err := os.MkdirTemp("", "ac-root-result-*")
	if err != nil {
		return fmt.Errorf("creating root hook result directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(resultDir) }()
	resultPath := filepath.Join(resultDir, "done")

	envArgs := []string{
		acenv.RootHookID + "=" + h.ID,
		acenv.RootHookResult + "=" + resultPath,
	}
	for _, key := range forwardedRootEnv {
		if value, ok := os.LookupEnv(key); ok {
			envArgs = append(envArgs, key+"="+value)
		}
	}
	args := append([]string{"--", envBin}, envArgs...)
	args = append(args, self)

	cmd := exec.CommandContext(ctx, sudo, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 5 * time.Second
	if env != nil {
		cmd.Stdin = env.Stdin
		cmd.Stdout = env.Stdout
		cmd.Stderr = env.Stderr
	}
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return fmt.Errorf("root process exited with code %d", exitErr.ExitCode())
		}
		return fmt.Errorf("running sudo: %w", err)
	}
	if _, err := os.Stat(resultPath); err != nil {
		return errors.New("root process exited without confirming hook execution; the configuration may have ignored an error")
	}
	return nil
}
