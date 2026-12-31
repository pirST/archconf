package programs

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pirST/archconf"
	"github.com/pirST/archconf/internal/pacman"
)

func firefoxRepo() *fakeRepo {
	repo := newFakeRepo()
	repo.targets["firefox"] = []repoPkg{{
		Name:    "firefox",
		Version: "149.0-1",
		Repo:    "extra",
		Depends: []string{"cairo", "glibc"},
		Size:    80 << 20,
		ISize:   250 << 20,
	}}
	repo.sync["cairo"] = repoPkg{Name: "cairo", Version: "1.18.0-1", Repo: "extra", Size: 5 << 20, ISize: 20 << 20}
	repo.sync["glibc"] = repoPkg{Name: "glibc", Version: "2.42-1", Repo: "core", Size: 10 << 20, ISize: 100 << 20}
	return repo
}

func TestRepoPlanResolvesDependencies(t *testing.T) {
	h := newTestHooks(t)
	h.repo = firefoxRepo()
	env, stdout, stderr := testEnvironment()
	g := newRepoGroup("firefox")

	planned, err := g.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}
	p, ok := planned.(*repoPlan)
	if !ok {
		t.Fatalf("Plan() returned %T, want *repoPlan", planned)
	}
	if p.Empty() {
		t.Fatal("plan is empty")
	}
	if got := p.Title(); got != "Repository packages" {
		t.Fatalf("Title() = %q", got)
	}
	if got := p.Summary(); got != "install or update 1 package (2 dependencies)" {
		t.Fatalf("Summary() = %q", got)
	}
	if got := strings.Join(repoPkgNames(p.targets), ","); got != "firefox" {
		t.Fatalf("targets = %q", got)
	}
	if got := strings.Join(repoPkgNames(p.deps), ","); got != "cairo,glibc" {
		t.Fatalf("deps = %q", got)
	}
	if !p.planned["firefox"] {
		t.Fatalf("planned = %v, want firefox", p.planned)
	}

	details := strings.Join(p.Details(), "\n")
	for _, want := range []string{
		"Targets (1):",
		"  extra/firefox 149.0-1",
		"Dependencies (2):",
		"  extra/cairo 1.18.0-1",
		"  core/glibc 2.42-1",
		"Total download size: 95.00 MiB",
		"Total installed size: 370.00 MiB",
	} {
		if !strings.Contains(details, want) {
			t.Errorf("details do not contain %q:\n%s", want, details)
		}
	}
	if strings.Contains(details, "Hooks:") {
		t.Fatalf("details contain hooks without planned hooks:\n%s", details)
	}
	if !h.repo.closed {
		t.Fatal("catalog was not closed after Plan")
	}
	if h.repo.conflicts != nil || len(h.repo.conflictCheck) != 3 {
		t.Fatalf("conflict check packages = %v, want firefox, cairo, glibc", h.repo.conflictCheck)
	}
	if stdout.Len() != 0 || stderr.Len() != 0 {
		t.Fatalf("unexpected output: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestRepoPlanNoDependencies(t *testing.T) {
	h := newTestHooks(t)
	h.repo.targets["neovim"] = []repoPkg{{Name: "neovim", Version: "0.11.0-1", Repo: "extra", Size: 10, ISize: 20}}
	env, _, _ := testEnvironment()
	g := newRepoGroup("neovim")

	planned, err := g.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}
	details := strings.Join(planned.Details(), "\n")
	for _, want := range []string{
		"Targets (1):",
		"  extra/neovim 0.11.0-1",
		"Dependencies: none",
		"Total download size: 10 B",
		"Total installed size: 20 B",
	} {
		if !strings.Contains(details, want) {
			t.Errorf("details do not contain %q:\n%s", want, details)
		}
	}
}

func TestRepoPlanTargetNotFound(t *testing.T) {
	h := newTestHooks(t)
	env, _, _ := testEnvironment()
	_, err := newRepoGroup("nope").Plan(context.Background(), env)
	if !errors.Is(err, pacman.ErrTargetNotFound) {
		t.Fatalf("Plan() error = %v, want ErrTargetNotFound", err)
	}
	if !strings.Contains(err.Error(), "target not found") {
		t.Fatalf("Plan() error = %q", err)
	}
	if !strings.Contains(err.Error(), "pacman -Syu") {
		t.Fatalf("Plan() error = %q, want pacman -Syu hint", err)
	}
	if !h.repo.closed {
		t.Fatal("catalog was not closed after a target error")
	}
}

