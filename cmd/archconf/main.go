// Command archconf is a console tool for configuring Arch Linux.
package main

import (
	"fmt"
	"io"
	"os"

	"archconf/internal/app"
	"archconf/internal/aur"
)

const version = "0.7.0"

const usage = `archconf - Arch Linux configuration tools

Usage:
  archconf <module> [command] [options]

Modules:
  app    install software from repositories (via libalpm)
  aur    build and install packages from the AUR

Options:
  -h, --help      show this help
  -V, --version   show version

Run "archconf app --help" for module details.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}

	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return 0
	case "-V", "--version", "version":
		fmt.Fprintln(stdout, "archconf "+version)
		return 0
	case "app":
		return app.Run(args[1:], stdin, stdout, stderr)
	case "aur":
		return aur.Run(args[1:], stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "archconf: unknown module %q\n\n", args[0])
		fmt.Fprint(stderr, usage)
		return 2
	}
}
