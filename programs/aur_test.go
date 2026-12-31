package programs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pirST/archconf"
)

func repoDepPkg(name, version, repo string) *pkg {
	return &pkg{
		Name:    name,
		Version: version,
		Repo:    repo,
		Source:  sourceRepo,
		RepoPkg: repoPkg{Name: name, Version: version, Repo: repo},
	}
}

func aurTargetPkg(name, version, base string) *pkg {
	return &pkg{Name: name, Version: version, Repo: "aur", Source: sourceAUR, Base: base}
}

func TestAURPlanResolvesThroughGroup(t *testing.T) {
	h := newTestHooks(t)
	h.repo.targets["spotify"] = []repoPkg{{Name: "spotify", Version: "9.0-1", Repo: "extra"}}
	h.repo.sync["libfoo"] = repoPkg{Name: "libfoo", Version: "1.0-1", Repo: "extra", Size: 10, ISize: 20}
	h.client = newFakeAUR(aurPkg("spotify", "2.0-1", "spotify", []string{"libfoo"}, nil, nil))
	// git and makepkg are deliberately missing: Plan must not require them.
	h.missingTools = map[string]bool{"git": true, "makepkg": true}
	env, stdout, stderr := testEnvironment()
	g := newAURGroup("spotify")

	planned, err := g.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}
	p, ok := planned.(*aurPlan)
	if !ok {
		t.Fatalf("Plan() returned %T, want *aurPlan", planned)
	}
	if p.Empty() {
		t.Fatal("plan is empty")
	}
	if got := p.Title(); got != "AUR packages" {
		t.Fatalf("Title() = %q", got)
	}
	if got := p.Summary(); got != "build and install 1 AUR package (1 repository dependency)" {
		t.Fatalf("Summary() = %q", got)
	}
	if got := pkgNames(p.Targets); strings.Join(got, ",") != "spotify" {
		t.Fatalf("targets = %v, want [spotify]", got)
	}
	if p.Targets[0].Source != sourceAUR || p.Targets[0].Version != "2.0-1" {
		t.Fatalf("target = %+v, want AUR spotify 2.0-1 (forceAUR)", p.Targets[0])
	}
	if got := pkgNames(p.Dependencies); strings.Join(got, ",") != "libfoo" {
		t.Fatalf("dependencies = %v, want [libfoo]", got)
	}
	if !p.planned["spotify"] {
		t.Fatalf("planned = %v, want spotify", p.planned)
	}
	if len(p.BuildOrder) != 1 || p.BuildOrder[0].Base != "spotify" {
		t.Fatalf("build order = %+v", p.BuildOrder)
	}

	details := strings.Join(p.Details(), "\n")
	for _, want := range []string{
		"Targets (1):",
		"  aur/spotify 2.0-1",
		"Dependencies (1):",
		"  extra/libfoo 1.0-1",
		"Total download size (repositories): 10 B",
		"Total installed size (repositories): 20 B",
		"AUR packages will be built from source using their PKGBUILD.",
	} {
		if !strings.Contains(details, want) {
			t.Errorf("details do not contain %q:\n%s", want, details)
		}
	}
	if strings.Contains(details, "Hooks:") {
		t.Fatalf("details contain hooks without planned hooks:\n%s", details)
	}
	if h.catalogOpens != 1 || !h.repo.closed {
		t.Fatalf("catalog opens = %d, closed = %v; want 1 and true", h.catalogOpens, h.repo.closed)
	}
	if h.prepareCalls != 0 || h.buildCalls != 0 || len(h.runCalls) != 0 {
		t.Fatalf("Plan performed build or system actions: prepare=%d build=%d run=%v", h.prepareCalls, h.buildCalls, h.runCalls)
	}
	if stdout.Len() != 0 || stderr.Len() != 0 {
		t.Fatalf("unexpected output: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestAURPlanShowsPlannedHooksOnly(t *testing.T) {
	h := newTestHooks(t)
	h.repo.installed["old"] = "1.0-1"
	h.client = newFakeAUR(
		aurPkg("app", "2.0-1", "app", nil, nil, nil),
		aurPkg("old", "1.0-1", "old", nil, nil, nil),
	)
	env, _, _ := testEnvironment()
	g := newAURGroup()
	app := g.add("app")
	app.PreInstall(h.recordingHook("hook:app:pre", nil))
	app.PostInstall(h.recordingHook("hook:app:post", nil), archconf.WithRoot())
	old := g.add("old")
	old.PostInstall(h.recordingHook("hook:old:post", nil))

	planned, err := g.Plan(context.Background(), env)
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}
	p := planned.(*aurPlan)
	details := strings.Join(p.Details(), "\n")
	for _, want := range []string{
		"Hooks:",
		"  app: PreInstall",
		"  app: PostInstall (root)",
	} {
		if !strings.Contains(details, want) {
			t.Errorf("details do not contain %q:\n%s", want, details)
		}
	}
	if strings.Contains(details, "old:") {
		t.Fatalf("details show hooks of an up-to-date target:\n%s", details)
	}
	if !p.planned["app"] || p.planned["old"] {
		t.Fatalf("planned = %v, want only app", p.planned)
	}
	if len(h.calls) != 0 {
		t.Fatalf("Plan ran hooks or commands: %v", h.calls)
	}
}

