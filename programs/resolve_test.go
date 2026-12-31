package programs

import (
	"bytes"
	"context"
	"strings"
	"testing"

	aurinfo "github.com/Jguer/aur"
)

func resolveForTest(t *testing.T, repo repoCatalog, client aurClient, targets ...string) (*aurPlan, string, error) {
	t.Helper()
	var stderr bytes.Buffer
	p, err := newResolver(context.Background(), repo, client, &stderr).resolve(targets)
	return p, stderr.String(), err
}

// resolveWithOptions runs the resolver with forceAUR and noUpgrade set.
func resolveWithOptions(t *testing.T, repo repoCatalog, client aurClient, forceAUR, noUpgrade bool, targets ...string) (*aurPlan, string, error) {
	t.Helper()
	var stderr bytes.Buffer
	r := newResolver(context.Background(), repo, client, &stderr)
	r.forceAUR = forceAUR
	r.noUpgrade = noUpgrade
	p, err := r.resolve(targets)
	return p, stderr.String(), err
}

func TestResolveAURWithRepoAndAURDependencies(t *testing.T) {
	repo := newFakeRepo()
	repo.sync["librepo"] = repoPkg{Name: "librepo", Version: "1.0-1", Repo: "extra", Depends: []string{"deep"}}
	repo.sync["deep"] = repoPkg{Name: "deep", Version: "2.0-1", Repo: "core"}
	repo.sync["buildtool"] = repoPkg{Name: "buildtool", Version: "3.0-1", Repo: "extra"}
	repo.sync["repo-only"] = repoPkg{Name: "repo-only", Version: "4.0-1", Repo: "extra"}

	client := newFakeAUR(
		aurPkg("app", "1.0-1", "app", []string{"librepo"}, []string{"buildtool", "libaur"}, nil),
		aurPkg("libaur", "2.0-1", "libaur", []string{"repo-only"}, nil, nil),
	)

	p, stderr, err := resolveForTest(t, repo, client, "app")
	if err != nil {
		t.Fatalf("resolve() error: %v", err)
	}
	if stderr != "" {
		t.Fatalf("unexpected warnings: %q", stderr)
	}

	if got := pkgNames(p.Targets); strings.Join(got, ",") != "app" {
		t.Fatalf("targets = %v, want [app]", got)
	}
	if p.Targets[0].Source != sourceAUR || p.Targets[0].Repo != "aur" {
		t.Fatalf("target source = %v, repo = %q", p.Targets[0].Source, p.Targets[0].Repo)
	}

	wantDeps := []string{"buildtool", "deep", "libaur", "librepo", "repo-only"}
	if got := pkgNames(p.Dependencies); strings.Join(got, ",") != strings.Join(wantDeps, ",") {
		t.Fatalf("dependencies = %v, want %v", got, wantDeps)
	}
	for _, dep := range p.Dependencies {
		wantSource := sourceRepo
		if dep.Name == "libaur" {
			wantSource = sourceAUR
		}
		if dep.Source != wantSource {
			t.Errorf("%s source = %v, want %v", dep.Name, dep.Source, wantSource)
		}
	}

	if len(p.BuildOrder) != 2 {
		t.Fatalf("build order = %+v, want 2 units", p.BuildOrder)
	}
	if p.BuildOrder[0].Base != "libaur" || p.BuildOrder[1].Base != "app" {
		t.Fatalf("build order = %+v, want libaur before app", p.BuildOrder)
	}
	if strings.Join(p.BuildOrder[0].Names, ",") != "libaur" {
		t.Fatalf("libaur unit names = %v", p.BuildOrder[0].Names)
	}

	if got := strings.Join(p.repoPackageNames(), ","); got != "buildtool,deep,librepo,repo-only" {
		t.Fatalf("repo package names = %q", got)
	}
	if !p.hasAUR() {
		t.Fatal("hasAUR() = false, want true")
	}
}

func TestResolveSkipsUpToDateTargets(t *testing.T) {
	t.Run("repo target", func(t *testing.T) {
		repo := newFakeRepo()
		repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
		repo.installed["jq"] = "1.0-1"
		client := newFakeAUR()

		p, stderr, err := resolveForTest(t, repo, client, "jq")
		if err != nil {
			t.Fatalf("resolve() error: %v", err)
		}
		if !p.Empty() {
			t.Fatalf("plan = %+v, want empty", p)
		}
		if !strings.Contains(stderr, "jq is up to date") {
			t.Fatalf("stderr = %q", stderr)
		}
	})

	t.Run("AUR target", func(t *testing.T) {
		repo := newFakeRepo()
		repo.installed["spotify"] = "1.0-1"
		client := newFakeAUR(aurPkg("spotify", "1.0-1", "spotify", nil, nil, nil))

		p, stderr, err := resolveForTest(t, repo, client, "spotify")
		if err != nil {
			t.Fatalf("resolve() error: %v", err)
		}
		if !p.Empty() {
			t.Fatalf("plan = %+v, want empty", p)
		}
		if !strings.Contains(stderr, "spotify is up to date") {
			t.Fatalf("stderr = %q", stderr)
		}
	})
}

