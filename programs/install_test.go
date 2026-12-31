package programs

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pirST/archconf"
)

func hookIDs(hooks []archconf.Hook) []string {
	ids := make([]string, 0, len(hooks))
	for _, h := range hooks {
		ids = append(ids, h.ID)
	}
	return ids
}

func hookNames(hooks []archconf.Hook) []string {
	names := make([]string, 0, len(hooks))
	for _, h := range hooks {
		names = append(names, h.Name)
	}
	return names
}

func TestAppReturnsSameHandleAndRegistersGroup(t *testing.T) {
	cleanQueue(t)

	a := App("jq")
	b := App("jq")
	if a != b {
		t.Fatal("App returned different handles for the same package")
	}
	if got := a.Name(); got != "jq" {
		t.Fatalf("Name() = %q, want jq", got)
	}
	if got := a.Source(); got != "repo" {
		t.Fatalf("Source() = %q, want repo", got)
	}
	c := App("neovim")
	if c == a {
		t.Fatal("different packages share a handle")
	}

	resource := archconf.Lookup(repoKey)
	g, ok := resource.(*repoGroup)
	if !ok {
		t.Fatalf("Lookup(%q) = %T, want *repoGroup", repoKey, resource)
	}
	if got := len(g.handles); got != 2 {
		t.Fatalf("handles = %d, want 2", got)
	}
	if g.handles[0] != a || g.handles[1] != c {
		t.Fatalf("handles order = %v, want [jq neovim]", []string{g.handles[0].name, g.handles[1].name})
	}
	if got := g.Key(); got != repoKey {
		t.Fatalf("Key() = %q", got)
	}
	if got := g.Stage(); got != archconf.StageRepoPackages {
		t.Fatalf("Stage() = %v, want StageRepoPackages", got)
	}
}

func TestAURReturnsSameHandleAndRegistersGroup(t *testing.T) {
	cleanQueue(t)

	a := AUR("paru")
	b := AUR("paru")
	if a != b {
		t.Fatal("AUR returned different handles for the same package")
	}
	if got := a.Name(); got != "paru" {
		t.Fatalf("Name() = %q", got)
	}
	if got := a.Source(); got != "aur" {
		t.Fatalf("Source() = %q, want aur", got)
	}
	c := AUR("spotify")
	if c == a {
		t.Fatal("different AUR packages share a handle")
	}

	resource := archconf.Lookup(aurKey)
	g, ok := resource.(*aurGroup)
	if !ok {
		t.Fatalf("Lookup(%q) = %T, want *aurGroup", aurKey, resource)
	}
	if got := len(g.handles); got != 2 {
		t.Fatalf("handles = %d, want 2", got)
	}
	if got := g.Key(); got != aurKey {
		t.Fatalf("Key() = %q", got)
	}
	if got := g.Stage(); got != archconf.StageAURPackages {
		t.Fatalf("Stage() = %v, want StageAURPackages", got)
	}
}

func TestAppsAndAURsAcceptMultipleNames(t *testing.T) {
	cleanQueue(t)

	packages := Apps("jq", "neovim", "jq")
	if got, want := strings.Join(packages.Names(), ","), "jq,neovim"; got != want {
		t.Fatalf("Apps names = %q, want %q", got, want)
	}
	if packages[0] != App("jq") || packages[1] != App("neovim") {
		t.Fatal("Apps returned handles that differ from App")
	}

	var visited []string
	packages.Each(func(p *Package) {
		visited = append(visited, p.Name())
	})
	if got, want := strings.Join(visited, ","), "jq,neovim"; got != want {
		t.Fatalf("Each visited = %q, want %q", got, want)
	}

	noop := func(context.Context) error { return nil }
	packages.PreInstall(noop)
	packages.PostInstall(noop)
	g := archconf.Lookup(repoKey).(*repoGroup)
	if got, want := strings.Join(hookNames(g.Hooks()), ","), "repo/jq: PreInstall,repo/jq: PostInstall,repo/neovim: PreInstall,repo/neovim: PostInstall"; got != want {
		t.Fatalf("hooks = %q, want %q", got, want)
	}

	cleanQueue(t)
	aurPackages := AURs("paru", "spotify")
	if got, want := strings.Join(aurPackages.Names(), ","), "paru,spotify"; got != want {
		t.Fatalf("AURs names = %q, want %q", got, want)
	}
	if aurPackages[0] != AUR("paru") || aurPackages[1] != AUR("spotify") {
		t.Fatal("AURs returned handles that differ from AUR")
	}
	aurGroupRes := archconf.Lookup(aurKey).(*aurGroup)
	aurPackages.PreInstall(noop)
	if got, want := strings.Join(hookNames(aurGroupRes.Hooks()), ","), "aur/paru: PreInstall,aur/spotify: PreInstall"; got != want {
		t.Fatalf("AUR hooks = %q, want %q", got, want)
	}

	cleanQueue(t)
	if got := Apps(); len(got) != 0 {
		t.Fatalf("Apps() returned %d handles, want 0", len(got))
	}
	if archconf.Lookup(repoKey) != nil {
		t.Fatal("Apps() with no names registered a package resource")
	}
}