func TestAURPlanRefusesRoot(t *testing.T) {
	h := newTestHooks(t)
	h.euidValue = 0
	env, _, _ := testEnvironment()
	_, err := newAURGroup("spotify").Plan(context.Background(), env)
	if err == nil || !strings.Contains(err.Error(), "do not run as root") {
		t.Fatalf("Plan() error = %v, want root refusal", err)
	}
	if h.catalogOpens != 0 {
		t.Fatalf("catalog was opened %d times while running as root", h.catalogOpens)
	}
	if len(h.calls) != 0 {
		t.Fatalf("root Plan performed work: %v", h.calls)
	}
}

func TestAURPlanErrors(t *testing.T) {
	t.Run("open catalog", func(t *testing.T) {
		h := newTestHooks(t)
		h.openErr = errors.New("no libalpm")
		env, _, _ := testEnvironment()
		_, err := newAURGroup("spotify").Plan(context.Background(), env)
		if err == nil || !strings.Contains(err.Error(), "no libalpm") {
			t.Fatalf("Plan() error = %v", err)
		}
	})

	t.Run("AUR client", func(t *testing.T) {
		h := newTestHooks(t)
		h.clientErr = errors.New("rpc down")
		env, _, _ := testEnvironment()
		_, err := newAURGroup("spotify").Plan(context.Background(), env)
		if err == nil || !strings.Contains(err.Error(), "rpc down") {
			t.Fatalf("Plan() error = %v", err)
		}
		if h.catalogOpens != 1 || !h.repo.closed {
			t.Fatalf("catalog opens = %d, closed = %v; want 1 and true", h.catalogOpens, h.repo.closed)
		}
	})

	t.Run("target not found", func(t *testing.T) {
		h := newTestHooks(t)
		env, _, _ := testEnvironment()
		_, err := newAURGroup("missing").Plan(context.Background(), env)
		if err == nil || !strings.Contains(err.Error(), "target not found in AUR") {
			t.Fatalf("Plan() error = %v", err)
		}
		if !h.repo.closed {
			t.Fatal("catalog was not closed after a resolve error")
		}
	})

	t.Run("invalid package name", func(t *testing.T) {
		h := newTestHooks(t)
		env, _, _ := testEnvironment()
		_, err := newAURGroup("-bad").Plan(context.Background(), env)
		if err == nil || !strings.Contains(err.Error(), "invalid package name") {
			t.Fatalf("Plan() error = %v", err)
		}
		if h.catalogOpens != 0 {
			t.Fatalf("catalog opened for an invalid name: %d", h.catalogOpens)
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		h := newTestHooks(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		env, _, _ := testEnvironment()
		_, err := newAURGroup("spotify").Plan(ctx, env)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Plan() error = %v, want context.Canceled", err)
		}
		if h.catalogOpens != 0 {
			t.Fatalf("catalog opened for a canceled context: %d", h.catalogOpens)
		}
	})
}

func TestAURPlanNoUpgrade(t *testing.T) {
	h := newTestHooks(t)
	h.repo.installed["spotify"] = "1.0-1"
	h.client = newFakeAUR(aurPkg("spotify", "2.0-1", "spotify", nil, nil, nil))

	normalEnv, _, _ := testEnvironment()
	planned, err := newAURGroup("spotify").Plan(context.Background(), normalEnv)
	if err != nil {
		t.Fatalf("normal Plan() error: %v", err)
	}
	if planned.(*aurPlan).Empty() {
		t.Fatal("normal plan is empty, want update")
	}

	noUpgradeEnv, _, stderr := testEnvironment()
	noUpgradeEnv.NoUpgrade = true
	planned, err = newAURGroup("spotify").Plan(context.Background(), noUpgradeEnv)
	if err != nil {
		t.Fatalf("no-upgrade Plan() error: %v", err)
	}
	if !planned.(*aurPlan).Empty() {
		t.Fatalf("no-upgrade plan = %+v, want empty", planned)
	}
	for _, want := range []string{"spotify is already installed (1.0-1)", "no-upgrade"} {
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("stderr = %q, want to contain %q", stderr.String(), want)
		}
	}

	// A missing AUR target is still built under --no-upgrade.
	h2 := newTestHooks(t)
	h2.client = newFakeAUR(aurPkg("spotify", "2.0-1", "spotify", nil, nil, nil))
	env2, _, _ := testEnvironment()
	env2.NoUpgrade = true
	planned, err = newAURGroup("spotify").Plan(context.Background(), env2)
	if err != nil {
		t.Fatalf("no-upgrade Plan() error: %v", err)
	}
	p := planned.(*aurPlan)
	if p.Empty() || !p.planned["spotify"] {
		t.Fatalf("no-upgrade plan = %+v, want spotify", p)
	}
	if !strings.Contains(p.Summary(), "build and install missing AUR packages (--no-upgrade): 1 AUR package") {
		t.Fatalf("Summary() = %q", p.Summary())
	}
}

