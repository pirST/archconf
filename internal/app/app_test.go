package app

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

type fakeBackend struct {
	plan        *plan
	planErr     error
	installErr  error
	prefetchErr error
	targets     []string
	installed   bool
	prefetched  bool
	closed      bool
}

func (f *fakeBackend) Plan(targets []string) (*plan, error) {
	f.targets = append([]string(nil), targets...)
	return f.plan, f.planErr
}

func (f *fakeBackend) Install(*plan) error {
	f.installed = true
	return f.installErr
}

func (f *fakeBackend) Prefetch(*plan) error {
	f.prefetched = true
	return f.prefetchErr
}

func (f *fakeBackend) Close() error {
	f.closed = true
	return nil
}

type testHooks struct {
	be          *fakeBackend
	openErr     error
	euid        int
	elevated    bool
	elevTargets []string
	elevCode    int
	opened      bool
}

func newHooks(t *testing.T, h testHooks) *testHooks {
	t.Helper()
	oldOpen, oldEuid, oldElevate := openBackend, euid, elevate
	t.Cleanup(func() {
		openBackend, euid, elevate = oldOpen, oldEuid, oldElevate
	})

	openBackend = func(io.Writer) (backend, error) {
		h.opened = true
		if h.openErr != nil {
			return nil, h.openErr
		}
		return h.be, nil
	}
	euid = func() int { return h.euid }
	elevate = func(targets []string, _ io.Reader, _, _ io.Writer) int {
		h.elevated = true
		h.elevTargets = append([]string(nil), targets...)
		return h.elevCode
	}
	return &h
}

func testPlan() *plan {
	return &plan{
		targets: []pkgInfo{
			{Name: "firefox", Version: "149.0-1", Repo: "extra", Size: 80 << 20, ISize: 250 << 20},
		},
		deps: []pkgInfo{
			{Name: "cairo", Version: "1.18.0-1", Repo: "extra", Size: 5 << 20, ISize: 20 << 20},
			{Name: "glibc", Version: "2.42-1", Repo: "core", Size: 10 << 20, ISize: 100 << 20},
		},
	}
}

func TestModuleHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run([]string{"--help"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if !strings.Contains(out.String(), "archconf app install") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestModuleNoCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run(nil, nil, &out, &errOut); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "Usage:") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestUnknownCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run([]string{"frobnicate"}, nil, &out, &errOut); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "unknown command") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestInstallHelp(t *testing.T) {
	for _, command := range []string{"install", "i"} {
		var out, errOut bytes.Buffer
		if code := Run([]string{command, "--help"}, nil, &out, &errOut); code != 0 {
			t.Fatalf("%s --help: exit code = %d, want 0", command, code)
		}
		if !strings.Contains(errOut.String(), "archconf app install") {
			t.Fatalf("%s --help: stderr = %q", command, errOut.String())
		}
	}
}

func TestInstallNoPackages(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run([]string{"install"}, nil, &out, &errOut); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "Usage:") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestUnknownOption(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run([]string{"install", "firefox", "--bogus"}, nil, &out, &errOut); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "unknown option") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestInstallAsRoot(t *testing.T) {
	be := &fakeBackend{plan: testPlan()}
	h := newHooks(t, testHooks{be: be, euid: 0})
	var out, errOut bytes.Buffer

	code := install([]string{"firefox"}, strings.NewReader("y\n"), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0, stderr: %s", code, errOut.String())
	}
	if !be.installed {
		t.Fatal("Install was not called")
	}
	if !be.closed {
		t.Fatal("backend was not closed")
	}
	if h.elevated {
		t.Fatal("sudo should not be used when already root")
	}
	if got := strings.Join(be.targets, " "); got != "firefox" {
		t.Fatalf("targets = %q", got)
	}

	for _, want := range []string{
		"Targets (1):",
		"extra/firefox 149.0-1",
		"Dependencies (2):",
		"core/glibc 2.42-1",
		"extra/cairo 1.18.0-1",
		"Total download size:",
		"Proceed with installation? [Y/n]",
		"Installation complete.",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout does not contain %q:\n%s", want, out.String())
		}
	}
}

