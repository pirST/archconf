package install

import (
	"context"
	"fmt"

	"github.com/pirST/archconf"
)

// Prepare refreshes the pacman sync databases before planning repository
// packages. It is called by archconf before any resource is planned.
func (g *repoGroup) Prepare(ctx context.Context, env *archconf.Env) error {
	return prepareSyncDBs(ctx, env)
}

// Prepare refreshes the pacman sync databases for AUR-only configurations.
// When a repository resource is present, its earlier Prepare already refreshed
// them, so this method does nothing.
func (g *aurGroup) Prepare(ctx context.Context, env *archconf.Env) error {
	if _, ok := archconf.Lookup(repoKey).(*repoGroup); ok {
		return nil
	}
	return prepareSyncDBs(ctx, env)
}

// prepareSyncDBs refreshes the sync databases once per update. It honors
// --dry-run (the core skips preparation entirely) and --no-refresh, and uses
// sudo only for pacman.
func prepareSyncDBs(ctx context.Context, env *archconf.Env) error {
	e := environment(env)
	if e.DryRun || e.NoRefresh {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	fmt.Fprintln(e.Stderr, ":: Refreshing package databases...")
	if err := runRoot(ctx, "pacman", []string{"-Sy", "--noconfirm"}, e.Stdout, e.Stderr); err != nil {
		return fmt.Errorf("refreshing package databases: %w", err)
	}
	return nil
}