func TestAURPlanSummaryAndDetails(t *testing.T) {
	t.Run("AUR and repository dependencies", func(t *testing.T) {
		repoDep := repoDepPkg("libfoo", "1.0-1", "extra")
		repoDep.RepoPkg.Size = 10
		repoDep.RepoPkg.ISize = 20
		p := &aurPlan{
			Targets:      []*pkg{aurTargetPkg("app", "2.0-1", "app")},
			Dependencies: []*pkg{aurTargetPkg("libaur", "1.5-1", "libaur"), repoDep},
		}
		if got := p.Summary(); got != "build and install 1 AUR package (1 AUR dependency, 1 repository dependency)" {
			t.Fatalf("Summary() = %q", got)
		}
		details := strings.Join(p.Details(), "\n")
		for _, want := range []string{
			"Targets (1):",
			"  aur/app 2.0-1",
			"Dependencies (2):",
			"  aur/libaur 1.5-1",
			"  extra/libfoo 1.0-1",
			"Total download size (repositories): 10 B",
			"Total installed size (repositories): 20 B",
			"AUR packages will be built from source using their PKGBUILD.",
		} {
			if !strings.Contains(details, want) {
				t.Errorf("details do not contain %q:\n%s", want, details)
			}
		}
	})

	t.Run("no dependencies", func(t *testing.T) {
		p := &aurPlan{Targets: []*pkg{aurTargetPkg("paru", "2.0-1", "paru")}}
		if got := p.Summary(); got != "build and install 1 AUR package (0 dependencies)" {
			t.Fatalf("Summary() = %q", got)
		}
		details := strings.Join(p.Details(), "\n")
		for _, want := range []string{
			"Targets (1):",
			"  aur/paru 2.0-1",
			"Dependencies: none",
			"AUR packages will be built from source using their PKGBUILD.",
		} {
			if !strings.Contains(details, want) {
				t.Errorf("details do not contain %q:\n%s", want, details)
			}
		}
	})

	t.Run("repository only", func(t *testing.T) {
		repoTarget := repoDepPkg("jq", "1.0-1", "extra")
		repoTarget.RepoPkg.Size = 10
		repoTarget.RepoPkg.ISize = 20
		p := &aurPlan{Targets: []*pkg{repoTarget}}
		if p.hasAUR() {
			t.Fatal("hasAUR() = true for a repository-only plan")
		}
		if got := p.Summary(); got != "install or update 1 package (0 dependencies)" {
			t.Fatalf("Summary() = %q", got)
		}
		if got := strings.Join(p.repoPackageNames(), ","); got != "jq" {
			t.Fatalf("repoPackageNames() = %q", got)
		}
		details := strings.Join(p.Details(), "\n")
		if strings.Contains(details, "built from source") {
			t.Fatalf("repository-only details mention building from source:\n%s", details)
		}
		for _, want := range []string{"  extra/jq 1.0-1", "Total download size (repositories): 10 B"} {
			if !strings.Contains(details, want) {
				t.Errorf("details do not contain %q:\n%s", want, details)
			}
		}
	})

	t.Run("empty", func(t *testing.T) {
		var p *aurPlan
		if !p.Empty() {
			t.Fatal("nil plan is not empty")
		}
		if !(&aurPlan{}).Empty() {
			t.Fatal("empty plan is not empty")
		}
		if p.Title() != "AUR packages" {
			t.Fatalf("Title() = %q", p.Title())
		}
	})
}