func TestResolveDoesNotDowngradeNewerTarget(t *testing.T) {
	t.Run("repo target", func(t *testing.T) {
		repo := newFakeRepo()
		repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
		repo.installed["jq"] = "2.0-1"
		client := newFakeAUR()

		p, stderr, err := resolveForTest(t, repo, client, "jq")
		if err != nil {
			t.Fatalf("resolve() error: %v", err)
		}
		if !p.Empty() {
			t.Fatalf("plan = %+v, want empty", p)
		}
		if !strings.Contains(stderr, "jq local version (2.0-1) is newer than repository version (1.0-1)") {
			t.Fatalf("stderr = %q", stderr)
		}
	})

	t.Run("AUR target", func(t *testing.T) {
		repo := newFakeRepo()
		repo.installed["spotify"] = "2.0-1"
		client := newFakeAUR(aurPkg("spotify", "1.0-1", "spotify", nil, nil, nil))

		p, stderr, err := resolveForTest(t, repo, client, "spotify")
		if err != nil {
			t.Fatalf("resolve() error: %v", err)
		}
		if !p.Empty() {
			t.Fatalf("plan = %+v, want empty", p)
		}
		if !strings.Contains(stderr, "spotify local version (2.0-1) is newer than AUR version (1.0-1)") {
			t.Fatalf("stderr = %q", stderr)
		}
	})
}

func TestResolveAURProvides(t *testing.T) {
	repo := newFakeRepo()
	client := newFakeAUR(
		aurPkg("app", "1.0-1", "app", []string{"virtual>=2"}, nil, nil),
		aurPkg("provider", "1.0-1", "provider", nil, nil, []string{"virtual=2.5"}),
	)
	// Search results, like the RPC, only contain names; full info is fetched
	// separately.
	client.providers["virtual"] = []aurinfo.Pkg{{Name: "provider"}}

	p, stderr, err := resolveForTest(t, repo, client, "app")
	if err != nil {
		t.Fatalf("resolve() error: %v", err)
	}
	if got := pkgNames(p.Dependencies); strings.Join(got, ",") != "provider" {
		t.Fatalf("dependencies = %v, want [provider]", got)
	}
	if !strings.Contains(stderr, "selecting provider") {
		t.Fatalf("stderr = %q", stderr)
	}

	// An unversioned provision must not satisfy a versioned dependency.
	repo2 := newFakeRepo()
	client2 := newFakeAUR(
		aurPkg("app", "1.0-1", "app", []string{"virtual>=2"}, nil, nil),
		aurPkg("provider", "1.0-1", "provider", nil, nil, []string{"virtual"}),
	)
	client2.providers["virtual"] = []aurinfo.Pkg{{Name: "provider"}}
	_, _, err = resolveForTest(t, repo2, client2, "app")
	if err == nil || !strings.Contains(err.Error(), "cannot resolve dependencies") {
		t.Fatalf("resolve() error = %v, want missing dependency", err)
	}
}

func TestResolveMissingDependency(t *testing.T) {
	repo := newFakeRepo()
	client := newFakeAUR(aurPkg("app", "1.0-1", "app", []string{"missing"}, nil, nil))

	_, _, err := resolveForTest(t, repo, client, "app")
	if err == nil {
		t.Fatal("resolve() error = nil, want missing dependency error")
	}
	for _, want := range []string{"cannot resolve dependencies", "missing (required by app)"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want to contain %q", err, want)
		}
	}
}

func TestResolveTargetNotFound(t *testing.T) {
	repo := newFakeRepo()
	client := newFakeAUR()

	_, _, err := resolveForTest(t, repo, client, "definitely-not-a-package")
	if err == nil || !strings.Contains(err.Error(), "target not found in repositories or AUR") {
		t.Fatalf("resolve() error = %v", err)
	}

	_, _, err = resolveWithOptions(t, repo, client, true, false, "definitely-not-a-package")
	if err == nil || !strings.Contains(err.Error(), "target not found in AUR") {
		t.Fatalf("forced AUR resolve() error = %v, want AUR target not found", err)
	}
}

