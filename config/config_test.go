package config

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/pirST/archconf"
	"github.com/pirST/archconf/internal/acenv"
)

type chownRecord struct {
	path string
	uid  int
	gid  int
}

type configTest struct {
	dir       string
	hookCalls int
	hookErr   error
	chowns    []chownRecord
}

func setupConfigTest(t *testing.T) *configTest {
	t.Helper()
	oldEuid, oldAccess, oldChown, oldHook := geteuid, accessPath, chownPath, runConfigHook
	t.Cleanup(func() {
		geteuid, accessPath, chownPath, runConfigHook = oldEuid, oldAccess, oldChown, oldHook
	})
	ct := &configTest{dir: t.TempDir()}
	geteuid = os.Geteuid
	accessPath = syscall.Access
	chownPath = func(path string, uid, gid int) error {
		ct.chowns = append(ct.chowns, chownRecord{path: path, uid: uid, gid: gid})
		return nil
	}
	runConfigHook = func(ctx context.Context, env *archconf.Env, h archconf.Hook) error {
		ct.hookCalls++
		if ct.hookErr != nil {
			return ct.hookErr
		}
		return h.Fn(ctx)
	}
	resetConfigQueue(t)
	return ct
}

func resetConfigQueue(t *testing.T) {
	t.Helper()
	reset := func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_ = archconf.Run(ctx, archconf.Options{})
	}
	reset()
	t.Cleanup(reset)
}

func (ct *configTest) path(name string) string {
	return filepath.Join(ct.dir, name)
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return string(data)
}

func TestININewFilePositionsAndDefaults(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("new.ini")
	INI(path).
		Ensure("top", "root", AtEnd()).
		Section("options").
		Ensure("Color", "auto", AtEnd()).
		Ensure("ILoveCandy", true, AtEnd())

	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := "top = root\n[options]\nColor = auto\nILoveCandy = true\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file = %q\nwant   %q", got, want)
	}
	for _, want := range []string{
		"Configuration file (INI):",
		"ensure 3 entries in " + path,
		`[options] Color = "auto"`,
		`[options] ILoveCandy = true`,
		"Update complete.",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout missing %q:\n%s", want, out.String())
		}
	}

	// Second run is a no-op.
	resetConfigQueue(t)
	INI(path).
		Ensure("top", "root", AtEnd()).
		Section("options").
		Ensure("Color", "auto", AtEnd()).
		Ensure("ILoveCandy", true, AtEnd())
	out.Reset()
	errOut.Reset()
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("second Run() error: %v", err)
	}
	if !strings.Contains(out.String(), "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second stdout = %q", out.String())
	}
	if got := readTestFile(t, path); got != want {
		t.Fatalf("second file = %q", got)
	}
}

func TestINIUpdatePreservesCommentsAndFormatting(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("update.ini")
	writeTestFile(t, path, "# header\n\n[a]\nkey: old   # keep this\nother = 1\n")

	INI(path).Section("a").Ensure("key", "new", AtEnd())
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := "# header\n\n[a]\nkey: new   # keep this\nother = 1\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file = %q\nwant   %q", got, want)
	}
	if !strings.Contains(out.String(), `[a] key = "new"`) {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestINIBeginningAndEndPositions(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("pos.ini")
	writeTestFile(t, path, "# root comment\ntop1 = a\ntop2 = b\n\n[existing] # section comment\nfirst = 1\nsecond = 2\n\n# trailing section comment\n")

	INI(path).
		Ensure("rootBegin", "x", AtBeginning()).
		Ensure("rootEnd", "y", AtEnd()).
		Section("existing").
		Ensure("begin", "3", AtBeginning()).
		Ensure("end", "4", AtEnd())
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := "# root comment\n" +
		"rootBegin = x\n" +
		"top1 = a\n" +
		"top2 = b\n" +
		"rootEnd = y\n" +
		"\n" +
		"[existing] # section comment\n" +
		"begin = 3\n" +
		"first = 1\n" +
		"second = 2\n" +
		"end = 4\n" +
		"\n" +
		"# trailing section comment\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file:\n%q\nwant:\n%q", got, want)
	}
}

