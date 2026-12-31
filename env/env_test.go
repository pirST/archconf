package env

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/pirST/archconf"
	"github.com/pirST/archconf/internal/acenv"
)

type chownCall struct {
	path string
	uid  int
	gid  int
}

type testEnv struct {
	globalDir  string
	home       string
	uid        int
	gid        int
	chowns     []chownCall
	hookCalls  int
	hookErr    error
	runHook    bool
	lookupErr  error
	lookupUser *user.User
}

func setupEnvTest(t *testing.T) *testEnv {
	t.Helper()
	oldGlobal := globalEnvironmentDir
	oldLookup := lookupUser
	oldEuid := geteuid
	oldChown := chownPath
	oldRunHook := runEnvHook
	t.Cleanup(func() {
		globalEnvironmentDir = oldGlobal
		lookupUser = oldLookup
		geteuid = oldEuid
		chownPath = oldChown
		runEnvHook = oldRunHook
	})

	te := &testEnv{
		globalDir: filepath.Join(t.TempDir(), "etc", "environment.d"),
		home:      filepath.Join(t.TempDir(), "home", "alice"),
		uid:       1000,
		gid:       1000,
	}
	if err := os.MkdirAll(te.home, 0o755); err != nil {
		t.Fatal(err)
	}
	globalEnvironmentDir = te.globalDir
	geteuid = func() int { return 1000 }
	chownPath = func(path string, uid, gid int) error {
		te.chowns = append(te.chowns, chownCall{path: path, uid: uid, gid: gid})
		return nil
	}
	runEnvHook = func(ctx context.Context, env *archconf.Env, h archconf.Hook) error {
		te.hookCalls++
		if te.hookErr != nil {
			return te.hookErr
		}
		return h.Fn(ctx)
	}
	lookupUser = func(name string) (*user.User, error) {
		if te.lookupErr != nil {
			return nil, te.lookupErr
		}
		if te.lookupUser != nil && te.lookupUser.Username == name {
			return te.lookupUser, nil
		}
		return nil, user.UnknownUserError(name)
	}
	te.lookupUser = &user.User{
		Username: "alice",
		Uid:      strconv.Itoa(te.uid),
		Gid:      strconv.Itoa(te.gid),
		HomeDir:  te.home,
	}
	resetEnvQueue(t)
	return te
}

func resetEnvQueue(t *testing.T) {
	t.Helper()
	reset := func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_ = archconf.Run(ctx, archconf.Options{})
	}
	reset()
	t.Cleanup(reset)
}

func userFile(te *testEnv) string {
	return filepath.Join(te.home, ".config", "environment.d", userFileName)
}

func globalFile(te *testEnv) string {
	return filepath.Join(te.globalDir, globalFileName)
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return string(data)
}

func TestSetGlobalCurrentUserAndPerUser(t *testing.T) {
	te := setupEnvTest(t)
	Set("FOO", "bar")
	Set("EDITOR", "nvim", ForUser("alice"))
	Set("ZED", "last", ForUser("alice"))

	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	_ = te

	wantGlobal := managedHeader + "FOO=\"bar\"\n"
	if got := readFile(t, globalFile(te)); got != wantGlobal {
		t.Fatalf("global file = %q, want %q", got, wantGlobal)
	}
	wantUser := managedHeader + "EDITOR=\"nvim\"\nZED=\"last\"\n"
	if got := readFile(t, userFile(te)); got != wantUser {
		t.Fatalf("user file = %q, want %q", got, wantUser)
	}
	for _, path := range []string{globalFile(te), userFile(te)} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o644 {
			t.Errorf("%s mode = %o, want 644", path, info.Mode().Perm())
		}
	}
	// Only the global file is written through the root hook; the per-user
	// file belongs to the invoking user and is written directly.
	if len(te.chowns) != 1 || te.chowns[0].uid != 0 || te.chowns[0].gid != 0 {
		t.Errorf("chown calls = %v, want exactly one root-owned global file", te.chowns)
	}
	if te.hookCalls != 1 {
		t.Errorf("root hook calls = %d, want 1 (global scope only)", te.hookCalls)
	}
	for _, want := range []string{
		"Environment variables (global):",
		"set 1 environment variable in " + globalFile(te),
		`FOO="bar"`,
		"requires root (sudo)",
		"Environment variables (user alice):",
		"set 2 environment variables in " + userFile(te),
		`EDITOR="nvim"`,
		`ZED="last"`,
		"Update complete.",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout missing %q:\n%s", want, out.String())
		}
	}
	// The current-user plan must not claim that root is required.
	userSection := out.String()[strings.Index(out.String(), "Environment variables (user alice):"):]
	if strings.Contains(userSection, "requires root") {
		t.Errorf("user section claims root is required:\n%s", userSection)
	}
}