func TestHookIDsNamesAndOptions(t *testing.T) {
	cleanQueue(t)

	noop := func(context.Context) error { return nil }
	pkg := App("neovim")
	pkg.PreInstall(noop)
	pkg.PreInstall(noop, archconf.WithName("custom pre"))
	pkg.PostInstall(noop, archconf.WithRoot())
	// A third handle must not change the IDs of the first two.
	App("vim").PostInstall(noop)

	repo := archconf.Lookup(repoKey).(*repoGroup)
	hooks := repo.Hooks()
	wantIDs := []string{"pkg/repo/neovim/pre/0", "pkg/repo/neovim/pre/1", "", "pkg/repo/vim/post/0"}
	ids := hookIDs(hooks)
	for i, want := range wantIDs {
		if want == "" {
			if !strings.HasPrefix(ids[i], "root/") {
				t.Fatalf("root repo hook ID = %q, want root/ prefix", ids[i])
			}
			continue
		}
		if ids[i] != want {
			t.Fatalf("repo hook ID[%d] = %q, want %q", i, ids[i], want)
		}
	}
	if got, want := strings.Join(hookNames(hooks), ","), "repo/neovim: PreInstall,custom pre,repo/neovim: PostInstall,repo/vim: PostInstall"; got != want {
		t.Fatalf("repo hook names = %q, want %q", got, want)
	}
	if hooks[0].Root || hooks[1].Root || !hooks[2].Root || hooks[3].Root {
		t.Fatalf("Root flags = %v,%v,%v,%v; want false,false,true,false", hooks[0].Root, hooks[1].Root, hooks[2].Root, hooks[3].Root)
	}
	for _, h := range hooks {
		if h.Root {
			if !strings.HasPrefix(h.ID, "root/") {
				t.Fatalf("unexpected root repo hook ID %q", h.ID)
			}
			continue
		}
		if !strings.HasPrefix(h.ID, "pkg/repo/") {
			t.Fatalf("unexpected repo hook ID %q", h.ID)
		}
	}

	aur := AUR("paru")
	aur.PreInstall(noop)
	aur.PostInstall(noop, archconf.WithRoot(), archconf.WithName("paru root hook"))
	aurGroupRes := archconf.Lookup(aurKey).(*aurGroup)
	aurHooks := aurGroupRes.Hooks()
	if got := hookIDs(aurHooks)[0]; got != "pkg/aur/paru/pre/0" {
		t.Fatalf("AUR non-root hook ID = %q, want pkg/aur/paru/pre/0", got)
	}
	if got := hookIDs(aurHooks)[1]; !strings.HasPrefix(got, "root/") {
		t.Fatalf("AUR root hook ID = %q, want root/ prefix", got)
	}
	if got, want := strings.Join(hookNames(aurHooks), ","), "aur/paru: PreInstall,paru root hook"; got != want {
		t.Fatalf("AUR hook names = %q, want %q", got, want)
	}
	if aurHooks[0].Root || !aurHooks[1].Root {
		t.Fatalf("AUR Root flags = %v,%v; want false,true", aurHooks[0].Root, aurHooks[1].Root)
	}

	// Simulate re-executing main in a fresh queue (as the root-hook process
	// does): hook IDs must be identical.
	resetInstallQueue()
	pkg2 := App("neovim")
	pkg2.PreInstall(noop)
	pkg2.PreInstall(noop, archconf.WithName("custom pre"))
	pkg2.PostInstall(noop, archconf.WithRoot())
	App("vim").PostInstall(noop)
	repo2 := archconf.Lookup(repoKey).(*repoGroup)
	if got, want := strings.Join(hookIDs(repo2.Hooks()), ","), strings.Join(hookIDs(hooks), ","); got != want {
		t.Fatalf("hook IDs changed across re-registration: got %q, want %q", got, want)
	}
}