func TestAURApplyFullPipeline(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := newTestHooks(t)
	h.repo = newFakeRepo()
	env, stdout, stderr := testEnvironment()
	env.Stdin = strings.NewReader("makepkg input")

	g := newAURGroup()
	app := g.add("app")
	app.PreInstall(h.recordingHook("hook:pre:app", nil))
	app.PostInstall(h.recordingHook("hook:post:app", nil))

	plan := &aurPlan{
		Targets:      []*pkg{aurTargetPkg("app", "2.0-1", "app")},
		Dependencies: []*pkg{repoDepPkg("libfoo", "1.0-1", "extra")},
		BuildOrder:   []buildUnit{{Base: "app", Names: []string{"app"}}},
		planned:      map[string]bool{"app": true},
	}

	if err := g.Apply(context.Background(), env, plan); err != nil {
		t.Fatalf("Apply() error: %v", err)
	}

	pkgFile := filepath.Join(h.buildOutDir, "app.pkg.tar.zst")
	want := []string{
		"runRoot:pacman:-Sw --noconfirm --needed libfoo",
		"prepare:app",
		"runRoot:pacman:-S --noconfirm --needed --asdeps libfoo",
		"hook:pre:app",
		"build:app",
		"runRoot:pacman:-U --noconfirm " + pkgFile,
		"hook:post:app",
	}
	if strings.Join(h.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v, want %v", h.calls, want)
	}

	if len(h.runCalls) != 3 {
		t.Fatalf("runRoot calls = %d, want 3", len(h.runCalls))
	}
	wantArgs := [][]string{
		{"-Sw", "--noconfirm", "--needed", "libfoo"},
		{"-S", "--noconfirm", "--needed", "--asdeps", "libfoo"},
		{"-U", "--noconfirm", pkgFile},
	}
	for i, call := range h.runCalls {
		if call.name != "pacman" {
			t.Fatalf("call %d command = %q, want pacman", i, call.name)
		}
		if got := strings.Join(call.args, " "); got != strings.Join(wantArgs[i], " ") {
			t.Fatalf("call %d args = %q, want %q", i, got, strings.Join(wantArgs[i], " "))
		}
		if call.stdout != stdout || call.stderr != stderr {
			t.Fatalf("call %d did not receive env.Stdout/env.Stderr", i)
		}
	}

	if h.prepareStdin != env.Stdin || h.buildStdin != env.Stdin {
		t.Fatal("makepkg steps did not receive env.Stdin")
	}
	if h.prepareStdout != stdout || h.prepareStderr != stderr {
		t.Fatal("prepare did not receive env.Stdout/env.Stderr")
	}
	if h.buildStdout != stdout || h.buildStderr != stderr {
		t.Fatal("build did not receive env.Stdout/env.Stderr")
	}
	if h.buildCatalog != h.repo {
		t.Fatal("build step did not receive the opened catalog")
	}
	if h.catalogOpens != 1 || !h.repo.closed {
		t.Fatalf("catalog opens = %d, closed = %v; want 1 and true", h.catalogOpens, h.repo.closed)
	}
	if h.catalogStderr != stderr {
		t.Fatal("catalog did not receive env.Stderr")
	}
	if _, err := os.Stat(h.prepareRoot); !os.IsNotExist(err) {
		t.Fatalf("build directory %q was not removed after success (err=%v)", h.prepareRoot, err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("unexpected stdout: %q", stdout.String())
	}
	for _, want := range []string{
		":: Downloading repository packages...",
		":: Fetching sources for app...",
		":: Installing repository packages...",
		":: Building app from AUR...",
		":: Installing app...",
	} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr does not contain %q:\n%s", want, stderr.String())
		}
	}
}