func TestINIEmptyStringValue(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("empty.ini")
	writeTestFile(t, path, "[a]\nkey = old\n")
	INI(path).Section("a").Ensure("key", "").Ensure("added", "", AtEnd())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := "[a]\nkey =\nadded =\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
	resetConfigQueue(t)
	INI(path).Section("a").Ensure("key", "").Ensure("added", "", AtEnd())
	var out bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("second Run() error: %v", err)
	}
	if !strings.Contains(out.String(), "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second run was not idempotent:\n%s", out.String())
	}

	commented := ct.path("commented.ini")
	writeTestFile(t, commented, "[a]\nkey = old # keep\n")
	resetConfigQueue(t)
	INI(commented).Section("a").Ensure("key", "").Ensure("other", "v", AtEnd())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("commented Run() error: %v", err)
	}
	if got, want := readTestFile(t, commented), "[a]\nkey = # keep\nother = v\n"; got != want {
		t.Fatalf("commented file = %q, want %q", got, want)
	}
	resetConfigQueue(t)
	INI(commented).Section("a").Ensure("key", "new", AtEnd())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("commented update Run() error: %v", err)
	}
	if got, want := readTestFile(t, commented), "[a]\nkey = new # keep\nother = v\n"; got != want {
		t.Fatalf("commented updated file = %q, want %q", got, want)
	}
}

func TestININewSectionPositions(t *testing.T) {
	t.Run("section at end", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("end.ini")
		writeTestFile(t, path, "[a]\nx = 1\n")
		INI(path).Section("b").Ensure("y", "2", SectionAtEnd())
		if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "[a]\nx = 1\n[b]\ny = 2\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})

	t.Run("section at beginning", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("begin.ini")
		writeTestFile(t, path, "# header\nroot = 1\n[a]\nx = 1\n")
		INI(path).Section("b").Ensure("y", "2", SectionAtBeginning())
		if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		want := "# header\nroot = 1\n[b]\ny = 2\n[a]\nx = 1\n"
		if got := readTestFile(t, path); got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})
}

func TestINIRemove(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("remove.ini")
	writeTestFile(t, path, "# top\nroot = 1\n[keep]\nx = 1\n[remove]\ny = 2\n; comment\n[last]\nz = 3\n")
	INI(path).
		Remove("root").
		Section("keep").Remove("x").
		Section("remove").Remove()
	var out bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := "# top\n[keep]\n[last]\nz = 3\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
	for _, s := range []string{"remove 3 entries in " + path, "remove root", "remove [keep] x", "remove [remove]"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("stdout missing %q:\n%s", s, out.String())
		}
	}

	resetConfigQueue(t)
	INI(path).
		Remove("root").
		Section("keep").Remove("x").
		Section("remove").Remove()
	out.Reset()
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("second Run() error: %v", err)
	}
	if !strings.Contains(out.String(), "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second run was not idempotent:\n%s", out.String())
	}
}

func TestINIMixedEnsureAndUnset(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("mixed.ini")
	writeTestFile(t, path, "[a]\nx = 1\n")
	INI(path).Section("a").Ensure("y", "2", AtEnd()).Unset("x")
	var out bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if got, want := readTestFile(t, path), "[a]\ny = 2\n"; got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
	for _, s := range []string{"ensure 1 entry, remove 1 entry in " + path, `[a] y = "2"`, "remove [a] x"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("stdout missing %q:\n%s", s, out.String())
		}
	}
}

func TestINIOnlyIfMissingAndRequireSection(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("opts.ini")
	writeTestFile(t, path, "[a]\nkey = old\n")

	INI(path).
		Section("a").Ensure("key", "new", OnlyIfMissing()).
		Section("a").Ensure("added", "v", OnlyIfMissing())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := "[a]\nkey = old\nadded = v\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}

	resetConfigQueue(t)
	INI(path).Section("missing").Ensure("k", "v", RequireSection())
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "RequireSection") {
		t.Fatalf("Run() error = %v, want RequireSection error", err)
	}
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file changed after failed plan: %q", got)
	}
}

