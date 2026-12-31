// Package archconf is the declarative configuration engine behind
// "ac update".
//
// A configuration file is an ordinary Go program. Its main function declares
// the desired state of the system by queueing resources and stage-bound
// callbacks, then defers Apply:
//
//	package main
//
//	import (
//		"context"
//		"github.com/pirST/archconf"
//		"github.com/pirST/archconf/programs"
//	)
//
//	func main() {
//		defer archconf.Apply()
//
//		programs.App("base-devel")
//		programs.Apps("git", "neovim")
//		neovim := programs.App("neovim")
//		neovim.PostInstall(func(context.Context) error {
//			return nil
//		})
//		neovim.Ensure(func(context.Context) error {
//			return nil
//		})
//		programs.AUR("paru")
//	}
//
// Apply validates all queued resources, builds a read-only plan, asks for
// confirmation and applies the changes in stage order. It is intended to be
// called with defer from the configuration's main function.
//
// Resources are registered through the programs package or other provider
// packages. A provider package implements Resource and registers values with
// Register. Resources never run during configuration construction; they are
// validated, planned and applied only by Apply/Run.
package archconf

import (
	"context"
	"io"
)

// Stage determines when a resource is applied relative to the other resources.
// Resources with a smaller stage run first; resources in the same stage run in
// registration order. The built-in stages leave room for system-configuration
// packages (files, services and so on) to be added later.
type Stage int

const (
	// StageRepoPackages installs or updates packages from pacman repositories.
	StageRepoPackages Stage = 100
	// StageAURPackages builds and installs packages from the AUR.
	StageAURPackages Stage = 200
	// StageAfterPackages is the default place for post-installation callbacks.
	StageAfterPackages Stage = 300
	// StageFiles is reserved for packages that manage configuration files.
	StageFiles Stage = 400
	// StageServices is reserved for packages that manage systemd units or
	// other services.
	StageServices Stage = 500
	// StageFinal is the default stage for archconf.Always hooks.
	StageFinal Stage = 900
)

// Plan is the read-only result of planning a Resource. Empty plans are skipped.
// Title, Summary and Details are used to render the update plan.
type Plan interface {
	Empty() bool
	Title() string
	Summary() string
	Details() []string
}

// Resource is a declarative unit of work, such as installing a set of packages
// or managing a file.
//
// Validate must be pure and must not read or modify the system. Plan may read
// the system but must not modify it. Apply is called only after the complete
// plan has been shown and confirmed, and receives the Plan returned by Plan.
type Resource interface {
	Key() string
	Stage() Stage
	Validate() error
	Plan(ctx context.Context, env *Env) (Plan, error)
	Apply(ctx context.Context, env *Env, plan Plan) error
}

// Preparer is an optional interface for resources that need a step before
// planning which may modify the system, such as refreshing package databases.
//
// Prepare runs after validation and before any Plan, in resource stage order,
// and is skipped in dry-run mode. An error from Prepare aborts the update before
// a plan is built. Prepare may already have changed the system, so it should be
// safe and idempotent and must respect Env.NoRefresh when it is optional.
type Preparer interface {
	Prepare(ctx context.Context, env *Env) error
}

// HookSource is implemented by resources that own stage-bound callbacks.
// Apply uses the reported hooks when a root-requiring hook is executed in an
// isolated root process.
type HookSource interface {
	Hooks() []Hook
}

// Env carries the runtime environment passed to resources and hooks.
type Env struct {
	Stdin     io.Reader
	Stdout    io.Writer
	Stderr    io.Writer
	DryRun    bool
	NoUpgrade bool
	NoRefresh bool
	CacheURL  string
}

// Options controls Run.
type Options struct {
	// DryRun builds and prints the plan without confirming or applying it.
	DryRun bool
	// Yes skips the interactive confirmation prompt.
	Yes bool
	// NoUpgrade installs missing packages but does not upgrade packages that
	// are already installed.
	NoUpgrade bool
	// NoRefresh asks package resources not to refresh package databases before
	// planning. It has no effect in dry-run mode, which never runs preparation.
	NoRefresh bool
	// CacheURL is the base URL of an optional HTTP cache for downloaded
	// packages and package databases. Empty disables the cache.
	CacheURL string
	// Stdin, Stdout and Stderr default to the process standard streams.
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}
