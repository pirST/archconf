package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/pirST/archconf/internal/cache"
)

// xferCommand implements the internal `ac _xfer` helper used as pacman's
// XferCommand. It is not part of the public CLI; pacman invokes it as root to
// download one file through the configured HTTP cache.
func xferCommand(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("ac _xfer", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: ac _xfer --cache URL ORIGIN_URL OUTPUT")
	}
	cacheURL := fs.String("cache", "", "cache base URL")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *cacheURL == "" {
		fmt.Fprintln(stderr, "ac _xfer: --cache is required")
		return 2
	}
	if fs.NArg() != 2 {
		fmt.Fprintln(stderr, "ac _xfer: expected ORIGIN_URL and OUTPUT")
		return 2
	}
	fetcher, err := cache.NewFetcher(*cacheURL, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "ac _xfer: %v\n", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := fetcher.Fetch(ctx, fs.Arg(0), fs.Arg(1)); err != nil {
		if errors.Is(err, cache.ErrOriginNotFound) {
			if key, keyErr := cache.KeyFromURL(fs.Arg(0)); keyErr == nil && strings.HasSuffix(key, ".db.sig") {
				// Database signatures are optional and frequently absent on
				// mirrors; let pacman ignore them without noisy output.
				return 1
			}
		}
		fmt.Fprintf(stderr, "ac _xfer: %v\n", err)
		return 1
	}
	return 0
}
