package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pirST/archconf"
)

// apply executes the AUR phase of the update. Repository packages are
// downloaded first, then AUR sources are fetched and verified, repository
// dependencies are installed, pre-install hooks run, AUR packages are built and
// installed in dependency order, and finally post-install hooks run.
//
// Sources are fetched before repository dependencies are installed so that a
// failed download leaves no installed packages behind. Consequently, a VCS
// source that needs a client from makedepends other than git (hg, svn, bzr or
// fossil) requires that client to be installed before the update, for example
// explicitly via install.App("mercurial").
func (p *aurPlan) apply(ctx context.Context, env *archconf.Env, pre, post []archconf.Hook) error {
	e := environment(env)
	if err := ctx.Err(); err != nil {
		return err
	}
	repoNames := p.repoPackageNames()
	repoTargets := p.repoTargetNames()
	repoDeps := p.repoDependencyNames()

	// Without AUR packages there is nothing to build; install repository
	// packages directly.
	if len(p.BuildOrder) == 0 {
		if len(repoNames) == 0 {
			return nil
		}
		if err := runHooks(ctx, e, pre); err != nil {
			return fmt.Errorf("pre-install hook: %w", err)
		}
		fmt.Fprintln(e.Stderr, ":: Installing repository packages...")
		if err := installRepoPackages(ctx, e, repoTargets, repoDeps); err != nil {
			return err
		}
		if err := runHooks(ctx, e, post); err != nil {
			return fmt.Errorf("post-install hook: %w", err)
		}
		return nil
	}

	// git and makepkg are only needed when something is built. They are
	// checked here rather than in Plan so that the repository stage has a
	// chance to install base-devel/git first.
	for _, tool := range []string{"git", "makepkg"} {
		if _, err := lookPath(tool); err != nil {
			return fmt.Errorf("%s not found in PATH (install git and base-devel)", tool)
		}
	}

	// The package database is needed later to read the names of the built
	// package files. Open it before touching the system.
	catalog, err := openCatalog(e.Stderr)
	if err != nil {
		return err
	}
	defer func() { _ = catalog.Close() }()

	// Download repository packages first so that a failed download aborts
	// before anything is fetched, built or installed.
	if len(repoNames) > 0 {
		fmt.Fprintln(e.Stderr, ":: Downloading repository packages...")
		if err := pacmanDownload(ctx, e, repoNames); err != nil {
			return fmt.Errorf("downloading repository packages: %w", err)
		}
	}

	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return fmt.Errorf("determining cache directory: %w", err)
	}
	buildParent := filepath.Join(cacheDir, "github.com/pirST/archconf")
	if err := os.MkdirAll(buildParent, 0o755); err != nil {
		return fmt.Errorf("creating build directory: %w", err)
	}
	root, err := os.MkdirTemp(buildParent, "aur-")
	if err != nil {
		return fmt.Errorf("creating build directory: %w", err)
	}

	success := false
	defer func() {
		if success {
			_ = os.RemoveAll(root)
			return
		}
		fmt.Fprintf(e.Stderr, "AUR build files kept in %s\n", root)
	}()

	// Clone every AUR repository and download/verify its sources before any
	// package is built or installed.
	dirs := make(map[string]string, len(p.BuildOrder))
	outDirs := make(map[string]string, len(p.BuildOrder))
	for _, unit := range p.BuildOrder {
		if err := ctx.Err(); err != nil {
			return err
		}
		fmt.Fprintf(e.Stderr, ":: Fetching sources for %s...\n", unit.Base)
		dir, outDir, err := prepareBuildUnit(ctx, root, unit, e.Stdin, e.Stdout, e.Stderr)
		if err != nil {
			return err
		}
		dirs[unit.Base] = dir
		outDirs[unit.Base] = outDir
	}

	// Everything is downloaded now; install the repository packages from the
	// package cache before building AUR packages.
	if len(repoNames) > 0 {
		fmt.Fprintln(e.Stderr, ":: Installing repository packages...")
		if err := installRepoPackages(ctx, e, repoTargets, repoDeps); err != nil {
			return err
		}
	}

	// Pre-install hooks run after repository dependencies are installed and
	// before AUR packages are built.
	if err := runHooks(ctx, e, pre); err != nil {
		return fmt.Errorf("pre-install hook: %w", err)
	}

	for _, unit := range p.BuildOrder {
		if err := ctx.Err(); err != nil {
			return err
		}
		fmt.Fprintf(e.Stderr, ":: Building %s from AUR...\n", unit.Base)
		files, err := buildPreparedUnit(ctx, dirs[unit.Base], outDirs[unit.Base], unit, catalog, e.Stdin, e.Stdout, e.Stderr)
		if err != nil {
			return err
		}

		fmt.Fprintf(e.Stderr, ":: Installing %s...\n", strings.Join(unit.Names, ", "))
		if err := pacmanInstallFiles(ctx, e, files, p.unitIsDependency(unit)); err != nil {
			return fmt.Errorf("installing built packages for %s: %w", unit.Base, err)
		}
	}

	// Post-install hooks run only after all AUR packages have been installed.
	if err := runHooks(ctx, e, post); err != nil {
		return fmt.Errorf("post-install hook: %w", err)
	}

	success = true
	return nil
}

func pacmanDownload(ctx context.Context, e *archconf.Env, names []string) error {
	args := append([]string{"-Sw", "--noconfirm", "--needed"}, names...)
	return runRoot(ctx, "pacman", args, e.Stdout, e.Stderr)
}

func pacmanInstall(ctx context.Context, e *archconf.Env, names []string) error {
	args := append([]string{"-S", "--noconfirm", "--needed"}, names...)
	return runRoot(ctx, "pacman", args, e.Stdout, e.Stderr)
}

