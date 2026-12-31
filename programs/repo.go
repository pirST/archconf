package programs

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/pirST/archconf"
	"github.com/pirST/archconf/internal/pacman"
)

// repoPlan is the read-only result of planning repository packages. Apply uses
// planned to decide which handles' hooks to run.
type repoPlan struct {
	targets []repoPkg
	deps    []repoPkg

	// planned maps the names of requested handles whose target package is
	// actually part of the plan to true.
	planned map[string]bool
	// hookDetails holds the display lines of the planned hooks.
	hookDetails []string
	noUpgrade   bool
}

func (p *repoPlan) Empty() bool {
	return p == nil || (len(p.targets) == 0 && len(p.deps) == 0)
}

func (p *repoPlan) Title() string {
	return "Repository packages"
}

func (p *repoPlan) Summary() string {
	deps := countLabel(len(p.deps), "dependency", "dependencies")
	if p.noUpgrade {
		return fmt.Sprintf("install missing packages (--no-upgrade): %s (%s)",
			countLabel(len(p.targets), "package", "packages"), deps)
	}
	return fmt.Sprintf("install or update %s (%s)",
		countLabel(len(p.targets), "package", "packages"), deps)
}

func (p *repoPlan) Details() []string {
	targetEntries := make([]string, 0, len(p.targets))
	for _, item := range p.targets {
		targetEntries = append(targetEntries, repoEntry(item))
	}
	depEntries := make([]string, 0, len(p.deps))
	for _, item := range p.deps {
		depEntries = append(depEntries, repoEntry(item))
	}

	lines := groupLines("Targets", targetEntries)
	lines = append(lines, groupLines("Dependencies", depEntries)...)
	lines = append(lines, hookLines(p.hookDetails)...)

	var download, installed int64
	for _, item := range p.targets {
		download += item.Size
		installed += item.ISize
	}
	for _, item := range p.deps {
		download += item.Size
		installed += item.ISize
	}
	lines = append(lines, sizeLines(download, installed, "")...)
	return lines
}

// targetNames returns the explicitly requested packages, in plan order.
func (p *repoPlan) targetNames() []string {
	names := make([]string, 0, len(p.targets))
	for _, item := range p.targets {
		names = append(names, item.Name)
	}
	return names
}

// dependencyNames returns the additional packages, in sorted order.
func (p *repoPlan) dependencyNames() []string {
	names := make([]string, 0, len(p.deps))
	for _, item := range p.deps {
		names = append(names, item.Name)
	}
	return names
}

func (p *repoPlan) sortDeps() {
	sort.Slice(p.deps, func(i, j int) bool {
		return p.deps[i].Name < p.deps[j].Name
	})
}

