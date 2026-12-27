package archconf

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pirST/archconf/internal/acenv"
)

func setTestEuid(t *testing.T, uid int) {
	t.Helper()
	old := euid
	euid = func() int { return uid }
	t.Cleanup(func() { euid = old })
}

func setTestRootRunner(t *testing.T, fn func(context.Context, Hook, *Env) error) {
	t.Helper()
	old := runRootHook
	runRootHook = fn
	t.Cleanup(func() { runRootHook = old })
}

func TestRunHookDryRunSkipsFunctionAndCondition(t *testing.T) {
	called := false
	conditionCalled := false
	env := &Env{
		DryRun: true,
		Stdout: &bytes.Buffer{},
		Stderr: &bytes.Buffer{},
	}
	h := Hook{
		ID:   "h1",
		Name: "test",
		Fn: func(context.Context) error {
			called = true
			return nil
		},
		Condition: func(context.Context) (bool, error) {
			conditionCalled = true
			return true, nil
		},
	}
	if err := env.RunHook(context.Background(), h); err != nil {
		t.Fatalf("RunHook() error = %v", err)
	}
	if called || conditionCalled {
		t.Fatalf("called=%v conditionCalled=%v, want both false", called, conditionCalled)
	}
}

func TestRunHookCondition(t *testing.T) {
	called := 0
	env := &Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
	h := Hook{
		ID:   "h1",
		Name: "conditional",
		Fn: func(context.Context) error {
			called++
			return nil
		},
		Condition: func(context.Context) (bool, error) { return false, nil },
	}
	if err := env.RunHook(context.Background(), h); err != nil {
		t.Fatalf("RunHook() error = %v", err)
	}
	if called != 0 {
		t.Fatalf("hook called %d times with false condition", called)
	}

	h.Condition = func(context.Context) (bool, error) { return true, nil }
	if err := env.RunHook(context.Background(), h); err != nil {
		t.Fatalf("RunHook() error = %v", err)
	}
	if called != 1 {
		t.Fatalf("hook called %d times with true condition", called)
	}

	h.Condition = func(context.Context) (bool, error) { return false, errors.New("condition broke") }
	if err := env.RunHook(context.Background(), h); err == nil || !strings.Contains(err.Error(), "condition broke") {
		t.Fatalf("RunHook() error = %v, want condition error", err)
	}
}

func TestRunHookRootUsesRunnerAsUser(t *testing.T) {
	setTestEuid(t, 1000)
	var got Hook
	setTestRootRunner(t, func(_ context.Context, h Hook, _ *Env) error {
		got = h
		return nil
	})

	fnCalled := false
	h := Hook{
		ID:   "root-hook",
		Name: "root work",
		Root: true,
		Fn: func(context.Context) error {
			fnCalled = true
			return nil
		},
	}
	env := &Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
	if err := env.RunHook(context.Background(), h); err != nil {
		t.Fatalf("RunHook() error = %v", err)
	}
	if got.ID != "root-hook" || !got.Root {
		t.Fatalf("root runner got %#v", got)
	}
	if fnCalled {
		t.Fatal("root hook function was executed in the user process")
	}
}

func TestRunHookRootRunsDirectlyWhenAlreadyRoot(t *testing.T) {
	setTestEuid(t, 0)
	runnerCalled := false
	setTestRootRunner(t, func(context.Context, Hook, *Env) error {
		runnerCalled = true
		return nil
	})
	fnCalled := false
	h := Hook{
		ID:   "root-hook",
		Name: "root work",
		Root: true,
		Fn: func(context.Context) error {
			fnCalled = true
			return nil
		},
	}
	env := &Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
	if err := env.RunHook(context.Background(), h); err != nil {
		t.Fatalf("RunHook() error = %v", err)
	}
	if runnerCalled {
		t.Fatal("root runner called while already root")
	}
	if !fnCalled {
		t.Fatal("hook function not called while already root")
	}
}

func TestRunHookWrapsError(t *testing.T) {
	env := &Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
	h := Hook{
		ID:   "h1",
		Name: "failing",
		Fn:   func(context.Context) error { return errors.New("boom") },
	}
	err := env.RunHook(context.Background(), h)
	if err == nil || !strings.Contains(err.Error(), `hook "failing": boom`) {
		t.Fatalf("RunHook() error = %v", err)
	}
}