func TestSetPerUserCurrentUserDoesNotUseRoot(t *testing.T) {
	te := setupEnvTest(t)
	Set("EDITOR", "nvim", ForUser("alice"))
	// The target user is the invoking user (1000 == 1000).
	if te.hookCalls != 0 {
		t.Fatal("setup called root hook")
	}
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if got := readFile(t, userFile(te)); got != managedHeader+"EDITOR=\"nvim\"\n" {
		t.Fatalf("user file = %q", got)
	}
	if len(te.chowns) != 0 || te.hookCalls != 0 {
		t.Fatalf("current-user apply used root: chowns=%v hooks=%d", te.chowns, te.hookCalls)
	}
	if !strings.Contains(out.String(), "Update complete.") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestSetGlobalRunsRootHookAndIsIdempotent(t *testing.T) {
	te := setupEnvTest(t)
	Set("GLOBAL", "value")
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("first Run() error: %v", err)
	}
	if te.hookCalls != 1 {
		t.Fatalf("root hook calls = %d, want 1", te.hookCalls)
	}
	if got, want := readFile(t, globalFile(te)), managedHeader+"GLOBAL=\"value\"\n"; got != want {
		t.Fatalf("global file = %q, want %q", got, want)
	}
	if len(te.chowns) == 0 {
		t.Fatal("root write did not chown the global file")
	}
	last := te.chowns[len(te.chowns)-1]
	if last.uid != 0 || last.gid != 0 {
		t.Fatalf("last chown = %+v, want 0:0", last)
	}

	// A second run must be a no-op: plan is empty, no root hook, nothing to do.
	resetEnvQueue(t)
	Set("GLOBAL", "value")
	out.Reset()
	errOut.Reset()
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("second Run() error: %v", err)
	}
	if te.hookCalls != 1 {
		t.Fatalf("root hook called again for unchanged file: calls=%d", te.hookCalls)
	}
	if !strings.Contains(out.String(), "Nothing to do: system already matches the configuration.") {
		t.Fatalf("second stdout = %q", out.String())
	}
}

func TestSetOtherUserUsesRootHookAndChowns(t *testing.T) {
	te := setupEnvTest(t)
	te.uid, te.gid = 2000, 2000
	te.lookupUser.Uid = "2000"
	te.lookupUser.Gid = "2000"
	Set("USER_VAR", "value", ForUser("alice"))
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if te.hookCalls != 1 {
		t.Fatalf("root hook calls = %d, want 1", te.hookCalls)
	}
	if got, want := readFile(t, userFile(te)), managedHeader+"USER_VAR=\"value\"\n"; got != want {
		t.Fatalf("user file = %q, want %q", got, want)
	}
	if len(te.chowns) < 2 {
		t.Fatalf("chowns = %v, want created directories and file", te.chowns)
	}
	for _, call := range te.chowns {
		if call.uid != 2000 || call.gid != 2000 {
			t.Errorf("chown %+v, want uid/gid 2000", call)
		}
	}
	if !strings.Contains(out.String(), "requires root (sudo)") {
		t.Fatalf("plan does not mention root:\n%s", out.String())
	}
}

func TestSetFileRewriteRemovesVariable(t *testing.T) {
	te := setupEnvTest(t)
	Set("A", "1")
	Set("B", "2")
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); err != nil {
		t.Fatalf("first Run() error: %v", err)
	}
	if got := readFile(t, globalFile(te)); got != managedHeader+"A=\"1\"\nB=\"2\"\n" {
		t.Fatalf("first file = %q", got)
	}

	resetEnvQueue(t)
	Set("A", "1")
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("second Run() error: %v", err)
	}
	if got := readFile(t, globalFile(te)); got != managedHeader+"A=\"1\"\n" {
		t.Fatalf("second file = %q, want B removed", got)
	}
	if !strings.Contains(out.String(), `A="1"`) || strings.Contains(out.String(), `B="2"`) {
		t.Fatalf("second plan output = %q", out.String())
	}
}

