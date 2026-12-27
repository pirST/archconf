package pacman

import (
	"bytes"
	"strings"
	"testing"

	alpm "github.com/Jguer/dyalpm"
)

func TestProgressPrinterDeduplicates(t *testing.T) {
	var buf bytes.Buffer
	print := progressPrinter(&buf)

	// Repeated callbacks with the same percentage must not duplicate lines.
	print(0, "oniguruma", 50, 2, 1)
	print(0, "oniguruma", 50, 2, 1)
	print(0, "oniguruma", 100, 2, 1)
	print(0, "oniguruma", 100, 2, 1)
	print(0, "oniguruma", 100, 2, 1)
	print(0, "jq", 100, 2, 2)
	print(0, "jq", 100, 2, 2)
	// Progress of non-install operations must be ignored.
	print(5, "conflicts", 50, 0, 0)

	got := buf.String()
	if n := strings.Count(got, "100%"); n != 2 {
		t.Fatalf("100%% printed %d times, want 2:\n%q", n, got)
	}
	if n := strings.Count(got, "50%"); n != 1 {
		t.Fatalf("50%% printed %d times, want 1:\n%q", n, got)
	}
	if !strings.Contains(got, "\roniguruma 100%\n") || !strings.Contains(got, "\rjq 100%\n") {
		t.Fatalf("unexpected progress output: %q", got)
	}
	if strings.Contains(got, "conflicts") {
		t.Fatalf("ignored operation was printed: %q", got)
	}
}

func TestRepoUsage(t *testing.T) {
	if got := repoUsage(nil); got != int(alpm.UsageAll) {
		t.Fatalf("repoUsage(nil) = %d, want %d", got, int(alpm.UsageAll))
	}
	if got, want := repoUsage([]string{"Sync", "Install"}), int(alpm.UsageSync|alpm.UsageInstall); got != want {
		t.Fatalf("repoUsage = %d, want %d", got, want)
	}
	if got, want := repoUsage([]string{"All"}), int(alpm.UsageAll); got != want {
		t.Fatalf("repoUsage = %d, want %d", got, want)
	}
}
