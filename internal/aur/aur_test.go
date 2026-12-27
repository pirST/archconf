package aur

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

type cliHooks struct {
	repo      repoCatalog
	openErr   error
	client    aurClient
	clientErr error
	euid      int
	sudoCalls [][]string
	sudoCode  int
	opened    bool
}

func newCLIHooks(t *testing.T, h cliHooks) *cliHooks {
	t.Helper()
	oldEuid, oldOpen, oldClient, oldSudo, oldLookPath := euid, openCatalog, newAURClient, runSudo, lookPath
	t.Cleanup(func() {
		euid, openCatalog, newAURClient, runSudo, lookPath = oldEuid, oldOpen, oldClient, oldSudo, oldLookPath
	})

	euid = func() int { return h.euid }
	lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	openCatalog = func(io.Writer) (repoCatalog, error) {
		h.opened = true
		if h.openErr != nil {
			return nil, h.openErr
		}
		return h.repo, nil
	}
	newAURClient = func() (aurClient, error) {
		if h.clientErr != nil {
			return nil, h.clientErr
		}
		return h.client, nil
	}
	runSudo = func(args []string, _ io.Reader, _, _ io.Writer) int {
		h.sudoCalls = append(h.sudoCalls, append([]string(nil), args...))
		return h.sudoCode
	}
	return &h
}

func TestModuleHelp(t *testing.T) {
	for _, arg := range []string{"-h", "--help", "help"} {
		var out, errOut bytes.Buffer
		if code := Run([]string{arg}, nil, &out, &errOut); code != 0 {
			t.Fatalf("%s: exit code = %d, want 0", arg, code)
		}
		if !strings.Contains(out.String(), "archconf aur install") {
			t.Fatalf("%s: stdout = %q", arg, out.String())
		}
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
		if !strings.Contains(errOut.String(), "archconf aur install") {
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

func TestInstallUnknownOption(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run([]string{"install", "spotify", "--bogus"}, nil, &out, &errOut); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "unknown option") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestInstallRefusesRoot(t *testing.T) {
	repo := newFakeRepo()
	h := newCLIHooks(t, cliHooks{repo: repo, client: newFakeAUR(), euid: 0})
	var out, errOut bytes.Buffer

	if code := Run([]string{"install", "-n", "spotify"}, nil, &out, &errOut); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "do not run as root") {
		t.Fatalf("stderr = %q", errOut.String())
	}
	if h.opened {
		t.Fatal("backend must not be opened when running as root")
	}
}

func TestInstallRepoOnlyFlow(t *testing.T) {
	repo := newFakeRepo()
	repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra", Size: 10, ISize: 20}}
	h := newCLIHooks(t, cliHooks{repo: repo, client: newFakeAUR(), euid: 1000})
	var out, errOut bytes.Buffer

	code := Run([]string{"install", "jq"}, strings.NewReader("y\n"), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0, stderr: %s", code, errOut.String())
	}
	for _, want := range []string{
		"Targets (1):",
		"  extra/jq 1.0-1",
		"Dependencies: none",
		"Total download size (repositories): 10 B",
		"Proceed with installation? [Y/n]",
		"Installation complete.",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout does not contain %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "AUR packages will be built") {
		t.Fatalf("unexpected AUR warning:\n%s", out.String())
	}
	if len(h.sudoCalls) != 1 {
		t.Fatalf("sudo calls = %v, want 1", h.sudoCalls)
	}
	if got := strings.Join(h.sudoCalls[0], " "); got != "app install --apply jq" {
		t.Fatalf("sudo args = %q", got)
	}
	if !repo.closed {
		t.Fatal("repository backend was not closed")
	}
}

func TestInstallRepoOnlyNoconfirm(t *testing.T) {
	repo := newFakeRepo()
	repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
	h := newCLIHooks(t, cliHooks{repo: repo, client: newFakeAUR(), euid: 1000})
	var out, errOut bytes.Buffer

	code := Run([]string{"install", "-n", "jq"}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0, stderr: %s", code, errOut.String())
	}
	if strings.Contains(out.String(), "Proceed with installation?") {
		t.Fatalf("noconfirm still prompted:\n%s", out.String())
	}
	if len(h.sudoCalls) != 1 {
		t.Fatalf("sudo calls = %v, want 1", h.sudoCalls)
	}
}

func TestInstallRepoFailure(t *testing.T) {
	repo := newFakeRepo()
	repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
	newCLIHooks(t, cliHooks{repo: repo, client: newFakeAUR(), euid: 1000, sudoCode: 7})
	var out, errOut bytes.Buffer

	code := Run([]string{"install", "-n", "jq"}, strings.NewReader(""), &out, &errOut)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "exit code 7") {
		t.Fatalf("stderr = %q", errOut.String())
	}
	if strings.Contains(out.String(), "Installation complete.") {
		t.Fatalf("success message printed after failure:\n%s", out.String())
	}
}

func TestInstallAURPlanDeclined(t *testing.T) {
	repo := newFakeRepo()
	repo.sync["libfoo"] = repoPkg{Name: "libfoo", Version: "1.0-1", Repo: "extra"}
	client := newFakeAUR(aurPkg("spotify", "2.0-1", "spotify", []string{"libfoo"}, nil, nil))
	h := newCLIHooks(t, cliHooks{repo: repo, client: client, euid: 1000})
	var out, errOut bytes.Buffer

	code := Run([]string{"install", "spotify"}, strings.NewReader("n\n"), &out, &errOut)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1, stderr: %s", code, errOut.String())
	}
	for _, want := range []string{
		"Targets (1):",
		"  aur/spotify 2.0-1",
		"Dependencies (1):",
		"  extra/libfoo 1.0-1",
		"AUR packages will be built from source",
		"Proceed with installation? [Y/n]",
		"Installation cancelled.",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout does not contain %q:\n%s", want, out.String())
		}
	}
	if len(h.sudoCalls) != 0 {
		t.Fatalf("sudo must not be called after declining: %v", h.sudoCalls)
	}
	if !repo.closed {
		t.Fatal("repository backend was not closed")
	}
}