// Plan resolves every requested repository package and its missing
// dependencies through libalpm. It is read-only: the databases are opened,
// queried and closed without modifying the system.
func (g *repoGroup) Plan(ctx context.Context, env *archconf.Env) (archconf.Plan, error) {
	e := environment(env)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, handle := range g.handles {
		if !validPackageName(handle.name) {
			return nil, fmt.Errorf("invalid package name %q", handle.name)
		}
	}

	catalog, err := openCatalog(e.Stderr)
	if err != nil {
		return nil, err
	}
	defer func() { _ = catalog.Close() }()

	result := &repoPlan{
		planned:   make(map[string]bool),
		noUpgrade: e.NoUpgrade,
	}
	selected := make(map[string]repoPkg)
	var installOrder []repoPkg
	var queue []repoPkg
	// targetMembers records the packages each handle resolves to. A handle is
	// planned when at least one of them is actually installed or updated; this
	// covers groups and providers that resolve to several packages.
	targetMembers := make(map[string][]string, len(g.handles))
	targetNames := make(map[string]bool)

	enqueue := func(pkg repoPkg, target bool) {
		if _, ok := selected[pkg.Name]; ok {
			return
		}
		selected[pkg.Name] = pkg
		installOrder = append(installOrder, pkg)
		if target {
			result.targets = append(result.targets, pkg)
			targetNames[pkg.Name] = true
		} else {
			result.deps = append(result.deps, pkg)
		}
		queue = append(queue, pkg)
	}

	for _, handle := range g.handles {
		pkgs, found, err := catalog.RepoTarget(handle.name)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, fmt.Errorf("%w: %s (if the package database is empty or stale, run `sudo pacman -Syu` first)", pacman.ErrTargetNotFound, handle.name)
		}
		for _, pkg := range pkgs {
			targetMembers[handle.name] = append(targetMembers[handle.name], pkg.Name)
			version, installed := catalog.InstalledVersion(pkg.Name)
			if installed {
				if e.NoUpgrade {
					fmt.Fprintf(e.Stderr, "warning: %s is already installed (%s) -- skipping (--no-upgrade)\n", pkg.Name, version)
					continue
				}
				if version == pkg.Version {
					fmt.Fprintf(e.Stderr, "warning: %s is up to date -- skipping\n", pkg.Name)
					continue
				}
				if compareVersions(version, pkg.Version) > 0 {
					fmt.Fprintf(e.Stderr, "warning: %s local version (%s) is newer than repository version (%s) -- skipping\n", pkg.Name, version, pkg.Version)
					continue
				}
			}
			enqueue(pkg, true)
		}
	}

	var missing []string
	for len(queue) > 0 {
		pkg := queue[0]
		queue = queue[1:]

		for _, dep := range pkg.Depends {
			if catalog.LocalSatisfier(dep) || findSatisfier(installOrder, dep) != nil {
				continue
			}
			provider, ok := catalog.SyncSatisfier(dep)
			if !ok {
				missing = append(missing, fmt.Sprintf("%s (required by %s)", dep, pkg.Name))
				continue
			}
			if e.NoUpgrade {
				if version, installed := catalog.InstalledVersion(provider.Name); installed {
					missing = append(missing, fmt.Sprintf(
						"dependency %s (installed %s) required by %s is not satisfied and --no-upgrade forbids upgrading %s",
						dep, version, pkg.Name, provider.Name))
					continue
				}
			}
			enqueue(provider, false)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("cannot resolve dependencies:\n  %s", strings.Join(missing, "\n  "))
	}

	if err := catalog.CheckConflicts(installOrder); err != nil {
		return nil, err
	}

	result.sortDeps()
	for _, handle := range g.handles {
		for _, name := range targetMembers[handle.name] {
			if targetNames[name] {
				result.planned[handle.name] = true
				break
			}
		}
	}
	result.hookDetails = plannedHookDetails(g.handles, result.planned)
	return result, nil
}

// Apply installs or updates the planned repository packages with pacman through
// sys.RunRoot and runs the hooks of the planned handles.
func (g *repoGroup) Apply(ctx context.Context, env *archconf.Env, plan archconf.Plan) error {
	planned, ok := plan.(*repoPlan)
	if !ok {
		return fmt.Errorf("unexpected plan type %T", plan)
	}
	e := environment(env)
	if e.DryRun || planned.Empty() {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	pre, post := collectHooks(g.handles, planned.planned)
	if err := runHooks(ctx, e, pre); err != nil {
		return fmt.Errorf("pre-install hook: %w", err)
	}
	if deps := planned.dependencyNames(); len(deps) > 0 {
		if err := pacmanInstallDeps(ctx, e, deps); err != nil {
			return fmt.Errorf("installing repository dependencies: %w", err)
		}
	}
	if targets := planned.targetNames(); len(targets) > 0 {
		if err := pacmanInstall(ctx, e, targets); err != nil {
			return fmt.Errorf("installing repository packages: %w", err)
		}
	}
	if err := runHooks(ctx, e, post); err != nil {
		return fmt.Errorf("post-install hook: %w", err)
	}
	return nil
}
