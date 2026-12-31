// Package programs provides the package installation resources of archconf.
//
// App declares a package from the configured pacman repositories, Apps declares
// several repository packages, and AUR/AURs do the same for the Arch User
// Repository. App and AUR return a *Package handle, while Apps and AURs return
// a Packages collection of handles. Both forms can be used to attach pre- and
// post-install callbacks and convergence callbacks:
//
//	func main() {
//		defer archconf.Apply()
//
//		programs.App("base-devel")
//		programs.Apps("git", "neovim")
//		neovim := programs.App("neovim")
//		neovim.PostInstall(func(context.Context) error {
//			return nil
//		})
//		neovim.Ensure(func(context.Context) error {
//			return nil
//		})
//		programs.AUR("paru")
//	}
//
// PreInstall and PostInstall are event hooks: they run only when the package is
// actually installed or updated by the plan. Ensure is a convergence hook: it
// runs after the package stage on every update for every declared handle, even
// when the package is already up to date or no package changes are needed.
//
// Repository packages are planned read-only through libalpm
// (StageRepoPackages) and installed with pacman. AUR packages are resolved
// through the AUR RPC, built as the calling user with git and makepkg and
// installed with pacman (StageAURPackages). Privileged steps run through
// sys.RunRoot, which prefixes them with sudo when needed. The package never
// performs a full system upgrade; sync databases are refreshed by Prepare
// unless --dry-run or --no-refresh is used.
package programs

import (
	"errors"
	"fmt"
	"strings"

	"github.com/pirST/archconf"
)

const (
	repoKey = "install/repo"
	aurKey  = "install/aur"
)

type pkgKind int

const (
	kindRepo pkgKind = iota
	kindAUR
)

func (k pkgKind) String() string {
	if k == kindAUR {
		return "aur"
	}
	return "repo"
}

// Package is a handle for a package requested from the repositories or the
// AUR. Handles are created by App, Apps, AUR, and AURs and belong to the
// current update (the queue is drained by archconf.Run).
type Package struct {
	name string
	kind pkgKind
	pre  []hookEntry
	post []hookEntry
}

// Packages is a collection of package handles returned by Apps and AURs. It is
// a slice, so its elements can be iterated over or indexed directly.
//
// PreInstall, PostInstall and Ensure apply a hook to every package in the
// collection. Event hooks run once for each package that is actually installed
// or updated; Ensure runs once for every declared package on each update, so
// with several packages it can run several times. Use Each to attach
// per-package hooks or archconf.OnStage for a single hook for the whole
// collection.
type Packages []*Package

// hookEntry pairs a hook with the default and short names assigned to it so
// the plan can show readable hook names while hook.Name keeps the fully
// qualified form used in error messages.
type hookEntry struct {
	hook        archconf.Hook
	defaultName string
	shortName   string
}

func (e hookEntry) display() string {
	name := e.hook.Name
	if name == e.defaultName {
		name = e.shortName
	}
	if e.hook.Root {
		name += " (root)"
	}
	return name
}

// App adds name to the packages installed or updated from the configured
// pacman repositories and returns its handle. Calling App again for the same
// name returns the same handle.
func App(name string) *Package {
	return repoGroupResource().add(name)
}

// Apps adds names to the packages installed or updated from the configured
// pacman repositories and returns their handles. Passing several names is
// equivalent to calling App once per name; duplicate names in one call are
// ignored and order is preserved. Passing no names is a no-op.
func Apps(names ...string) Packages {
	if len(names) == 0 {
		return nil
	}
	return addPackages(repoGroupResource().add, names)
}

// AUR adds name to the packages built and installed from the Arch User
// Repository and returns its handle. The target is always resolved in the AUR;
// its dependencies still prefer repository packages. Calling AUR again for the
// same name returns the same handle.
func AUR(name string) *Package {
	return aurGroupResource().add(name)
}

// AURs adds names to the packages built and installed from the Arch User
// Repository and returns their handles. Each target is always resolved in the
// AUR; its dependencies still prefer repository packages. Passing several
// names is equivalent to calling AUR once per name; duplicate names in one call
// are ignored and order is preserved. Passing no names is a no-op.
func AURs(names ...string) Packages {
	if len(names) == 0 {
		return nil
	}
	return addPackages(aurGroupResource().add, names)
}