func TestValidationErrors(t *testing.T) {
	t.Run("invalid package names", func(t *testing.T) {
		for _, name := range []string{"", ".", "..", "-bad", "foo/bar", "foo bar", "foo;rm"} {
			if err := newRepoGroup(name).Validate(); err == nil || !strings.Contains(err.Error(), "invalid package name") {
				t.Errorf("repo Validate(%q) = %v, want invalid package name error", name, err)
			}
			if err := newAURGroup(name).Validate(); err == nil || !strings.Contains(err.Error(), "invalid package name") {
				t.Errorf("AUR Validate(%q) = %v, want invalid package name error", name, err)
			}
		}
		for _, name := range []string{"firefox", "visual-studio-code-bin", "foo@bar", "pkg_name", "pkg+git", "pipes.sh"} {
			if err := newRepoGroup(name).Validate(); err != nil {
				t.Errorf("repo Validate(%q) = %v, want nil", name, err)
			}
			if err := newAURGroup(name).Validate(); err != nil {
				t.Errorf("AUR Validate(%q) = %v, want nil", name, err)
			}
		}
	})

	t.Run("nil hook function", func(t *testing.T) {
		g := newRepoGroup("foo")
		g.byName["foo"].PreInstall(nil)
		err := g.Validate()
		if err == nil || !strings.Contains(err.Error(), "has no function") {
			t.Fatalf("Validate() = %v, want nil hook function error", err)
		}
		g2 := newAURGroup("bar")
		g2.byName["bar"].PostInstall(nil)
		err = g2.Validate()
		if err == nil || !strings.Contains(err.Error(), "has no function") {
			t.Fatalf("AUR Validate() = %v, want nil hook function error", err)
		}
	})

	t.Run("valid hooks", func(t *testing.T) {
		noop := func(context.Context) error { return nil }
		g := newRepoGroup("foo")
		g.byName["foo"].PreInstall(noop, nil, archconf.WithName("hook"))
		if err := g.Validate(); err != nil {
			t.Fatalf("Validate() = %v, want nil", err)
		}
	})
}

func TestRunRejectsNilHookWithoutPanic(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	App("foo").PreInstall(nil)

	var out, errOut bytes.Buffer
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut})
	if err == nil || !strings.Contains(err.Error(), "has no function") {
		t.Fatalf("Run() error = %v, want hook validation error", err)
	}
	if h.catalogOpens != 0 || len(h.calls) != 0 {
		t.Fatalf("invalid configuration opened catalog or ran hooks: catalog=%d calls=%v", h.catalogOpens, h.calls)
	}
}

func TestRunRejectsAppAndAURConflict(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	App("jq")
	AUR("jq")

	var out, errOut bytes.Buffer
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut})
	if err == nil {
		t.Fatal("Run() error = nil, want validation error")
	}
	for _, want := range []string{`"jq"`, "both from repositories", "AUR"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Run() error = %q, want to contain %q", err, want)
		}
	}
	if h.catalogOpens != 0 || len(h.calls) != 0 {
		t.Fatalf("conflicting configuration opened catalog or ran hooks: catalog=%d calls=%v", h.catalogOpens, h.calls)
	}
	if archconf.Lookup(repoKey) != nil || archconf.Lookup(aurKey) != nil {
		t.Fatal("Run did not drain the queue after a validation error")
	}
}

