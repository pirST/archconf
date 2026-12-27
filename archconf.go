// Package archconf is a library for installing and managing Arch Linux packages
// from Go programs.
//
// Application references are created from package names:
//
//	import "archconf"
//
//	func main() {
//		jq := archconf.App("jq")
//		if err := jq.Install(); err != nil {
//			log.Fatal(err)
//		}
//		if err := archconf.AUR("paru").Install(); err != nil {
//			log.Fatal(err)
//		}
//	}
//
// Every call is idempotent: an already installed package at the current
// version is left alone. Application values are lightweight references that
// can be stored and reused.
package archconf

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	internalapp "archconf/internal/app"
	internalaur "archconf/internal/aur"
)

// Source identifies where a package comes from.
type Source string

const (
	// SourceRepository is an official Arch Linux repository (pacman).
	SourceRepository Source = "repo"
	// SourceAUR is the Arch User Repository.
	SourceAUR Source = "aur"
)

// Application is a reference to an Arch Linux application and the package that
// provides it. Use App or AUR to obtain one.
//
// Application values are references that can be stored and reused. Installing
// the same application again is a no-op when it is already up to date. Future
// per-application settings can be attached to this type without changing how
// applications are referenced.
type Application struct {
	name   string
	source Source
}

// App returns an application from the configured pacman repositories.
//
// In Go only exported identifiers are available to other packages, so the
// function is named App, not app.
func App(name string) *Application {
	return &Application{name: name, source: SourceRepository}
}

// AUR returns an application from the Arch User Repository.
func AUR(name string) *Application {
	return &Application{name: name, source: SourceAUR}
}

// Name returns the Arch package name.
func (a *Application) Name() string {
	if a == nil {
		return ""
	}
	return a.name
}

// Source returns where the application comes from.
func (a *Application) Source() Source {
	if a == nil {
		return ""
	}
	return a.source
}

// String returns a readable source/name pair such as "repo/jq" or "aur/paru".
func (a *Application) String() string {
	if a == nil {
		return "<nil>"
	}
	return string(a.source) + "/" + a.name
}

// Option customizes package installation.
type Option func(*installConfig)

type installConfig struct {
	stdout io.Writer
	stderr io.Writer
}

// WithOutput redirects command output (for example pacman and makepkg)
// to stdout and stderr. Nil writers keep their default (os.Stdout/os.Stderr);
// pass io.Discard to silence a stream.
func WithOutput(stdout, stderr io.Writer) Option {
	return func(c *installConfig) {
		if stdout != nil {
			c.stdout = stdout
		}
		if stderr != nil {
			c.stderr = stderr
		}
	}
}

// Install ensures that the application and its package dependencies are
// installed. It is idempotent: if the application is already installed at the
// available version, nothing is done.
//
// Install uses context.Background. Use InstallContext to pass a context.
func (a *Application) Install() error {
	return a.InstallContext(context.Background())
}

// InstallContext ensures that the application and its package dependencies are
// installed, without asking for confirmation. It is idempotent: if the
// application is already installed at the available version, nothing is done.
//
// Repository packages are planned through libalpm. Applying a transaction
// requires root; when the calling process is not root, the library runs pacman
// through sudo. AUR packages are built as the calling user and installed
// through sudo as well, so an AUR installation must not run as root.
//
// Installation calls in one process are serialized.
func (a *Application) InstallContext(ctx context.Context, opts ...Option) error {
	if a == nil {
		return errors.New("archconf: nil application")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if a.name == "" {
		return errors.New("archconf: empty package name")
	}
	if !validPackageName(a.name) {
		return fmt.Errorf("archconf: invalid package name %q", a.name)
	}
	if a.source != SourceRepository && a.source != SourceAUR {
		return fmt.Errorf("archconf: unknown package source %q", a.source)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	cfg := installConfig{stdout: os.Stdout, stderr: os.Stderr}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.stdout == nil {
		cfg.stdout = io.Discard
	}
	if cfg.stderr == nil {
		cfg.stderr = io.Discard
	}

	installMu.Lock()
	defer installMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}

	var err error
	switch a.source {
	case SourceRepository:
		err = ensureRepo(ctx, a.name, cfg.stdout, cfg.stderr)
	case SourceAUR:
		err = ensureAUR(ctx, a.name, cfg.stdout, cfg.stderr)
	}
	if err != nil {
		return fmt.Errorf("archconf: install %s: %w", a, err)
	}
	return nil
}

// Hooks are variables so tests can replace the system-facing operations.
var (
	ensureRepo = internalapp.Ensure
	ensureAUR  = internalaur.Ensure
)

// installMu serializes libalpm transactions and AUR builds in this process.
var installMu sync.Mutex

func validPackageName(name string) bool {
	if name == "" || name == "." || name == ".." || name[0] == '-' {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '@', r == '.', r == '_', r == '+', r == '-':
		default:
			return false
		}
	}
	return true
}