// addPackages adds names in order and returns their handles, dropping
// duplicates that resolve to the same package handle.
func addPackages(add func(string) *Package, names []string) Packages {
	packages := make(Packages, 0, len(names))
	seen := make(map[*Package]struct{}, len(names))
	for _, name := range names {
		p := add(name)
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		packages = append(packages, p)
	}
	return packages
}

func repoGroupResource() *repoGroup {
	return archconf.Register(&repoGroup{}).(*repoGroup)
}

func aurGroupResource() *aurGroup {
	return archconf.Register(&aurGroup{}).(*aurGroup)
}

// Name returns the package name.
func (p *Package) Name() string { return p.name }

// Source returns "repo" for packages added with App and "aur" for packages
// added with AUR.
func (p *Package) Source() string { return p.kind.String() }

// PreInstall registers fn to run before the package is installed or updated.
// The hook runs only when this package is actually part of the plan: packages
// that are already up to date and packages that are only pulled in as
// dependencies do not trigger it. Hooks run in registration order.
func (p *Package) PreInstall(fn archconf.HookFunc, opts ...archconf.HookOption) *Package {
	p.pre = append(p.pre, p.newHook(fn, "pre", "PreInstall", len(p.pre), opts))
	return p
}

// PostInstall registers fn to run after the package has been installed or
// updated successfully. The hook runs only when this package is actually part
// of the plan. Hooks run in registration order.
func (p *Package) PostInstall(fn archconf.HookFunc, opts ...archconf.HookOption) *Package {
	p.post = append(p.post, p.newHook(fn, "post", "PostInstall", len(p.post), opts))
	return p
}

// Ensure registers fn to run after the package stage on every update, even when
// this package is already installed and up to date, is skipped by
// --no-upgrade, or no package changes are needed. It is intended for
// idempotent configuration that restores the desired state of the package on
// each update.
//
// Ensure hooks run at StageAfterPackages, after repository and AUR packages
// have been applied. If installing or updating a package fails, Ensure hooks
// are not run. A failed Ensure hook is retried on the next update. The hook is
// skipped during --dry-run.
//
// The callback is arbitrary Go code and is executed on every update; make it
// idempotent, or use archconf.WithCondition to skip it when the desired state
// is already present. Use PostInstall for code that must run only when the
// package is actually installed or updated. WithRoot, WithName and
// WithCondition are supported; standard root-hook rules apply.
func (p *Package) Ensure(fn archconf.HookFunc, opts ...archconf.HookOption) *Package {
	defaultName := fmt.Sprintf("%s/%s: Ensure", p.kind, p.name)
	options := make([]archconf.HookOption, 0, len(opts)+1)
	options = append(options, archconf.WithName(defaultName))
	options = append(options, opts...)
	archconf.OnStage(archconf.StageAfterPackages, fn, options...)
	return p
}

// newHook builds a hook with a stable ID that is identical when the
// configuration's main function is executed again in a root-hook process.
func (p *Package) newHook(fn archconf.HookFunc, stage, label string, index int, opts []archconf.HookOption) hookEntry {
	h := archconf.NewHook(fn, opts...)
	defaultName := fmt.Sprintf("%s/%s: %s", p.kind, p.name, label)
	if h.Name == "" {
		h.Name = defaultName
	}
	if h.Root {
		h.ID = archconf.RootHookID(fmt.Sprintf("pkg/%s/%s/%s", p.kind, p.name, stage), h.Name, h.Fn)
	} else {
		h.ID = fmt.Sprintf("pkg/%s/%s/%s/%d", p.kind, p.name, stage, index)
	}
	return hookEntry{
		hook:        h,
		defaultName: defaultName,
		shortName:   fmt.Sprintf("%s: %s", p.name, label),
	}
}

func (p *Package) hooks() []archconf.Hook {
	hooks := make([]archconf.Hook, 0, len(p.pre)+len(p.post))
	for _, entry := range p.pre {
		hooks = append(hooks, entry.hook)
	}
	for _, entry := range p.post {
		hooks = append(hooks, entry.hook)
	}
	return hooks
}

// PreInstall registers fn to run before every package in the collection is
// installed or updated. If several packages are planned, fn runs once for
// each of them.
func (ps Packages) PreInstall(fn archconf.HookFunc, opts ...archconf.HookOption) Packages {
	for _, p := range ps {
		p.PreInstall(fn, opts...)
	}
	return ps
}