func TestRunHookValidation(t *testing.T) {
	env := &Env{}
	for _, h := range []Hook{
		{Name: "no id", Fn: func(context.Context) error { return nil }},
		{ID: "no-name", Fn: func(context.Context) error { return nil }},
		{ID: "no-fn", Name: "no fn"},
	} {
		if err := env.RunHook(context.Background(), h); err == nil {
			t.Errorf("RunHook(%#v) succeeded, want validation error", h)
		}
	}
}

func TestRootHookIDFromEnv(t *testing.T) {
	t.Setenv(acenv.RootHookID, "root/abc")
	id, ok := rootHookID()
	if !ok || id != "root/abc" {
		t.Fatalf("rootHookID() = %q, %v", id, ok)
	}
	if !RootHookMode() {
		t.Fatal("RootHookMode() = false, want true")
	}

	t.Setenv(acenv.RootHookID, "")
	if _, ok := rootHookID(); ok {
		t.Fatal("rootHookID() found an ID in an empty environment")
	}
	if RootHookMode() {
		t.Fatal("RootHookMode() = true, want false")
	}
}

func TestRootHookIDStability(t *testing.T) {
	fn := func(context.Context) error { return nil }
	id := RootHookID("stage/900", "first", fn)
	if !strings.HasPrefix(id, "root/") {
		t.Fatalf("RootHookID() = %q, want root/ prefix", id)
	}
	if got := RootHookID("stage/900", "first", fn); got != id {
		t.Fatalf("RootHookID() changed between calls: %q != %q", got, id)
	}
	if got := RootHookID("stage/900", "second", fn); got == id {
		t.Fatal("different hook names produced the same root hook ID")
	}
	if got := RootHookID("stage/800", "first", fn); got == id {
		t.Fatal("different scopes produced the same root hook ID")
	}
}

func TestExecuteRootHookDoesNotRunWrongHookAfterShift(t *testing.T) {
	firstRan := false
	secondRan := false
	firstFn := func(context.Context) error {
		firstRan = true
		return nil
	}
	secondFn := func(context.Context) error {
		secondRan = true
		return nil
	}
	firstID := RootHookID("stage/900", "first", firstFn)
	secondID := RootHookID("stage/900", "second", secondFn)

	// Simulate a root process in which the first hook is no longer registered
	// (for example, its registration depended on state that changed during the
	// update). The first ID must not silently resolve to the second hook.
	child := []Resource{
		&hookSourceResource{key: "r", hooks: []Hook{{
			ID: secondID, Name: "second", Root: true, Fn: secondFn,
		}}},
	}
	if err := executeRootHook(context.Background(), firstID, child); err == nil || !strings.Contains(err.Error(), "not registered") {
		t.Fatalf("executeRootHook(firstID) error = %v, want not registered", err)
	}
	if firstRan || secondRan {
		t.Fatalf("firstRan=%v secondRan=%v, want both false", firstRan, secondRan)
	}
	if err := executeRootHook(context.Background(), secondID, child); err != nil {
		t.Fatalf("executeRootHook(secondID) error = %v", err)
	}
	if firstRan || !secondRan {
		t.Fatalf("firstRan=%v secondRan=%v, want only second", firstRan, secondRan)
	}
}

type hookSourceResource struct {
	key   string
	hooks []Hook
	plan  Plan
}

func (r *hookSourceResource) Key() string     { return r.key }
func (r *hookSourceResource) Stage() Stage    { return 1 }
func (r *hookSourceResource) Validate() error { return nil }
func (r *hookSourceResource) Plan(context.Context, *Env) (Plan, error) {
	return r.plan, nil
}
func (r *hookSourceResource) Apply(context.Context, *Env, Plan) error { return nil }
func (r *hookSourceResource) Hooks() []Hook                           { return r.hooks }

func TestExecuteRootHook(t *testing.T) {
	called := false
	h := Hook{
		ID:   "root/1",
		Name: "root callback",
		Root: true,
		Fn: func(context.Context) error {
			called = true
			return nil
		},
	}
	resources := []Resource{
		&hookSourceResource{key: "r", hooks: []Hook{h}},
	}
	if err := executeRootHook(context.Background(), "root/1", resources); err != nil {
		t.Fatalf("executeRootHook() error = %v", err)
	}
	if !called {
		t.Fatal("root hook was not called")
	}
}