func TestResolveCircularAURDependency(t *testing.T) {
	repo := newFakeRepo()
	client := newFakeAUR(
		aurPkg("a", "1.0-1", "a", []string{"b"}, nil, nil),
		aurPkg("b", "1.0-1", "b", []string{"a"}, nil, nil),
	)

	_, _, err := resolveForTest(t, repo, client, "a")
	if err == nil || !strings.Contains(err.Error(), "circular AUR dependency") {
		t.Fatalf("resolve() error = %v, want circular dependency error", err)
	}
}

func TestResolveSplitPackageBase(t *testing.T) {
	repo := newFakeRepo()
	client := newFakeAUR(
		aurPkg("app", "1.0-1", "app", []string{"split-a", "split-b"}, nil, nil),
		aurPkg("split-a", "2.0-1", "split", nil, nil, nil),
		aurPkg("split-b", "2.0-1", "split", nil, nil, nil),
	)

	p, _, err := resolveForTest(t, repo, client, "app")
	if err != nil {
		t.Fatalf("resolve() error: %v", err)
	}
	if got := pkgNames(p.Dependencies); strings.Join(got, ",") != "split-a,split-b" {
		t.Fatalf("dependencies = %v", got)
	}
	if len(p.BuildOrder) != 2 {
		t.Fatalf("build order = %+v, want 2 units", p.BuildOrder)
	}
	if p.BuildOrder[0].Base != "split" {
		t.Fatalf("first build base = %q, want split", p.BuildOrder[0].Base)
	}
	if got := strings.Join(p.BuildOrder[0].Names, ","); got != "split-a,split-b" {
		t.Fatalf("split unit names = %q", got)
	}
	if p.BuildOrder[1].Base != "app" {
		t.Fatalf("second build base = %q, want app", p.BuildOrder[1].Base)
	}
}

func TestResolveForcedAURIgnoresRepositoryTarget(t *testing.T) {
	repo := newFakeRepo()
	repo.targets["app"] = []repoPkg{{Name: "app", Version: "9.0-1", Repo: "extra"}}
	client := newFakeAUR(aurPkg("app", "2.0-1", "app", nil, nil, nil))

	p, stderr, err := resolveWithOptions(t, repo, client, true, false, "app")
	if err != nil {
		t.Fatalf("resolve() error: %v", err)
	}
	if stderr != "" {
		t.Fatalf("unexpected warnings: %q", stderr)
	}
	if got := len(p.Targets); got != 1 {
		t.Fatalf("targets = %d, want 1", got)
	}
	if p.Targets[0].Source != sourceAUR || p.Targets[0].Version != "2.0-1" {
		t.Fatalf("target = %+v, want AUR version 2.0-1", p.Targets[0])
	}
}

func TestResolveNoUpgradeTargetAlreadyInstalled(t *testing.T) {
	repo := newFakeRepo()
	repo.installed["spotify"] = "1.0-1"
	client := newFakeAUR(aurPkg("spotify", "2.0-1", "spotify", nil, nil, nil))

	// Without --no-upgrade an installed target is updated.
	p, stderr, err := resolveWithOptions(t, repo, client, true, false, "spotify")
	if err != nil {
		t.Fatalf("normal resolve() error: %v", err)
	}
	if got := len(p.Targets); got != 1 || p.Targets[0].Version != "2.0-1" {
		t.Fatalf("normal plan targets = %+v, want spotify 2.0-1", p.Targets)
	}
	if strings.Contains(stderr, "no-upgrade") {
		t.Fatalf("normal resolve warned about no-upgrade: %q", stderr)
	}

	// With --no-upgrade the installed target is skipped with a warning.
	p, stderr, err = resolveWithOptions(t, repo, client, true, true, "spotify")
	if err != nil {
		t.Fatalf("no-upgrade resolve() error: %v", err)
	}
	if !p.Empty() {
		t.Fatalf("no-upgrade plan = %+v, want empty", p)
	}
	for _, want := range []string{"spotify is already installed", "no-upgrade"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want to contain %q", stderr, want)
		}
	}
}

func TestResolveNoUpgradeTargetMissingIsInstalled(t *testing.T) {
	repo := newFakeRepo()
	client := newFakeAUR(aurPkg("spotify", "2.0-1", "spotify", nil, nil, nil))

	p, stderr, err := resolveWithOptions(t, repo, client, true, true, "spotify")
	if err != nil {
		t.Fatalf("resolve() error: %v", err)
	}
	if stderr != "" {
		t.Fatalf("unexpected warnings: %q", stderr)
	}
	if got := pkgNames(p.Targets); strings.Join(got, ",") != "spotify" {
		t.Fatalf("targets = %v, want [spotify]", got)
	}
}

