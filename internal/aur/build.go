package aur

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

	"archconf/internal/sys"
)

// Hooks are variables so tests can replace the build steps.
var (
	prepareBuildUnit  = prepareUnit
	buildPreparedUnit = buildUnitFiles
)

// apply is the command-line apply path. It performs package transactions by
// re-executing the archconf binary through sudo.
func (p *plan) apply(repo repoCatalog, stdin io.Reader, stdout, stderr io.Writer) error {
	return p.applyWith(context.Background(), cliApplyHost{}, repo, stdin, stdout, stderr)
}

// applyHost abstracts how repository and AUR packages are installed. The
// command-line module delegates to archconf and sudo; the library uses pacman
// and sudo (or pacman directly when already root).
type applyHost interface {
	PrefetchRepos(ctx context.Context, names []string, stdin io.Reader, stdout, stderr io.Writer) error
	InstallRepos(ctx context.Context, names []string, stdin io.Reader, stdout, stderr io.Writer) error
	InstallFiles(ctx context.Context, files []string, stdin io.Reader, stdout, stderr io.Writer) error
}

// applyWith downloads everything it can first, then installs repository packages
// and finally builds and installs the AUR packages in dependency order.
func (p *plan) applyWith(ctx context.Context, host applyHost, repo repoCatalog, stdin io.Reader, stdout, stderr io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	repoNames := p.repoPackageNames()

	// Without AUR packages there is nothing to build; install repository
	// packages directly. libalpm downloads them before installing as well.
	if len(p.BuildOrder) == 0 {
		if len(repoNames) == 0 {
			return nil
		}
		return host.InstallRepos(ctx, repoNames, stdin, stdout, stderr)
	}

	// Download repository packages first so that a failed download aborts
	// before anything is fetched, built or installed.
	if len(repoNames) > 0 {
		if err := host.PrefetchRepos(ctx, repoNames, stdin, stdout, stderr); err != nil {
			return err
		}
	}

	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return fmt.Errorf("determining cache directory: %w", err)
	}
	buildParent := filepath.Join(cacheDir, "archconf")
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
		fmt.Fprintf(stderr, "archconf aur: build files kept in %s\n", root)
	}()

	// Clone every AUR repository and download/verify its sources before any
	// package is built or installed.
	dirs := make(map[string]string, len(p.BuildOrder))
	outDirs := make(map[string]string, len(p.BuildOrder))
	for _, unit := range p.BuildOrder {
		if err := ctx.Err(); err != nil {
			return err
		}
		fmt.Fprintf(stderr, ":: Fetching sources for %s...\n", unit.Base)
		dir, outDir, err := prepareBuildUnit(root, unit, stdin, stdout, stderr)
		if err != nil {
			return err
		}
		dirs[unit.Base] = dir
		outDirs[unit.Base] = outDir
	}

	// Everything is downloaded now; install the repository packages from the
	// package cache before building AUR packages.
	if len(repoNames) > 0 {
		if err := host.InstallRepos(ctx, repoNames, stdin, stdout, stderr); err != nil {
			return err
		}
	}

	for _, unit := range p.BuildOrder {
		if err := ctx.Err(); err != nil {
			return err
		}
		fmt.Fprintf(stderr, ":: Building %s from AUR...\n", unit.Base)
		files, err := buildPreparedUnit(dirs[unit.Base], outDirs[unit.Base], unit, repo, stdin, stdout, stderr)
		if err != nil {
			return err
		}

		fmt.Fprintf(stderr, ":: Installing %s...\n", strings.Join(unit.Names, ", "))
		if err := host.InstallFiles(ctx, files, stdin, stdout, stderr); err != nil {
			return fmt.Errorf("installing built packages for %s: %w", unit.Base, err)
		}
	}

	success = true
	return nil
}

// cliApplyHost preserves the command-line behavior: privileged steps re-execute
// archconf itself through sudo.
type cliApplyHost struct{}

