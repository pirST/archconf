package programs

import (
	"fmt"

	"github.com/pirST/archconf/internal/ui"
)

// plural returns singular when n == 1 and pluralForm otherwise.
func plural(n int, singular, pluralForm string) string {
	if n == 1 {
		return singular
	}
	return pluralForm
}

// countLabel formats a count with its noun, for example "1 package" or
// "2 packages".
func countLabel(n int, singular, pluralForm string) string {
	return fmt.Sprintf("%d %s", n, plural(n, singular, pluralForm))
}

// groupLines renders a titled list such as "Targets (2):" followed by indented
// entries. Empty groups are rendered as "Targets: none".
func groupLines(title string, items []string) []string {
	if len(items) == 0 {
		return []string{title + ": none"}
	}
	lines := make([]string, 0, len(items)+1)
	lines = append(lines, fmt.Sprintf("%s (%d):", title, len(items)))
	for _, item := range items {
		lines = append(lines, "  "+item)
	}
	return lines
}

// hookLines renders the planned hooks section. It returns nil when there are
// no hooks so the section is omitted entirely.
func hookLines(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	lines := make([]string, 0, len(items)+1)
	lines = append(lines, "Hooks:")
	for _, item := range items {
		lines = append(lines, "  "+item)
	}
	return lines
}

// sizeLines renders the download and install totals when they are known.
func sizeLines(download, installed int64, suffix string) []string {
	var lines []string
	if download > 0 {
		lines = append(lines, fmt.Sprintf("Total download size%s: %s", suffix, ui.FormatSize(download)))
	}
	if installed > 0 {
		lines = append(lines, fmt.Sprintf("Total installed size%s: %s", suffix, ui.FormatSize(installed)))
	}
	return lines
}

func repoEntry(p repoPkg) string {
	if p.Repo != "" {
		return fmt.Sprintf("%s/%s %s", p.Repo, p.Name, p.Version)
	}
	return fmt.Sprintf("%s %s", p.Name, p.Version)
}

func aurEntry(p *pkg) string {
	repo := p.Repo
	if repo == "" {
		repo = "aur"
	}
	return fmt.Sprintf("%s/%s %s", repo, p.Name, p.Version)
}