func TestAURApplyRepoOnlySkipsPrefetchAndPrepare(t *testing.T) {
	h := newTestHooks(t)
	h.missingTools = map[string]bool{"git": true, "makepkg": true}
	env, stdout, stderr := testEnvironment()
	g := newAURGroup()
	app := g.add("app")
	app.PostInstall(h.recordingHook("hook:post:app", nil))

	plan := &aurPlan{
		Targets: []*pkg{repoDepPkg("jq", "1.0-1", "extra")},
	}
	if err := g.Apply(context.Background(), env, plan); err != nil {
		t.Fatalf("Apply() error: %v", err)
	}
	want := []string{"runRoot:pacman:-S --noconfirm --needed jq"}
	if strings.Join(h.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v, want %v", h.calls, want)
	}
	if h.catalogOpens != 0 || h.prepareCalls != 0 || h.buildCalls != 0 {
		t.Fatalf("repo-only apply opened catalog or built: catalog=%d prepare=%d build=%d", h.catalogOpens, h.prepareCalls, h.buildCalls)
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), ":: Installing repository packages...") {
		t.Fatalf("output: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestAURApplyMissingTools(t *testing.T) {
	for _, tool := range []string{"git", "makepkg"} {
		t.Run(tool, func(t *testing.T) {
			h := newTestHooks(t)
			h.missingTools = map[string]bool{tool: true}
			env, _, _ := testEnvironment()
			plan := &aurPlan{
				Targets:    []*pkg{aurTargetPkg("app", "1.0-1", "app")},
				BuildOrder: []buildUnit{{Base: "app", Names: []string{"app"}}},
				planned:    map[string]bool{"app": true},
			}
			err := newAURGroup("app").Apply(context.Background(), env, plan)
			if err == nil || !strings.Contains(err.Error(), tool+" not found in PATH") {
				t.Fatalf("Apply() error = %v, want %s missing", err, tool)
			}
			if !strings.Contains(err.Error(), "install git and base-devel") {
				t.Fatalf("Apply() error = %q, want installation hint", err)
			}
			if h.catalogOpens != 0 || len(h.calls) != 0 {
				t.Fatalf("missing tools still caused work: catalog=%d calls=%v", h.catalogOpens, h.calls)
			}
		})
	}
}

func TestAURApplyPrefetchFailure(t *testing.T) {
	h := newTestHooks(t)
	downloadErr := errors.New("download failed")
	h.runRootErr = downloadErr
	env, _, stderr := testEnvironment()
	plan := &aurPlan{
		Targets:      []*pkg{aurTargetPkg("app", "1.0-1", "app")},
		Dependencies: []*pkg{repoDepPkg("libfoo", "1.0-1", "extra")},
		BuildOrder:   []buildUnit{{Base: "app", Names: []string{"app"}}},
		planned:      map[string]bool{"app": true},
	}
	g := newAURGroup("app")
	app := g.byName["app"]
	app.PreInstall(h.recordingHook("hook:pre:app", nil))

	err := g.Apply(context.Background(), env, plan)
	if !errors.Is(err, downloadErr) {
		t.Fatalf("Apply() error = %v, want download error", err)
	}
	if !strings.Contains(err.Error(), "downloading repository packages") {
		t.Fatalf("Apply() error = %q", err)
	}
	want := []string{"runRoot:pacman:-Sw --noconfirm --needed libfoo"}
	if strings.Join(h.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v, want %v", h.calls, want)
	}
	if h.prepareCalls != 0 || h.buildCalls != 0 {
		t.Fatalf("prepare/build ran after failed download: prepare=%d build=%d", h.prepareCalls, h.buildCalls)
	}
	if !h.repo.closed {
		t.Fatal("catalog was not closed after a prefetch error")
	}
	if strings.Contains(stderr.String(), "build files kept") {
		t.Fatalf("build directory reported kept when none was created:\n%s", stderr.String())
	}
}

func TestAURApplyPrepareFailureKeepsBuildFiles(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := newTestHooks(t)
	cloneErr := errors.New("git clone failed")
	h.prepareErr = cloneErr
	env, _, stderr := testEnvironment()
	plan := &aurPlan{
		Targets:      []*pkg{aurTargetPkg("app", "1.0-1", "app")},
		Dependencies: []*pkg{repoDepPkg("libfoo", "1.0-1", "extra")},
		BuildOrder:   []buildUnit{{Base: "app", Names: []string{"app"}}},
		planned:      map[string]bool{"app": true},
	}
	g := newAURGroup("app")
	app := g.byName["app"]
	app.PostInstall(h.recordingHook("hook:post:app", nil))

	err := g.Apply(context.Background(), env, plan)
	if !errors.Is(err, cloneErr) {
		t.Fatalf("Apply() error = %v, want clone error", err)
	}
	want := []string{
		"runRoot:pacman:-Sw --noconfirm --needed libfoo",
		"prepare:app",
	}
	if strings.Join(h.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v, want %v", h.calls, want)
	}
	if strings.Contains(stderr.String(), ":: Installing repository packages...") {
		t.Fatalf("repository packages were installed after a source failure:\n%s", stderr.String())
	}
	if !strings.Contains(stderr.String(), "AUR build files kept in "+h.prepareRoot) {
		t.Fatalf("stderr = %q, want kept build directory %q", stderr.String(), h.prepareRoot)
	}
	if _, err := os.Stat(h.prepareRoot); err != nil {
		t.Fatalf("build directory was not kept: %v", err)
	}
	if !h.repo.closed {
		t.Fatal("catalog was not closed after a prepare error")
	}
}

func TestAURApplyRepoInstallFailure(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := newTestHooks(t)
	installErr := errors.New("repo install failed")
	h.runRootErrFn = func(_ string, args []string) error {
		if len(args) > 0 && args[0] == "-S" {
			return installErr
		}
		return nil
	}
	env, _, stderr := testEnvironment()
	g := newAURGroup()
	app := g.add("app")
	app.PreInstall(h.recordingHook("hook:pre:app", nil))
	app.PostInstall(h.recordingHook("hook:post:app", nil))
	plan := &aurPlan{
		Targets:      []*pkg{aurTargetPkg("app", "1.0-1", "app")},
		Dependencies: []*pkg{repoDepPkg("libfoo", "1.0-1", "extra")},
		BuildOrder:   []buildUnit{{Base: "app", Names: []string{"app"}}},
		planned:      map[string]bool{"app": true},
	}

	err := g.Apply(context.Background(), env, plan)
	if !errors.Is(err, installErr) {
		t.Fatalf("Apply() error = %v, want repo install error", err)
	}
	if !strings.Contains(err.Error(), "installing repository dependencies") {
		t.Fatalf("Apply() error = %q", err)
	}
	want := []string{
		"runRoot:pacman:-Sw --noconfirm --needed libfoo",
		"prepare:app",
		"runRoot:pacman:-S --noconfirm --needed --asdeps libfoo",
	}
	if strings.Join(h.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v, want %v", h.calls, want)
	}
	if !strings.Contains(stderr.String(), "AUR build files kept in") {
		t.Fatalf("stderr = %q, want kept build files", stderr.String())
	}
}

func TestAURApplyPreHookFailure(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := newTestHooks(t)
	hookErr := errors.New("pre boom")
	env, _, stderr := testEnvironment()
	g := newAURGroup()
	app := g.add("app")
	app.PreInstall(h.recordingHook("hook:pre:app", hookErr))
	app.PostInstall(h.recordingHook("hook:post:app", nil))
	plan := &aurPlan{
		Targets:      []*pkg{aurTargetPkg("app", "1.0-1", "app")},
		Dependencies: []*pkg{repoDepPkg("libfoo", "1.0-1", "extra")},
		BuildOrder:   []buildUnit{{Base: "app", Names: []string{"app"}}},
		planned:      map[string]bool{"app": true},
	}

	err := g.Apply(context.Background(), env, plan)
	if !errors.Is(err, hookErr) {
		t.Fatalf("Apply() error = %v, want hook error", err)
	}
	for _, want := range []string{"pre-install hook", "aur/app: PreInstall"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Apply() error = %q, want to contain %q", err, want)
		}
	}
	want := []string{
		"runRoot:pacman:-Sw --noconfirm --needed libfoo",
		"prepare:app",
		"runRoot:pacman:-S --noconfirm --needed --asdeps libfoo",
		"hook:pre:app",
	}
	if strings.Join(h.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v, want %v", h.calls, want)
	}
	if h.buildCalls != 0 {
		t.Fatalf("build ran after a failed pre hook: %d", h.buildCalls)
	}
	if !strings.Contains(stderr.String(), "AUR build files kept in") {
		t.Fatalf("stderr = %q, want kept build files", stderr.String())
	}
}

