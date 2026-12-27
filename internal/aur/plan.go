package aur

import (
	"fmt"
	"io"

	"archconf/internal/ui"
)

func (p *plan) hasAUR() bool {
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
func (p *plan) repoPackageNames() []string {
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

func (p *plan) print(w io.Writer) {
	printGroup(w, "Targets", p.Targets)
	printGroup(w, "Dependencies", p.Dependencies)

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
	if download > 0 || installed > 0 {
		fmt.Fprintln(w)
		if download > 0 {
			fmt.Fprintf(w, "Total download size (repositories): %s\n", ui.FormatSize(download))
		}
		if installed > 0 {
			fmt.Fprintf(w, "Total installed size (repositories): %s\n", ui.FormatSize(installed))
		}
	}
}

func printGroup(w io.Writer, title string, items []*pkg) {
	if len(items) == 0 {
		fmt.Fprintf(w, "%s: none\n", title)
		return
	}
	fmt.Fprintf(w, "%s (%d):\n", title, len(items))
	for _, item := range items {
		repo := item.Repo
		if repo == "" {
			repo = "aur"
		}
		fmt.Fprintf(w, "  %s/%s %s\n", repo, item.Name, item.Version)
	}
}
