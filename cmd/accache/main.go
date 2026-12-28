// Command accache is a small HTTP file cache for pacman packages and sync
// databases. Run it on a machine reachable by clients and point ac update at
// it with --cache http://host:port.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/pirST/archconf/internal/cache"
)

const usage = `accache - HTTP cache for archconf packages and databases

Usage:
  accache [--listen ADDR] [--dir DIR]

Options:
  --listen ADDR   listen address (default ":8080")
  --dir DIR       cache directory (default "~/.cache/accache")
  -h, --help      show this help

Routes:
  GET  /            list cached files
  GET  /healthz     health check
  GET  /<file>      download a cached file
  HEAD /<file>      cache metadata (ETag, Last-Modified)
  PUT  /<file>      store a file (used by ac)

The service has no authentication and accepts uploads. Bind it to a trusted
network or put it behind an authenticating reverse proxy/firewall.
`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fs := flag.NewFlagSet("accache", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	listen := fs.String("listen", ":8080", "listen address")
	dir := fs.String("dir", "", "cache directory")
	help := fs.Bool("h", false, "show help")
	helpLong := fs.Bool("help", false, "show help")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *help || *helpLong {
		fmt.Fprint(os.Stdout, usage)
		return 0
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(os.Stderr, "accache: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *listen == "" {
		fmt.Fprintln(os.Stderr, "accache: empty listen address")
		return 2
	}

	cacheDir := *dir
	if cacheDir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			fmt.Fprintf(os.Stderr, "accache: determining cache directory: %v\n", err)
			return 1
		}
		cacheDir = filepath.Join(base, "accache")
	}
	logger := log.New(os.Stderr, "accache: ", log.LstdFlags)
	handler, err := cache.NewHandler(cacheDir, logger)
	if err != nil {
		fmt.Fprintf(os.Stderr, "accache: %v\n", err)
		return 1
	}

	server := &http.Server{
		Addr:              *listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() { errCh <- server.ListenAndServe() }()
	logger.Printf("serving %s on http://%s", cacheDir, displayAddr(*listen))

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
		logger.Printf("shutting down")
		return 0
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Printf("%v", err)
			return 1
		}
		return 0
	}
}

func displayAddr(listen string) string {
	if len(listen) > 0 && listen[0] == ':' {
		return "localhost" + listen
	}
	return listen
}
