package programs

import (
	"fmt"
	"strings"
)

// aurPlan is the result of resolving AUR targets and their dependencies. It is
// read-only and implements archconf.Plan.
type aurPlan struct {
	Targets      []*pkg
	Dependencies []*pkg
	BuildOrder   []buildUnit

	// planned maps the names of requested handles that are actually part of
	// the plan to true. Only their hooks are shown and executed.
	planned map[string]bool
	// hookDetails holds the display lines of the planned hooks.
	hookDetails []string
	noUpgrade   bool
}

func (p *aurPlan) Empty() bool {
	return p == nil || (len(p.Targets) == 0 && len(p.Dependencies) == 0)
}

func (p *aurPlan) Title() string {
	return "AUR packages"
}

func (p *aurPlan) Summary() string {
	var aurTargets, repoTargets, aurDeps, repoDeps int
	for _, item := range p.Targets {
		if item.Source == sourceAUR {
			aurTargets++
		} else {
			repoTargets++
		}
	}
	for _, item := range p.Dependencies {
		if item.Source == sourceAUR {
			aurDeps++
		} else {
			repoDeps++
		}
	}

	var targetPart string
	if repoTargets == 0 {
		if p.noUpgrade {
			targetPart = fmt.Sprintf("build and install missing AUR packages (--no-upgrade): %s", countLabel(aurTargets, "AUR package", "AUR packages"))
		} else {
			targetPart = fmt.Sprintf("build and install %s", countLabel(aurTargets, "AUR package", "AUR packages"))
		}
	} else {
		targets := aurTargets + repoTargets
		if p.noUpgrade {
			targetPart = fmt.Sprintf("install missing packages (--no-upgrade): %s", countLabel(targets, "package", "packages"))
		} else {
			targetPart = fmt.Sprintf("install or update %s", countLabel(targets, "package", "packages"))
		}
	}

	var depParts []string
	if aurDeps > 0 {
		depParts = append(depParts, countLabel(aurDeps, "AUR dependency", "AUR dependencies"))
	}
	if repoDeps > 0 {
		depParts = append(depParts, countLabel(repoDeps, "repository dependency", "repository dependencies"))
	}
	if len(depParts) == 0 {
		depParts = append(depParts, countLabel(0, "dependency", "dependencies"))
	}
	return fmt.Sprintf("%s (%s)", targetPart, strings.Join(depParts, ", "))
}

func (p *aurPlan) Details() []string {
	targetEntries := make([]string, 0, len(p.Targets))
	for _, item := range p.Targets {
		targetEntries = append(targetEntries, aurEntry(item))
	}
	depEntries := make([]string, 0, len(p.Dependencies))
	for _, item := range p.Dependencies {
		depEntries = append(depEntries, aurEntry(item))
	}

	lines := groupLines("Targets", targetEntries)
	lines = append(lines, groupLines("Dependencies", depEntries)...)
	lines = append(lines, hookLines(p.hookDetails)...)

	var download, installed int64
	for _, item := range p.Targets {
		if item.Source == sourceRepo {
			download += item.RepoPkg.Size
			installed += item.RepoPkg.ISize
		}
	}
	for _, item := range p.Dependencies {
		if item.Source == sourceRepo {
			download += item.RepoPkg.Size
			installed += item.RepoPkg.ISize
		}
	}
	lines = append(lines, sizeLines(download, installed, " (repositories)")...)

	if p.hasAUR() {
		lines = append(lines, "AUR packages will be built from source using their PKGBUILD.")
	}
	return lines
}

func (p *aurPlan) hasAUR() bool {
	for _, item := range p.Targets {
		if item.Source == sourceAUR {
			return true
		}
	}
	for _, item := range p.Dependencies {
		if item.Source == sourceAUR {
			return true
		}
	}
	return false
}

// repoPackageNames returns the repository packages from the plan in the order
// they should be installed (targets first, dependencies sorted).
func (p *aurPlan) repoPackageNames() []string {
	seen := make(map[string]bool)
	names := make([]string, 0)
	add := func(items []*pkg) {
		for _, item := range items {
			if item.Source != sourceRepo || seen[item.Name] {
				continue
			}
			seen[item.Name] = true
			names = append(names, item.Name)
		}
	}
	add(p.Targets)
	add(p.Dependencies)
	return names
}

// repoTargetNames returns the repository packages explicitly listed as
// targets. AUR targets resolved through programs.AUR always come from the AUR,
// so this list is normally empty; it keeps manually constructed plans correct.
func (p *aurPlan) repoTargetNames() []string {
	var names []string
	for _, item := range p.Targets {
		if item.Source == sourceRepo {
			names = append(names, item.Name)
		}
	}
	return names
}

// repoDependencyNames returns the repository packages installed as
// dependencies of AUR packages.
func (p *aurPlan) repoDependencyNames() []string {
	var names []string
	for _, item := range p.Dependencies {
		if item.Source == sourceRepo {
			names = append(names, item.Name)
		}
	}
	return names
}

// unitIsDependency reports whether every package built from unit is only a
// dependency (no requested handle). Such packages are installed with --asdeps.
// For a split package that contains both a requested target and dependency
// packages, the whole unit is installed as explicit to keep the transaction
// together.
func (p *aurPlan) unitIsDependency(unit buildUnit) bool {
	for _, name := range unit.Names {
		if p.planned[name] {
			return false
		}
	}
	return true
}
