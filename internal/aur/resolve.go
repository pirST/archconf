package aur

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	aurinfo "github.com/Jguer/aur"
	alpm "github.com/Jguer/dyalpm"

	"archconf/internal/pacman"
)

var errAURNotFound = errors.New("not found in AUR")

// repoCatalog is the part of the pacman backend used to resolve repository
// packages and to inspect built package files.
type repoCatalog interface {
	Close() error
	LocalSatisfier(dep string) bool
	InstalledVersion(name string) (string, bool)
	SyncSatisfier(dep string) (repoPkg, bool)
	RepoTarget(target string) (pkgs []repoPkg, found bool, err error)
	PackageFileName(file string) (string, error)
}

// repoPkg is a repository package reduced to the data needed for resolution.
type repoPkg struct {
	Name     string
	Version  string
	Repo     string
	Depends  []string
	Provides []string
	Size     int64
	ISize    int64
}

func repoPkgFromAlpm(pkg alpm.Package) repoPkg {
	result := repoPkg{
		Name:    pkg.Name(),
		Version: pkg.Version(),
		Size:    pkg.Size(),
		ISize:   pkg.ISize(),
	}
	if db := pkg.DB(); db != nil {
		result.Repo = db.Name()
	}
	for _, dep := range pkg.Depends() {
		result.Depends = append(result.Depends, dep.String())
	}
	for _, provide := range pkg.Provides() {
		result.Provides = append(result.Provides, provide.String())
	}
	return result
}

// pacmanRepo adapts the libalpm backend to repoCatalog.
type pacmanRepo struct {
	backend *pacman.Backend
}

func (r pacmanRepo) Close() error {
	return r.backend.Close()
}

func (r pacmanRepo) LocalSatisfier(dep string) bool {
	return r.backend.LocalSatisfier(dep)
}

func (r pacmanRepo) InstalledVersion(name string) (string, bool) {
	pkg, ok := r.backend.InstalledPackage(name)
	if !ok {
		return "", false
	}
	return pkg.Version(), true
}

func (r pacmanRepo) SyncSatisfier(dep string) (repoPkg, bool) {
	pkg := r.backend.SyncSatisfier(dep)
	if pkg == nil {
		return repoPkg{}, false
	}
	return repoPkgFromAlpm(pkg), true
}

