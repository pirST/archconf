package archconf

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

type fakePlan struct {
	empty   bool
	title   string
	summary string
	details []string
}

func (p *fakePlan) Empty() bool       { return p.empty }
func (p *fakePlan) Title() string     { return p.title }
func (p *fakePlan) Summary() string   { return p.summary }
func (p *fakePlan) Details() []string { return p.details }

type fakeResource struct {
	key         string
	stage       Stage
	validateErr error
	plan        Plan
	planErr     error
	planFn      func(context.Context, *Env) (Plan, error)
	applyErr    error
	applyFn     func(context.Context, *Env, Plan) error
	hooks       []Hook

	planCalls  int
	applyCalls int
	seenEnv    *Env
}

func (r *fakeResource) Key() string     { return r.key }
func (r *fakeResource) Stage() Stage    { return r.stage }
func (r *fakeResource) Validate() error { return r.validateErr }

func (r *fakeResource) Plan(ctx context.Context, env *Env) (Plan, error) {
	r.planCalls++
	r.seenEnv = env
	if r.planFn != nil {
		return r.planFn(ctx, env)
	}
	if r.planErr != nil {
		return nil, r.planErr
	}
	if r.plan != nil {
		return r.plan, nil
	}
	return &fakePlan{empty: true, title: r.key}, nil
}

func (r *fakeResource) Apply(ctx context.Context, env *Env, plan Plan) error {
	r.applyCalls++
	r.seenEnv = env
	if r.applyFn != nil {
		return r.applyFn(ctx, env, plan)
	}
	return r.applyErr
}

func (r *fakeResource) Hooks() []Hook { return r.hooks }

func resetQueueForTest(t *testing.T) {
	t.Helper()
	drainQueue()
	t.Cleanup(func() { drainQueue() })
}

func changePlan(title string) *fakePlan {
	return &fakePlan{
		title:   title,
		summary: "make a change",
		details: []string{"detail"},
	}
}

func TestRegisterReturnsExistingResource(t *testing.T) {
	resetQueueForTest(t)
	first := &fakeResource{key: "same", stage: 1, plan: changePlan("one")}
	second := &fakeResource{key: "same", stage: 2, plan: changePlan("two")}

	if got := Register(first); got != first {
		t.Fatalf("Register(first) = %v, want first", got)
	}
	if got := Register(second); got != first {
		t.Fatalf("Register(second) = %v, want existing first", got)
	}
	queued := drainQueue()
	if len(queued) != 1 || queued[0] != first {
		t.Fatalf("queue = %#v, want only first", queued)
	}
}