func TestAURApplyBuildFailure(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := newTestHooks(t)
	buildErr := errors.New("make failed")
	h.buildErr = buildErr
	env, _, stderr := testEnvironment()
	g := newAURGroup()
	app := g.add("app")
	app.PreInstall(h.recordingHook("hook:pre:app", nil))
	app.PostInstall(h.recordingHook("hook:post:app", nil))
	plan := &aurPlan{
		Targets:    []*pkg{aurTargetPkg("app", "1.0-1", "app")},
		BuildOrder: []buildUnit{{Base: "app", Names: []string{"app"}}},
		planned:    map[string]bool{"app": true},
	}

	err := g.Apply(context.Background(), env, plan)
	if !errors.Is(err, buildErr) {
		t.Fatalf("Apply() error = %v, want build error", err)
	}
	for _, call := range h.calls {
		if strings.Contains(call, "runRoot:pacman:-U") {
			t.Fatalf("packages were installed after a failed build: %v", h.calls)
		}
		if call == "hook:post:app" {
			t.Fatalf("post hook ran after a failed build: %v", h.calls)
		}
	}
	if !strings.Contains(stderr.String(), "AUR build files kept in") {
		t.Fatalf("stderr = %q, want kept build files", stderr.String())
	}
}

func TestAURApplyInstallFilesFailure(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := newTestHooks(t)
	installErr := errors.New("pacman -U failed")
	h.runRootErrFn = func(_ string, args []string) error {
		if len(args) > 0 && args[0] == "-U" {
			return installErr
		}
		return nil
	}
	env, _, stderr := testEnvironment()
	g := newAURGroup()
	app := g.add("app")
	app.PostInstall(h.recordingHook("hook:post:app", nil))
	plan := &aurPlan{
		Targets:    []*pkg{aurTargetPkg("app", "1.0-1", "app")},
		BuildOrder: []buildUnit{{Base: "app", Names: []string{"app"}}},
		planned:    map[string]bool{"app": true},
	}

	err := g.Apply(context.Background(), env, plan)
	if !errors.Is(err, installErr) {
		t.Fatalf("Apply() error = %v, want install error", err)
	}
	if !strings.Contains(err.Error(), "installing built packages for app") {
		t.Fatalf("Apply() error = %q", err)
	}
	for _, call := range h.calls {
		if call == "hook:post:app" {
			t.Fatalf("post hook ran after a failed install: %v", h.calls)
		}
	}
	if !strings.Contains(stderr.String(), "AUR build files kept in") {
		t.Fatalf("stderr = %q, want kept build files", stderr.String())
	}
}

func TestAURApplyPostHookFailure(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := newTestHooks(t)
	hookErr := errors.New("post boom")
	env, _, _ := testEnvironment()
	g := newAURGroup()
	app := g.add("app")
	app.PostInstall(h.recordingHook("hook:post:app", hookErr))
	plan := &aurPlan{
		Targets:    []*pkg{aurTargetPkg("app", "1.0-1", "app")},
		BuildOrder: []buildUnit{{Base: "app", Names: []string{"app"}}},
		planned:    map[string]bool{"app": true},
	}

	err := g.Apply(context.Background(), env, plan)
	if !errors.Is(err, hookErr) {
		t.Fatalf("Apply() error = %v, want hook error", err)
	}
	if !strings.Contains(err.Error(), "post-install hook") {
		t.Fatalf("Apply() error = %q", err)
	}
	want := []string{
		"prepare:app",
		"build:app",
		"runRoot:pacman:-U --noconfirm " + filepath.Join(h.buildOutDir, "app.pkg.tar.zst"),
		"hook:post:app",
	}
	if len(h.calls) != len(want) {
		t.Fatalf("calls = %v, want %v", h.calls, want)
	}
	for i := range want {
		if h.calls[i] != want[i] {
			t.Fatalf("call %d = %q, want %q (all: %v)", i, h.calls[i], want[i], h.calls)
		}
	}
}