func (r pacmanRepo) RepoTarget(target string) ([]repoPkg, bool, error) {
	pkgs, err := r.backend.RepoTarget(target)
	if errors.Is(err, pacman.ErrTargetNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	result := make([]repoPkg, 0, len(pkgs))
	for _, pkg := range pkgs {
		result = append(result, repoPkgFromAlpm(pkg))
	}
	return result, true, nil
}

func (r pacmanRepo) PackageFileName(file string) (string, error) {
	pkg, err := r.backend.LoadPackageFile(file)
	if err != nil {
		return "", err
	}
	return pkg.Name(), nil
}

type source int

const (
	sourceRepo source = iota
	sourceAUR
)

// pkg is one package selected by the resolver, from a repository or the AUR.
type pkg struct {
	Name    string
	Version string
	Repo    string
	Source  source
	RepoPkg repoPkg
	AURPkg  aurinfo.Pkg
	Base    string
}

// dependencies returns the dependency strings that must be satisfied to build
// and use this package. Repository packages only need runtime dependencies;
// AUR packages also need their make dependencies to be built.
func (p *pkg) dependencies() []string {
	if p.Source == sourceRepo {
		return p.RepoPkg.Depends
	}
	deps := make([]string, 0, len(p.AURPkg.Depends)+len(p.AURPkg.MakeDepends))
	deps = append(deps, p.AURPkg.Depends...)
	deps = append(deps, p.AURPkg.MakeDepends...)
	return deps
}

// buildUnit groups the selected AUR packages that share a package base. They
// are built together because they come from one PKGBUILD.
type buildUnit struct {
	Base  string
	Names []string
}

type plan struct {
	Targets      []*pkg
	Dependencies []*pkg
	BuildOrder   []buildUnit
}

func (p *plan) empty() bool {
	return len(p.Targets) == 0 && len(p.Dependencies) == 0
}

// aurClient is the part of the AUR RPC client used by the resolver.
type aurClient interface {
	Info(ctx context.Context, pkgs []string) ([]aurinfo.Pkg, error)
	Search(ctx context.Context, query string, by aurinfo.By) ([]aurinfo.Pkg, error)
}

type resolver struct {
	ctx        context.Context
	repo       repoCatalog
	aur        aurClient
	stderr     io.Writer
	infoCache  map[string]*aurinfo.Pkg
	selected   map[string]*pkg
	queue      []*pkg
	targets    []*pkg
	deps       []*pkg
	missing    []string
	missingSet map[string]bool
	// forceAUR makes explicit targets resolve in the AUR even when a
	// repository package with the same name exists. Dependencies still prefer
	// repository packages.
	forceAUR bool
}

func newResolver(ctx context.Context, repo repoCatalog, client aurClient, stderr io.Writer) *resolver {
	return &resolver{
		ctx:        ctx,
		repo:       repo,
		aur:        client,
		stderr:     stderr,
		infoCache:  make(map[string]*aurinfo.Pkg),
		selected:   make(map[string]*pkg),
		missingSet: make(map[string]bool),
	}
}

// resolve builds the installation plan for the given targets.
func (r *resolver) resolve(targets []string) (*plan, error) {
	for _, target := range targets {
		if err := r.addTarget(target); err != nil {
			return nil, err
		}
	}

	for len(r.queue) > 0 {
		current := r.queue[0]
		r.queue = r.queue[1:]

		for _, dep := range current.dependencies() {
			if r.satisfied(dep) {
				continue
			}
			if pkg, ok := r.repo.SyncSatisfier(dep); ok {
				r.addRepo(pkg, false)
				continue
			}
			info, err := r.resolveAURDep(dep)
			if errors.Is(err, errAURNotFound) {
				r.addMissing(fmt.Sprintf("%s (required by %s)", dep, current.Name))
				continue
			}
			if err != nil {
				return nil, err
			}
			r.addAUR(info, false)
		}
	}

	if len(r.missing) > 0 {
		return nil, fmt.Errorf("cannot resolve dependencies:\n  %s", strings.Join(r.missing, "\n  "))
	}

	order, err := r.buildOrder()
	if err != nil {
		return nil, err
	}

	sort.Slice(r.deps, func(i, j int) bool {
		return r.deps[i].Name < r.deps[j].Name
	})

	return &plan{
		Targets:      r.targets,
		Dependencies: r.deps,
		BuildOrder:   order,
	}, nil
}

func (r *resolver) addMissing(msg string) {
	if r.missingSet[msg] {
		return
	}
	r.missingSet[msg] = true
	r.missing = append(r.missing, msg)
}

func (r *resolver) satisfied(dep string) bool {
	if r.repo.LocalSatisfier(dep) {
		return true
	}
	for _, p := range r.selected {
		if p.Source == sourceAUR {
			if satisfiesAUR(dep, &p.AURPkg) {
				return true
			}
			continue
		}
		if satisfiesPackage(dep, p.RepoPkg.Name, p.RepoPkg.Version, p.RepoPkg.Provides) {
			return true
		}
	}
	return false
}

func (r *resolver) addRepo(rp repoPkg, target bool) *pkg {
	if existing, ok := r.selected[rp.Name]; ok {
		return existing
	}
	p := &pkg{
		Name:    rp.Name,
		Version: rp.Version,
		Repo:    rp.Repo,
		Source:  sourceRepo,
		RepoPkg: rp,
	}
	r.selected[p.Name] = p
	if target {
		r.targets = append(r.targets, p)
	} else {
		r.deps = append(r.deps, p)
	}
	r.queue = append(r.queue, p)
	return p
}

func (r *resolver) addAUR(info *aurinfo.Pkg, target bool) *pkg {
	if existing, ok := r.selected[info.Name]; ok {
		return existing
	}
	base := info.PackageBase
	if base == "" {
		base = info.Name
	}
	p := &pkg{
		Name:    info.Name,
		Version: info.Version,
		Repo:    "aur",
		Source:  sourceAUR,
		AURPkg:  *info,
		Base:    base,
	}
	r.selected[p.Name] = p
	if target {
		r.targets = append(r.targets, p)
	} else {
		r.deps = append(r.deps, p)
	}
	r.queue = append(r.queue, p)
	return p
}

func (r *resolver) addTarget(target string) error {
	if !r.forceAUR {
		pkgs, found, err := r.repo.RepoTarget(target)
		if err != nil {
			return err
		}
		if found {
			for _, rp := range pkgs {
				if version, ok := r.repo.InstalledVersion(rp.Name); ok && version == rp.Version {
					fmt.Fprintf(r.stderr, "warning: %s is up to date -- skipping\n", rp.Name)
					continue
				}
				r.addRepo(rp, true)
			}
			return nil
		}
	}

	info, err := r.resolveAURTarget(target)
	if err != nil {
		return err
	}
	if version, ok := r.repo.InstalledVersion(info.Name); ok && version == info.Version {
		fmt.Fprintf(r.stderr, "warning: %s is up to date -- skipping\n", info.Name)
		return nil
	}
	r.addAUR(info, true)
	return nil
}

func (r *resolver) resolveAURTarget(target string) (*aurinfo.Pkg, error) {
	name, _, _ := splitDep(target)
	info, ok, err := r.lookupOne(name)
	if err != nil {
		return nil, fmt.Errorf("querying AUR: %w", err)
	}
	if !ok {
		return nil, fmt.Errorf("target not found in repositories or AUR: %s", target)
	}
	if !satisfiesAUR(target, info) {
		return nil, fmt.Errorf("AUR package %s %s does not satisfy %s", info.Name, info.Version, target)
	}
	return info, nil
}

func (r *resolver) resolveAURDep(dep string) (*aurinfo.Pkg, error) {
	name, _, _ := splitDep(dep)

	if info, ok, err := r.lookupOne(name); err != nil {
		return nil, fmt.Errorf("querying AUR: %w", err)
	} else if ok && satisfiesAUR(dep, info) {
		return info, nil
	}

	results, err := r.aur.Search(r.ctx, name, aurinfo.Provides)
	if err != nil {
		return nil, fmt.Errorf("searching AUR for a provider of %s: %w", dep, err)
	}
	if len(results) == 0 {
		return nil, errAURNotFound
	}

	names := make([]string, 0, len(results))
	for _, result := range results {
		names = append(names, result.Name)
	}
	infos, err := r.infoMany(names)
	if err != nil {
		return nil, fmt.Errorf("querying AUR: %w", err)
	}

	candidates := make([]*aurinfo.Pkg, 0, len(infos))
	for _, info := range infos {
		if satisfiesAUR(dep, info) {
			candidates = append(candidates, info)
		}
	}
	if len(candidates) == 0 {
		return nil, errAURNotFound
	}

	sort.Slice(candidates, func(i, j int) bool {
		exactI := candidates[i].Name == name
		exactJ := candidates[j].Name == name
		if exactI != exactJ {
			return exactI
		}
		if candidates[i].Popularity != candidates[j].Popularity {
			return candidates[i].Popularity > candidates[j].Popularity
		}
		return candidates[i].Name < candidates[j].Name
	})

	chosen := candidates[0]
	fmt.Fprintf(r.stderr, "warning: %s is provided by %d AUR packages; selecting %s\n",
		name, len(candidates), chosen.Name)
	return chosen, nil
}

func (r *resolver) lookupOne(name string) (*aurinfo.Pkg, bool, error) {
	if info, ok := r.infoCache[name]; ok {
		return info, true, nil
	}
	infos, err := r.infoMany([]string{name})
	if err != nil {
		return nil, false, err
	}
	info, ok := infos[name]
	return info, ok, nil
}

func (r *resolver) infoMany(names []string) (map[string]*aurinfo.Pkg, error) {
	result := make(map[string]*aurinfo.Pkg, len(names))
	pending := make([]string, 0, len(names))
	requested := make(map[string]bool, len(names))
	for _, name := range names {
		if requested[name] {
			continue
		}
		requested[name] = true
		if info, ok := r.infoCache[name]; ok {
			result[name] = info
			continue
		}
		pending = append(pending, name)
	}

	const batchSize = 100
	for start := 0; start < len(pending); start += batchSize {
		end := min(start+batchSize, len(pending))
		infos, err := r.aur.Info(r.ctx, pending[start:end])
		if err != nil {
			return nil, err
		}
		for i := range infos {
			info := infos[i]
			cached := &info
			r.infoCache[info.Name] = cached
			if requested[info.Name] {
				result[info.Name] = cached
			}
		}
	}
	return result, nil
}

// buildOrder groups selected AUR packages by package base and orders the
// bases so that AUR dependencies are built and installed first.
func (r *resolver) buildOrder() ([]buildUnit, error) {
	aurPkgs := make([]*pkg, 0)
	for _, p := range r.selected {
		if p.Source == sourceAUR {
			aurPkgs = append(aurPkgs, p)
		}
	}
	if len(aurPkgs) == 0 {
		return nil, nil
	}

	sort.Slice(aurPkgs, func(i, j int) bool {
		return aurPkgs[i].Name < aurPkgs[j].Name
	})

	namesByBase := make(map[string][]string)
	for _, p := range aurPkgs {
		namesByBase[p.Base] = append(namesByBase[p.Base], p.Name)
	}

	dependents := make(map[string]map[string]bool, len(namesByBase))
	indegree := make(map[string]int, len(namesByBase))
	for base := range namesByBase {
		dependents[base] = make(map[string]bool)
		indegree[base] = 0
	}

	for _, p := range aurPkgs {
		for _, dep := range p.dependencies() {
			if r.repo.LocalSatisfier(dep) {
				continue
			}
			if r.selectedRepoProvides(dep) {
				continue
			}
			provider := r.plannedAURSatisfier(dep)
			if provider == nil || provider.Base == p.Base {
				continue
			}
			if dependents[provider.Base][p.Base] {
				continue
			}
			dependents[provider.Base][p.Base] = true
			indegree[p.Base]++
		}
	}

	ready := make([]string, 0)
	for base, degree := range indegree {
		if degree == 0 {
			ready = append(ready, base)
		}
	}
	sort.Strings(ready)

	order := make([]string, 0, len(namesByBase))
	for len(ready) > 0 {
		base := ready[0]
		ready = ready[1:]
		order = append(order, base)

		next := make([]string, 0, len(dependents[base]))
		for dependent := range dependents[base] {
			next = append(next, dependent)
		}
		sort.Strings(next)
		for _, dependent := range next {
			indegree[dependent]--
			if indegree[dependent] == 0 {
				ready = append(ready, dependent)
			}
		}
		sort.Strings(ready)
	}

	if len(order) != len(namesByBase) {
		cyclic := make([]string, 0)
		for base, degree := range indegree {
			if degree > 0 {
				cyclic = append(cyclic, base)
			}
		}
		sort.Strings(cyclic)
		return nil, fmt.Errorf("circular AUR dependency between package bases: %s", strings.Join(cyclic, ", "))
	}

	units := make([]buildUnit, 0, len(order))
	for _, base := range order {
		names := namesByBase[base]
		sort.Strings(names)
		units = append(units, buildUnit{Base: base, Names: names})
	}
	return units, nil
}

func (r *resolver) plannedAURSatisfier(dep string) *pkg {
	name, _, _ := splitDep(dep)
	if p, ok := r.selected[name]; ok && p.Source == sourceAUR && satisfiesAUR(dep, &p.AURPkg) {
		return p
	}

	var candidates []*pkg
	for _, p := range r.selected {
		if p.Source == sourceAUR && satisfiesAUR(dep, &p.AURPkg) {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].Name < candidates[j].Name
	})
	return candidates[0]
}

func (r *resolver) selectedRepoProvides(dep string) bool {
	for _, p := range r.selected {
		if p.Source == sourceRepo &&
			satisfiesPackage(dep, p.RepoPkg.Name, p.RepoPkg.Version, p.RepoPkg.Provides) {
			return true
		}
	}
	return false
}
