package app

import (
	"fmt"
	"io"
	"strings"

	alpm "github.com/Jguer/dyalpm"

	"archconf/internal/pacman"
)

// backend is the package-management abstraction used by the app module.
type backend interface {
	// Plan resolves the targets and their dependencies without touching the
	// system. It is used to show the user what would be installed.
	Plan(targets []string) (*plan, error)
	// Install applies a previously resolved plan. It must run as root.
	Install(p *plan) error
	// Prefetch downloads the packages from a resolved plan without installing
	// them. It must run as root.
	Prefetch(p *plan) error
	Close() error
}

// alpmBackend implements backend using libalpm through dyalpm, the library
// yay uses to work with the pacman databases and transactions.
type alpmBackend struct {
	*pacman.Backend
	stderr io.Writer
}

func newAlpmBackend(stderr io.Writer) (*alpmBackend, error) {
	b, err := pacman.Open(stderr)
	if err != nil {
		return nil, err
	}
	return &alpmBackend{Backend: b, stderr: stderr}, nil
}

// Plan resolves the targets and all of their missing dependencies against the
// local database and the configured repositories.
func (b *alpmBackend) Plan(targets []string) (*plan, error) {
	result := &plan{}
	installSet := make(map[string]alpm.Package)
	var installOrder []alpm.Package
	var queue []alpm.Package

	enqueue := func(pkg alpm.Package, target bool) {
		if pkg == nil {
			return
		}
		if _, ok := installSet[pkg.Name()]; ok {
			return
		}
		installSet[pkg.Name()] = pkg
		installOrder = append(installOrder, pkg)
		info := newPkgInfo(pkg)
		if target {
			result.targets = append(result.targets, info)
		} else {
			result.deps = append(result.deps, info)
		}
		queue = append(queue, pkg)
	}

	for _, target := range targets {
		pkgs, err := b.RepoTarget(target)
		if err != nil {
			return nil, err
		}
		for _, pkg := range pkgs {
			if local, ok := b.InstalledPackage(pkg.Name()); ok && local.Version() == pkg.Version() {
				fmt.Fprintf(b.stderr, "warning: %s is up to date -- skipping\n", pkg.Name())
				continue
			}
			enqueue(pkg, true)
		}
	}

	var missing []string
	for len(queue) > 0 {
		pkg := queue[0]
		queue = queue[1:]

		for _, dep := range pkg.Depends() {
			depString := dep.String()
			if b.LocalSatisfier(depString) || alpm.FindSatisfier(installOrder, depString) != nil {
				continue
			}
			provider := b.SyncSatisfier(depString)
			if provider == nil {
				missing = append(missing, fmt.Sprintf("%s (required by %s)", depString, pkg.Name()))
				continue
			}
			enqueue(provider, false)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("cannot resolve dependencies:\n  %s", strings.Join(missing, "\n  "))
	}

	if err := b.CheckConflicts(installOrder); err != nil {
		return nil, err
	}

	result.sortDeps()
	return result, nil
}

// Install commits the resolved packages in a libalpm transaction.
func (b *alpmBackend) Install(p *plan) error {
	return b.Backend.InstallPkgs(p.packages())
}

// Prefetch downloads the resolved packages into the package cache.
func (b *alpmBackend) Prefetch(p *plan) error {
	return b.Backend.DownloadPkgs(p.packages())
}
