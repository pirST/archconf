package archconf

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/pirST/archconf/internal/acenv"
	"github.com/pirST/archconf/internal/ui"
)

var errCancelled = errors.New("update cancelled")

// applyMu/applyState make extra or reentrant calls to Apply harmless. Multiple
// calls occur when a configuration has both an explicit and a deferred Apply;
// in root-hook mode they must not execute the selected hook twice. Calling
// Apply from a hook is ignored instead of deadlocking.
var (
	applyMu     sync.Mutex
	applyState  int // 0 = not started, 1 = running, 2 = finished
	runFinished bool
	runErr      error
)

// Apply is the entry point called from a configuration's main function:
//
//	func main() {
//		defer archconf.Apply()
//		// queue resources and hooks
//	}
//
// It validates the queued resources, prints the plan, asks for confirmation and
// applies the plan. On failure it prints an error and exits with a non-zero
// status. On success it returns, letting main exit normally.
//
// Apply reads its options from environment variables set by the ac command. It
// must be deferred directly from main so that a panic in main is not followed
// by applying a partially constructed configuration. SIGINT and SIGTERM cancel
// the update context passed to resources and hooks.
func Apply() {
	if r := recover(); r != nil {
		panic(r)
	}
	applyMu.Lock()
	if applyState != 0 {
		applyMu.Unlock()
		return
	}
	if runFinished {
		// The configuration called Run explicitly before the deferred Apply.
		// Do not run a second update (and, in root-hook mode, do not execute
		// the selected hook twice). Report the recorded error, if any.
		err := runErr
		applyMu.Unlock()
		if err != nil {
			if !errors.Is(err, errCancelled) {
				fmt.Fprintf(os.Stderr, "ac: %v\n", err)
			}
			os.Exit(exitCode(err))
		}
		return
	}
	applyState = 1
	applyMu.Unlock()
	defer func() {
		applyMu.Lock()
		applyState = 2
		applyMu.Unlock()
	}()
	apply()
}

func apply() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if id, ok := rootHookID(); ok {
		if err := executeRootHook(ctx, id, currentQueue()); err != nil {
			fmt.Fprintf(os.Stderr, "ac: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if euid() == 0 {
		fmt.Fprintln(os.Stderr, "ac: refusing to run the configuration as root; run as a regular user (sudo is used only for privileged actions)")
		os.Exit(1)
	}

	opts := optionsFromEnv()
	if err := Run(ctx, opts); err != nil {
		if !errors.Is(err, errCancelled) {
			fmt.Fprintf(os.Stderr, "ac: %v\n", err)
		}
		os.Exit(exitCode(err))
	}
}

func optionsFromEnv() Options {
	return Options{
		DryRun:    envBool(acenv.DryRun),
		Yes:       envBool(acenv.Yes),
		NoUpgrade: envBool(acenv.NoUpgrade),
		NoRefresh: envBool(acenv.NoRefresh),
		CacheURL:  os.Getenv(acenv.CacheURL),
		Stdin:     os.Stdin,
		Stdout:    os.Stdout,
		Stderr:    os.Stderr,
	}
}

func envBool(name string) bool {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return false
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return false
	}
	return parsed
}

// Run executes one update against the resources currently in the queue. It is
// the programmatic counterpart of Apply: it returns an error instead of exiting
// and lets the caller provide streams and options. Run drains the queue and
// writes the completion marker only if the update finishes successfully.
//
// Run also handles the internal root-hook mode: when the configuration was
// started by sudo to execute one root hook, Run executes only that hook and
// returns. A configuration using root hooks through Run directly must propagate
// the returned error; using Apply is recommended.
func Run(ctx context.Context, opts Options) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var err error
	if id, ok := rootHookID(); ok {
		err = executeRootHook(ctx, id, currentQueue())
	} else {
		err = runUpdate(ctx, opts)
		if err == nil {
			markApplied()
		}
	}
	applyMu.Lock()
	runFinished = true
	runErr = err
	applyMu.Unlock()
	return err
}

func runUpdate(ctx context.Context, opts Options) error {
	opts = normalizeOptions(opts)

	resources := orderResources(drainQueue())
	activate(resources)
	defer deactivate()
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(resources) == 0 {
		fmt.Fprintln(opts.Stdout, "Nothing to do: no resources were registered.")
		return nil
	}

	if err := validateResources(resources); err != nil {
		return err
	}

	env := &Env{
		Stdin:     opts.Stdin,
		Stdout:    opts.Stdout,
		Stderr:    opts.Stderr,
		DryRun:    opts.DryRun,
		NoUpgrade: opts.NoUpgrade,
		NoRefresh: opts.NoRefresh,
		CacheURL:  opts.CacheURL,
	}
	if err := prepareResources(ctx, resources, env); err != nil {
		return err
	}
	changes, err := planResources(ctx, resources, env)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		fmt.Fprintln(opts.Stdout, "Nothing to do: system already matches the configuration.")
		return nil
	}

	renderPlan(opts.Stdout, changes)
	if opts.DryRun {
		fmt.Fprintln(opts.Stdout, "Dry run: no changes were applied.")
		return nil
	}
	if !opts.Yes {
		ok, err := ui.ConfirmContext(ctx, opts.Stdout, opts.Stdin)
		if err != nil {
			return err
		}
		if !ok {
			fmt.Fprintln(opts.Stdout, "Update cancelled.")
			return errCancelled
		}
	}

	for _, change := range changes {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := change.resource.Apply(ctx, env, change.plan); err != nil {
			return fmt.Errorf("applying %s: %w", change.resource.Key(), err)
		}
	}
	fmt.Fprintln(opts.Stdout, "Update complete.")
	return nil
}

