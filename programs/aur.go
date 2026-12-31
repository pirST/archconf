package programs

import (
	"context"
	"errors"
	"fmt"

	"github.com/pirST/archconf"
)

var errRunAsRoot = errors.New("do not run as root; AUR packages are built as the calling user")

// aurGroup is the archconf resource that builds and installs packages from the
// Arch User Repository.
type aurGroup struct {
	packageSet
}

func (g *aurGroup) add(name string) *Package { return g.packageSet.add(name, kindAUR) }

func (g *aurGroup) Key() string            { return aurKey }
func (g *aurGroup) Stage() archconf.Stage  { return archconf.StageAURPackages }
func (g *aurGroup) Hooks() []archconf.Hook { return g.hooks() }

// Validate checks package names and hooks. Conflicts with repository packages
// are reported by repoGroup.Validate, which can inspect both resources.
func (g *aurGroup) Validate() error {
	return joinErrors(g.validateBasic())
}

// Plan resolves the requested AUR targets together with their repository and
// AUR dependencies. It is read-only: it queries libalpm and the AUR RPC and
// never installs, builds or synchronizes anything.
func (g *aurGroup) Plan(ctx context.Context, env *archconf.Env) (archconf.Plan, error) {
	e := environment(env)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if euid() == 0 {
		return nil, errRunAsRoot
	}

	targets := make([]string, 0, len(g.handles))
	for _, handle := range g.handles {
		if !validPackageName(handle.name) {
			return nil, fmt.Errorf("invalid package name %q", handle.name)
		}
		targets = append(targets, handle.name)
	}

	catalog, err := openCatalog(e.Stderr)
	if err != nil {
		return nil, err
	}
	defer func() { _ = catalog.Close() }()

	client, err := newAURClient()
	if err != nil {
		return nil, err
	}

	resolver := newResolver(ctx, catalog, client, e.Stderr)
	resolver.forceAUR = true
	resolver.noUpgrade = e.NoUpgrade
	plan, err := resolver.resolve(targets)
	if err != nil {
		return nil, err
	}

	plan.noUpgrade = e.NoUpgrade
	plan.planned = make(map[string]bool, len(g.handles))
	for _, handle := range g.handles {
		for _, target := range plan.Targets {
			if target.Source == sourceAUR && target.Name == handle.name {
				plan.planned[handle.name] = true
				break
			}
		}
	}
	plan.hookDetails = plannedHookDetails(g.handles, plan.planned)
	return plan, nil
}

// Apply builds and installs the planned AUR packages as the calling user,
// installs repository dependencies through pacman and runs the hooks of the
// planned handles.
func (g *aurGroup) Apply(ctx context.Context, env *archconf.Env, p archconf.Plan) error {
	planned, ok := p.(*aurPlan)
	if !ok {
		return fmt.Errorf("unexpected plan type %T", p)
	}
	e := environment(env)
	if e.DryRun || planned.Empty() {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if euid() == 0 {
		return errRunAsRoot
	}

	pre, post := collectHooks(g.handles, planned.planned)
	return planned.apply(ctx, e, pre, post)
}