func TestAURApplyMultipleUnitsOrder(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := newTestHooks(t)
	env, _, _ := testEnvironment()
	g := newAURGroup()
	first := g.add("first")
	first.PreInstall(h.recordingHook("hook:pre:first", nil))
	first.PostInstall(h.recordingHook("hook:post:first", nil))
	second := g.add("second")
	second.PreInstall(h.recordingHook("hook:pre:second", nil))
	second.PostInstall(h.recordingHook("hook:post:second", nil))
	plan := &aurPlan{
		Targets: []*pkg{
			aurTargetPkg("first", "1.0-1", "first"),
			aurTargetPkg("second", "1.0-1", "second"),
		},
		Dependencies: []*pkg{repoDepPkg("libfoo", "1.0-1", "extra")},
		BuildOrder: []buildUnit{
			{Base: "first", Names: []string{"first"}},
			{Base: "second", Names: []string{"second"}},
		},
		planned: map[string]bool{"first": true, "second": true},
	}

	if err := g.Apply(context.Background(), env, plan); err != nil {
		t.Fatalf("Apply() error: %v", err)
	}
	firstFile := filepath.Join(filepath.Dir(h.buildOutDir), "first-packages", "first.pkg.tar.zst")
	secondFile := filepath.Join(h.buildOutDir, "second.pkg.tar.zst")
	want := []string{
		"runRoot:pacman:-Sw --noconfirm --needed libfoo",
		"prepare:first",
		"prepare:second",
		"runRoot:pacman:-S --noconfirm --needed --asdeps libfoo",
		"hook:pre:first",
		"hook:pre:second",
		"build:first",
		"runRoot:pacman:-U --noconfirm " + firstFile,
		"build:second",
		"runRoot:pacman:-U --noconfirm " + secondFile,
		"hook:post:first",
		"hook:post:second",
	}
	if strings.Join(h.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v, want %v", h.calls, want)
	}
}

func TestAURApplyMarksDependencyUnitsAsDeps(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := newTestHooks(t)
	env, _, _ := testEnvironment()
	g := newAURGroup("app")
	g.add("app")
	plan := &aurPlan{
		Targets:      []*pkg{aurTargetPkg("app", "1.0-1", "app")},
		Dependencies: []*pkg{aurTargetPkg("libaur", "1.0-1", "libaur")},
		BuildOrder: []buildUnit{
			{Base: "libaur", Names: []string{"libaur"}},
			{Base: "app", Names: []string{"app"}},
		},
		planned: map[string]bool{"app": true},
	}

	if err := g.Apply(context.Background(), env, plan); err != nil {
		t.Fatalf("Apply() error: %v", err)
	}
	var depInstall, targetInstall bool
	for _, call := range h.runCalls {
		got := strings.Join(call.args, " ")
		if strings.HasPrefix(got, "-U --noconfirm --asdeps ") && strings.Contains(got, "libaur") {
			depInstall = true
		}
		if strings.HasPrefix(got, "-U --noconfirm ") && !strings.Contains(got, "--asdeps") && strings.Contains(got, "app.pkg.tar.zst") {
			targetInstall = true
		}
	}
	if !depInstall {
		t.Fatalf("dependency AUR unit was not installed with --asdeps: %v", h.calls)
	}
	if !targetInstall {
		t.Fatalf("target AUR unit was not installed explicitly: %v", h.calls)
	}
}

func TestAURApplyRepoOnlyRunsPlannedHooks(t *testing.T) {
	h := newTestHooks(t)
	env, _, _ := testEnvironment()
	g := newAURGroup()
	app := g.add("app")
	app.PreInstall(h.recordingHook("hook:pre:app", nil))
	app.PostInstall(h.recordingHook("hook:post:app", nil))
	plan := &aurPlan{
		Targets: []*pkg{repoDepPkg("jq", "1.0-1", "extra")},
		planned: map[string]bool{"app": true},
	}

	if err := g.Apply(context.Background(), env, plan); err != nil {
		t.Fatalf("Apply() error: %v", err)
	}
	want := []string{
		"hook:pre:app",
		"runRoot:pacman:-S --noconfirm --needed jq",
		"hook:post:app",
	}
	if strings.Join(h.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v, want %v", h.calls, want)
	}
}