func TestRunDryRunPrintsPlanAndHooksWithoutApplying(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	h.repo = firefoxRepo()
	firefox := App("firefox")
	firefox.PreInstall(h.recordingHook("hook:pre:firefox", nil))
	firefox.PostInstall(h.recordingHook("hook:post:firefox", nil), archconf.WithRoot())

	var out, errOut bytes.Buffer
	err := archconf.Run(context.Background(), archconf.Options{DryRun: true, Stdout: &out, Stderr: &errOut})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	for _, want := range []string{
		"Update plan:",
		"Repository packages:",
		"install or update 1 package (2 dependencies)",
		"Targets (1):",
		"    extra/firefox 149.0-1",
		"Dependencies (2):",
		"    extra/cairo 1.18.0-1",
		"    core/glibc 2.42-1",
		"Hooks:",
		"    firefox: PreInstall",
		"    firefox: PostInstall (root)",
		"Dry run: no changes were applied.",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout does not contain %q:\n%s", want, out.String())
		}
	}
	if len(h.calls) != 0 || len(h.runCalls) != 0 {
		t.Fatalf("dry run performed work: %v", h.calls)
	}
	if !h.repo.closed {
		t.Fatal("catalog was not closed after dry-run planning")
	}
}

func TestRunRepositoryUpdateWithHooks(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	h.repo.targets["app"] = []repoPkg{{Name: "app", Version: "1.0-1", Repo: "extra", Depends: []string{"lib"}}}
	h.repo.sync["lib"] = repoPkg{Name: "lib", Version: "2.0-1", Repo: "extra"}
	h.repo.targets["tool"] = []repoPkg{{Name: "tool", Version: "3.0-1", Repo: "extra"}}

	app := App("app")
	app.PreInstall(h.recordingHook("hook:pre:app", nil))
	app.PostInstall(h.recordingHook("hook:post:app", nil))
	tool := App("tool")
	tool.PreInstall(h.recordingHook("hook:pre:tool", nil))
	tool.PostInstall(h.recordingHook("hook:post:tool", nil))

	var out, errOut bytes.Buffer
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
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
	for i, call := range h.runCalls {
		if call.stdout != &out || call.stderr != &errOut {
			t.Fatalf("pacman call %d did not receive the Run streams: %+v", i, call)
		}
	}
	for _, s := range []string{"Update plan:", "Repository packages:", "Update complete."} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("stdout does not contain %q:\n%s", s, out.String())
		}
	}
	if errOut.Len() != 0 {
		t.Fatalf("unexpected stderr: %q", errOut.String())
	}
}

func TestRunHookErrorAbortsUpdate(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	h.repo.targets["app"] = []repoPkg{{Name: "app", Version: "1.0-1", Repo: "extra"}}
	boom := errors.New("pre hook boom")
	app := App("app")
	app.PreInstall(h.recordingHook("hook:pre:app", boom))
	app.PostInstall(h.recordingHook("hook:post:app", nil))

	var out, errOut bytes.Buffer
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut})
	if !errors.Is(err, boom) {
		t.Fatalf("Run() error = %v, want wrapped hook error", err)
	}
	for _, want := range []string{"applying install/repo", "pre-install hook", `hook "repo/app: PreInstall"`} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Run() error = %q, want to contain %q", err, want)
		}
	}
	if got := strings.Join(h.calls, "|"); got != "hook:pre:app" {
		t.Fatalf("calls = %q, want only the failing pre hook", got)
	}
	if strings.Contains(out.String(), "Update complete.") {
		t.Fatalf("success message printed after hook failure:\n%s", out.String())
	}
}