// PostInstall registers fn to run after every package in the collection has
// been installed or updated successfully. If several packages are planned, fn
// runs once for each of them.
func (ps Packages) PostInstall(fn archconf.HookFunc, opts ...archconf.HookOption) Packages {
	for _, p := range ps {
		p.PostInstall(fn, opts...)
	}
	return ps
}

// Ensure registers fn as a convergence hook for every package in the
// collection. It runs once per package after the package stage on every
// update, even if the packages are already installed or no package changes are
// needed. Use Each to attach different hooks per package, or archconf.OnStage
// for one hook for the whole collection.
func (ps Packages) Ensure(fn archconf.HookFunc, opts ...archconf.HookOption) Packages {
	for _, p := range ps {
		p.Ensure(fn, opts...)
	}
	return ps
}

// Each calls fn for every package in the collection, preserving order. It
// returns ps so calls can be chained.
func (ps Packages) Each(fn func(*Package)) Packages {
	for _, p := range ps {
		fn(p)
	}
	return ps
}

// Names returns the package names in registration order.
func (ps Packages) Names() []string {
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = p.name
	}
	return names
}

// packageSet is the shared handle registry of the repository and AUR
// resources. It keeps handles in registration order and deduplicates repeated
// declarations by name.
type packageSet struct {
	handles []*Package
	byName  map[string]*Package
}

func (s *packageSet) add(name string, kind pkgKind) *Package {
	if existing, ok := s.byName[name]; ok {
		return existing
	}
	if s.byName == nil {
		s.byName = make(map[string]*Package)
	}
	p := &Package{name: name, kind: kind}
	s.byName[name] = p
	s.handles = append(s.handles, p)
	return p
}

func (s *packageSet) hooks() []archconf.Hook {
	var hooks []archconf.Hook
	for _, p := range s.handles {
		hooks = append(hooks, p.hooks()...)
	}
	return hooks
}

func (s *packageSet) validateBasic() []error {
	var errs []error
	for _, p := range s.handles {
		if !validPackageName(p.name) {
			errs = append(errs, fmt.Errorf("invalid package name %q", p.name))
		}
		for _, h := range p.hooks() {
			if err := h.Validate(); err != nil {
				errs = append(errs, fmt.Errorf("package %q: %w", p.name, err))
			}
		}
	}
	return errs
}

// plannedHookDetails returns display lines for the hooks of handles that are
// part of the plan, in execution order: pre-install hooks first, then
// post-install hooks; handles keep their registration order.
func plannedHookDetails(handles []*Package, planned map[string]bool) []string {
	var details []string
	for _, p := range handles {
		if !planned[p.name] {
			continue
		}
		for _, entry := range p.pre {
			details = append(details, entry.display())
		}
	}
	for _, p := range handles {
		if !planned[p.name] {
			continue
		}
		for _, entry := range p.post {
			details = append(details, entry.display())
		}
	}
	return details
}

// repoGroup is the archconf resource that installs repository packages.
type repoGroup struct {
	packageSet
}

func (g *repoGroup) add(name string) *Package { return g.packageSet.add(name, kindRepo) }

func (g *repoGroup) Key() string            { return repoKey }
func (g *repoGroup) Stage() archconf.Stage  { return archconf.StageRepoPackages }
func (g *repoGroup) Hooks() []archconf.Hook { return g.hooks() }

// Validate checks package names, hooks and conflicts with the AUR resource.
func (g *repoGroup) Validate() error {
	errs := g.validateBasic()
	if aur, ok := archconf.Lookup(aurKey).(*aurGroup); ok {
		for _, p := range g.handles {
			if _, conflict := aur.byName[p.name]; conflict {
				errs = append(errs, fmt.Errorf("package %q is requested both from repositories (App) and from the AUR (AUR)", p.name))
			}
		}
	}
	return joinErrors(errs)
}

func joinErrors(errs []error) error {
	switch len(errs) {
	case 0:
		return nil
	case 1:
		return errs[0]
	default:
		return errors.Join(errs...)
	}
}

// validPackageName reports whether name is a valid pacman/AUR package name.
// Names must be non-empty, must not be "." or "..", must not start with "-"
// and may only contain letters, digits and the characters "@._+-".
func validPackageName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, "-") {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '@', r == '.', r == '_', r == '+', r == '-':
		default:
			return false
		}
	}
	return true
}