func TestINIValidation(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("bad.ini")
	cases := []struct {
		name string
		cfg  func()
		want string
	}{
		{"duplicate", func() { INI(path).Ensure("a", 1); INI(path).Ensure("a", 2) }, "duplicate entry"},
		{"invalid key", func() { INI(path).Ensure("bad=key", 1) }, "invalid character"},
		{"invalid value", func() { INI(path).Ensure("a", "bad;comment") }, "must not contain"},
		{"newline value", func() { INI(path).Ensure("a", "x\ny") }, "must not contain"},
		{"multi segment section", func() { INI(path).Section("a", "b").Ensure("k", "v") }, "exactly one section"},
		{"invalid section", func() { INI(path).Section("a]b").Ensure("k", "v") }, "invalid character"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetConfigQueue(t)
			tc.cfg()
			err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Run() error = %v, want %q", err, tc.want)
			}
			if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("invalid config created file: %v", statErr)
			}
		})
	}
}

func TestINICRLF(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("crlf.ini")
	writeTestFile(t, path, "[a]\r\nx = 1\r\n")
	INI(path).Section("a").Ensure("y", "2", AtEnd()).Ensure("x", "9", AtEnd())
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := "[a]\r\nx = 9\r\ny = 2\r\n"
	if got := readTestFile(t, path); got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
}

func TestRootHookAndMetadataPreservation(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("root.ini")
	writeTestFile(t, path, "[a]\nx = 1\n")
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	INI(path, WithRoot()).Section("a").Ensure("y", "2", AtEnd())
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if ct.hookCalls != 1 {
		t.Fatalf("root hook calls = %d, want 1", ct.hookCalls)
	}
	if !strings.Contains(out.String(), "requires root (sudo)") {
		t.Fatalf("plan lacks root note:\n%s", out.String())
	}
	if got, want := readTestFile(t, path), "[a]\nx = 1\ny = 2\n"; got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600 (existing mode must be preserved)", info.Mode().Perm())
	}
	if len(ct.chowns) != 1 {
		t.Fatalf("chowns = %v, want one existing-owner chown", ct.chowns)
	}
	// The existing temp file is owned by the invoking user; ownership is preserved.
	uid, gid := os.Getuid(), os.Getgid()
	if ct.chowns[0].uid != uid || ct.chowns[0].gid != gid {
		t.Fatalf("chown = %+v, want %d:%d", ct.chowns[0], uid, gid)
	}

	// Second run is a no-op and must not invoke the root hook again.
	resetConfigQueue(t)
	INI(path, WithRoot()).Section("a").Ensure("y", "2", AtEnd())
	out.Reset()
	errOut.Reset()
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("second Run() error: %v", err)
	}
	if ct.hookCalls != 1 {
		t.Fatalf("root hook called again for unchanged file: %d", ct.hookCalls)
	}
	if !strings.Contains(out.String(), "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second stdout = %q", out.String())
	}
}

func TestRootHookNewFileOwnership(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("new-root.ini")
	INI(path, WithRoot()).Ensure("k", "v")
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if got, want := readTestFile(t, path), "k = v\n"; got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
	if len(ct.chowns) != 1 || ct.chowns[0].uid != 0 || ct.chowns[0].gid != 0 {
		t.Fatalf("chowns = %v, want new root file owned 0:0", ct.chowns)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %o, want 644", info.Mode().Perm())
	}
}

