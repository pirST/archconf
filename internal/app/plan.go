package app

import (
	"fmt"
	"io"
	"sort"

	alpm "github.com/Jguer/dyalpm"

	"archconf/internal/ui"
)

// pkgInfo is the display-friendly view of a package that will be installed.
type pkgInfo struct {
	Name    string
	Version string
	Repo    string
	Size    int64
	ISize   int64
	pkg     alpm.Package
}

func newPkgInfo(pkg alpm.Package) pkgInfo {
	info := pkgInfo{
		Name:    pkg.Name(),
		Version: pkg.Version(),
		Size:    pkg.Size(),
		ISize:   pkg.ISize(),
		pkg:     pkg,
	}
	if db := pkg.DB(); db != nil {
		info.Repo = db.Name()
	}
	return info
}

// plan is the result of dependency resolution: explicitly requested targets
// and the additional dependencies that will be installed.
type plan struct {
	targets []pkgInfo
	deps    []pkgInfo
}

func (p *plan) empty() bool {
	return len(p.targets) == 0 && len(p.deps) == 0
}

func (p *plan) packages() []alpm.Package {
	pkgs := make([]alpm.Package, 0, len(p.targets)+len(p.deps))
	for _, info := range p.targets {
		if info.pkg != nil {
			pkgs = append(pkgs, info.pkg)
		}
	}
	for _, info := range p.deps {
		if info.pkg != nil {
			pkgs = append(pkgs, info.pkg)
		}
	}
	return pkgs
}

func (p *plan) sortDeps() {
	sort.Slice(p.deps, func(i, j int) bool {
		return p.deps[i].Name < p.deps[j].Name
	})
}

// printPlan renders the targets, the resolved dependencies and their sizes.
func printPlan(w io.Writer, p *plan) {
	printGroup(w, "Targets", p.targets)
	printGroup(w, "Dependencies", p.deps)

	var download, installed int64
	for _, info := range p.targets {
		download += info.Size
		installed += info.ISize
	}
	for _, info := range p.deps {
		download += info.Size
		installed += info.ISize
	}
	if download > 0 || installed > 0 {
		fmt.Fprintln(w)
		if download > 0 {
			fmt.Fprintf(w, "Total download size: %s\n", ui.FormatSize(download))
		}
		if installed > 0 {
			fmt.Fprintf(w, "Total installed size: %s\n", ui.FormatSize(installed))
		}
	}
}

func printGroup(w io.Writer, title string, items []pkgInfo) {
	if len(items) == 0 {
		fmt.Fprintf(w, "%s: none\n", title)
		return
	}
	fmt.Fprintf(w, "%s (%d):\n", title, len(items))
	for _, item := range items {
		if item.Repo != "" {
			fmt.Fprintf(w, "  %s/%s %s\n", item.Repo, item.Name, item.Version)
		} else {
			fmt.Fprintf(w, "  %s %s\n", item.Name, item.Version)
		}
	}
}