func TestResolveNoUpgradeDoesNotUpdateInstalledRepoDependency(t *testing.T) {
	repo := newFakeRepo()
	repo.installed["librepo"] = "1.0-1"
	repo.sync["librepo>=2"] = repoPkg{Name: "librepo", Version: "2.0-1", Repo: "extra"}
	repo.sync["libextra"] = repoPkg{Name: "libextra", Version: "1.0-1", Repo: "extra"}
	client := newFakeAUR(
		aurPkg("app", "1.0-1", "app", []string{"librepo>=2", "libextra"}, nil, nil),
	)

	// Normal mode plans the upgrade of the installed repository dependency.
	p, _, err := resolveWithOptions(t, repo, client, true, false, "app")
	if err != nil {
		t.Fatalf("normal resolve() error: %v", err)
	}
	if got := pkgNames(p.Dependencies); strings.Join(got, ",") != "libextra,librepo" {
		t.Fatalf("normal dependencies = %v, want [libextra librepo]", got)
	}

	// Under --no-upgrade librepo cannot be upgraded, so the plan must fail
	// instead of silently dropping the unsatisfied dependency.
	_, _, err = resolveWithOptions(t, repo, client, true, true, "app")
	want := "dependency librepo>=2 (installed 1.0-1) required by app is not satisfied and --no-upgrade forbids upgrading librepo"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("no-upgrade resolve() error = %v, want %q", err, want)
	}
}

func TestResolveNoUpgradeDoesNotUpdateInstalledAURDependency(t *testing.T) {
	repo := newFakeRepo()
	repo.installed["libaur"] = "1.0-1"
	client := newFakeAUR(
		aurPkg("app", "1.0-1", "app", []string{"libaur>=2"}, nil, nil),
		aurPkg("libaur", "2.0-1", "libaur", nil, nil, nil),
	)

	// Normal mode resolves and builds the newer AUR dependency first.
	p, _, err := resolveWithOptions(t, repo, client, true, false, "app")
	if err != nil {
		t.Fatalf("normal resolve() error: %v", err)
	}
	if got := pkgNames(p.Dependencies); strings.Join(got, ",") != "libaur" {
		t.Fatalf("normal dependencies = %v, want [libaur]", got)
	}
	if len(p.BuildOrder) != 2 || p.BuildOrder[0].Base != "libaur" {
		t.Fatalf("normal build order = %+v, want libaur before app", p.BuildOrder)
	}

	// Under --no-upgrade libaur cannot be rebuilt, so the plan must fail.
	_, _, err = resolveWithOptions(t, repo, client, true, true, "app")
	want := "dependency libaur>=2 (installed 1.0-1) required by app is not satisfied and --no-upgrade forbids upgrading libaur"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("no-upgrade resolve() error = %v, want %q", err, want)
	}
}

func TestResolveNoUpgradeKeepsSatisfiedDependencies(t *testing.T) {
	repo := newFakeRepo()
	repo.installed["librepo"] = "2.0-1"
	repo.local["librepo>=2"] = true
	repo.installed["libaur"] = "2.0-1"
	repo.local["libaur>=2"] = true
	client := newFakeAUR(
		aurPkg("app", "1.0-1", "app", []string{"librepo>=2", "libaur>=2"}, nil, nil),
	)

	p, stderr, err := resolveWithOptions(t, repo, client, true, true, "app")
	if err != nil {
		t.Fatalf("no-upgrade resolve() error: %v", err)
	}
	if len(p.Dependencies) != 0 || len(p.BuildOrder) != 1 || p.BuildOrder[0].Base != "app" {
		t.Fatalf("plan = %+v, want only app", p)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q, want none", stderr)
	}
}

func TestResolveNoUpgradeRepoTarget(t *testing.T) {
	repo := newFakeRepo()
	repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "2.0-1", Repo: "extra"}}
	repo.installed["jq"] = "1.0-1"
	client := newFakeAUR()

	p, stderr, err := resolveWithOptions(t, repo, client, false, true, "jq")
	if err != nil {
		t.Fatalf("resolve() error: %v", err)
	}
	if !p.Empty() {
		t.Fatalf("plan = %+v, want empty", p)
	}
	for _, want := range []string{"jq is already installed", "no-upgrade"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want to contain %q", stderr, want)
		}
	}

	// A missing repository target is still installed under --no-upgrade.
	repo.targets["neovim"] = []repoPkg{{Name: "neovim", Version: "0.11-1", Repo: "extra"}}
	p, stderr, err = resolveWithOptions(t, repo, client, false, true, "neovim")
	if err != nil {
		t.Fatalf("resolve() error: %v", err)
	}
	if got := pkgNames(p.Targets); strings.Join(got, ",") != "neovim" {
		t.Fatalf("targets = %v, want [neovim]", got)
	}
	if stderr != "" {
		t.Fatalf("unexpected warnings: %q", stderr)
	}
}