func TestRepoPlanTargetError(t *testing.T) {
	h := newTestHooks(t)
	h.repo.targetErr = errors.New("database corrupt")
	env, _, _ := testEnvironment()
	_, err := newRepoGroup("firefox").Plan(context.Background(), env)
	if err == nil || !strings.Contains(err.Error(), "database corrupt") {
		t.Fatalf("Plan() error = %v, want database error", err)
	}
	if !h.repo.closed {
		t.Fatal("catalog was not closed after a target error")
	}
}

func TestRepoPlanOpenError(t *testing.T) {
	h := newTestHooks(t)
	h.openErr = errors.New("no libalpm")
	env, _, _ := testEnvironment()
	_, err := newRepoGroup("firefox").Plan(context.Background(), env)
	if err == nil || !strings.Contains(err.Error(), "no libalpm") {
		t.Fatalf("Plan() error = %v, want open error", err)
	}
}

func TestRepoPlanMissingDependency(t *testing.T) {
	h := newTestHooks(t)
	h.repo.targets["app"] = []repoPkg{{Name: "app", Version: "1.0-1", Repo: "extra", Depends: []string{"missing"}}}
	env, _, _ := testEnvironment()
	_, err := newRepoGroup("app").Plan(context.Background(), env)
	if err == nil {
		t.Fatal("Plan() error = nil, want missing dependency error")
	}
	for _, want := range []string{"cannot resolve dependencies", "missing (required by app)"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want to contain %q", err, want)
		}
	}
}

func TestRepoPlanConflictError(t *testing.T) {
	h := newTestHooks(t)
	h.repo.targets["app"] = []repoPkg{{Name: "app", Version: "1.0-1", Repo: "extra"}}
	h.repo.conflicts = errors.New("package conflicts detected:\n  app conflicts with other")
	env, _, _ := testEnvironment()
	_, err := newRepoGroup("app").Plan(context.Background(), env)
	if err == nil || !strings.Contains(err.Error(), "package conflicts detected") {
		t.Fatalf("Plan() error = %v, want conflict error", err)
	}
	if !h.repo.closed {
		t.Fatal("catalog was not closed after a conflict error")
	}
}

func TestRepoPlanCanceledContext(t *testing.T) {
	h := newTestHooks(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	env, _, _ := testEnvironment()
	_, err := newRepoGroup("firefox").Plan(ctx, env)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Plan() error = %v, want context.Canceled", err)
	}
	if h.catalogOpens != 0 {
		t.Fatalf("catalog was opened for a canceled context: %d", h.catalogOpens)
	}
}