func TestRootHookFailureAndAutoRootDetection(t *testing.T) {
	t.Run("failure", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("fail.ini")
		writeTestFile(t, path, "[a]\nx = 1\n")
		ct.hookErr = errors.New("sudo failed")
		INI(path, WithRoot()).Section("a").Ensure("y", "2")
		var out bytes.Buffer
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "sudo failed") {
			t.Fatalf("Run() error = %v", err)
		}
		if got := readTestFile(t, path); got != "[a]\nx = 1\n" {
			t.Fatalf("file changed after failed root hook: %q", got)
		}
		if strings.Contains(out.String(), "Update complete.") {
			t.Fatalf("success printed after failure:\n%s", out.String())
		}
	})

	t.Run("owner mismatch auto root", func(t *testing.T) {
		ct := setupConfigTest(t)
		path := ct.path("auto.ini")
		writeTestFile(t, path, "[a]\nx = 1\n")
		geteuid = func() int { return 2000 }
		INI(path).Section("a").Ensure("y", "2")
		if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if ct.hookCalls != 1 {
			t.Fatalf("root hook calls = %d, want 1", ct.hookCalls)
		}
		if got := readTestFile(t, path); got != "[a]\nx = 1\ny = 2\n" {
			t.Fatalf("file = %q", got)
		}
		if len(ct.chowns) != 1 || ct.chowns[0].uid != os.Getuid() || ct.chowns[0].gid != os.Getgid() {
			t.Fatalf("chowns = %v, want preserved real owner", ct.chowns)
		}
	})
}

func TestRootModeExecutesOnlySelectedFileHook(t *testing.T) {
	ct := setupConfigTest(t)
	one := ct.path("one.ini")
	two := ct.path("two.ini")
	writeTestFile(t, one, "[a]\n")
	writeTestFile(t, two, "[b]\n")
	INI(one, WithRoot()).Section("a").Ensure("x", 1)
	INI(two, WithRoot()).Section("b").Ensure("y", 2)
	absOne, err := resolvePath(one)
	if err != nil {
		t.Fatal(err)
	}
	resource := archconf.Lookup("config:" + absOne).(archconf.HookSource)
	id := resource.Hooks()[0].ID
	t.Setenv(acenv.RootHookID, id)
	var out bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("root-mode Run() error: %v", err)
	}
	if got, want := readTestFile(t, one), "[a]\nx = 1\n"; got != want {
		t.Fatalf("selected file = %q, want %q", got, want)
	}
	if got := readTestFile(t, two); got != "[b]\n" {
		t.Fatalf("unselected file was modified: %q", got)
	}
	if ct.hookCalls != 0 {
		t.Fatalf("root mode used parent hook wrapper: %d", ct.hookCalls)
	}
}

func TestConfigDryRunAndMetadata(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("mode.ini")
	writeTestFile(t, path, "[a]\nx = 1\n")
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	INI(path).Section("a").Ensure("y", 2)
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{DryRun: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("dry-run Run() error: %v", err)
	}
	if got := readTestFile(t, path); got != "[a]\nx = 1\n" {
		t.Fatalf("dry-run changed file: %q", got)
	}
	for _, want := range []string{"Update plan:", "Configuration file (INI):", `[a] y = 2`, "Dry run: no changes were applied."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("dry-run stdout missing %q:\n%s", want, out.String())
		}
	}

	resetConfigQueue(t)
	INI(path).Section("a").Ensure("y", 2)
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}

	newPath := ct.path("new-mode.ini")
	INI(newPath).Ensure("a", 1)
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("new-file Run() error: %v", err)
	}
	info, err = os.Stat(newPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("new file mode = %o, want 644", info.Mode().Perm())
	}
}