func TestSetDryRunAndCondition(t *testing.T) {
	te := setupEnvTest(t)
	Set("DRY", "1", ForUser("alice"))
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{DryRun: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("dry-run Run() error: %v", err)
	}
	if _, err := os.Stat(userFile(te)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("dry-run created %s: %v", userFile(te), err)
	}
	for _, want := range []string{"Environment variables (user alice):", `DRY="1"`, "Dry run: no changes were applied."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("dry-run stdout missing %q:\n%s", want, out.String())
		}
	}
	if te.hookCalls != 0 || len(te.chowns) != 0 {
		t.Fatalf("dry-run performed writes: hooks=%d chowns=%v", te.hookCalls, te.chowns)
	}
}

func TestSetFormattingAndLiteralValues(t *testing.T) {
	te := setupEnvTest(t)
	Set("A", "simple", ForUser("alice"))
	Set("B", "with space", ForUser("alice"))
	Set("C", `a"b`, ForUser("alice"))
	Set("D", `a\b`, ForUser("alice"))
	Set("E", "$HOME", ForUser("alice"))
	Set("F", "a`b", ForUser("alice"))
	Set("G", "  padded  ", ForUser("alice"))
	Set("H", "x=y;z#q", ForUser("alice"))
	Set("I", "привет", ForUser("alice"))
	Set("J", "tab\there", ForUser("alice"))
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := managedHeader +
		"A=\"simple\"\n" +
		"B=\"with space\"\n" +
		"C=\"a\\\"b\"\n" +
		"D=\"a\\\\b\"\n" +
		"E=\"$$HOME\"\n" +
		"F=\"a\\`b\"\n" +
		"G=\"  padded  \"\n" +
		"H=\"x=y;z#q\"\n" +
		"I=\"привет\"\n" +
		"J=\"tab\there\"\n"
	if got := readFile(t, userFile(te)); got != want {
		t.Fatalf("file = %q\nwant   %q", got, want)
	}
	if len(te.chowns) != 0 || te.hookCalls != 0 {
		t.Fatalf("current-user write used root: chowns=%v hooks=%d", te.chowns, te.hookCalls)
	}
}

func TestSetValidationAndPlanErrors(t *testing.T) {
	t.Run("invalid name", func(t *testing.T) {
		te := setupEnvTest(t)
		Set("1BAD", "x")
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "invalid environment variable name") {
			t.Fatalf("Run() error = %v", err)
		}
		if _, statErr := os.Stat(globalFile(te)); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("invalid config wrote file: %v", statErr)
		}
	})
	t.Run("empty value", func(t *testing.T) {
		setupEnvTest(t)
		Set("EMPTY", "")
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "empty values are not supported") {
			t.Fatalf("Run() error = %v", err)
		}
	})
	t.Run("newline value", func(t *testing.T) {
		setupEnvTest(t)
		Set("BAD", "a\nb")
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "must not contain") {
			t.Fatalf("Run() error = %v", err)
		}
	})
	t.Run("duplicate variable", func(t *testing.T) {
		setupEnvTest(t)
		Set("DUP", "1")
		Set("DUP", "2")
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "set more than once") {
			t.Fatalf("Run() error = %v", err)
		}
	})
	t.Run("invalid user name", func(t *testing.T) {
		setupEnvTest(t)
		Set("X", "1", ForUser("bad/name"))
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "invalid user name") {
			t.Fatalf("Run() error = %v", err)
		}
	})
	t.Run("unknown user", func(t *testing.T) {
		setupEnvTest(t)
		Set("X", "1", ForUser("ghost"))
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), `user "ghost"`) {
			t.Fatalf("Run() error = %v", err)
		}
	})
	t.Run("empty user name", func(t *testing.T) {
		setupEnvTest(t)
		Set("X", "1", ForUser(""))
		err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		if err == nil || !strings.Contains(err.Error(), "user name is empty") {
			t.Fatalf("Run() error = %v", err)
		}
	})
}