func TestInstallDeclined(t *testing.T) {
	be := &fakeBackend{plan: testPlan()}
	newHooks(t, testHooks{be: be, euid: 0})
	var out, errOut bytes.Buffer

	code := install([]string{"firefox"}, strings.NewReader("n\n"), &out, &errOut)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if be.installed {
		t.Fatal("Install must not be called after declining")
	}
	if !be.closed {
		t.Fatal("backend was not closed")
	}
	if !strings.Contains(out.String(), "Installation cancelled.") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestInstallNoconfirm(t *testing.T) {
	be := &fakeBackend{plan: testPlan()}
	newHooks(t, testHooks{be: be, euid: 0})
	var out, errOut bytes.Buffer

	code := install([]string{"-n", "firefox"}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0, stderr: %s", code, errOut.String())
	}
	if !be.installed {
		t.Fatal("Install was not called")
	}
	if strings.Contains(out.String(), "Proceed with installation?") {
		t.Fatalf("noconfirm still prompted:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Targets (1):") {
		t.Fatalf("plan was not printed:\n%s", out.String())
	}
}

func TestInstallNonRootElevates(t *testing.T) {
	be := &fakeBackend{plan: testPlan()}
	h := newHooks(t, testHooks{be: be, euid: 1000, elevCode: 0})
	var out, errOut bytes.Buffer

	code := install([]string{"firefox", "neovim"}, strings.NewReader("y\n"), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0, stderr: %s", code, errOut.String())
	}
	if !h.elevated {
		t.Fatal("sudo re-execution was not requested")
	}
	if got := strings.Join(h.elevTargets, " "); got != "firefox neovim" {
		t.Fatalf("elevated targets = %q", got)
	}
	if be.installed {
		t.Fatal("Install must not run as a regular user")
	}
	if !be.closed {
		t.Fatal("read-only backend was not closed before sudo")
	}
	if !strings.Contains(out.String(), "Dependencies (2):") {
		t.Fatalf("plan was not printed before sudo:\n%s", out.String())
	}
}

func TestInstallNonRootNoconfirm(t *testing.T) {
	be := &fakeBackend{plan: testPlan()}
	h := newHooks(t, testHooks{be: be, euid: 1000})
	var out, errOut bytes.Buffer

	code := install([]string{"--noconfirm", "firefox"}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0, stderr: %s", code, errOut.String())
	}
	if !h.elevated || be.installed {
		t.Fatalf("elevated = %v, installed = %v; want elevated without local install", h.elevated, be.installed)
	}
	if strings.Contains(out.String(), "Proceed with installation?") {
		t.Fatalf("noconfirm still prompted:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Targets (1):") {
		t.Fatalf("plan was not printed:\n%s", out.String())
	}
}

func TestInstallElevateFailureCode(t *testing.T) {
	be := &fakeBackend{plan: testPlan()}
	h := newHooks(t, testHooks{be: be, euid: 1000, elevCode: 13})
	var out, errOut bytes.Buffer

	if code := install([]string{"firefox"}, strings.NewReader("y\n"), &out, &errOut); code != 13 {
		t.Fatalf("exit code = %d, want 13", code)
	}
	if !h.elevated {
		t.Fatal("sudo re-execution was not requested")
	}
}

func TestInstallApplyRequiresRoot(t *testing.T) {
	be := &fakeBackend{plan: testPlan()}
	h := newHooks(t, testHooks{be: be, euid: 1000})
	var out, errOut bytes.Buffer

	code := install([]string{"--apply", "firefox"}, strings.NewReader(""), &out, &errOut)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if h.opened {
		t.Fatal("backend must not be opened for a rejected --apply")
	}
	if !strings.Contains(errOut.String(), "requires root") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestInstallApplySkipsPrompt(t *testing.T) {
	be := &fakeBackend{plan: testPlan()}
	newHooks(t, testHooks{be: be, euid: 0})
	var out, errOut bytes.Buffer

	code := install([]string{"--apply", "firefox"}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0, stderr: %s", code, errOut.String())
	}
	if !be.installed {
		t.Fatal("Install was not called")
	}
	if strings.Contains(out.String(), "Targets (1):") || strings.Contains(out.String(), "Proceed with installation?") {
		t.Fatalf("--apply must not print the plan or prompt:\n%s", out.String())
	}
	if strings.Contains(out.String(), "Installation complete.") {
		t.Fatalf("--apply must not print the completion message:\n%s", out.String())
	}
}

func TestPrefetchRequiresRoot(t *testing.T) {
	be := &fakeBackend{plan: testPlan()}
	h := newHooks(t, testHooks{be: be, euid: 1000})
	var out, errOut bytes.Buffer

	code := install([]string{"--prefetch", "firefox"}, strings.NewReader(""), &out, &errOut)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if h.opened {
		t.Fatal("backend must not be opened when prefetch is rejected")
	}
	if !strings.Contains(errOut.String(), "--prefetch requires root") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestPrefetchSkipsPlanPromptAndInstall(t *testing.T) {
	be := &fakeBackend{plan: testPlan()}
	newHooks(t, testHooks{be: be, euid: 0})
	var out, errOut bytes.Buffer

	code := install([]string{"--prefetch", "firefox"}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0, stderr: %s", code, errOut.String())
	}
	if !be.prefetched {
		t.Fatal("Prefetch was not called")
	}
	if be.installed {
		t.Fatal("Install must not be called in prefetch mode")
	}
	if !be.closed {
		t.Fatal("backend was not closed")
	}
	for _, unwanted := range []string{"Targets (1):", "Proceed with installation?", "Installation complete."} {
		if strings.Contains(out.String(), unwanted) {
			t.Fatalf("prefetch mode printed %q:\n%s", unwanted, out.String())
		}
	}
}

func TestPrefetchError(t *testing.T) {
	be := &fakeBackend{plan: testPlan(), prefetchErr: errors.New("download failed")}
	newHooks(t, testHooks{be: be, euid: 0})
	var out, errOut bytes.Buffer

	code := install([]string{"--prefetch", "firefox"}, strings.NewReader(""), &out, &errOut)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if be.installed {
		t.Fatal("Install must not be called after a prefetch error")
	}
	if !strings.Contains(errOut.String(), "download failed") {
		t.Fatalf("stderr = %q", errOut.String())
	}
	if strings.Contains(out.String(), "Installation complete.") {
		t.Fatalf("success message printed after prefetch failure:\n%s", out.String())
	}
}

func TestApplyAndPrefetchConflict(t *testing.T) {
	be := &fakeBackend{plan: testPlan()}
	h := newHooks(t, testHooks{be: be, euid: 0})
	var out, errOut bytes.Buffer

	code := install([]string{"--apply", "--prefetch", "firefox"}, strings.NewReader(""), &out, &errOut)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if h.opened {
		t.Fatal("backend must not be opened for conflicting flags")
	}
}

func TestInstallEmptyPlan(t *testing.T) {
	be := &fakeBackend{plan: &plan{}}
	newHooks(t, testHooks{be: be, euid: 0})
	var out, errOut bytes.Buffer

	code := install([]string{"firefox"}, strings.NewReader("y\n"), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if be.installed {
		t.Fatal("Install must not be called for an empty plan")
	}
	if !be.closed {
		t.Fatal("backend was not closed")
	}
	if strings.Contains(out.String(), "Proceed with installation?") {
		t.Fatalf("empty plan must not prompt:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Nothing to do") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestInstallPlanError(t *testing.T) {
	be := &fakeBackend{planErr: errors.New("cannot resolve dependencies: boom")}
	newHooks(t, testHooks{be: be, euid: 0})
	var out, errOut bytes.Buffer

	code := install([]string{"firefox"}, strings.NewReader("y\n"), &out, &errOut)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if be.installed {
		t.Fatal("Install must not be called after a plan error")
	}
	if !be.closed {
		t.Fatal("backend was not closed")
	}
	if !strings.Contains(errOut.String(), "boom") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestInstallBackendError(t *testing.T) {
	h := newHooks(t, testHooks{openErr: errors.New("no libalpm"), euid: 0})
	var out, errOut bytes.Buffer

	code := install([]string{"firefox"}, strings.NewReader("y\n"), &out, &errOut)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "no libalpm") {
		t.Fatalf("stderr = %q", errOut.String())
	}
	if h.elevated {
		t.Fatal("sudo must not be used when the backend cannot be opened")
	}
}

func TestInstallError(t *testing.T) {
	be := &fakeBackend{plan: testPlan(), installErr: errors.New("disk full")}
	newHooks(t, testHooks{be: be, euid: 0})
	var out, errOut bytes.Buffer

	code := install([]string{"-n", "firefox"}, strings.NewReader(""), &out, &errOut)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "disk full") {
		t.Fatalf("stderr = %q", errOut.String())
	}
	if strings.Contains(out.String(), "Installation complete.") {
		t.Fatalf("success message printed after failure:\n%s", out.String())
	}
}

func TestSudoArgs(t *testing.T) {
	got := strings.Join(sudoArgs("/usr/bin/archconf", []string{"firefox", "neovim"}), " ")
	want := "-- /usr/bin/archconf app install --apply firefox neovim"
	if got != want {
		t.Fatalf("sudoArgs = %q, want %q", got, want)
	}
}

func TestPrintPlan(t *testing.T) {
	var buf bytes.Buffer
	printPlan(&buf, testPlan())
	got := buf.String()
	for _, want := range []string{
		"Targets (1):",
		"  extra/firefox 149.0-1",
		"Dependencies (2):",
		"  extra/cairo 1.18.0-1",
		"  core/glibc 2.42-1",
		"Total download size: 95.00 MiB",
		"Total installed size: 370.00 MiB",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output does not contain %q:\n%s", want, got)
		}
	}
}

func TestPrintPlanNoDependencies(t *testing.T) {
	var buf bytes.Buffer
	printPlan(&buf, &plan{targets: []pkgInfo{{Name: "neovim", Version: "0.11.0-1", Repo: "extra", Size: 10, ISize: 20}}})
	got := buf.String()
	for _, want := range []string{
		"Targets (1):",
		"  extra/neovim 0.11.0-1",
		"Dependencies: none",
		"Total download size: 10 B",
		"Total installed size: 20 B",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output does not contain %q:\n%s", want, got)
		}
	}
}