// prepareResources runs the optional pre-planning step. A dry run never
// prepares anything because preparation may change the system.
func prepareResources(ctx context.Context, resources []Resource, env *Env) error {
	if env.DryRun {
		return nil
	}
	for _, resource := range resources {
		if err := ctx.Err(); err != nil {
			return err
		}
		preparer, ok := resource.(Preparer)
		if !ok {
			continue
		}
		if err := preparer.Prepare(ctx, env); err != nil {
			return fmt.Errorf("preparing %s: %w", resource.Key(), err)
		}
	}
	return nil
}

// markApplied records that the update completed successfully. The ac command
// sets the marker path and reports an error when a configuration never finished
// archconf.Apply (or archconf.Run failed without the configuration exiting
// non-zero).
func markApplied() {
	path := os.Getenv(acenv.AppliedMarker)
	if path == "" {
		return
	}
	_ = os.WriteFile(path, []byte("1\n"), 0o600)
}

func normalizeOptions(opts Options) Options {
	if opts.Stdin == nil {
		opts.Stdin = os.Stdin
	}
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}
	return opts
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var validation *validationError
	if errors.As(err, &validation) {
		return 2
	}
	return 1
}

type validationError struct {
	errs []error
}

func (e *validationError) Error() string {
	return formatErrors("configuration is invalid:", e.errs)
}

func (e *validationError) Unwrap() []error {
	return e.errs
}

type planError struct {
	errs []error
}

func (e *planError) Error() string {
	return formatErrors("cannot build update plan:", e.errs)
}

func (e *planError) Unwrap() []error {
	return e.errs
}

func formatErrors(prefix string, errs []error) string {
	var b strings.Builder
	b.WriteString(prefix)
	for _, err := range errs {
		b.WriteString("\n  - ")
		b.WriteString(strings.ReplaceAll(err.Error(), "\n", "\n    "))
	}
	return b.String()
}

func validateResources(resources []Resource) error {
	var errs []error
	seenKeys := make(map[string]bool, len(resources))
	invalid := make([]bool, len(resources))
	for i, resource := range resources {
		label := resource.Key()
		if label == "" {
			label = fmt.Sprintf("resource #%d", i+1)
			errs = append(errs, fmt.Errorf("%s: resource has no key", label))
		} else if seenKeys[label] {
			errs = append(errs, fmt.Errorf("%s: duplicate resource key", label))
		} else {
			seenKeys[label] = true
		}
		if err := resource.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", label, err))
			invalid[i] = true
		}
	}

	seenHooks := make(map[string]bool)
	rootNames := make(map[string]string)
	for i, resource := range resources {
		// A resource that already failed validation reports its own hook
		// problems (if it checks them at all). Skip its hooks here so the user
		// does not see the same problem twice.
		if invalid[i] {
			continue
		}
		source, ok := resource.(HookSource)
		if !ok {
			continue
		}
		for _, hook := range source.Hooks() {
			label := hook.Name
			if label == "" {
				label = hook.ID
			}
			if label == "" {
				label = "hook"
			}
			if err := hook.Validate(); err != nil {
				errs = append(errs, fmt.Errorf("hook %s: %w", label, err))
				continue
			}
			if hook.Root {
				if prior, ok := rootNames[hook.Name]; ok {
					errs = append(errs, fmt.Errorf("hook %s: root hooks must have unique names (already used by %s); use archconf.WithName", label, prior))
					continue
				}
				resourceLabel := resource.Key()
				if resourceLabel == "" {
					resourceLabel = fmt.Sprintf("resource #%d", i+1)
				}
				rootNames[hook.Name] = resourceLabel
			}
			if seenHooks[hook.ID] {
				errs = append(errs, fmt.Errorf("hook %s: duplicate hook ID %q", label, hook.ID))
				continue
			}
			seenHooks[hook.ID] = true
		}
	}
	if len(errs) > 0 {
		return &validationError{errs: errs}
	}
	return nil
}

type resourcePlan struct {
	resource Resource
	plan     Plan
}

func planResources(ctx context.Context, resources []Resource, env *Env) ([]resourcePlan, error) {
	var (
		changes []resourcePlan
		errs    []error
	)
	for _, resource := range resources {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		plan, err := resource.Plan(ctx, env)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", resource.Key(), err))
			continue
		}
		if plan == nil {
			errs = append(errs, fmt.Errorf("%s: plan is nil", resource.Key()))
			continue
		}
		if plan.Empty() {
			continue
		}
		changes = append(changes, resourcePlan{resource: resource, plan: plan})
	}
	if len(errs) > 0 {
		return nil, &planError{errs: errs}
	}
	return changes, nil
}

func renderPlan(w io.Writer, changes []resourcePlan) {
	fmt.Fprintln(w, "Update plan:")
	for _, change := range changes {
		fmt.Fprintln(w)
		title := change.plan.Title()
		if title == "" {
			title = change.resource.Key()
		}
		title = strings.TrimSuffix(title, ":")
		fmt.Fprintf(w, "%s:\n", title)
		if summary := change.plan.Summary(); summary != "" {
			fmt.Fprintf(w, "  %s\n", summary)
		}
		for _, line := range change.plan.Details() {
			fmt.Fprintf(w, "  %s\n", line)
		}
	}
	fmt.Fprintln(w)
}

func hookSourceHooks(resources []Resource) []Hook {
	var hooks []Hook
	for _, resource := range resources {
		if source, ok := resource.(HookSource); ok {
			hooks = append(hooks, source.Hooks()...)
		}
	}
	return hooks
}
