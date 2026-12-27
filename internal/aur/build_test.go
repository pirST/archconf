package aur

import (
	"bytes"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

type applyHooks struct {
	calls      []string
	sudoCalls  [][]string
	sudoCode   int
	prepareErr error
	buildErr   error
}

func useApplyHooks(t *testing.T, h *applyHooks) *applyHooks {
	t.Helper()
	oldSudo, oldPrepare, oldBuild := runSudo, prepareBuildUnit, buildPreparedUnit
	t.Cleanup(func() {
		runSudo, prepareBuildUnit, buildPreparedUnit = oldSudo, oldPrepare, oldBuild
	})

	runSudo = func(args []string, _ io.Reader, _, _ io.Writer) int {
		h.calls = append(h.calls, "sudo:"+strings.Join(args, " "))
		h.sudoCalls = append(h.sudoCalls, append([]string(nil), args...))
		return h.sudoCode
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

func applyTestPlan(units ...buildUnit) *plan {
	p := &plan{
		Targets:      make([]*pkg, 0),
		Dependencies: []*pkg{{Name: "libfoo", Version: "1.0-1", Repo: "extra", Source: sourceRepo}},
		BuildOrder:   units,
	}
	for _, unit := range units {
		for _, name := range unit.Names {
			p.Targets = append(p.Targets, &pkg{Name: name, Source: sourceAUR, Base: unit.Base})
		}
	}
	return p
}

func TestApplyPrefetchesBeforeInstallAndBuild(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := useApplyHooks(t, &applyHooks{})
	p := applyTestPlan(buildUnit{Base: "app", Names: []string{"app"}})
	var stdout, stderr bytes.Buffer

	if err := p.apply(nil, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("apply() error: %v", err)
	}

	want := []string{
		"sudo:app install --prefetch libfoo",
		"prepare:app",
		"sudo:app install --apply libfoo",
		"build:app",
	}
	if len(h.calls) != len(want)+1 {
		t.Fatalf("calls = %v", h.calls)
	}
	for i, call := range want {
		if h.calls[i] != call {
			t.Fatalf("call %d = %q, want %q (all: %v)", i, h.calls[i], call, h.calls)
		}
	}
	if last := h.calls[len(want)]; !strings.HasPrefix(last, "sudo:aur install-files ") {
		t.Fatalf("last call = %q, want sudo aur install-files", last)
	}
	if got := strings.Join(h.sudoCalls[0], " "); got != "app install --prefetch libfoo" {
		t.Fatalf("prefetch args = %q", got)
	}
	if got := strings.Join(h.sudoCalls[1], " "); got != "app install --apply libfoo" {
		t.Fatalf("repo install args = %q", got)
	}
	if !strings.Contains(stderr.String(), "Downloading repository packages") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestApplyRepoOnlySkipsPrefetch(t *testing.T) {
	h := useApplyHooks(t, &applyHooks{})
	p := applyTestPlan()
	var stdout, stderr bytes.Buffer

	if err := p.apply(nil, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("apply() error: %v", err)
	}
	if got := strings.Join(h.calls, "|"); got != "sudo:app install --apply libfoo" {
		t.Fatalf("calls = %q", got)
	}
}

func TestApplyStopsWhenRepoPrefetchFails(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := useApplyHooks(t, &applyHooks{sudoCode: 7})
	p := applyTestPlan(buildUnit{Base: "app", Names: []string{"app"}})
	var stdout, stderr bytes.Buffer

	err := p.apply(nil, strings.NewReader(""), &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "downloading repository packages failed (exit code 7)") {
		t.Fatalf("apply() error = %v", err)
	}
	if got := strings.Join(h.calls, "|"); got != "sudo:app install --prefetch libfoo" {
		t.Fatalf("calls = %q, want only prefetch", got)
	}
}

func TestApplyStopsWhenSourceFetchFails(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := useApplyHooks(t, &applyHooks{prepareErr: errors.New("git clone failed")})
	p := applyTestPlan(buildUnit{Base: "app", Names: []string{"app"}})
	var stdout, stderr bytes.Buffer

	err := p.apply(nil, strings.NewReader(""), &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "git clone failed") {
		t.Fatalf("apply() error = %v", err)
	}
	want := []string{
		"sudo:app install --prefetch libfoo",
		"prepare:app",
	}
	if got := strings.Join(h.calls, "|"); got != strings.Join(want, "|") {
		t.Fatalf("calls = %q, want %v", got, want)
	}
	if !strings.Contains(stderr.String(), "build files kept") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestApplyStopsWhenBuildFails(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := useApplyHooks(t, &applyHooks{buildErr: errors.New("build failed")})
	p := applyTestPlan(buildUnit{Base: "app", Names: []string{"app"}})
	var stdout, stderr bytes.Buffer

	err := p.apply(nil, strings.NewReader(""), &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "build failed") {
		t.Fatalf("apply() error = %v", err)
	}
	for _, call := range h.calls {
		if strings.HasPrefix(call, "sudo:aur install-files") {
			t.Fatalf("packages were installed after a failed build: %v", h.calls)
		}
	}
}

func TestApplyInstallsBuildUnitsInOrder(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	h := useApplyHooks(t, &applyHooks{})
	p := applyTestPlan(
		buildUnit{Base: "first", Names: []string{"first"}},
		buildUnit{Base: "second", Names: []string{"second"}},
	)
	var stdout, stderr bytes.Buffer

	if err := p.apply(nil, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("apply() error: %v", err)
	}

	want := []string{
		"sudo:app install --prefetch libfoo",
		"prepare:first",
		"prepare:second",
		"sudo:app install --apply libfoo",
		"build:first",
	}
	if len(h.calls) != 8 {
		t.Fatalf("calls = %v", h.calls)
	}
	for i, call := range want {
		if h.calls[i] != call {
			t.Fatalf("call %d = %q, want %q (all: %v)", i, h.calls[i], call, h.calls)
		}
	}
	if !strings.HasPrefix(h.calls[5], "sudo:aur install-files ") {
		t.Fatalf("call 5 = %q, want install-files", h.calls[5])
	}
	if h.calls[6] != "build:second" {
		t.Fatalf("call 6 = %q, want build:second", h.calls[6])
	}
	if !strings.HasPrefix(h.calls[7], "sudo:aur install-files ") {
		t.Fatalf("call 7 = %q, want install-files", h.calls[7])
	}
}
