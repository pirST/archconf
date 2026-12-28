// Command ac validates, compiles and applies an archconf configuration.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/pirST/archconf/internal/cache"
)

const version = "0.8.0"

const updateOptionsHelp = `  -f, --file PATH   configuration file or directory
      --dry-run     validate and print the plan without applying it or
                    refreshing package databases
  -y, --yes         do not ask for confirmation
      --no-upgrade  install missing packages but do not upgrade installed ones
      --no-refresh  do not refresh package databases before planning
      --cache URL   HTTP cache base URL for downloaded packages and databases
  -h, --help        show this help
`

const usage = `ac - apply a declarative archconf configuration

Usage:
  ac update [options] [configuration.go]
  ac help [update]
  ac --help
  ac --version

Commands:
  update    validate, compile and run configuration.go
  help      show this help; "ac help update" shows update options and notes

Global options:
  -h, --help      show this help
  -V, --version   show version

Options for "ac update":
` + updateOptionsHelp + `
Run "ac update --help" for details, defaults and examples.
`

const updateUsage = `ac update - apply configuration.go

Usage:
  ac update [options] [configuration.go]

Reads configuration.go (or the given file/directory), checks it, compiles it
with the Go toolchain and runs it. The program queues declarative resources
and defers archconf.Apply(). Apply validates the resources, shows the plan,
asks for confirmation and applies the plan.

If no path is given, ./configuration.go is used. A directory argument means
configuration.go inside that directory.

Options:
` + updateOptionsHelp + `

By default, if the configuration uses package resources, ac refreshes the
pacman sync databases (sudo pacman -Sy) before planning. --dry-run and
--no-refresh skip the refresh.

--cache points pacman downloads (packages and sync databases) at an HTTP cache
served by accache. The cache is applied to package downloads and to the
database refresh; --dry-run performs no downloads.

The command must be run as a regular user. It never runs the configuration
program as root; sudo is used only for privileged package operations and for
callbacks explicitly marked with archconf.WithRoot(). A root callback runs in a
separate sudo process that executes main again as root to register hooks, so
keep main declarative and register root hooks unconditionally with unique names.
`

// geteuid is a variable so tests can exercise the root check.
var geteuid = os.Geteuid

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}

	switch args[0] {
	case "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	case "help":
		if len(args) == 1 {
			fmt.Fprint(stdout, usage)
			return 0
		}
		switch args[1] {
		case "update":
			fmt.Fprint(stdout, updateUsage)
			return 0
		default:
			fmt.Fprintf(stderr, "ac: unknown help topic %q\n\n", args[1])
			fmt.Fprint(stderr, usage)
			return 2
		}
	case "-V", "--version", "version":
		fmt.Fprintln(stdout, "ac "+version)
		return 0
	case "update":
		return updateCommand(args[1:], stdin, stdout, stderr)
	case "_xfer":
		// Internal helper invoked by pacman's XferCommand; not public CLI.
		return xferCommand(args[1:], stderr)
	default:
		fmt.Fprintf(stderr, "ac: unknown command %q\n\n", args[0])
		fmt.Fprint(stderr, usage)
		return 2
	}
}

type updateOptions struct {
	configPath string
	dryRun     bool
	yes        bool
	noUpgrade  bool
	noRefresh  bool
	cacheURL   string
}

func updateCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ac update", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, updateUsage) }

	var (
		opts updateOptions
		file string
		help bool
	)
	fs.StringVar(&file, "f", "", "configuration file or directory")
	fs.StringVar(&file, "file", "", "configuration file or directory")
	fs.BoolVar(&opts.dryRun, "dry-run", false, "print the plan without applying it")
	fs.BoolVar(&opts.yes, "y", false, "do not ask for confirmation")
	fs.BoolVar(&opts.yes, "yes", false, "do not ask for confirmation")
	fs.BoolVar(&opts.noUpgrade, "no-upgrade", false, "do not upgrade installed packages")
	fs.BoolVar(&opts.noRefresh, "no-refresh", false, "do not refresh package databases")
	fs.StringVar(&opts.cacheURL, "cache", "", "HTTP cache base URL for downloaded packages and databases")
	fs.BoolVar(&help, "h", false, "show this help")
	fs.BoolVar(&help, "help", false, "show this help")

	flagArgs, positional, err := splitUpdateArgs(args)
	if err != nil {
		fmt.Fprintf(stderr, "ac update: %v\n", err)
		return 2
	}
	ordered := flagArgs
	if len(positional) > 0 {
		ordered = append(ordered, "--")
		ordered = append(ordered, positional...)
	}
	if err := fs.Parse(ordered); err != nil {
		return 2
	}
	if help {
		fmt.Fprint(stdout, updateUsage)
		return 0
	}
	if opts.cacheURL != "" {
		if _, err := cache.ValidateBaseURL(opts.cacheURL); err != nil {
			fmt.Fprintf(stderr, "ac update: --cache: %v\n", err)
			return 2
		}
	}

	rest := fs.Args()
	if len(rest) > 1 {
		fmt.Fprintln(stderr, "ac update: too many arguments; expected at most one configuration path")
		return 2
	}
	if file != "" && len(rest) == 1 {
		fmt.Fprintln(stderr, "ac update: configuration path given both as an argument and with --file")
		return 2
	}
	switch {
	case file != "":
		opts.configPath = file
	case len(rest) == 1:
		opts.configPath = rest[0]
	}

	if geteuid() == 0 {
		fmt.Fprintln(stderr, "ac update: refusing to run as root; run as a regular user (sudo is used only for privileged actions)")
		return 1
	}

	cfgPath, err := resolveConfigPath(opts.configPath)
	if err != nil {
		fmt.Fprintf(stderr, "ac update: %v\n", err)
		return 2
	}
	if err := validateConfigSource(cfgPath); err != nil {
		fmt.Fprintf(stderr, "ac update: %v\n", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	build, err := buildConfig(ctx, cfgPath)
	if err != nil {
		if ctx.Err() != nil {
			return 130
		}
		fmt.Fprintf(stderr, "ac update: %v\n", err)
		return 2
	}
	defer build.cleanup()

	code, err := runConfig(ctx, build, opts, stdin, stdout, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "ac update: %v\n", err)
		if code == 0 {
			code = 1
		}
	}
	if code == 0 {
		if _, err := os.Stat(build.marker); err != nil {
			fmt.Fprintln(stderr, "ac update: configuration did not complete archconf.Apply(); add `defer archconf.Apply()` to main (or return errors from archconf.Run)")
			return 2
		}
	}
	return code
}

// splitUpdateArgs separates options from positional arguments so that options
// may also come after the configuration path (for example
// "ac update configuration.go --dry-run"). Known options that take a separate
// value consume the following argument; unknown options are passed to
// flag.FlagSet so it can report them.
func splitUpdateArgs(args []string) (flagArgs, positional []string, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			return flagArgs, positional, nil
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			positional = append(positional, arg)
			continue
		}

		flagArgs = append(flagArgs, arg)
		if strings.Contains(arg, "=") {
			continue
		}
		switch arg {
		case "-f", "--file", "--cache":
			if i+1 >= len(args) {
				return nil, nil, fmt.Errorf("option %s requires a value", arg)
			}
			i++
			flagArgs = append(flagArgs, args[i])
		}
	}
	return flagArgs, positional, nil
}
