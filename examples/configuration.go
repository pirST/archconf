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

	"github.com/pirST/archconf"
	"github.com/pirST/archconf/install"
)

func main() {
	// Apply is the entry point of the configuration. It validates every
	// queued resource, prints the plan and applies it after confirmation.
	defer archconf.Apply()

	// Repository packages are installed and updated in StageRepoPackages.
	install.App("base-devel")
	install.App("git")
	neovim := install.App("neovim")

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

	// AUR targets are built from source as the current user.
	paru := install.AUR("paru")
	paru.PostInstall(func(context.Context) error {
		fmt.Println("paru is installed")
		return nil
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
	// archconf.Always(func(context.Context) error {
	// 	return os.MkdirAll("/var/lib/example", 0o755)
	// }, archconf.WithRoot(), archconf.WithName("prepare /var/lib/example"),
	// 	archconf.WithCondition(func(context.Context) (bool, error) {
	// 		_, err := os.Stat("/var/lib/example")
	// 		return os.IsNotExist(err), nil
	// 	}))
}