func TestRepoPlanSkipsUpToDateAndUpgradesOutdated(t *testing.T) {
	h := newTestHooks(t)
	h.repo.targets["up-to-date"] = []repoPkg{{Name: "up-to-date", Version: "1.0-1", Repo: "extra"}}
	h.repo.targets["outdated"] = []repoPkg{{Name: "outdated", Version: "2.0-1", Repo: "extra"}}
	h.repo.installed["up-to-date"] = "1.0-1"
	h.repo.installed["outdated"] = "1.0-1"
	env, _, stderr := testEnvironment()
	g := newRepoGroup("up-to-date", "outdated")

	planned, err := g.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}
	p := planned.(*repoPlan)
	if got := strings.Join(repoPkgNames(p.targets), ","); got != "outdated" {
		t.Fatalf("targets = %q, want [outdated]", got)
	}
	if !p.planned["outdated"] || p.planned["up-to-date"] {
		t.Fatalf("planned = %v, want only outdated", p.planned)
	}
	if !strings.Contains(stderr.String(), "warning: up-to-date is up to date -- skipping") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRepoPlanDoesNotDowngradeNewerInstalled(t *testing.T) {
	h := newTestHooks(t)
	h.repo.targets["newer"] = []repoPkg{{Name: "newer", Version: "1.0-1", Repo: "extra"}}
	h.repo.installed["newer"] = "2.0-1"
	env, _, stderr := testEnvironment()
	g := newRepoGroup("newer")

	planned, err := g.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}
	p := planned.(*repoPlan)
	if !p.Empty() || p.planned["newer"] {
		t.Fatalf("plan = %+v, want empty and no planned handles", p)
	}
	if !strings.Contains(stderr.String(), "newer local version (2.0-1) is newer than repository version (1.0-1)") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRepoPlanNoUpgrade(t *testing.T) {
	t.Run("installed target skipped, missing target installed", func(t *testing.T) {
		h := newTestHooks(t)
		h.repo.targets["installed"] = []repoPkg{{Name: "installed", Version: "2.0-1", Repo: "extra"}}
		h.repo.targets["missing"] = []repoPkg{{Name: "missing", Version: "1.0-1", Repo: "extra"}}
		h.repo.installed["installed"] = "1.0-1"
		env, _, stderr := testEnvironment()
		env.NoUpgrade = true
		g := newRepoGroup("installed", "missing")

		planned, err := g.Plan(context.Background(), env)
		if err != nil {
			t.Fatalf("Plan() error: %v", err)
		}
		p := planned.(*repoPlan)
		if got := strings.Join(repoPkgNames(p.targets), ","); got != "missing" {
			t.Fatalf("targets = %q, want [missing]", got)
		}
		if p.planned["installed"] || !p.planned["missing"] {
			t.Fatalf("planned = %v, want only missing", p.planned)
		}
		if !strings.Contains(stderr.String(), "warning: installed is already installed (1.0-1) -- skipping (--no-upgrade)") {
			t.Fatalf("stderr = %q", stderr.String())
		}
		if got, want := p.Summary(), "install missing packages (--no-upgrade): 1 package (0 dependencies)"; got != want {
			t.Fatalf("Summary() = %q, want %q", got, want)
		}
	})

	t.Run("installed unsatisfying dependency fails", func(t *testing.T) {
		h := newTestHooks(t)
		h.repo.targets["app"] = []repoPkg{{Name: "app", Version: "1.0-1", Repo: "extra", Depends: []string{"lib>=2"}}}
		h.repo.sync["lib>=2"] = repoPkg{Name: "lib", Version: "2.0-1", Repo: "extra"}
		h.repo.installed["lib"] = "1.0-1"
		env, _, _ := testEnvironment()
		env.NoUpgrade = true

		_, err := newRepoGroup("app").Plan(context.Background(), env)
		want := "dependency lib>=2 (installed 1.0-1) required by app is not satisfied and --no-upgrade forbids upgrading lib"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("Plan() error = %v, want %q", err, want)
		}

		// Without --no-upgrade the installed dependency is upgraded.
		env2, _, _ := testEnvironment()
		planned2, err := newRepoGroup("app").Plan(context.Background(), env2)
		if err != nil {
			t.Fatalf("Plan() error: %v", err)
		}
		if got := repoPkgNames(planned2.(*repoPlan).deps); strings.Join(got, ",") != "lib" {
			t.Fatalf("normal deps = %q, want [lib]", got)
		}
	})

	t.Run("satisfied installed dependency is left alone", func(t *testing.T) {
		h := newTestHooks(t)
		h.repo.targets["app"] = []repoPkg{{Name: "app", Version: "1.0-1", Repo: "extra", Depends: []string{"lib>=2"}}}
		h.repo.local["lib>=2"] = true
		h.repo.installed["lib"] = "2.0-1"
		env, _, stderr := testEnvironment()
		env.NoUpgrade = true

		planned, err := newRepoGroup("app").Plan(context.Background(), env)
		if err != nil {
			t.Fatalf("Plan() error: %v", err)
		}
		p := planned.(*repoPlan)
		if got := strings.Join(repoPkgNames(p.targets), ","); got != "app" {
			t.Fatalf("targets = %q, want [app]", got)
		}
		if len(p.deps) != 0 {
			t.Fatalf("deps = %v, want none", repoPkgNames(p.deps))
		}
		if stderr.Len() != 0 {
			t.Fatalf("stderr = %q, want none", stderr.String())
		}
	})

	t.Run("up-to-date target skipped without update", func(t *testing.T) {
		h := newTestHooks(t)
		h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
		h.repo.installed["jq"] = "1.0-1"
		env, _, stderr := testEnvironment()
		env.NoUpgrade = true

		planned, err := newRepoGroup("jq").Plan(context.Background(), env)
		if err != nil {
			t.Fatalf("Plan() error: %v", err)
		}
		if !planned.(*repoPlan).Empty() {
			t.Fatalf("plan = %+v, want empty", planned)
		}
		if !strings.Contains(stderr.String(), "jq is already installed (1.0-1) -- skipping (--no-upgrade)") {
			t.Fatalf("stderr = %q", stderr.String())
		}
	})
}