func pacmanInstallDeps(ctx context.Context, e *archconf.Env, names []string) error {
	args := append([]string{"-S", "--noconfirm", "--needed", "--asdeps"}, names...)
	return runRoot(ctx, "pacman", args, e.Stdout, e.Stderr)
}

// installRepoPackages installs repository dependencies first (marked as
// dependencies) and then explicitly requested repository targets.
func installRepoPackages(ctx context.Context, e *archconf.Env, targets, deps []string) error {
	if len(deps) > 0 {
		if err := pacmanInstallDeps(ctx, e, deps); err != nil {
			return fmt.Errorf("installing repository dependencies: %w", err)
		}
	}
	if len(targets) > 0 {
		if err := pacmanInstall(ctx, e, targets); err != nil {
			return fmt.Errorf("installing repository packages: %w", err)
		}
	}
	return nil
}

func pacmanInstallFiles(ctx context.Context, e *archconf.Env, files []string, asDeps bool) error {
	args := []string{"-U", "--noconfirm"}
	if asDeps {
		args = append(args, "--asdeps")
	}
	args = append(args, files...)
	return runRoot(ctx, "pacman", args, e.Stdout, e.Stderr)
}

func validateUnit(unit buildUnit) error {
	if !validPackageName(unit.Base) {
		return fmt.Errorf("invalid AUR package base name %q", unit.Base)
	}
	for _, name := range unit.Names {
		if !validPackageName(name) {
			return fmt.Errorf("invalid AUR package name %q", name)
		}
	}
	return nil
}

// prepareUnit clones one AUR package base and downloads and verifies its
// sources. Nothing is compiled or installed here.
func prepareUnit(ctx context.Context, root string, unit buildUnit, stdin io.Reader, stdout, stderr io.Writer) (string, string, error) {
	if err := validateUnit(unit); err != nil {
		return "", "", err
	}

	dir := filepath.Join(root, unit.Base)
	fmt.Fprintf(stderr, ":: Cloning %s...\n", unit.Base)
	if err := runCommand(ctx, "git", []string{"clone", "--no-progress", "https://aur.archlinux.org/" + unit.Base + ".git", dir}, root, nil, nil, stdout, stderr); err != nil {
		return "", "", fmt.Errorf("cloning AUR repository %s: %w", unit.Base, err)
	}

	outDir := filepath.Join(root, unit.Base+"-packages")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", "", fmt.Errorf("creating package output directory: %w", err)
	}

	env := withEnv(os.Environ(), "PKGDEST", outDir)
	// --verifysource downloads the sources and checks their integrity, then
	// exits before extraction and compilation. Dependencies are skipped
	// because they are installed only after all downloads have succeeded.
	args := []string{"--noconfirm", "--noprogressbar", "--nodeps", "--verifysource", "--force"}
	if err := runCommand(ctx, "makepkg", args, dir, env, stdin, stdout, stderr); err != nil {
		return "", "", fmt.Errorf("fetching sources for %s: %w", unit.Base, err)
	}

	return dir, outDir, nil
}

func buildUnitFiles(ctx context.Context, dir, outDir string, unit buildUnit, repo repoCatalog, stdin io.Reader, stdout, stderr io.Writer) ([]string, error) {
	if err := validateUnit(unit); err != nil {
		return nil, err
	}

	env := withEnv(os.Environ(), "PKGDEST", outDir)
	args := []string{"--noconfirm", "--noprogressbar", "--nocheck", "--force"}
	if len(unit.Names) > 1 {
		// Split packages from one base may depend on each other; they are all
		// installed together after the build, so makepkg's dependency check
		// (which only looks at the installed database) would fail here.
		args = append(args, "--nodeps")
	}
	if err := runCommand(ctx, "makepkg", args, dir, env, stdin, stdout, stderr); err != nil {
		return nil, fmt.Errorf("building %s with makepkg: %w", unit.Base, err)
	}

	needed := make(map[string]bool, len(unit.Names))
	for _, name := range unit.Names {
		needed[name] = true
	}
	found := make(map[string]bool, len(unit.Names))

	entries, err := os.ReadDir(outDir)
	if err != nil {
		return nil, fmt.Errorf("reading built packages: %w", err)
	}

	files := make([]string, 0, len(unit.Names))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.Contains(name, ".pkg.tar") || strings.HasSuffix(name, ".sig") {
			continue
		}
		path := filepath.Join(outDir, name)
		pkgName, err := repo.PackageFileName(path)
		if err != nil {
			return nil, fmt.Errorf("reading built package %s: %w", name, err)
		}
		if needed[pkgName] {
			files = append(files, path)
			found[pkgName] = true
		}
	}

	var missing []string
	for _, name := range unit.Names {
		if !found[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("makepkg did not produce packages for: %s", strings.Join(missing, ", "))
	}

	sort.Strings(files)
	return files, nil
}

func runCommand(ctx context.Context, bin string, args []string, dir string, env []string, stdin io.Reader, stdout, stderr io.Writer) error {
	path, err := lookPath(bin)
	if err != nil {
		return fmt.Errorf("%s not found in PATH", bin)
	}

	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return fmt.Errorf("%s exited with code %d", bin, exitErr.ExitCode())
		}
		return err
	}
	return nil
}

func withEnv(env []string, key, value string) []string {
	prefix := key + "="
	result := make([]string, 0, len(env)+1)
	for _, item := range env {
		if !strings.HasPrefix(item, prefix) {
			result = append(result, item)
		}
	}
	return append(result, prefix+value)
}
