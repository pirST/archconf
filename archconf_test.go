package archconf

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestApplicationDescriptors(t *testing.T) {
	repo := App("jq")
	if repo.Name() != "jq" || repo.Source() != SourceRepository || repo.String() != "repo/jq" {
		t.Fatalf("unexpected repository application: %#v", repo)
	}
	aur := AUR("paru")
	if aur.Name() != "paru" || aur.Source() != SourceAUR || aur.String() != "aur/paru" {
		t.Fatalf("unexpected AUR application: %#v", aur)
	}
	var nilApp *Application
	if nilApp.Name() != "" || nilApp.Source() != "" || nilApp.String() != "<nil>" {
		t.Fatalf("nil application accessors = %q, %q, %q", nilApp.Name(), nilApp.Source(), nilApp.String())
	}
	if err := nilApp.Install(); err == nil {
		t.Fatal("nil application Install() error = nil, want error")
	}
}

func replaceInstallers(t *testing.T, repoFn, aurFn func(context.Context, string, io.Writer, io.Writer) error) {
	t.Helper()
	oldRepo, oldAUR := ensureRepo, ensureAUR
	t.Cleanup(func() { ensureRepo, ensureAUR = oldRepo, oldAUR })
	ensureRepo, ensureAUR = repoFn, aurFn
}

func TestInstallDispatchesBySourceAndPassesWriters(t *testing.T) {
	var repoName, aurName string
	var repoOut, repoErr, aurOut, aurErr io.Writer
	replaceInstallers(t, func(_ context.Context, name string, stdout, stderr io.Writer) error {
		repoName, repoOut, repoErr = name, stdout, stderr
		return nil
	}, func(_ context.Context, name string, stdout, stderr io.Writer) error {
		aurName, aurOut, aurErr = name, stdout, stderr
		return nil
	})

	var out, errOut bytes.Buffer
	if err := App("jq").InstallContext(context.Background(), WithOutput(&out, &errOut)); err != nil {
		t.Fatalf("repository InstallContext() error: %v", err)
	}
	if repoName != "jq" {
		t.Fatalf("repository installer got %q, want jq", repoName)
	}
	if repoOut != &out || repoErr != &errOut {
		t.Fatal("repository installer did not receive the configured writers")
	}

	var aurOutBuf, aurErrBuf bytes.Buffer
	if err := AUR("paru").InstallContext(context.Background(), WithOutput(&aurOutBuf, &aurErrBuf)); err != nil {
		t.Fatalf("AUR InstallContext() error: %v", err)
	}
	if aurName != "paru" {
		t.Fatalf("AUR installer got %q, want paru", aurName)
	}
	if aurOut != &aurOutBuf || aurErr != &aurErrBuf {
		t.Fatal("AUR installer did not receive the configured writers")
	}
}

func TestInstallWrapsErrors(t *testing.T) {
	sentinel := errors.New("backend exploded")
	replaceInstallers(t, func(context.Context, string, io.Writer, io.Writer) error {
		return sentinel
	}, nil)

	err := App("jq").Install()
	if !errors.Is(err, sentinel) {
		t.Fatalf("Install() error = %v, want wrapped sentinel", err)
	}
	if !strings.Contains(err.Error(), "repo/jq") {
		t.Fatalf("Install() error %q does not name the package", err)
	}
}

func TestInstallRejectsInvalidNamesAndContexts(t *testing.T) {
	var called atomic.Bool
	replaceInstallers(t, func(context.Context, string, io.Writer, io.Writer) error {
		called.Store(true)
		return nil
	}, func(context.Context, string, io.Writer, io.Writer) error {
		called.Store(true)
		return nil
	})

	for _, name := range []string{"", "-Syu", "foo bar", "foo=bar", "../etc", "foo/bar"} {
		if err := App(name).Install(); err == nil {
			t.Errorf("App(%q).Install() error = nil, want validation error", name)
		}
	}
	if called.Load() {
		t.Fatal("installer was called for invalid package names")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := App("jq").InstallContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("InstallContext with canceled context = %v, want context.Canceled", err)
	}
	if called.Load() {
		t.Fatal("installer was called with a canceled context")
	}
}

func TestInstallCallsAreSerialized(t *testing.T) {
	var active, maxActive atomic.Int32
	started := make(chan struct{})
	var startOnce sync.Once
	replaceInstallers(t, func(context.Context, string, io.Writer, io.Writer) error {
		current := active.Add(1)
		for {
			old := maxActive.Load()
			if current <= old || maxActive.CompareAndSwap(old, current) {
				break
			}
		}
		startOnce.Do(func() { close(started) })
		time.Sleep(10 * time.Millisecond)
		active.Add(-1)
		return nil
	}, nil)

	var wg sync.WaitGroup
	for _, name := range []string{"jq", "firefox", "neovim", "git"} {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			if err := App(name).Install(); err != nil {
				t.Errorf("App(%q).Install() error: %v", name, err)
			}
		}(name)
	}
	<-started
	wg.Wait()
	if got := maxActive.Load(); got != 1 {
		t.Fatalf("maximum concurrent installers = %d, want 1", got)
	}
}