func TestExecuteRootHookErrors(t *testing.T) {
	root := Hook{ID: "root", Name: "root", Root: true, Fn: func(context.Context) error { return nil }}
	nonRoot := Hook{ID: "plain", Name: "plain", Fn: func(context.Context) error { return nil }}
	resources := []Resource{
		&hookSourceResource{key: "r", hooks: []Hook{root, nonRoot}},
	}
	if err := executeRootHook(context.Background(), "missing", resources); err == nil || !strings.Contains(err.Error(), "not registered") {
		t.Fatalf("missing hook error = %v", err)
	}
	if err := executeRootHook(context.Background(), "plain", resources); err == nil || !strings.Contains(err.Error(), "not marked") {
		t.Fatalf("non-root hook error = %v", err)
	}
	if err := executeRootHook(context.Background(), "", resources); err == nil {
		t.Fatal("empty hook ID succeeded")
	}

	duplicate := []Resource{
		&hookSourceResource{key: "r1", hooks: []Hook{root}},
		&hookSourceResource{key: "r2", hooks: []Hook{root}},
	}
	if err := executeRootHook(context.Background(), "root", duplicate); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("duplicate hook error = %v", err)
	}
}

func TestRunAlwaysWithRootOption(t *testing.T) {
	resetQueueForTest(t)
	setTestEuid(t, 1000)
	var rootIDs []string
	setTestRootRunner(t, func(_ context.Context, h Hook, _ *Env) error {
		rootIDs = append(rootIDs, h.ID)
		return nil
	})

	fn := func(context.Context) error { return nil }
	wantID := RootHookID("stage/900", "root always", fn)
	Always(fn, WithRoot(), WithName("root always"))
	var out bytes.Buffer
	if err := Run(context.Background(), Options{Yes: true, Stdout: &out, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(rootIDs) != 1 || rootIDs[0] != wantID {
		t.Fatalf("root hook IDs = %v, want [%s]", rootIDs, wantID)
	}
	if !strings.Contains(out.String(), `run "root always"`) || !strings.Contains(out.String(), "requires root (sudo)") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestRunRejectsDuplicateRootHookNames(t *testing.T) {
	resetQueueForTest(t)
	Always(func(context.Context) error { return nil }, WithRoot(), WithName("same name"))
	Always(func(context.Context) error { return nil }, WithRoot(), WithName("same name"))

	err := Run(context.Background(), Options{DryRun: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "unique names") {
		t.Fatalf("Run() error = %v, want duplicate root hook name error", err)
	}
}

func TestRunInRootModeExecutesOnlySelectedHook(t *testing.T) {
	resetQueueForTest(t)
	hookRan := false
	fn := func(context.Context) error {
		hookRan = true
		return nil
	}
	id := RootHookID("test", "root hook", fn)
	t.Setenv(acenv.RootHookID, id)

	res := &fakeResource{
		key:   "resource",
		stage: 1,
		plan:  changePlan("Should not be planned"),
		hooks: []Hook{{ID: id, Name: "root hook", Root: true, Fn: fn}},
	}
	Register(res)

	var out bytes.Buffer
	if err := Run(context.Background(), Options{Yes: true, Stdout: &out, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !hookRan {
		t.Fatal("selected root hook was not executed")
	}
	if res.planCalls != 0 || res.applyCalls != 0 {
		t.Fatalf("root mode planned/applied resources: plan=%d apply=%d", res.planCalls, res.applyCalls)
	}
	if out.Len() != 0 {
		t.Fatalf("root mode wrote output: %q", out.String())
	}
}

func TestRunConditionalAlwaysSkipped(t *testing.T) {
	resetQueueForTest(t)
	called := false
	Always(func(context.Context) error {
		called = true
		return nil
	}, WithCondition(func(context.Context) (bool, error) { return false, nil }))

	var out bytes.Buffer
	if err := Run(context.Background(), Options{Yes: true, Stdout: &out, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if called {
		t.Fatal("conditional hook ran")
	}
	if !strings.Contains(out.String(), "runs only if its condition is met") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestOptionsFromEnv(t *testing.T) {
	t.Setenv(acenv.DryRun, "1")
	t.Setenv(acenv.Yes, "true")
	t.Setenv(acenv.NoUpgrade, "0")
	opts := optionsFromEnv()
	if !opts.DryRun || !opts.Yes || opts.NoUpgrade {
		t.Fatalf("optionsFromEnv() = %+v", opts)
	}
}

func TestNewHookOptions(t *testing.T) {
	h := NewHook(func(context.Context) error { return nil }, WithRoot(), WithName("named"))
	if !h.Root || h.Name != "named" || h.Fn == nil {
		t.Fatalf("NewHook() = %#v", h)
	}
}
