package aur

import (
	"context"
	"fmt"
	"io"
)

// Ensure installs target from the AUR together with its repository and AUR
// dependencies, without asking for confirmation. It is the library entry point
// used by archconf.Application.Install.
//
// The target is always taken from the AUR; dependencies still prefer packages
// from the configured repositories. AUR packages are built as the calling user
// and installed through pacman and sudo, so the process must not run as root.
// Repeating the call when the package is already installed at the AUR version
// is a no-op.
func Ensure(ctx context.Context, target string, stdout, stderr io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if euid() == 0 {
		return fmt.Errorf("do not run as root; AUR packages are built as the calling user")
	}

	repo, err := openCatalog(stderr)
	if err != nil {
		return err
	}
	defer func() { _ = repo.Close() }()

	client, err := newAURClient()
	if err != nil {
		return err
	}

	r := newResolver(ctx, repo, client, stderr)
	r.forceAUR = true
	p, err := r.resolve([]string{target})
	if err != nil {
		return err
	}
	if p.empty() {
		return nil
	}

	for _, tool := range []string{"git", "makepkg"} {
		if _, err := lookPath(tool); err != nil {
			return fmt.Errorf("%s not found in PATH (install git and base-devel)", tool)
		}
	}

	if err := p.applyWith(ctx, pacmanApplyHost{}, repo, nil, stdout, stderr); err != nil {
		return err
	}
	return nil
}
