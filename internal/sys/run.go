// Package sys runs system commands that need root privileges.
package sys

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

// euid and lookPath are variables so tests can replace them.
var (
	euid     = os.Geteuid
	lookPath = exec.LookPath
)

// RunRoot runs name with args, prefixing it with sudo when the current process
// is not root. The command is never passed through a shell. stdout and stderr
// receive the command output; nil writers discard it.
//
// sudo may ask for a password through the controlling terminal. Use a
// passwordless sudoers rule or run the calling program from a terminal when
// the library is used non-interactively.
func RunRoot(ctx context.Context, name string, args []string, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	path, err := lookPath(name)
	if err != nil {
		return fmt.Errorf("%s not found in PATH", name)
	}

	command := path
	commandArgs := args
	if euid() != 0 {
		sudo, err := lookPath("sudo")
		if err != nil {
			return errors.New("sudo not found in PATH; install sudo or run as root")
		}
		command = sudo
		// The absolute path avoids depending on sudo's secure_path and the
		// leading -- stops package manager arguments being read as sudo flags.
		commandArgs = append([]string{"--", path}, args...)
	}

	cmd := exec.CommandContext(ctx, command, commandArgs...)
	// Give sudo/pacman a chance to handle SIGINT and terminate their own
	// children instead of being SIGKILLed immediately by the default
	// CommandContext cancellation.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 5 * time.Second
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("running %s: %w", name, ctxErr)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return fmt.Errorf("%s exited with code %d", name, exitErr.ExitCode())
		}
		return fmt.Errorf("running %s: %w", name, err)
	}
	return nil
}