func TestInstallNothingToDo(t *testing.T) {
	repo := newFakeRepo()
	repo.installed["spotify"] = "1.0-1"
	client := newFakeAUR(aurPkg("spotify", "1.0-1", "spotify", nil, nil, nil))
	newCLIHooks(t, cliHooks{repo: repo, client: client, euid: 1000})
	var out, errOut bytes.Buffer

	code := Run([]string{"install", "spotify"}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0, stderr: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "Nothing to do") {
		t.Fatalf("stdout = %q", out.String())
	}
	if !strings.Contains(errOut.String(), "up to date") {
		t.Fatalf("stderr = %q", errOut.String())
	}
	if strings.Contains(out.String(), "Proceed with installation?") {
		t.Fatalf("empty plan must not prompt:\n%s", out.String())
	}
}

func TestInstallBackendError(t *testing.T) {
	newCLIHooks(t, cliHooks{openErr: errors.New("no libalpm"), euid: 1000})
	var out, errOut bytes.Buffer

	code := Run([]string{"install", "-n", "spotify"}, strings.NewReader(""), &out, &errOut)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "no libalpm") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestInstallAURClientError(t *testing.T) {
	repo := newFakeRepo()
	newCLIHooks(t, cliHooks{repo: repo, clientErr: errors.New("rpc down"), euid: 1000})
	var out, errOut bytes.Buffer

	code := Run([]string{"install", "-n", "spotify"}, strings.NewReader(""), &out, &errOut)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "rpc down") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestInstallFilesRequiresRoot(t *testing.T) {
	newCLIHooks(t, cliHooks{euid: 1000})
	var out, errOut bytes.Buffer

	if code := Run([]string{"install-files", "pkg.tar.zst"}, nil, &out, &errOut); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "must be run as root") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestInstallFilesNoFiles(t *testing.T) {
	newCLIHooks(t, cliHooks{euid: 0})
	var out, errOut bytes.Buffer

	if code := Run([]string{"install-files"}, nil, &out, &errOut); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "no package files") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestSudoArgs(t *testing.T) {
	got := strings.Join(sudoArgs("/usr/bin/archconf", []string{"app", "install", "--apply", "jq"}), " ")
	want := "-- /usr/bin/archconf app install --apply jq"
	if got != want {
		t.Fatalf("sudoArgs = %q, want %q", got, want)
	}
}

func TestValidPackageName(t *testing.T) {
	valid := []string{"spotify", "visual-studio-code-bin", "lib32-glibc", "foo@bar", "pkg_name", "pkg+git"}
	for _, name := range valid {
		if !validPackageName(name) {
			t.Errorf("validPackageName(%q) = false, want true", name)
		}
	}
	invalid := []string{"", ".", "..", "../etc", "foo/bar", "foo bar", "foo;rm"}
	for _, name := range invalid {
		if validPackageName(name) {
			t.Errorf("validPackageName(%q) = true, want false", name)
		}
	}
}