func (cliApplyHost) PrefetchRepos(_ context.Context, names []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fmt.Fprintln(stderr, ":: Downloading repository packages...")
	args := append([]string{"app", "install", "--prefetch"}, names...)
	if code := runSudo(args, stdin, stdout, stderr); code != 0 {
		return fmt.Errorf("downloading repository packages failed (exit code %d)", code)
	}
	return nil
}

func (cliApplyHost) InstallRepos(_ context.Context, names []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fmt.Fprintln(stderr, ":: Installing repository packages...")
	args := append([]string{"app", "install", "--apply"}, names...)
	if code := runSudo(args, stdin, stdout, stderr); code != 0 {
		return fmt.Errorf("installing repository packages failed (exit code %d)", code)
	}
	return nil
}

func (cliApplyHost) InstallFiles(_ context.Context, files []string, stdin io.Reader, stdout, stderr io.Writer) error {
	args := append([]string{"aur", "install-files"}, files...)
	if code := runSudo(args, stdin, stdout, stderr); code != 0 {
		return fmt.Errorf("aur install-files failed (exit code %d)", code)
	}
	return nil
}

// runRoot executes privileged system commands for the library path. Tests can
// replace it.
var runRoot = sys.RunRoot

// pacmanApplyHost installs through the system pacman executable. It is used by
// the library, where re-executing an archconf binary is not guaranteed.
type pacmanApplyHost struct{}

func (pacmanApplyHost) PrefetchRepos(ctx context.Context, names []string, _ io.Reader, stdout, stderr io.Writer) error {
	fmt.Fprintln(stderr, ":: Downloading repository packages...")
	args := append([]string{"-Sw", "--noconfirm", "--needed"}, names...)
	return runRoot(ctx, "pacman", args, stdout, stderr)
}

func (pacmanApplyHost) InstallRepos(ctx context.Context, names []string, _ io.Reader, stdout, stderr io.Writer) error {
	fmt.Fprintln(stderr, ":: Installing repository packages...")
	args := append([]string{"-S", "--noconfirm", "--needed"}, names...)
	return runRoot(ctx, "pacman", args, stdout, stderr)
}

func (pacmanApplyHost) InstallFiles(ctx context.Context, files []string, _ io.Reader, stdout, stderr io.Writer) error {
	args := append([]string{"-U", "--noconfirm"}, files...)
	return runRoot(ctx, "pacman", args, stdout, stderr)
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
func prepareUnit(root string, unit buildUnit, stdin io.Reader, stdout, stderr io.Writer) (string, string, error) {
	if err := validateUnit(unit); err != nil {
		return "", "", err
	}

	dir := filepath.Join(root, unit.Base)
	fmt.Fprintf(stderr, ":: Cloning %s...\n", unit.Base)
	if err := runCommand("git", []string{"clone", "--no-progress", "https://aur.archlinux.org/" + unit.Base + ".git", dir}, root, nil, nil, stdout, stderr); err != nil {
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
	if err := runCommand("makepkg", args, dir, env, stdin, stdout, stderr); err != nil {
		return "", "", fmt.Errorf("fetching sources for %s: %w", unit.Base, err)
	}

	return dir, outDir, nil
}

func buildUnitFiles(dir, outDir string, unit buildUnit, repo repoCatalog, stdin io.Reader, stdout, stderr io.Writer) ([]string, error) {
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
	if err := runCommand("makepkg", args, dir, env, stdin, stdout, stderr); err != nil {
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

func runCommand(bin string, args []string, dir string, env []string, stdin io.Reader, stdout, stderr io.Writer) error {
	path, err := exec.LookPath(bin)
	if err != nil {
		return fmt.Errorf("%s not found in PATH", bin)
	}

	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Run(); err != nil {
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

func validPackageName(name string) bool {
	if name == "" || name == "." || name == ".." {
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