func TestSetRootHookRegistrationAndStableIDs(t *testing.T) {
	setupEnvTest(t)
	Set("X", "1")
	Set("Y", "2", ForUser("alice"))
	globalHook, ok := archconf.Lookup(globalResourceKey).(archconf.HookSource)
	if !ok {
		t.Fatal("global env resource is not a HookSource")
	}
	hooks := globalHook.Hooks()
	if len(hooks) != 1 || !hooks[0].Root || hooks[0].Name != "env/global" || !strings.HasPrefix(hooks[0].ID, "root/") {
		t.Fatalf("global root hook = %+v", hooks)
	}
	userHook, ok := archconf.Lookup(userResourcePrefix + "alice").(archconf.HookSource)
	if !ok {
		t.Fatal("user env resource is not a HookSource")
	}
	uh := userHook.Hooks()
	if len(uh) != 1 || !uh[0].Root || uh[0].Name != "env/user/alice" {
		t.Fatalf("user root hook = %+v", uh)
	}

	// The ID must be independent of registration order and identical in a
	// fresh root-hook process.
	againGlobal := newResource("", false)
	againUser := newResource("alice", true)
	if againGlobal.hook.ID != hooks[0].ID {
		t.Fatalf("global root hook ID changed: %q != %q", againGlobal.hook.ID, hooks[0].ID)
	}
	if againUser.hook.ID != uh[0].ID {
		t.Fatalf("user root hook ID changed: %q != %q", againUser.hook.ID, uh[0].ID)
	}
}

func TestSetUnreadableOtherUserFilePlan(t *testing.T) {
	te := setupEnvTest(t)
	te.lookupUser.Uid = "2000"
	te.lookupUser.Gid = "2000"
	// Make the home directory inaccessible so planning cannot read the file.
	if err := os.Chmod(te.home, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(te.home, 0o755) })
	Set("X", "1", ForUser("alice"))
	resource := archconf.Lookup(userResourcePrefix + "alice")
	plan, err := resource.Plan(context.Background(), &archconf.Env{})
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}
	p := plan.(*envPlan)
	if p.Empty() {
		t.Fatal("plan is empty for unreadable file")
	}
	if !p.unreadable || !p.root {
		t.Fatalf("plan = %+v, want unreadable and root", p)
	}
	details := strings.Join(p.Details(), "\n")
	if !strings.Contains(details, "not readable") {
		t.Fatalf("details = %q, want unreadable note", details)
	}
}

func TestSetRootHookFailurePropagates(t *testing.T) {
	te := setupEnvTest(t)
	te.hookErr = errors.New("sudo failed")
	Set("X", "1")
	var out, errOut bytes.Buffer
	err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut})
	if err == nil || !strings.Contains(err.Error(), "sudo failed") {
		t.Fatalf("Run() error = %v, want hook failure", err)
	}
	if _, statErr := os.Stat(globalFile(te)); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("failed root hook created file: %v", statErr)
	}
	if strings.Contains(out.String(), "Update complete.") {
		t.Fatalf("success printed after failed hook:\n%s", out.String())
	}
}

func TestSetRootModeExecutesOnlySelectedEnvHook(t *testing.T) {
	te := setupEnvTest(t)
	te.lookupUser.Uid = "2000"
	te.lookupUser.Gid = "2000"
	Set("GLOBAL", "value")
	Set("USER_ONLY", "value", ForUser("alice"))

	globalResource := archconf.Lookup(globalResourceKey).(archconf.HookSource)
	userResource := archconf.Lookup(userResourcePrefix + "alice").(archconf.HookSource)
	globalID := globalResource.Hooks()[0].ID
	userID := userResource.Hooks()[0].ID
	if globalID == userID {
		t.Fatal("global and user env hooks share an ID")
	}

	// Simulate the isolated root process selecting only the user env hook.
	t.Setenv(acenv.RootHookID, userID)
	var out, errOut bytes.Buffer
	if err := archconf.Run(context.Background(), archconf.Options{Yes: true, Stdout: &out, Stderr: &errOut}); err != nil {
		t.Fatalf("root-mode Run() error: %v", err)
	}
	if got := readFile(t, userFile(te)); got != managedHeader+"USER_ONLY=\"value\"\n" {
		t.Fatalf("selected user hook wrote %q", got)
	}
	if _, err := os.Stat(globalFile(te)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("root mode executed an unselected global hook: %v", err)
	}
	if te.hookCalls != 0 {
		t.Fatalf("root mode used parent hook wrapper: calls=%d", te.hookCalls)
	}
}