func TestRepoPlanGroupAndProviderHandles(t *testing.T) {
	h := newTestHooks(t)
	h.repo.targets["group"] = []repoPkg{
		{Name: "group-a", Version: "1.0-1", Repo: "extra"},
		{Name: "group-b", Version: "1.0-1", Repo: "extra"},
	}
	h.repo.targets["virtual"] = []repoPkg{{Name: "provider", Version: "2.0-1", Repo: "extra"}}
	h.repo.installed["group-a"] = "1.0-1"
	env, _, stderr := testEnvironment()
	g := newRepoGroup("group", "virtual")

	planned, err := g.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}
	p := planned.(*repoPlan)
	if got := strings.Join(repoPkgNames(p.targets), ","); got != "group-b,provider" {
		t.Fatalf("targets = %q, want group-b,provider", got)
	}
	if !p.planned["group"] {
		t.Fatalf("group handle was not planned: %v", p.planned)
	}
	if !p.planned["virtual"] {
		t.Fatalf("provider handle was not planned: %v", p.planned)
	}
	if !strings.Contains(stderr.String(), "group-a is up to date -- skipping") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRepoPlanGroupAllUpToDateIsNotPlanned(t *testing.T) {
	h := newTestHooks(t)
	h.repo.targets["group"] = []repoPkg{
		{Name: "group-a", Version: "1.0-1", Repo: "extra"},
		{Name: "group-b", Version: "1.0-1", Repo: "extra"},
	}
	h.repo.installed["group-a"] = "1.0-1"
	h.repo.installed["group-b"] = "1.0-1"
	env, _, _ := testEnvironment()
	g := newRepoGroup("group")
	app := g.add("group")
	app.PostInstall(func(context.Context) error { t.Fatal("hook must not run in Plan"); return nil })

	planned, err := g.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}
	p := planned.(*repoPlan)
	if !p.Empty() {
		t.Fatalf("plan = %+v, want empty", p)
	}
	if p.planned["group"] {
		t.Fatalf("planned = %v, want empty", p.planned)
	}
	if len(p.hookDetails) != 0 {
		t.Fatalf("hookDetails = %v, want none", p.hookDetails)
	}
}

func TestRepoPlanShowsPlannedHooksOnly(t *testing.T) {
	h := newTestHooks(t)
	h.repo.targets["app"] = []repoPkg{{Name: "app", Version: "1.0-1", Repo: "extra"}}
	h.repo.targets["old"] = []repoPkg{{Name: "old", Version: "1.0-1", Repo: "extra"}}
	h.repo.installed["old"] = "1.0-1"
	env, _, _ := testEnvironment()

	g := newRepoGroup()
	app := g.add("app")
	app.PreInstall(h.recordingHook("hook:app:pre", nil))
	app.PostInstall(h.recordingHook("hook:app:post", nil), archconf.WithRoot())
	app.PreInstall(h.recordingHook("hook:app:pre2", nil), archconf.WithName("custom pre"))
	old := g.add("old")
	old.PostInstall(h.recordingHook("hook:old:post", nil))

	planned, err := g.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}
	p := planned.(*repoPlan)
	details := strings.Join(p.Details(), "\n")
	for _, want := range []string{
		"Hooks:",
		"  app: PreInstall",
		"  custom pre",
		"  app: PostInstall (root)",
	} {
		if !strings.Contains(details, want) {
			t.Errorf("details do not contain %q:\n%s", want, details)
		}
	}
	if strings.Contains(details, "old:") || strings.Contains(details, "old: PostInstall") {
		t.Fatalf("details show hooks of an up-to-date target:\n%s", details)
	}
	if len(h.calls) != 0 {
		t.Fatalf("Plan ran hooks or commands: %v", h.calls)
	}
}

