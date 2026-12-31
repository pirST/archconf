// Package main is an example archconf configuration.
//
// Run it from the archconf repository:
//
//	ac update --dry-run examples/configuration.go
//	ac update examples/configuration.go
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/pirST/archconf"
	"github.com/pirST/archconf/config"
	"github.com/pirST/archconf/env"
	"github.com/pirST/archconf/programs"
)

func main() {
	// Apply is the entry point of the configuration. It validates every
	// queued resource, prints the plan and applies it after confirmation.
	defer archconf.Apply()

	// Repository packages are installed and updated in StageRepoPackages.
	// Apps declares several packages at once; App returns a handle when
	// hooks are needed.
	programs.Apps("base-devel", "git")
	neovim := programs.App("neovim")

	// PreInstall and PostInstall run only when the package is actually
	// installed or updated. They are skipped for up-to-date packages and
	// during --dry-run.
	neovim.PreInstall(func(context.Context) error {
		fmt.Println("installing neovim...")
		return nil
	})
	neovim.PostInstall(func(context.Context) error {
		fmt.Println("neovim is installed")
		return nil
	})
	// Ensure, unlike PostInstall, runs on every ac update after the package
	// stages, even when neovim is already up to date. The callback should be
	// idempotent (or use archconf.WithCondition for an explicit check).
	neovim.Ensure(func(context.Context) error {
		fmt.Println("ensuring neovim configuration")
		return nil
	})

	// Environment variables are written as systemd environment.d drop-ins.
	// Without ForUser the variable is global; here it is set for the user
	// running ac (USER is normally set in an interactive session).
	env.Set("ARCHCONF_EXAMPLE", "1", env.ForUser(os.Getenv("USER")))

	// Configuration files are edited declaratively: Section selects a
	// section/table/object and Ensure adds or updates one entry. Existing
	// content outside declared entries is preserved, and entries that already
	// match are not rewritten.
	settings := config.JSON("~/.config/archconf-example/settings.json")
	settings.Ensure("theme", "dark", config.AtBeginning())
	settings.Section("editor").Ensure("tab_width", 4, config.AtEnd())

	// Arrays are addressed by zero-based index. Missing containers and
	// index == len(array) are created; indices beyond the end are an error.
	settings.Section("servers").Index(0).Ensure("host", "localhost")
	settings.Section("args").Index(0).EnsureValue("--verbose")

	// Remove deletes a key, Remove() without a key deletes a section/object,
	// and Unset is an alias. Removing something already absent is a no-op.
	settings.Section("editor").Remove("old_option")
	settings.Section("legacy").Remove()

	// Array elements are removed by value or truncated from the end; removing
	// by position would not be idempotent, so it is intentionally rejected.
	settings.Section("args").RemoveValue("--debug")
	settings.Section("args").Truncate(8)

	// JSONC accepts // and /* */ comments and trailing commas while preserving
	// them outside the changed entries.
	jsonc := config.JSONC("~/.config/archconf-example/settings.jsonc")
	jsonc.Ensure("theme", "dark")
	jsonc.Section("args").Index(0).EnsureValue("--verbose")

	// XML maps elements to paths: a key selects a child element, @attr and
	// #text address an attribute or text, and repeated elements are indexed.
	// Creating a new XML file requires the root element name.
	xmlCfg := config.XML("~/.config/archconf-example/settings.xml", config.WithRootElement("configuration"))
	xmlCfg.Section("server").Ensure("@enabled", true)
	xmlCfg.Section("server").Ensure("host", "localhost")

	// AUR targets are built from source as the current user. AURs declares
	// several packages and Each attaches a hook to each of them.
	programs.AURs("paru", "spotify").Each(func(p *programs.Package) {
		p.PostInstall(func(context.Context) error {
			fmt.Printf("%s is installed\n", p.Name())
			return nil
		})
	})

	// Callbacks that should run on every update are registered through
	// Always or OnStage. Use WithRoot to run a callback through sudo, or
	// WithCondition to decide at apply time whether it should run.
	archconf.Always(func(context.Context) error {
		fmt.Println("update finished")
		return nil
	}, archconf.WithName("report"))

	// Example of a root-only step that runs only when a directory does not
	// exist yet:
	//
	//archconf.Always(func(context.Context) error {
	//	return os.MkdirAll("/var/lib/example", 0o755)
	//}, archconf.WithRoot(), archconf.WithName("prepare /var/lib/example"),
	//	archconf.WithCondition(func(context.Context) (bool, error) {
	//		_, err := os.Stat("/var/lib/example")
	//		return os.IsNotExist(err), nil
	//	}))
}
