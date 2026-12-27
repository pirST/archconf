package aur

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

type libraryHooks struct {
	calls      []string
	runRoots   [][]string
	runErr     error
	prepareErr error
	buildErr   error
	onRoot     func(args []string)
}

// useLibraryHooks wires the library path with fake repositories, AUR data,
// tools and build steps. The returned calls record pacman invocations and
// AUR build steps in order.
func useLibraryHooks(t *testing.T, repo *fakeRepo, client *fakeAUR, euidValue int) *libraryHooks {
	t.Helper()
	newCLIHooks(t, cliHooks{repo: repo, client: client, euid: euidValue})

	h := &libraryHooks{}
	oldRunRoot, oldPrepare, oldBuild := runRoot, prepareBuildUnit, buildPreparedUnit
	t.Cleanup(func() {
		runRoot, prepareBuildUnit, buildPreparedUnit = oldRunRoot, oldPrepare, oldBuild
	})

	runRoot = func(_ context.Context, name string, args []string, _, _ io.Writer) error {
		h.calls = append(h.calls, name+":"+strings.Join(args, " "))
		h.runRoots = append(h.runRoots, append([]string(nil), args...))
		if h.onRoot != nil {
			h.onRoot(args)
		}
		return h.runErr
	}
	prepareBuildUnit = func(root string, unit buildUnit, _ io.Reader, _, _ io.Writer) (string, string, error) {
		h.calls = append(h.calls, "prepare:"+unit.Base)
		if h.prepareErr != nil {
			return "", "", h.prepareErr
		}
		return filepath.Join(root, unit.Base), filepath.Join(root, unit.Base+"-packages"), nil
	}
	buildPreparedUnit = func(_ string, outDir string, unit buildUnit, _ repoCatalog, _ io.Reader, _, _ io.Writer) ([]string, error) {
		h.calls = append(h.calls, "build:"+unit.Base)
		if h.buildErr != nil {
			return nil, h.buildErr
		}
		return []string{filepath.Join(outDir, unit.Base+".pkg.tar.zst")}, nil
	}
	return h
}

func TestEnsureAURForcesAURBuildsAndInstallsWithPacmanIdempotently(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	repo := newFakeRepo()
	repo.targets["app"] = []repoPkg{{Name: "app", Version: "9.0-1", Repo: "extra"}}
	repo.sync["libfoo"] = repoPkg{Name: "libfoo", Version: "1.0-1", Repo: "extra"}
	client := newFakeAUR(aurPkg("app", "2.0-1", "app", []string{"libfoo"}, nil, nil))
	h := useLibraryHooks(t, repo, client, 1000)

	// Simulate real package installation so the second call can observe it.
	h.onRoot = func(args []string) {
		switch {
		case len(args) > 0 && args[0] == "-S":
			repo.installed["libfoo"] = "1.0-1"
		case len(args) > 0 && args[0] == "-U":
			repo.installed["app"] = "2.0-1"
		}
	}

	var out, errOut bytes.Buffer
	if err := Ensure(context.Background(), "app", &out, &errOut); err != nil {
		t.Fatalf("Ensure() error: %v", err)
	}
	if len(h.calls) != 5 {
		t.Fatalf("calls = %v, want 5 calls", h.calls)
	}
	for i, want := range []string{
		"pacman:-Sw --noconfirm --needed libfoo",
		"prepare:app",
		"pacman:-S --noconfirm --needed libfoo",
		"build:app",
	} {
		if h.calls[i] != want {
			t.Errorf("call %d = %q, want %q", i, h.calls[i], want)
		}
	}
	if !strings.HasPrefix(h.calls[4], "pacman:-U --noconfirm ") || !strings.HasSuffix(h.calls[4], "app.pkg.tar.zst") {
		t.Fatalf("final install call = %q", h.calls[4])
	}
	if repo.installed["app"] != "2.0-1" {
		t.Fatalf("installed AUR version = %q, want 2.0-1", repo.installed["app"])
	}
	if repo.installed["libfoo"] != "1.0-1" {
		t.Fatalf("installed repository dependency = %q, want 1.0-1", repo.installed["libfoo"])
	}

	// The second call must be a no-op: no resolver apply, no builds, no sudo.
	before := len(h.calls)
	if err := Ensure(context.Background(), "app", &out, &errOut); err != nil {
		t.Fatalf("second Ensure() error: %v", err)
	}
	if len(h.calls) != before {
		t.Fatalf("second Ensure() performed work: %v", h.calls[before:])
	}
}

func TestEnsureAURRefusesRoot(t *testing.T) {
	repo := newFakeRepo()
	// newCLIHooks tracks whether the backend was opened.
	hooks := newCLIHooks(t, cliHooks{repo: repo, client: newFakeAUR(), euid: 0})
	oldRunRoot := runRoot
	t.Cleanup(func() { runRoot = oldRunRoot })
	runRoot = func(context.Context, string, []string, io.Writer, io.Writer) error {
		t.Fatal("runRoot called for a root AUR install")
		return nil
	}

	var out, errOut bytes.Buffer
	err := Ensure(context.Background(), "paru", &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "do not run as root") {
		t.Fatalf("Ensure() error = %v, want root refusal", err)
	}
	if hooks.opened {
		t.Fatal("backend was opened even though AUR installation as root was refused")
	}
}

func TestEnsureAURBuildFailureIsReturned(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	repo := newFakeRepo()
	client := newFakeAUR(aurPkg("app", "1.0-1", "app", nil, nil, nil))
	h := useLibraryHooks(t, repo, client, 1000)
	h.buildErr = errors.New("make failed")

	var out, errOut bytes.Buffer
	err := Ensure(context.Background(), "app", &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "make failed") {
		t.Fatalf("Ensure() error = %v, want build failure", err)
	}
	for _, call := range h.calls {
		if strings.HasPrefix(call, "pacman:-U") {
			t.Fatalf("install ran after a build failure: %v", h.calls)
		}
	}
}

func TestEnsureAURCanceledContext(t *testing.T) {
	repo := newFakeRepo()
	hooks := newCLIHooks(t, cliHooks{repo: repo, client: newFakeAUR(), euid: 1000})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := Ensure(ctx, "paru", nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Ensure() error = %v, want context.Canceled", err)
	}
	if hooks.opened {
		t.Fatal("backend was opened for a canceled context")
	}
}

func TestResolveForcedAURIgnoresRepositoryTarget(t *testing.T) {
	repo := newFakeRepo()
	repo.targets["app"] = []repoPkg{{Name: "app", Version: "9.0-1", Repo: "extra"}}
	client := newFakeAUR(aurPkg("app", "2.0-1", "app", nil, nil, nil))

	var stderr bytes.Buffer
	r := newResolver(context.Background(), repo, client, &stderr)
	r.forceAUR = true
	p, err := r.resolve([]string{"app"})
	if err != nil {
		t.Fatalf("resolve() error: %v", err)
	}
	if got := len(p.Targets); got != 1 {
		t.Fatalf("targets = %d, want 1", got)
	}
	if p.Targets[0].Source != sourceAUR || p.Targets[0].Version != "2.0-1" {
		t.Fatalf("target = %+v, want AUR version 2.0-1", p.Targets[0])
	}
}