func TestRepoApplyCommandAndHookOrder(t *testing.T) {
	h := newTestHooks(t)
	h.repo.targets["app"] = []repoPkg{{Name: "app", Version: "1.0-1", Repo: "extra", Depends: []string{"lib"}}}
	h.repo.sync["lib"] = repoPkg{Name: "lib", Version: "2.0-1", Repo: "extra"}
	h.repo.targets["tool"] = []repoPkg{{Name: "tool", Version: "3.0-1", Repo: "extra"}}
	env, stdout, stderr := testEnvironment()

	g := newRepoGroup()
	app := g.add("app")
	app.PreInstall(h.recordingHook("hook:pre:app", nil))
	app.PostInstall(h.recordingHook("hook:post:app", nil))
	tool := g.add("tool")
	tool.PreInstall(h.recordingHook("hook:pre:tool", nil))
	tool.PostInstall(h.recordingHook("hook:post:tool", nil))

	planned, err := g.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}
	if err := g.Apply(context.Background(), env, planned); err != nil {
		t.Fatalf("Apply() error: %v", err)
	}

	want := []string{
		"hook:pre:app",
		"hook:pre:tool",
		"runRoot:pacman:-S --noconfirm --needed --asdeps lib",
		"runRoot:pacman:-S --noconfirm --needed app tool",
		"hook:post:app",
		"hook:post:tool",
	}
	if strings.Join(h.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v, want %v", h.calls, want)
	}
	if len(h.runCalls) != 2 {
		t.Fatalf("runRoot calls = %d, want 2", len(h.runCalls))
	}
	wantArgs := []string{
		"-S --noconfirm --needed --asdeps lib",
		"-S --noconfirm --needed app tool",
	}
	for i, call := range h.runCalls {
		if call.name != "pacman" {
			t.Fatalf("command[%d] = %q, want pacman", i, call.name)
		}
		if got := strings.Join(call.args, " "); got != wantArgs[i] {
			t.Fatalf("args[%d] = %q, want %q", i, got, wantArgs[i])
		}
		if call.stdout != stdout || call.stderr != stderr {
			t.Fatalf("pacman call %d did not receive env.Stdout/env.Stderr", i)
		}
	}
	if stdout.Len() != 0 {
		t.Fatalf("unexpected stdout: %q", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}

func TestRepoApplyRunsHooksOnlyForPlannedTargets(t *testing.T) {
	h := newTestHooks(t)
	env, _, _ := testEnvironment()

	g := newRepoGroup()
	app := g.add("app")
	app.PreInstall(h.recordingHook("hook:pre:app", nil))
	app.PostInstall(h.recordingHook("hook:post:app", nil))
	dep := g.add("dep")
	dep.PreInstall(h.recordingHook("hook:pre:dep", nil))
	dep.PostInstall(h.recordingHook("hook:post:dep", nil))
	skipped := g.add("skipped")
	skipped.PreInstall(h.recordingHook("hook:pre:skipped", nil))
	skipped.PostInstall(h.recordingHook("hook:post:skipped", nil))

	// dep is a dependency only; skipped is not part of the plan at all.
	p := &repoPlan{
		targets: []repoPkg{{Name: "app", Version: "1.0-1", Repo: "extra"}},
		deps:    []repoPkg{{Name: "dep", Version: "1.0-1", Repo: "extra"}},
		planned: map[string]bool{"app": true},
	}
	if err := g.Apply(context.Background(), env, p); err != nil {
		t.Fatalf("Apply() error: %v", err)
	}
	want := []string{
		"hook:pre:app",
		"runRoot:pacman:-S --noconfirm --needed --asdeps dep",
		"runRoot:pacman:-S --noconfirm --needed app",
		"hook:post:app",
	}
	if strings.Join(h.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v, want %v", h.calls, want)
	}
}

func TestRepoApplyEmptyPlanAndDryRunAreNoOps(t *testing.T) {
	h := newTestHooks(t)
	env, _, _ := testEnvironment()
	g := newRepoGroup()
	app := g.add("app")
	app.PostInstall(h.recordingHook("hook:post", nil))

	if err := g.Apply(context.Background(), env, &repoPlan{}); err != nil {
		t.Fatalf("Apply(empty) error: %v", err)
	}
	if err := g.Apply(context.Background(), env, nil); err == nil {
		t.Fatal("Apply(nil) error = nil, want unexpected plan error")
	}

	env.DryRun = true
	p := &repoPlan{
		targets: []repoPkg{{Name: "app", Version: "1.0-1", Repo: "extra"}},
		planned: map[string]bool{"app": true},
	}
	if err := g.Apply(context.Background(), env, p); err != nil {
		t.Fatalf("Apply(dry-run) error: %v", err)
	}
	if len(h.calls) != 0 {
		t.Fatalf("dry-run or empty plan performed work: %v", h.calls)
	}
}

func TestRepoApplyPreHookFailureAborts(t *testing.T) {
	h := newTestHooks(t)
	h.repo.targets["app"] = []repoPkg{{Name: "app", Version: "1.0-1", Repo: "extra"}}
	env, _, _ := testEnvironment()
	boom := errors.New("pre boom")

	g := newRepoGroup()
	app := g.add("app")
	app.PreInstall(h.recordingHook("hook:pre:app", boom))
	app.PostInstall(h.recordingHook("hook:post:app", nil))

	planned, err := g.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}
	err = g.Apply(context.Background(), env, planned)
	if !errors.Is(err, boom) {
		t.Fatalf("Apply() error = %v, want wrapped pre hook error", err)
	}
	for _, want := range []string{"pre-install hook", "repo/app: PreInstall"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Apply() error = %q, want to contain %q", err, want)
		}
	}
	if got := strings.Join(h.calls, "|"); got != "hook:pre:app" {
		t.Fatalf("calls = %q, want only the failing pre hook", got)
	}
}

