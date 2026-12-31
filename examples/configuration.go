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
	// section/table/object, Ensure adds or updates one entry, and
	// AtBeginning/AtEnd controls where a new entry goes. Existing content
	// outside declared entries is preserved.
	settings := config.JSON("~/.config/archconf-example/settings.json")
	settings.Ensure("theme", "dark", config.AtBeginning())
	settings.Section("editor").Ensure("tab_width", 4, config.AtEnd())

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