func TestConfigPathResolutionAndSymlinks(t *testing.T) {
	ct := setupConfigTest(t)
	t.Setenv("HOME", ct.dir)
	INI("~/tilde.ini").Ensure("a", 1)
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("tilde Run() error: %v", err)
	}
	if got := readTestFile(t, filepath.Join(ct.dir, "tilde.ini")); got != "a = 1\n" {
		t.Fatalf("tilde file = %q", got)
	}

	resetConfigQueue(t)
	target := ct.path("real.ini")
	writeTestFile(t, target, "[a]\nx = 1\n")
	link := ct.path("link.ini")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	INI(link).Section("a").Ensure("y", 2)
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("symlink Run() error: %v", err)
	}
	if got := readTestFile(t, target); got != "[a]\nx = 1\ny = 2\n" {
		t.Fatalf("symlink target = %q", got)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink was replaced: %v, %v", info, err)
	}

	// A dangling symlink is resolved to its target, which gets created while the
	// symlink itself is left in place.
	resetConfigQueue(t)
	newTarget := ct.path("new-target.ini")
	dangling := ct.path("dangling.ini")
	if err := os.Symlink(newTarget, dangling); err != nil {
		t.Fatal(err)
	}
	INI(dangling).Ensure("a", 1)
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("dangling symlink Run() error: %v", err)
	}
	if got := readTestFile(t, newTarget); got != "a = 1\n" {
		t.Fatalf("dangling symlink target = %q", got)
	}
	if info, err := os.Lstat(dangling); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("dangling symlink was replaced: %v, %v", info, err)
	}

	// A symlink in a parent directory is resolved too.
	resetConfigQueue(t)
	realDir := ct.path("real-dir")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dirLink := ct.path("dir-link")
	if err := os.Symlink(realDir, dirLink); err != nil {
		t.Fatal(err)
	}
	INI(filepath.Join(dirLink, "app.ini")).Ensure("a", 1)
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("symlinked dir Run() error: %v", err)
	}
	if got := readTestFile(t, filepath.Join(realDir, "app.ini")); got != "a = 1\n" {
		t.Fatalf("symlinked dir target = %q", got)
	}
	if info, err := os.Lstat(dirLink); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("directory symlink was replaced: %v, %v", info, err)
	}
}

func TestConfigValidationErrors(t *testing.T) {
	ct := setupConfigTest(t)
	path := ct.path("bad.ini")

	t.Run("no entries", func(t *testing.T) {
		resetConfigQueue(t)
		INI(path)
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "no configuration entries") {
			t.Fatalf("Run() error = %v", err)
		}
	})
	t.Run("format conflict", func(t *testing.T) {
		resetConfigQueue(t)
		INI(path).Ensure("a", 1)
		JSON(path).Ensure("a", 1)
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "already declared") {
			t.Fatalf("Run() error = %v", err)
		}
	})
	t.Run("empty path", func(t *testing.T) {
		resetConfigQueue(t)
		INI("").Ensure("a", 1)
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "file path is empty") {
			t.Fatalf("Run() error = %v", err)
		}
	})
	t.Run("INI unsupported operations", func(t *testing.T) {
		cases := []struct {
			name string
			set  func()
			want string
		}{
			{"index", func() { INI(path).Section("a").Index(0).Ensure("x", 1) }, "does not support arrays"},
			{"ensure value", func() { INI(path).Section("a").EnsureValue(1) }, "not supported for INI"},
			{"remove value", func() { INI(path).Section("a").RemoveValue(1) }, "not supported for INI"},
			{"truncate", func() { INI(path).Section("a").Truncate(1) }, "not supported for INI"},
			{"remove root", func() { INI(path).Remove() }, "file root"},
			{"remove multiple keys", func() { INI(path).Remove("a", "b") }, "at most one key"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				resetConfigQueue(t)
				tc.set()
				err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("Run() error = %v, want %q", err, tc.want)
				}
			})
		}
	})
	t.Run("duplicate across handles", func(t *testing.T) {
		resetConfigQueue(t)
		INI(path).Ensure("a", 1)
		INI(path).Ensure("a", 2)
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "duplicate entry") {
			t.Fatalf("Run() error = %v", err)
		}
	})
	t.Run("unreadable existing file", func(t *testing.T) {
		resetConfigQueue(t)
		writeTestFile(t, path, "[a]\n")
		if err := os.Chmod(path, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
		INI(path).Section("a").Ensure("x", 1)
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "reading") {
			t.Fatalf("Run() error = %v", err)
		}
	})
}