func TestRepoApplyPacmanFailureSkipsPostHooks(t *testing.T) {
	h := newTestHooks(t)
	h.repo.targets["app"] = []repoPkg{{Name: "app", Version: "1.0-1", Repo: "extra"}}
	pacmanErr := errors.New("pacman failed")
	h.runRootErr = pacmanErr
	env, _, _ := testEnvironment()

	g := newRepoGroup()
	app := g.add("app")
	app.PreInstall(h.recordingHook("hook:pre:app", nil))
	app.PostInstall(h.recordingHook("hook:post:app", nil))

	planned, err := g.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}
	err = g.Apply(context.Background(), env, planned)
	if !errors.Is(err, pacmanErr) {
		t.Fatalf("Apply() error = %v, want wrapped pacman error", err)
	}
	if !strings.Contains(err.Error(), "installing repository packages") {
		t.Fatalf("Apply() error = %q", err)
	}
	want := "hook:pre:app|runRoot:pacman:-S --noconfirm --needed app"
	if got := strings.Join(h.calls, "|"); got != want {
		t.Fatalf("calls = %q, want %q", got, want)
	}
}

func TestRepoApplyPostHookFailureIsReturned(t *testing.T) {
	h := newTestHooks(t)
	h.repo.targets["app"] = []repoPkg{{Name: "app", Version: "1.0-1", Repo: "extra"}}
	env, _, _ := testEnvironment()
	boom := errors.New("post boom")

	g := newRepoGroup()
	app := g.add("app")
	app.PostInstall(h.recordingHook("hook:post:app", boom))

	planned, err := g.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}
	err = g.Apply(context.Background(), env, planned)
	if !errors.Is(err, boom) {
		t.Fatalf("Apply() error = %v, want wrapped post hook error", err)
	}
	if !strings.Contains(err.Error(), "post-install hook") {
		t.Fatalf("Apply() error = %q", err)
	}
	want := "runRoot:pacman:-S --noconfirm --needed app|hook:post:app"
	if got := strings.Join(h.calls, "|"); got != want {
		t.Fatalf("calls = %q, want %q", got, want)
	}
}
