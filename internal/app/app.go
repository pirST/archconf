// Package app implements the "app" module of archconf: installing software
// from Arch Linux repositories through libalpm (github.com/Jguer/dyalpm).
package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"archconf/internal/sys"
	"archconf/internal/ui"
)

const usage = `archconf app - install software from repositories

Usage:
  archconf app install [options] <package> [package...]

Commands:
  install, i    install packages from configured pacman repositories

Run "archconf app install --help" for command details.
`

const installUsage = `archconf app install - install packages from repositories

Usage:
  archconf app install [options] <package> [package...]

Packages and their dependencies are resolved through libalpm (the library used
by pacman and yay) and listed before the transaction starts. You are asked for
confirmation before anything is installed. When started as a regular user, sudo
is used to apply the transaction after confirmation.

Options:
  -n, --noconfirm   do not ask for installation confirmation
  -h, --help        show this help

Examples:
  archconf app install firefox
  archconf app install -n firefox neovim
`

// Hooks are variables so tests can replace the system-facing pieces.
var (
	openBackend = func(stderr io.Writer) (backend, error) { return newAlpmBackend(stderr) }
	euid        = os.Geteuid
	elevate     = runSudo
	runRoot     = sys.RunRoot
)

// Run executes the app module with the arguments following "archconf app".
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
		return install(args[1:], stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "archconf app: unknown command %q\n\n", args[0])
		fmt.Fprint(stderr, usage)
		return 2
	}
}

func install(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("archconf app install", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, installUsage) }

	var (
		noconfirm bool
		apply     bool
		prefetch  bool
	)
	fs.BoolVar(&noconfirm, "n", false, "do not ask for confirmation")
	fs.BoolVar(&noconfirm, "noconfirm", false, "do not ask for confirmation")
	// --apply is an internal flag used after sudo has re-executed archconf.
	fs.BoolVar(&apply, "apply", false, "internal: apply the transaction without confirmation")
	// --prefetch is an internal flag used by the aur module to download
	// repository packages before any AUR package is built.
	fs.BoolVar(&prefetch, "prefetch", false, "internal: download packages without installing them")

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
			fmt.Fprintf(stderr, "archconf app install: unknown option %q\n", target)
			return 2
		}
	}
	if apply && prefetch {
		fmt.Fprintln(stderr, "archconf app install: --apply and --prefetch cannot be combined")
		return 2
	}
	if apply && euid() != 0 {
		fmt.Fprintln(stderr, "archconf app install: --apply requires root")
		return 1
	}
	if prefetch && euid() != 0 {
		fmt.Fprintln(stderr, "archconf app install: --prefetch requires root")
		return 1
	}

	be, err := openBackend(stderr)
	if err != nil {
		fmt.Fprintf(stderr, "archconf app install: %v\n", err)
		return 1
	}

	p, err := be.Plan(targets)
	if err != nil {
		_ = be.Close()
		fmt.Fprintf(stderr, "archconf app install: %v\n", err)
		return 1
	}
	if p.empty() {
		_ = be.Close()
		if !apply && !prefetch {
			fmt.Fprintln(stdout, "Nothing to do: all requested packages are up to date.")
		}
		return 0
	}

	if !apply && !prefetch {
		printPlan(stdout, p)
		if !noconfirm && !ui.Confirm(stdout, stdin) {
			_ = be.Close()
			fmt.Fprintln(stdout, "Installation cancelled.")
			return 1
		}
	}

	if euid() != 0 {
		// The transaction needs root. Release the read-only handle and let
		// sudo run the same command again to apply the installation.
		_ = be.Close()
		code := elevate(targets, stdin, stdout, stderr)
		if code == 0 && !apply && !prefetch {
			fmt.Fprintln(stdout, "Installation complete.")
		}
		return code
	}

	defer func() { _ = be.Close() }()
	if prefetch {
		if err := be.Prefetch(p); err != nil {
			fmt.Fprintf(stderr, "archconf app install: %v\n", err)
			return 1
		}
		return 0
	}
	if err := be.Install(p); err != nil {
		fmt.Fprintf(stderr, "archconf app install: %v\n", err)
		return 1
	}
	if !apply {
		fmt.Fprintln(stdout, "Installation complete.")
	}
	return 0
}

// runSudo re-executes archconf's install command as root after the user has
// already confirmed the resolution shown by the parent process.
func runSudo(targets []string, stdin io.Reader, stdout, stderr io.Writer) int {
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "archconf app install: cannot locate executable: %v\n", err)
		return 1
	}
	sudoPath, err := exec.LookPath("sudo")
	if err != nil {
		fmt.Fprintln(stderr, "archconf app install: sudo not found in PATH; run archconf as root instead")
		return 1
	}

	cmd := exec.Command(sudoPath, sudoArgs(self, targets)...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		fmt.Fprintf(stderr, "archconf app install: failed to run sudo: %v\n", err)
		return 1
	}
	return 0
}

func sudoArgs(self string, targets []string) []string {
	args := []string{"--", self, "app", "install", "--apply"}
	return append(args, targets...)
}

// Ensure installs target from the configured pacman repositories if it is not
// already installed at the available version. It is the library entry point
// used by archconf.Application.Install; unlike the command-line module it never
// asks for confirmation.
//
// When the process is root the transaction is applied directly through
// libalpm. Otherwise the resolved packages are installed by running pacman
// through sudo.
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

	be, err := openBackend(stderr)
	if err != nil {
		return err
	}

	p, err := be.Plan([]string{target})
	if err != nil {
		_ = be.Close()
		return err
	}
	if p.empty() {
		return be.Close()
	}

	if euid() == 0 {
		defer func() { _ = be.Close() }()
		return be.Install(p)
	}

	// The read-only libalpm handle is not needed for the privileged command.
	if err := be.Close(); err != nil {
		return err
	}

	names := plannedNames(p)
	args := make([]string, 0, 3+len(names))
	args = append(args, "-S", "--noconfirm", "--needed")
	args = append(args, names...)
	return runRoot(ctx, "pacman", args, stdout, stderr)
}

// plannedNames returns the names of every package in the plan, targets first.
func plannedNames(p *plan) []string {
	names := make([]string, 0, len(p.targets)+len(p.deps))
	for _, item := range p.targets {
		names = append(names, item.Name)
	}
	for _, item := range p.deps {
		names = append(names, item.Name)
	}
	return names
}