func TestRunHookCondition(t *testing.T) {
	t.Run("false skips hook", func(t *testing.T) {
		cleanQueue(t)
		h := newTestHooks(t)
		h.repo.targets["app"] = []repoPkg{{Name: "app", Version: "1.0-1", Repo: "extra"}}
		app := App("app")
		app.PreInstall(h.recordingHook("hook:pre:app", nil), archconf.WithCondition(func(context.Context) (bool, error) {
			return false, nil
		}))
		app.PostInstall(h.recordingHook("hook:post:app", nil), archconf.WithCondition(func(context.Context) (bool, error) {
			return true, nil
		}))

		var out, errOut bytes.Buffer
		if err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut}); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := []string{
			"runRoot:pacman:-S --noconfirm --needed app",
			"hook:post:app",
		}
		if strings.Join(h.calls, "|") != strings.Join(want, "|") {
			t.Fatalf("calls = %v, want %v", h.calls, want)
		}
	})

	t.Run("condition error aborts", func(t *testing.T) {
		cleanQueue(t)
		h := newTestHooks(t)
		h.repo.targets["app"] = []repoPkg{{Name: "app", Version: "1.0-1", Repo: "extra"}}
		condErr := errors.New("condition failed")
		app := App("app")
		app.PreInstall(h.recordingHook("hook:pre:app", nil), archconf.WithCondition(func(context.Context) (bool, error) {
			return false, condErr
		}))

		var out, errOut bytes.Buffer
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut})
		if !errors.Is(err, condErr) {
			t.Fatalf("Run() error = %v, want wrapped condition error", err)
		}
		if !strings.Contains(err.Error(), "condition") {
			t.Fatalf("Run() error = %q, want condition context", err)
		}
		if len(h.calls) != 0 {
			t.Fatalf("commands ran after a condition error: %v", h.calls)
		}
	})
}

func TestRunRepositoryIdempotent(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
	h.repo.installed["jq"] = "1.0-1"
	App("jq").PostInstall(h.recordingHook("hook:post:jq", nil))

	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if !strings.Contains(out.String(), "Nothing to do: system already matches the configuration.") {
		t.Fatalf("stdout = %q", out.String())
	}
	if !strings.Contains(errOut.String(), "jq is up to date -- skipping") {
		t.Fatalf("stderr = %q", errOut.String())
	}
	if len(h.calls) != 0 {
		t.Fatalf("up-to-date update performed work: %v", h.calls)
	}
}

func TestRunAURFullPipeline(t *testing.T) {
	cleanQueue(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := newTestHooks(t)
	h.repo.sync["libfoo"] = repoPkg{Name: "libfoo", Version: "1.0-1", Repo: "extra"}
	h.client = newFakeAUR(aurPkg("app", "2.0-1", "app", []string{"libfoo"}, nil, nil))

	paru := AUR("app")
	paru.PreInstall(h.recordingHook("hook:pre:app", nil))
	paru.PostInstall(h.recordingHook("hook:post:app", nil))

	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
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
	for _, s := range []string{
		"Update plan:",
		"AUR packages:",
		"build and install 1 AUR package (1 repository dependency)",
		"    aur/app 2.0-1",
		"    app: PreInstall",
		"    app: PostInstall",
		"AUR packages will be built from source using their PKGBUILD.",
		"Update complete.",
	} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("stdout does not contain %q:\n%s", s, out.String())
		}
	}
	for _, s := range []string{":: Downloading repository packages...", ":: Building app from AUR..."} {
		if !strings.Contains(errOut.String(), s) {
			t.Errorf("stderr does not contain %q:\n%s", s, errOut.String())
		}
	}
	if h.catalogOpens != 2 {
		t.Fatalf("catalog opens = %d, want 2 (Plan and Apply)", h.catalogOpens)
	}
	if !h.repo.closed {
		t.Fatal("catalog was not closed after Run")
	}
}

func TestRunAURNoUpgrade(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	h.repo.installed["spotify"] = "1.0-1"
	h.client = newFakeAUR(aurPkg("spotify", "2.0-1", "spotify", nil, nil, nil))
	spotify := AUR("spotify")
	spotify.PostInstall(h.recordingHook("hook:post:spotify", nil))

	var out, errOut bytes.Buffer
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, NoUpgrade: true, Stdout: &out, Stderr: &errOut})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if !strings.Contains(out.String(), "Nothing to do: system already matches the configuration.") {
		t.Fatalf("stdout = %q", out.String())
	}
	for _, want := range []string{"spotify is already installed (1.0-1)", "no-upgrade"} {
		if !strings.Contains(errOut.String(), want) {
			t.Fatalf("stderr = %q, want to contain %q", errOut.String(), want)
		}
	}
	if len(h.calls) != 0 || h.prepareCalls != 0 || h.buildCalls != 0 {
		t.Fatalf("--no-upgrade performed work: calls=%v prepare=%d build=%d", h.calls, h.prepareCalls, h.buildCalls)
	}

	// Without --no-upgrade (dry run) the same configuration plans an update.
	cleanQueue(t)
	AUR("spotify").PostInstall(func(context.Context) error { return nil })
	var planOut, planErr bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{DryRun: true, Stdout: &planOut, Stderr: &planErr}); err != nil {
		t.Fatalf("dry-run Run() error: %v", err)
	}
	if !strings.Contains(planOut.String(), "build and install 1 AUR package") || !strings.Contains(planOut.String(), "aur/spotify 2.0-1") {
		t.Fatalf("dry-run plan output = %q", planOut.String())
	}
}

