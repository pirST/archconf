package aur

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	aurinfo "github.com/Jguer/aur"
)

type fakeRepo struct {
	installed map[string]string
	local     map[string]bool
	sync      map[string]repoPkg
	targets   map[string][]repoPkg
	closed    bool
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		installed: make(map[string]string),
		local:     make(map[string]bool),
		sync:      make(map[string]repoPkg),
		targets:   make(map[string][]repoPkg),
	}
}

func (f *fakeRepo) Close() error {
	f.closed = true
	return nil
}

func (f *fakeRepo) LocalSatisfier(dep string) bool {
	return f.local[dep]
}

func (f *fakeRepo) InstalledVersion(name string) (string, bool) {
	version, ok := f.installed[name]
	return version, ok
}

func (f *fakeRepo) SyncSatisfier(dep string) (repoPkg, bool) {
	pkg, ok := f.sync[dep]
	return pkg, ok
}

func (f *fakeRepo) RepoTarget(target string) ([]repoPkg, bool, error) {
	pkgs, ok := f.targets[target]
	return pkgs, ok, nil
}

func (f *fakeRepo) PackageFileName(file string) (string, error) {
	return "", errors.New("not implemented")
}

type fakeAUR struct {
	infos       map[string]aurinfo.Pkg
	providers   map[string][]aurinfo.Pkg
	infoCalls   int
	searchCalls int
}

func newFakeAUR(pkgs ...aurinfo.Pkg) *fakeAUR {
	result := &fakeAUR{
		infos:     make(map[string]aurinfo.Pkg),
		providers: make(map[string][]aurinfo.Pkg),
	}
	for _, pkg := range pkgs {
		result.infos[pkg.Name] = pkg
	}
	return result
}

func (f *fakeAUR) Info(_ context.Context, names []string) ([]aurinfo.Pkg, error) {
	f.infoCalls++
	result := make([]aurinfo.Pkg, 0, len(names))
	for _, name := range names {
		if pkg, ok := f.infos[name]; ok {
			result = append(result, pkg)
		}
	}
	return result, nil
}

func (f *fakeAUR) Search(_ context.Context, query string, by aurinfo.By) ([]aurinfo.Pkg, error) {
	f.searchCalls++
	if by != aurinfo.Provides {
		return nil, nil
	}
	return f.providers[query], nil
}

func aurPkg(name, version, base string, depends, makeDepends, provides []string) aurinfo.Pkg {
	return aurinfo.Pkg{
		Name:        name,
		Version:     version,
		PackageBase: base,
		Depends:     depends,
		MakeDepends: makeDepends,
		Provides:    provides,
	}
}

func resolveForTest(t *testing.T, repo repoCatalog, client aurClient, targets ...string) (*plan, string, error) {
	t.Helper()
	var stderr bytes.Buffer
	p, err := newResolver(context.Background(), repo, client, &stderr).resolve(targets)
	return p, stderr.String(), err
}

func pkgNames(items []*pkg) []string {
	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, item.Name)
	}
	return names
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
		if !p.empty() {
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
		if !p.empty() {
			t.Fatalf("plan = %+v, want empty", p)
		}
		if !strings.Contains(stderr, "spotify is up to date") {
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