func TestRunOrdersByStageThenRegistration(t *testing.T) {
	resetQueueForTest(t)
	var order []string
	makeResource := func(key string, stage Stage) *fakeResource {
		r := &fakeResource{key: key, stage: stage, plan: changePlan(key)}
		r.applyFn = func(context.Context, *Env, Plan) error {
			order = append(order, key)
			return nil
		}
		return r
	}

	Register(makeResource("late", StageAURPackages))
	Register(makeResource("first-a", StageRepoPackages))
	Register(makeResource("first-b", StageRepoPackages))
	Register(makeResource("after", StageAfterPackages))

	var out, errOut bytes.Buffer
	err := Run(context.Background(), Options{
		Yes:    true,
		Stdin:  strings.NewReader(""),
		Stdout: &out,
		Stderr: &errOut,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if got := strings.Join(order, ","); got != "first-a,first-b,late,after" {
		t.Fatalf("apply order = %q", got)
	}
	if !strings.Contains(out.String(), "Update complete.") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestRunDryRunPlansWithoutApplying(t *testing.T) {
	resetQueueForTest(t)
	r := &fakeResource{key: "pkg", stage: StageRepoPackages, plan: changePlan("Packages")}
	Register(r)

	var out bytes.Buffer
	err := Run(context.Background(), Options{
		DryRun: true,
		Stdout: &out,
		Stderr: &bytes.Buffer{},
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if r.applyCalls != 0 {
		t.Fatalf("Apply called %d times in dry-run", r.applyCalls)
	}
	text := out.String()
	for _, want := range []string{"Update plan:", "Packages:", "  make a change", "  detail", "Dry run: no changes were applied."} {
		if !strings.Contains(text, want) {
			t.Errorf("stdout missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Update complete.") {
		t.Fatalf("dry-run printed completion:\n%s", text)
	}
}

func TestRunDeclinedConfirmation(t *testing.T) {
	resetQueueForTest(t)
	r := &fakeResource{key: "pkg", stage: StageRepoPackages, plan: changePlan("Packages")}
	Register(r)

	var out bytes.Buffer
	err := Run(context.Background(), Options{
		Stdin:  strings.NewReader("n\n"),
		Stdout: &out,
		Stderr: &bytes.Buffer{},
	})
	if !errors.Is(err, errCancelled) {
		t.Fatalf("Run() error = %v, want errCancelled", err)
	}
	if r.applyCalls != 0 {
		t.Fatal("Apply called after decline")
	}
	if !strings.Contains(out.String(), "Update cancelled.") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestRunEmptyConfirmationDefaultsToYes(t *testing.T) {
	resetQueueForTest(t)
	r := &fakeResource{key: "pkg", stage: StageRepoPackages, plan: changePlan("Packages")}
	Register(r)

	err := Run(context.Background(), Options{
		Stdin:  strings.NewReader("\n"),
		Stdout: &bytes.Buffer{},
		Stderr: &bytes.Buffer{},
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if r.applyCalls != 1 {
		t.Fatalf("Apply called %d times, want 1", r.applyCalls)
	}
}

func TestRunValidationAggregatesErrorsBeforePlanning(t *testing.T) {
	resetQueueForTest(t)
	r1 := &fakeResource{key: "one", stage: 1, validateErr: errors.New("bad field")}
	r2 := &fakeResource{key: "two", stage: 2, validateErr: errors.New("other problem")}
	Register(r1)
	Register(r2)

	err := Run(context.Background(), Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	if err == nil {
		t.Fatal("Run() succeeded, want validation error")
	}
	var validation *validationError
	if !errors.As(err, &validation) {
		t.Fatalf("error type = %T, want *validationError", err)
	}
	if exitCode(err) != 2 {
		t.Fatalf("exitCode = %d, want 2", exitCode(err))
	}
	for _, want := range []string{"configuration is invalid:", "one: bad field", "two: other problem"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q:\n%s", want, err)
		}
	}
	if r1.planCalls != 0 || r2.planCalls != 0 {
		t.Fatal("Plan called despite validation errors")
	}
}

func TestRunValidatesHooks(t *testing.T) {
	resetQueueForTest(t)
	Register(&fakeResource{
		key: "one", stage: 1, hooks: []Hook{
			{ID: "h1", Name: "first", Fn: func(context.Context) error { return nil }},
		},
	})
	Register(&fakeResource{
		key: "two", stage: 2, hooks: []Hook{
			{ID: "h1", Name: "duplicate", Fn: func(context.Context) error { return nil }},
			{ID: "h2", Name: "broken", Fn: nil},
		},
	})

	err := Run(context.Background(), Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	if err == nil {
		t.Fatal("Run() succeeded, want validation error")
	}
	var validation *validationError
	if !errors.As(err, &validation) {
		t.Fatalf("error type = %T, want *validationError", err)
	}
	for _, want := range []string{"duplicate hook ID", "has no function"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q:\n%s", want, err)
		}
	}
}

func TestRunPlanErrorsAggregateAndSkipApply(t *testing.T) {
	resetQueueForTest(t)
	r1 := &fakeResource{key: "one", stage: 1, planErr: errors.New("missing package")}
	r2 := &fakeResource{key: "two", stage: 2, planErr: errors.New("no provider")}
	r3 := &fakeResource{key: "three", stage: 3, plan: changePlan("Three")}
	Register(r1)
	Register(r2)
	Register(r3)

	err := Run(context.Background(), Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	if err == nil {
		t.Fatal("Run() succeeded, want plan error")
	}
	var planErr *planError
	if !errors.As(err, &planErr) {
		t.Fatalf("error type = %T, want *planError", err)
	}
	for _, want := range []string{"cannot build update plan:", "one: missing package", "two: no provider"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q:\n%s", want, err)
		}
	}
	if r3.applyCalls != 0 {
		t.Fatal("Apply called despite plan errors")
	}
}

func TestRunStopsOnApplyError(t *testing.T) {
	resetQueueForTest(t)
	first := &fakeResource{key: "first", stage: 1, plan: changePlan("First"), applyErr: errors.New("boom")}
	second := &fakeResource{key: "second", stage: 2, plan: changePlan("Second")}
	Register(first)
	Register(second)

	err := Run(context.Background(), Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "applying first: boom") {
		t.Fatalf("Run() error = %v", err)
	}
	if second.applyCalls != 0 {
		t.Fatal("second resource applied after failure")
	}
}

func TestRunNothingToDo(t *testing.T) {
	resetQueueForTest(t)
	Register(&fakeResource{key: "noop", stage: 1, plan: &fakePlan{empty: true}})

	var out bytes.Buffer
	err := Run(context.Background(), Options{Yes: true, Stdout: &out, Stderr: &bytes.Buffer{}})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !strings.Contains(out.String(), "Nothing to do") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestRunEmptyQueue(t *testing.T) {
	resetQueueForTest(t)
	var out bytes.Buffer
	if err := Run(context.Background(), Options{Stdout: &out, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !strings.Contains(out.String(), "no resources were registered") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestRunPassesOptionsToEnv(t *testing.T) {
	resetQueueForTest(t)
	r := &fakeResource{key: "pkg", stage: 1, plan: changePlan("Packages")}
	Register(r)

	if err := Run(context.Background(), Options{
		DryRun:    true,
		NoUpgrade: true,
		Stdout:    &bytes.Buffer{},
		Stderr:    &bytes.Buffer{},
	}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if r.seenEnv == nil || !r.seenEnv.DryRun || !r.seenEnv.NoUpgrade {
		t.Fatalf("env = %#v, want DryRun and NoUpgrade", r.seenEnv)
	}
}

func TestRunPlanRendering(t *testing.T) {
	resetQueueForTest(t)
	Register(&fakeResource{
		key:   "pkg",
		stage: StageAURPackages,
		plan: &fakePlan{
			title:   "AUR packages:",
			summary: "build 1 package",
			details: []string{"Targets (1):", "  aur/paru 2.0-1"},
		},
	})

	var out bytes.Buffer
	if err := Run(context.Background(), Options{DryRun: true, Stdout: &out, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	want := "Update plan:\n\nAUR packages:\n  build 1 package\n  Targets (1):\n    aur/paru 2.0-1\n\nDry run: no changes were applied.\n"
	if out.String() != want {
		t.Fatalf("stdout:\n%q\nwant:\n%q", out.String(), want)
	}
}

func TestStageHookIDsAreStableAndOrdered(t *testing.T) {
	resetQueueForTest(t)
	var calls []string
	Always(func(context.Context) error {
		calls = append(calls, "always")
		return nil
	})
	OnStage(StageAfterPackages, func(context.Context) error {
		calls = append(calls, "after")
		return nil
	})
	Register(&fakeResource{
		key: "pkg", stage: StageRepoPackages, plan: changePlan("Packages"),
		applyFn: func(context.Context, *Env, Plan) error {
			calls = append(calls, "packages")
			return nil
		},
	})

	queued := orderResources(drainQueue())
	var ids []string
	for _, resource := range queued {
		if source, ok := resource.(HookSource); ok {
			for _, hook := range source.Hooks() {
				ids = append(ids, hook.ID)
			}
		}
	}
	if got := strings.Join(ids, ","); got != "stage/300/1,stage/900/0" {
		t.Fatalf("hook IDs = %q", got)
	}

	// Re-register and apply.
	Always(func(context.Context) error {
		calls = append(calls, "always")
		return nil
	})
	OnStage(StageAfterPackages, func(context.Context) error {
		calls = append(calls, "after")
		return nil
	})
	Register(&fakeResource{
		key: "pkg", stage: StageRepoPackages, plan: changePlan("Packages"),
		applyFn: func(context.Context, *Env, Plan) error {
			calls = append(calls, "packages")
			return nil
		},
	})
	if err := Run(context.Background(), Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if got := strings.Join(calls, ","); got != "packages,after,always" {
		t.Fatalf("call order = %q", got)
	}
}

func TestRunCancelledContext(t *testing.T) {
	resetQueueForTest(t)
	Register(&fakeResource{key: "pkg", stage: 1, plan: changePlan("Packages")})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Run(ctx, Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled", err)
	}
}

type preparingResource struct {
	*fakeResource
	prepareErr   error
	prepareFn    func(context.Context, *Env) error
	prepareCalls int
	preparedEnv  *Env
}

func (r *preparingResource) Prepare(ctx context.Context, env *Env) error {
	r.prepareCalls++
	r.preparedEnv = env
	if r.prepareFn != nil {
		return r.prepareFn(ctx, env)
	}
	return r.prepareErr
}

func TestRunPreparesResourcesBeforePlanning(t *testing.T) {
	resetQueueForTest(t)
	var events []string
	makeResource := func(key string, stage Stage) *preparingResource {
		base := &fakeResource{
			key:   key,
			stage: stage,
			planFn: func(context.Context, *Env) (Plan, error) {
				events = append(events, "plan:"+key)
				return changePlan(key), nil
			},
			applyFn: func(context.Context, *Env, Plan) error {
				events = append(events, "apply:"+key)
				return nil
			},
		}
		r := &preparingResource{fakeResource: base}
		r.prepareFn = func(context.Context, *Env) error {
			events = append(events, "prepare:"+key)
			return nil
		}
		return r
	}

	late := makeResource("late", StageAURPackages)
	early := makeResource("early", StageRepoPackages)
	Register(late)
	Register(early)

	if err := Run(context.Background(), Options{Yes: true, NoRefresh: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	want := "prepare:early,prepare:late,plan:early,plan:late,apply:early,apply:late"
	if got := strings.Join(events, ","); got != want {
		t.Fatalf("events = %q, want %q", got, want)
	}
	if early.preparedEnv == nil || !early.preparedEnv.NoRefresh {
		t.Fatalf("prepared env = %#v, want NoRefresh=true", early.preparedEnv)
	}
}

func TestRunSkipsPreparationInDryRun(t *testing.T) {
	resetQueueForTest(t)
	r := &preparingResource{fakeResource: &fakeResource{
		key:   "pkg",
		stage: StageRepoPackages,
		plan:  changePlan("Packages"),
	}}
	Register(r)

	var out bytes.Buffer
	if err := Run(context.Background(), Options{DryRun: true, Stdout: &out, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if r.prepareCalls != 0 {
		t.Fatalf("Prepare called %d times in dry-run, want 0", r.prepareCalls)
	}
	if r.planCalls != 1 || r.applyCalls != 0 {
		t.Fatalf("plan=%d apply=%d, want plan=1 apply=0", r.planCalls, r.applyCalls)
	}
}

func TestRunPreparationErrorAbortsBeforePlanning(t *testing.T) {
	resetQueueForTest(t)
	boom := errors.New("database refresh failed")
	r := &preparingResource{
		fakeResource: &fakeResource{key: "pkg", stage: StageRepoPackages, plan: changePlan("Packages")},
		prepareErr:   boom,
	}
	Register(r)

	err := Run(context.Background(), Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	if !errors.Is(err, boom) {
		t.Fatalf("Run() error = %v, want wrapped prepare error", err)
	}
	if !strings.Contains(err.Error(), "preparing pkg") {
		t.Fatalf("Run() error = %q, want resource key", err)
	}
	if r.planCalls != 0 || r.applyCalls != 0 {
		t.Fatalf("plan=%d apply=%d after failed preparation; want 0,0", r.planCalls, r.applyCalls)
	}
	if exitCode(err) != 1 {
		t.Fatalf("exitCode = %d, want 1", exitCode(err))
	}
}