func TestRunAURInstallsAndSecondRunIsNoOp(t *testing.T) {
	cleanQueue(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := newTestHooks(t)
	// A repository package with the same name must be ignored for an AUR
	// target; the target always comes from the AUR.
	h.repo.targets["app"] = []repoPkg{{Name: "app", Version: "9.0-1", Repo: "extra"}}
	h.repo.sync["libfoo"] = repoPkg{Name: "libfoo", Version: "1.0-1", Repo: "extra"}
	h.client = newFakeAUR(aurPkg("app", "2.0-1", "app", []string{"libfoo"}, nil, nil))
	// Simulate pacman installing packages so the next run can observe them.
	h.onRunRoot = func(args []string) {
		if len(args) == 0 {
			return
		}
		switch args[0] {
		case "-S":
			h.repo.installed["libfoo"] = "1.0-1"
		case "-U":
			h.repo.installed["app"] = "2.0-1"
		}
	}

	first := AUR("app")
	first.PostInstall(h.recordingHook("hook:post:app", nil))
	var out1, err1 bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out1, Stderr: &err1}); err != nil {
		t.Fatalf("first Run() error: %v", err)
	}
	if h.repo.installed["app"] != "2.0-1" || h.repo.installed["libfoo"] != "1.0-1" {
		t.Fatalf("installed state = %v, want app 2.0-1 and libfoo 1.0-1", h.repo.installed)
	}
	before := len(h.calls)
	if before == 0 {
		t.Fatal("first run performed no work")
	}
	if !strings.Contains(out1.String(), "Update complete.") {
		t.Fatalf("first run stdout = %q", out1.String())
	}

	// The second run must be a no-op: the AUR target is already installed at
	// the AUR version.
	resetInstallQueue()
	second := AUR("app")
	second.PostInstall(h.recordingHook("hook:post:app", nil))
	var out2, err2 bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out2, Stderr: &err2}); err != nil {
		t.Fatalf("second Run() error: %v", err)
	}
	if len(h.calls) != before {
		t.Fatalf("second run performed work: %v", h.calls[before:])
	}
	if !strings.Contains(out2.String(), "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second run stdout = %q", out2.String())
	}
	if !strings.Contains(err2.String(), "app is up to date -- skipping") {
		t.Fatalf("second run stderr = %q", err2.String())
	}
}

func TestRunAURToolsCheckedInApplyNotPlan(t *testing.T) {
	t.Run("dry run succeeds without git", func(t *testing.T) {
		cleanQueue(t)
		h := newTestHooks(t)
		h.client = newFakeAUR(aurPkg("app", "1.0-1", "app", nil, nil, nil))
		h.missingTools = map[string]bool{"git": true, "makepkg": true}
		AUR("app")

		var out, errOut bytes.Buffer
		if err := archconf.Run(context.Background(), archconf.Options{DryRun: true, Stdout: &out, Stderr: &errOut}); err != nil {
			t.Fatalf("dry-run Run() error: %v", err)
		}
		if !strings.Contains(out.String(), "AUR packages:") || !strings.Contains(out.String(), "aur/app 1.0-1") {
			t.Fatalf("dry-run stdout = %q", out.String())
		}
	})

	t.Run("apply fails with missing git", func(t *testing.T) {
		cleanQueue(t)
		h := newTestHooks(t)
		h.client = newFakeAUR(aurPkg("app", "1.0-1", "app", nil, nil, nil))
		h.missingTools = map[string]bool{"git": true}
		AUR("app")

		var out, errOut bytes.Buffer
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut})
		if err == nil || !strings.Contains(err.Error(), "git not found in PATH (install git and base-devel)") {
			t.Fatalf("Run() error = %v, want missing git error", err)
		}
		if !strings.Contains(out.String(), "AUR packages:") {
			t.Fatalf("plan was not shown before the apply error:\n%s", out.String())
		}
		if strings.Contains(out.String(), "Update complete.") {
			t.Fatalf("success message printed after failure:\n%s", out.String())
		}
		if h.catalogOpens != 1 || h.prepareCalls != 0 || len(h.runCalls) != 0 {
			t.Fatalf("work happened after missing git: catalog=%d prepare=%d run=%v", h.catalogOpens, h.prepareCalls, h.runCalls)
		}
	})
}