func TestAURApplyEmptyPlanAndDryRunAreNoOps(t *testing.T) {
	h := newTestHooks(t)
	env, _, _ := testEnvironment()
	g := newAURGroup()
	app := g.add("app")
	app.PostInstall(h.recordingHook("hook:post:app", nil))

	if err := g.Apply(context.Background(), env, &aurPlan{}); err != nil {
		t.Fatalf("Apply(empty) error: %v", err)
	}
	if err := g.Apply(context.Background(), env, &repoPlan{}); err == nil {
		t.Fatal("Apply(wrong plan) error = nil, want unexpected plan error")
	}

	env.DryRun = true
	plan := &aurPlan{
		Targets:    []*pkg{aurTargetPkg("app", "1.0-1", "app")},
		BuildOrder: []buildUnit{{Base: "app", Names: []string{"app"}}},
		planned:    map[string]bool{"app": true},
	}
	if err := g.Apply(context.Background(), env, plan); err != nil {
		t.Fatalf("Apply(dry-run) error: %v", err)
	}
	if len(h.calls) != 0 || h.catalogOpens != 0 {
		t.Fatalf("dry-run or empty plan performed work: calls=%v catalog=%d", h.calls, h.catalogOpens)
	}
}

func TestAURApplyRefusesRoot(t *testing.T) {
	h := newTestHooks(t)
	h.euidValue = 0
	env, _, _ := testEnvironment()
	plan := &aurPlan{
		Targets:    []*pkg{aurTargetPkg("app", "1.0-1", "app")},
		BuildOrder: []buildUnit{{Base: "app", Names: []string{"app"}}},
		planned:    map[string]bool{"app": true},
	}
	err := newAURGroup("app").Apply(context.Background(), env, plan)
	if err == nil || !strings.Contains(err.Error(), "do not run as root") {
		t.Fatalf("Apply() error = %v, want root refusal", err)
	}
	if len(h.calls) != 0 || h.catalogOpens != 0 {
		t.Fatalf("root Apply performed work: calls=%v catalog=%d", h.calls, h.catalogOpens)
	}
}

func TestAURApplyCanceledContext(t *testing.T) {
	h := newTestHooks(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	env, _, _ := testEnvironment()
	plan := &aurPlan{
		Targets:    []*pkg{aurTargetPkg("app", "1.0-1", "app")},
		BuildOrder: []buildUnit{{Base: "app", Names: []string{"app"}}},
		planned:    map[string]bool{"app": true},
	}
	err := newAURGroup("app").Apply(ctx, env, plan)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Apply() error = %v, want context.Canceled", err)
	}
	if len(h.calls) != 0 || h.catalogOpens != 0 {
		t.Fatalf("canceled Apply performed work: calls=%v catalog=%d", h.calls, h.catalogOpens)
	}
}

func TestAURApplyOpenCatalogError(t *testing.T) {
	h := newTestHooks(t)
	h.openErr = errors.New("no libalpm")
	env, _, _ := testEnvironment()
	plan := &aurPlan{
		Targets:      []*pkg{aurTargetPkg("app", "1.0-1", "app")},
		Dependencies: []*pkg{repoDepPkg("libfoo", "1.0-1", "extra")},
		BuildOrder:   []buildUnit{{Base: "app", Names: []string{"app"}}},
		planned:      map[string]bool{"app": true},
	}
	err := newAURGroup("app").Apply(context.Background(), env, plan)
	if err == nil || !strings.Contains(err.Error(), "no libalpm") {
		t.Fatalf("Apply() error = %v, want catalog error", err)
	}
	if len(h.calls) != 0 {
		t.Fatalf("Apply performed work after a catalog error: %v", h.calls)
	}
}

func TestValidateUnitAndPrepareUnitRejectInvalidNames(t *testing.T) {
	cases := []buildUnit{
		{Base: "-bad", Names: []string{"ok"}},
		{Base: "ok", Names: []string{"bad/name"}},
		{Base: "..", Names: []string{"ok"}},
	}
	for _, unit := range cases {
		if err := validateUnit(unit); err == nil {
			t.Errorf("validateUnit(%+v) = nil, want error", unit)
		}
		if _, _, err := prepareUnit(context.Background(), t.TempDir(), unit, nil, os.Stderr, os.Stderr); err == nil {
			t.Errorf("prepareUnit(%+v) = nil, want error", unit)
		}
		if _, err := buildUnitFiles(context.Background(), "", "", unit, nil, nil, os.Stderr, os.Stderr); err == nil {
			t.Errorf("buildUnitFiles(%+v) = nil, want error", unit)
		}
	}
	if err := validateUnit(buildUnit{Base: "pipes.sh", Names: []string{"pipes.sh"}}); err != nil {
		t.Fatalf("validateUnit(valid) error: %v", err)
	}
}

func TestWithEnv(t *testing.T) {
	got := withEnv([]string{"A=1", "PKGDEST=/old", "B=2"}, "PKGDEST", "/new")
	want := []string{"A=1", "B=2", "PKGDEST=/new"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("withEnv() = %v, want %v", got, want)
	}
}
