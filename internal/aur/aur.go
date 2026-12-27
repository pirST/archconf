// Package aur implements the "aur" module of archconf: installing packages
// from the Arch User Repository. AUR packages are built from source as the
// calling user and installed through libalpm.
package aur

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	aurrpc "github.com/Jguer/aur/rpc"

	"archconf/internal/pacman"
	"archconf/internal/ui"
)

const usage = `archconf aur - install packages from the Arch User Repository

Usage:
  archconf aur install [options] <package> [package...]

Commands:
  install, i    resolve, build and install packages from the AUR

Targets are looked up in the configured pacman repositories first and then in
the AUR. Repository dependencies and build-time dependencies are installed
automatically. Run "archconf aur install --help" for command details.
`

const installUsage = `archconf aur install - build and install AUR packages

Usage:
  archconf aur install [options] <package> [package...]

Targets are looked up in the configured pacman repositories first and then in
the AUR by exact package name. Dependencies are resolved recursively, including
other AUR packages and make dependencies. The resulting plan is shown and you
are asked to confirm before anything is built or installed.

AUR packages are cloned with git, built with makepkg in a temporary directory
as the calling user, and installed with libalpm. Do not run this command as
root; sudo is only used to install packages.

Options:
  -n, --noconfirm   do not ask for installation confirmation
  -h, --help        show this help

Examples:
  archconf aur install spotify
  archconf aur install -n yay
`

// Hooks are variables so tests can replace the system-facing pieces.
var (
	euid = os.Geteuid

	openBackend = func(stderr io.Writer) (*pacman.Backend, error) {
		return pacman.Open(stderr)
	}
	openCatalog = func(stderr io.Writer) (repoCatalog, error) {
		backend, err := openBackend(stderr)
		if err != nil {
			return nil, err
		}
		return pacmanRepo{backend: backend}, nil
	}
	newAURClient = func() (aurClient, error) {
		return aurrpc.NewClient(aurrpc.WithHTTPClient(&http.Client{Timeout: 30 * time.Second}))
	}
	runSudo  = defaultRunSudo
	lookPath = exec.LookPath
)

// Run executes the aur module with the arguments following "archconf aur".
// It returns a process exit code.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	if args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stdout, usage)
		return 0
	}

	switch args[0] {
	case "install", "i":
		return installCommand(args[1:], stdin, stdout, stderr)
	case "install-files":
		// Internal command used after sudo to install built package files.
		return installFilesCommand(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "archconf aur: unknown command %q\n\n", args[0])
		fmt.Fprint(stderr, usage)
		return 2
	}
}

func installCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("archconf aur install", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, installUsage) }

	var noconfirm bool
	fs.BoolVar(&noconfirm, "n", false, "do not ask for confirmation")
	fs.BoolVar(&noconfirm, "noconfirm", false, "do not ask for confirmation")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	targets := fs.Args()
	if len(targets) == 0 {
		fs.Usage()
		return 2
	}
	for _, target := range targets {
		if strings.HasPrefix(target, "-") {
			fmt.Fprintf(stderr, "archconf aur install: unknown option %q\n", target)
			return 2
		}
	}
	if euid() == 0 {
		fmt.Fprintln(stderr, "archconf aur install: do not run as root; AUR packages are built as the calling user")
		return 1
	}
	if _, err := lookPath("sudo"); err != nil {
		fmt.Fprintln(stderr, "archconf aur install: sudo not found in PATH")
		return 1
	}

	repo, err := openCatalog(stderr)
	if err != nil {
		fmt.Fprintf(stderr, "archconf aur install: %v\n", err)
		return 1
	}
	defer func() { _ = repo.Close() }()

	client, err := newAURClient()
	if err != nil {
		fmt.Fprintf(stderr, "archconf aur install: %v\n", err)
		return 1
	}

	p, err := newResolver(context.Background(), repo, client, stderr).resolve(targets)
	if err != nil {
		fmt.Fprintf(stderr, "archconf aur install: %v\n", err)
		return 1
	}
	if p.empty() {
		fmt.Fprintln(stdout, "Nothing to do: all requested packages are up to date.")
		return 0
	}

	if p.hasAUR() {
		for _, tool := range []string{"git", "makepkg"} {
			if _, err := lookPath(tool); err != nil {
				fmt.Fprintf(stderr, "archconf aur install: %s not found in PATH (install git and base-devel)\n", tool)
				return 1
			}
		}
	}

	p.print(stdout)
	if p.hasAUR() {
		fmt.Fprintln(stdout, "\nAUR packages will be built from source using their PKGBUILD.")
	}
	if !noconfirm && !ui.Confirm(stdout, stdin) {
		fmt.Fprintln(stdout, "Installation cancelled.")
		return 1
	}

	if err := p.apply(repo, stdin, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "archconf aur install: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, "Installation complete.")
	return 0
}

func installFilesCommand(args []string, stdout, stderr io.Writer) int {
	if euid() != 0 {
		fmt.Fprintln(stderr, "archconf aur install-files: must be run as root")
		return 1
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, "archconf aur install-files: no package files given")
		return 2
	}

	backend, err := openBackend(stderr)
	if err != nil {
		fmt.Fprintf(stderr, "archconf aur install-files: %v\n", err)
		return 1
	}
	defer func() { _ = backend.Close() }()

	if err := backend.InstallFiles(args); err != nil {
		fmt.Fprintf(stderr, "archconf aur install-files: %v\n", err)
		return 1
	}
	return 0
}

func sudoArgs(self string, args []string) []string {
	result := []string{"--", self}
	return append(result, args...)
}

func defaultRunSudo(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "archconf aur: cannot locate executable: %v\n", err)
		return 1
	}
	sudoPath, err := exec.LookPath("sudo")
	if err != nil {
		fmt.Fprintln(stderr, "archconf aur: sudo not found in PATH")
		return 1
	}

	cmd := exec.Command(sudoPath, sudoArgs(self, args)...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		fmt.Fprintf(stderr, "archconf aur: failed to run sudo: %v\n", err)
		return 1
	}
	return 0
}