func TestRunAURRefusesRootDuringPlan(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	h.euidValue = 0
	h.client = newFakeAUR(aurPkg("app", "1.0-1", "app", nil, nil, nil))
	AUR("app")

	var out, errOut bytes.Buffer
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut})
	if err == nil || !strings.Contains(err.Error(), "do not run as root") {
		t.Fatalf("Run() error = %v, want root refusal", err)
	}
	if h.catalogOpens != 0 || len(h.calls) != 0 {
		t.Fatalf("root run performed work: catalog=%d calls=%v", h.catalogOpens, h.calls)
	}
}

func TestRunAppliesRepositoryStageBeforeAURStage(t *testing.T) {
	cleanQueue(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := newTestHooks(t)
	h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
	h.repo.sync["jq"] = repoPkg{Name: "jq", Version: "1.0-1", Repo: "extra"}
	h.client = newFakeAUR(aurPkg("app", "2.0-1", "app", []string{"jq"}, nil, nil))

	App("jq").PostInstall(h.recordingHook("hook:post:jq", nil))
	AUR("app").PostInstall(h.recordingHook("hook:post:app", nil))

	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	// The repository stage runs first. Its planned package is still included
	// in the AUR plan because both plans are built before anything is applied;
	// --needed makes the second pacman -S a no-op.
	pkgFile := filepath.Join(h.buildOutDir, "app.pkg.tar.zst")
	want := []string{
		"runRoot:pacman:-S --noconfirm --needed jq",
		"hook:post:jq",
		"runRoot:pacman:-Sw --noconfirm --needed jq",
		"prepare:app",
		"runRoot:pacman:-S --noconfirm --needed --asdeps jq",
		"build:app",
		"runRoot:pacman:-U --noconfirm " + pkgFile,
		"hook:post:app",
	}
	if strings.Join(h.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v, want %v", h.calls, want)
	}
	if !strings.Contains(out.String(), "Repository packages:") || !strings.Contains(out.String(), "AUR packages:") {
		t.Fatalf("plan output missing sections:\n%s", out.String())
	}
}

func TestRunAURRepositoryOnlyPlan(t *testing.T) {
	// The AUR resource can theoretically produce a repository-only plan; it
	// must install packages directly without requiring git/makepkg.
	h := newTestHooks(t)
	h.missingTools = map[string]bool{"git": true, "makepkg": true}
	env, _, _ := testEnvironment()
	plan := &aurPlan{Targets: []*pkg{repoDepPkg("jq", "1.0-1", "extra")}}
	if err := newAURGroup().Apply(context.Background(), env, plan); err != nil {
		t.Fatalf("Apply() error: %v", err)
	}
	want := "runRoot:pacman:-S --noconfirm --needed jq"
	if got := strings.Join(h.calls, "|"); got != want {
		t.Fatalf("calls = %q, want %q", got, want)
	}
}

func countSyncRefreshes(calls []string) int {
	count := 0
	for _, call := range calls {
		if call == "runRoot:pacman:-Sy --noconfirm" {
			count++
		}
	}
	return count
}

func TestRunRefreshesSyncDBsBeforePlanning(t *testing.T) {
	t.Run("repository packages", func(t *testing.T) {
		cleanQueue(t)
		h := newTestHooks(t)
		h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
		App("jq")

		var out, errOut bytes.Buffer
		if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := []string{
			"runRoot:pacman:-Sy --noconfirm",
			"runRoot:pacman:-S --noconfirm --needed jq",
		}
		if got := strings.Join(h.calls, "|"); got != strings.Join(want, "|") {
			t.Fatalf("calls = %q, want %q", got, strings.Join(want, "|"))
		}
		if !strings.Contains(errOut.String(), ":: Refreshing package databases...") {
			t.Fatalf("stderr = %q, want refresh message", errOut.String())
		}
	})

	t.Run("AUR only", func(t *testing.T) {
		cleanQueue(t)
		t.Setenv("XDG_CACHE_HOME", t.TempDir())
		h := newTestHooks(t)
		h.client = newFakeAUR(aurPkg("app", "1.0-1", "app", nil, nil, nil))
		AUR("app")

		var out, errOut bytes.Buffer
		if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if countSyncRefreshes(h.calls) != 1 {
			t.Fatalf("refresh count = %d, want 1; calls = %v", countSyncRefreshes(h.calls), h.calls)
		}
		if h.calls[0] != "runRoot:pacman:-Sy --noconfirm" {
			t.Fatalf("first call = %q, want database refresh", h.calls[0])
		}
		if !strings.Contains(strings.Join(h.calls, "|"), "build:app") {
			t.Fatalf("AUR build did not run: %v", h.calls)
		}
	})

	t.Run("both resources refresh once", func(t *testing.T) {
		cleanQueue(t)
		t.Setenv("XDG_CACHE_HOME", t.TempDir())
		h := newTestHooks(t)
		h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
		h.client = newFakeAUR(aurPkg("app", "1.0-1", "app", nil, nil, nil))
		App("jq")
		AUR("app")

		var out, errOut bytes.Buffer
		if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if got := countSyncRefreshes(h.calls); got != 1 {
			t.Fatalf("refresh count = %d, want 1; calls = %v", got, h.calls)
		}
		if h.calls[0] != "runRoot:pacman:-Sy --noconfirm" {
			t.Fatalf("first call = %q, want database refresh", h.calls[0])
		}
	})
}

func TestRunDryRunSkipsSyncRefresh(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
	App("jq")

	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{DryRun: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if len(h.calls) != 0 {
		t.Fatalf("dry-run performed work: %v", h.calls)
	}
	if strings.Contains(errOut.String(), "Refreshing package databases") {
		t.Fatalf("dry-run printed refresh message: %q", errOut.String())
	}
	if !strings.Contains(out.String(), "Dry run: no changes were applied.") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestRunNoRefreshSkipsSyncRefresh(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
	App("jq")

	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if countSyncRefreshes(h.calls) != 0 {
		t.Fatalf("--no-refresh still refreshed databases: %v", h.calls)
	}
	want := "runRoot:pacman:-S --noconfirm --needed jq"
	if got := strings.Join(h.calls, "|"); got != want {
		t.Fatalf("calls = %q, want %q", got, want)
	}
}

func TestRunRefreshFailureAbortsBeforePlanning(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	refreshErr := errors.New("db refresh failed")
	h.runRootErrFn = func(_ string, args []string) error {
		if len(args) > 0 && args[0] == "-Sy" {
			return refreshErr
		}
		return nil
	}
	App("jq")

	var out, errOut bytes.Buffer
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut})
	if !errors.Is(err, refreshErr) {
		t.Fatalf("Run() error = %v, want refresh error", err)
	}
	for _, want := range []string{"preparing install/repo", "refreshing package databases"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Run() error = %q, want %q", err, want)
		}
	}
	if h.catalogOpens != 0 {
		t.Fatalf("catalog opened %d times after failed refresh", h.catalogOpens)
	}
	want := []string{"runRoot:pacman:-Sy --noconfirm"}
	if got := h.calls; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

func TestRunRefreshesEvenWhenPlanIsEmpty(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
	h.repo.installed["jq"] = "1.0-1"
	App("jq")

	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if got := strings.Join(h.calls, "|"); got != "runRoot:pacman:-Sy --noconfirm" {
		t.Fatalf("calls = %q, want only refresh", got)
	}
	if !strings.Contains(out.String(), "Nothing to do: system already matches the configuration.") {
		t.Fatalf("stdout = %q", out.String())
	}
}
