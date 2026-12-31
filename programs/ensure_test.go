package programs

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pirST/archconf"
)

func TestEnsureRunsForUpToDatePackage(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
	h.repo.installed["jq"] = "1.0-1"
	App("jq").Ensure(h.recordingHook("hook:ensure:jq", nil))

	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if got, want := strings.Join(h.calls, "|"), "hook:ensure:jq"; got != want {
		t.Fatalf("calls = %q, want %q", got, want)
	}
	if strings.Contains(out.String(), "Nothing to do") {
		t.Fatalf("Ensure hook was treated as nothing to do:\n%s", out.String())
	}
	for _, want := range []string{"Update plan:", "Hook:", `run "repo/jq: Ensure"`, "Update complete."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout missing %q:\n%s", want, out.String())
		}
	}
	if !strings.Contains(errOut.String(), "jq is up to date -- skipping") {
		t.Fatalf("stderr = %q, want up-to-date warning", errOut.String())
	}
}

func TestEnsureRunsAfterPackageInstall(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
	jq := App("jq")
	jq.PreInstall(h.recordingHook("hook:pre:jq", nil))
	jq.PostInstall(h.recordingHook("hook:post:jq", nil))
	jq.Ensure(h.recordingHook("hook:ensure:jq", nil))

	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := []string{
		"hook:pre:jq",
		"runRoot:pacman:-S --noconfirm --needed jq",
		"hook:post:jq",
		"hook:ensure:jq",
	}
	if got := h.calls; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	for _, want := range []string{"Repository packages:", "Hook:", `run "repo/jq: Ensure"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout missing %q:\n%s", want, out.String())
		}
	}
}

func TestEnsureNotRunWhenPackageInstallFails(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
	h.runRootErr = errors.New("pacman failed")
	App("jq").Ensure(h.recordingHook("hook:ensure:jq", nil))

	var out, errOut bytes.Buffer
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut})
	if err == nil || !strings.Contains(err.Error(), "pacman failed") {
		t.Fatalf("Run() error = %v, want pacman failure", err)
	}
	if got := strings.Join(h.calls, "|"); got != "runRoot:pacman:-S --noconfirm --needed jq" {
		t.Fatalf("calls = %q, Ensure must not run after a failed install", got)
	}
	if strings.Contains(out.String(), "Update complete.") {
		t.Fatalf("success message printed after failure:\n%s", out.String())
	}
}

func TestEnsureSkippedOnDryRun(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
	App("jq").Ensure(h.recordingHook("hook:ensure:jq", nil))

	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{DryRun: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if len(h.calls) != 0 {
		t.Fatalf("dry-run performed work: %v", h.calls)
	}
	for _, want := range []string{"Update plan:", "Repository packages:", `run "repo/jq: Ensure"`, "Dry run: no changes were applied."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout missing %q:\n%s", want, out.String())
		}
	}
}

func TestEnsureRunsWithNoUpgradeAndCondition(t *testing.T) {
	t.Run("no-upgrade", func(t *testing.T) {
		cleanQueue(t)
		h := newTestHooks(t)
		h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "2.0-1", Repo: "extra"}}
		h.repo.installed["jq"] = "1.0-1"
		App("jq").Ensure(h.recordingHook("hook:ensure:jq", nil))

		var out, errOut bytes.Buffer
		if err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoUpgrade: true, NoRefresh: true, Stdout: &out, Stderr: &errOut}); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if got := strings.Join(h.calls, "|"); got != "hook:ensure:jq" {
			t.Fatalf("calls = %q, want only Ensure", got)
		}
		if !strings.Contains(out.String(), "Update complete.") {
			t.Fatalf("stdout = %q", out.String())
		}
	})

	t.Run("condition false", func(t *testing.T) {
		cleanQueue(t)
		h := newTestHooks(t)
		h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
		h.repo.installed["jq"] = "1.0-1"
		App("jq").Ensure(h.recordingHook("hook:ensure:jq", nil),
			archconf.WithCondition(func(context.Context) (bool, error) { return false, nil }))

		var out, errOut bytes.Buffer
		if err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut}); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if len(h.calls) != 0 {
			t.Fatalf("Ensure ran despite a false condition: %v", h.calls)
		}
		for _, want := range []string{`run "repo/jq: Ensure"`, "runs only if its condition is met"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("stdout missing %q:\n%s", want, out.String())
			}
		}
	})
}

func TestEnsureRetriesAfterFailure(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
	h.repo.installed["jq"] = "1.0-1"
	boom := errors.New("configuration failed")

	App("jq").Ensure(func(context.Context) error {
		h.record("hook:ensure:jq")
		return boom
	})
	var out, errOut bytes.Buffer
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut})
	if err == nil || !errors.Is(err, boom) {
		t.Fatalf("first Run() error = %v, want hook error", err)
	}
	if got := strings.Join(h.calls, "|"); got != "hook:ensure:jq" {
		t.Fatalf("first calls = %q", got)
	}

	resetInstallQueue()
	App("jq").Ensure(h.recordingHook("hook:ensure:jq", nil))
	out.Reset()
	errOut.Reset()
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("second Run() error: %v", err)
	}
	if got, want := strings.Join(h.calls, "|"), "hook:ensure:jq|hook:ensure:jq"; got != want {
		t.Fatalf("calls = %q, want %q", got, want)
	}
}

func TestEnsureOnPackagesCollectionAndCustomName(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
	h.repo.targets["neovim"] = []repoPkg{{Name: "neovim", Version: "1.0-1", Repo: "extra"}}
	h.repo.installed["jq"] = "1.0-1"
	h.repo.installed["neovim"] = "1.0-1"

	Apps("jq", "neovim").Ensure(h.recordingHook("hook:ensure", nil))
	App("jq").Ensure(h.recordingHook("hook:custom", nil), archconf.WithName("custom jq setup"))

	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if got, want := strings.Join(h.calls, "|"), "hook:ensure|hook:ensure|hook:custom"; got != want {
		t.Fatalf("calls = %q, want %q", got, want)
	}
	for _, want := range []string{
		`run "repo/jq: Ensure"`,
		`run "repo/neovim: Ensure"`,
		`run "custom jq setup"`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout missing %q:\n%s", want, out.String())
		}
	}
}

func TestEnsureForUpToDateAURPackage(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	h.repo.installed["app"] = "2.0-1"
	h.client = newFakeAUR(aurPkg("app", "2.0-1", "app", nil, nil, nil))
	AUR("app").Ensure(h.recordingHook("hook:ensure:app", nil))

	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if got, want := strings.Join(h.calls, "|"), "hook:ensure:app"; got != want {
		t.Fatalf("calls = %q, want %q", got, want)
	}
	for _, want := range []string{`run "aur/app: Ensure"`, "Update complete."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout missing %q:\n%s", want, out.String())
		}
	}
}

func TestEnsureRootPlanAndValidation(t *testing.T) {
	t.Run("root plan", func(t *testing.T) {
		cleanQueue(t)
		h := newTestHooks(t)
		h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
		h.repo.installed["jq"] = "1.0-1"
		App("jq").Ensure(h.recordingHook("hook:ensure:jq", nil), archconf.WithRoot())

		var out, errOut bytes.Buffer
		if err := archconf.Run(context.Background(), archconf.Options{DryRun: true, Stdout: &out, Stderr: &errOut}); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		for _, want := range []string{`run "repo/jq: Ensure"`, "requires root (sudo)"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("stdout missing %q:\n%s", want, out.String())
			}
		}
	})

	t.Run("nil function", func(t *testing.T) {
		cleanQueue(t)
		h := newTestHooks(t)
		App("jq").Ensure(nil, archconf.WithName("bad ensure"))
		var out, errOut bytes.Buffer
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, NoRefresh: true, Stdout: &out, Stderr: &errOut})
		if err == nil || !strings.Contains(err.Error(), "has no function") {
			t.Fatalf("Run() error = %v, want hook validation error", err)
		}
		if h.catalogOpens != 0 || len(h.calls) != 0 {
			t.Fatalf("invalid hook opened catalog or performed work: catalog=%d calls=%v", h.catalogOpens, h.calls)
		}
	})
}
