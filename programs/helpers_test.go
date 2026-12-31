package programs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	aurinfo "github.com/Jguer/aur"

	"github.com/pirST/archconf"
)

// fakeRepo is an in-memory repoCatalog for tests.
type fakeRepo struct {
	installed map[string]string
	local     map[string]bool
	sync      map[string]repoPkg
	targets   map[string][]repoPkg

	targetErr     error
	conflicts     error
	conflictCheck []string
	pkgNames      func(file string) (string, error)

	closed bool
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		installed: make(map[string]string),
		local:     make(map[string]bool),
		sync:      make(map[string]repoPkg),
		targets:   make(map[string][]repoPkg),
	}
}

func (f *fakeRepo) Close() error {
	f.closed = true
	return nil
}

func (f *fakeRepo) LocalSatisfier(dep string) bool {
	return f.local[dep]
}

func (f *fakeRepo) InstalledVersion(name string) (string, bool) {
	version, ok := f.installed[name]
	return version, ok
}

func (f *fakeRepo) SyncSatisfier(dep string) (repoPkg, bool) {
	pkg, ok := f.sync[dep]
	return pkg, ok
}

func (f *fakeRepo) RepoTarget(target string) ([]repoPkg, bool, error) {
	if f.targetErr != nil {
		return nil, false, f.targetErr
	}
	pkgs, ok := f.targets[target]
	return pkgs, ok, nil
}

func (f *fakeRepo) PackageFileName(file string) (string, error) {
	if f.pkgNames != nil {
		return f.pkgNames(file)
	}
	return "", errors.New("not implemented")
}

func (f *fakeRepo) CheckConflicts(pkgs []repoPkg) error {
	f.conflictCheck = f.conflictCheck[:0]
	for _, pkg := range pkgs {
		f.conflictCheck = append(f.conflictCheck, pkg.Name)
	}
	return f.conflicts
}

// fakeAUR is an in-memory aurClient for tests.
type fakeAUR struct {
	infos       map[string]aurinfo.Pkg
	providers   map[string][]aurinfo.Pkg
	infoCalls   int
	searchCalls int
	infoErr     error
	searchErr   error
}

func newFakeAUR(pkgs ...aurinfo.Pkg) *fakeAUR {
	result := &fakeAUR{
		infos:     make(map[string]aurinfo.Pkg),
		providers: make(map[string][]aurinfo.Pkg),
	}
	for _, pkg := range pkgs {
		result.infos[pkg.Name] = pkg
	}
	return result
}

func (f *fakeAUR) Info(_ context.Context, names []string) ([]aurinfo.Pkg, error) {
	f.infoCalls++
	if f.infoErr != nil {
		return nil, f.infoErr
	}
	result := make([]aurinfo.Pkg, 0, len(names))
	for _, name := range names {
		if pkg, ok := f.infos[name]; ok {
			result = append(result, pkg)
		}
	}
	return result, nil
}

func (f *fakeAUR) Search(_ context.Context, query string, by aurinfo.By) ([]aurinfo.Pkg, error) {
	f.searchCalls++
	if f.searchErr != nil {
		return nil, f.searchErr
	}
	if by != aurinfo.Provides {
		return nil, nil
	}
	return f.providers[query], nil
}

func aurPkg(name, version, base string, depends, makeDepends, provides []string) aurinfo.Pkg {
	return aurinfo.Pkg{
		Name:        name,
		Version:     version,
		PackageBase: base,
		Depends:     depends,
		MakeDepends: makeDepends,
		Provides:    provides,
	}
}

type runRootCall struct {
	name   string
	args   []string
	stdout io.Writer
	stderr io.Writer
}

// testHooks replaces all replaceable system-facing operations with fakes for
// one test and restores them on cleanup. Tests in this package must not call
// t.Parallel because these hooks and the archconf resource queue are global.
type testHooks struct {
	repo   *fakeRepo
	client *fakeAUR

	euidValue    int
	openErr      error
	clientErr    error
	runRootErr   error
	runRootErrFn func(name string, args []string) error
	prepareErr   error
	buildErr     error
	missingTools map[string]bool
	onRunRoot    func(args []string)
	buildFiles   func(unit buildUnit, outDir string) ([]string, error)

	calls         []string
	runCalls      []runRootCall
	catalogOpens  int
	catalogStderr io.Writer

	prepareCalls  int
	prepareRoot   string
	prepareStdin  io.Reader
	prepareStdout io.Writer
	prepareStderr io.Writer

	buildCalls   int
	buildStdin   io.Reader
	buildStdout  io.Writer
	buildStderr  io.Writer
	buildOutDir  string
	buildCatalog repoCatalog
}

func newTestHooks(t *testing.T) *testHooks {
	t.Helper()
	h := &testHooks{
		repo:      newFakeRepo(),
		client:    newFakeAUR(),
		euidValue: 1000,
	}
	oldEuid, oldLookPath, oldRunRoot := euid, lookPath, runRoot
	oldOpenCatalog, oldNewAURClient := openCatalog, newAURClient
	oldPrepare, oldBuild := prepareBuildUnit, buildPreparedUnit
	t.Cleanup(func() {
		euid, lookPath, runRoot = oldEuid, oldLookPath, oldRunRoot
		openCatalog, newAURClient = oldOpenCatalog, oldNewAURClient
		prepareBuildUnit, buildPreparedUnit = oldPrepare, oldBuild
	})

	euid = func() int { return h.euidValue }
	lookPath = func(name string) (string, error) {
		if h.missingTools[name] {
			return "", exec.ErrNotFound
		}
		return "/usr/bin/" + name, nil
	}
	openCatalog = func(stderr io.Writer) (repoCatalog, error) {
		h.catalogOpens++
		h.catalogStderr = stderr
		if h.openErr != nil {
			return nil, h.openErr
		}
		h.repo.closed = false
		return h.repo, nil
	}
	newAURClient = func() (aurClient, error) {
		if h.clientErr != nil {
			return nil, h.clientErr
		}
		return h.client, nil
	}
	runRoot = func(_ context.Context, name string, args []string, stdout, stderr io.Writer) error {
		h.runCalls = append(h.runCalls, runRootCall{
			name:   name,
			args:   append([]string(nil), args...),
			stdout: stdout,
			stderr: stderr,
		})
		h.calls = append(h.calls, "runRoot:"+name+":"+strings.Join(args, " "))
		if h.onRunRoot != nil {
			h.onRunRoot(args)
		}
		if h.runRootErrFn != nil {
			if err := h.runRootErrFn(name, args); err != nil {
				return err
			}
		}
		return h.runRootErr
	}
	prepareBuildUnit = func(_ context.Context, root string, unit buildUnit, stdin io.Reader, stdout, stderr io.Writer) (string, string, error) {
		h.prepareCalls++
		h.prepareRoot = root
		h.prepareStdin, h.prepareStdout, h.prepareStderr = stdin, stdout, stderr
		h.calls = append(h.calls, "prepare:"+unit.Base)
		if h.prepareErr != nil {
			return "", "", h.prepareErr
		}
		return filepath.Join(root, unit.Base), filepath.Join(root, unit.Base+"-packages"), nil
	}
	buildPreparedUnit = func(_ context.Context, _ string, outDir string, unit buildUnit, catalog repoCatalog, stdin io.Reader, stdout, stderr io.Writer) ([]string, error) {
		h.buildCalls++
		h.buildOutDir = outDir
		h.buildCatalog = catalog
		h.buildStdin, h.buildStdout, h.buildStderr = stdin, stdout, stderr
		h.calls = append(h.calls, "build:"+unit.Base)
		if h.buildErr != nil {
			return nil, h.buildErr
		}
		if h.buildFiles != nil {
			return h.buildFiles(unit, outDir)
		}
		return []string{filepath.Join(outDir, unit.Base+".pkg.tar.zst")}, nil
	}
	return h
}

// record appends an event to the shared ordered call log.
func (h *testHooks) record(event string) {
	h.calls = append(h.calls, event)
}

// recordingHook returns a hook that records its event and returns err.
func (h *testHooks) recordingHook(event string, err error) archconf.HookFunc {
	return func(context.Context) error {
		h.record(event)
		return err
	}
}

// resetInstallQueue drains the global archconf resource queue without running
// any resource. Run drains the queue before checking the context, so a canceled
// context makes it a pure reset.
func resetInstallQueue() {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = archconf.Run(ctx, archconf.Options{})
}

// cleanQueue gives a test a clean global queue and drains it on cleanup.
func cleanQueue(t *testing.T) {
	t.Helper()
	resetInstallQueue()
	t.Cleanup(resetInstallQueue)
}

// testEnvironment returns an Env with distinct streams for direct resource
// calls.
func testEnvironment() (*archconf.Env, *bytes.Buffer, *bytes.Buffer) {
	var stdout, stderr bytes.Buffer
	env := &archconf.Env{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
	}
	return env, &stdout, &stderr
}

func newRepoGroup(names ...string) *repoGroup {
	g := &repoGroup{}
	for _, name := range names {
		g.add(name)
	}
	return g
}

func newAURGroup(names ...string) *aurGroup {
	g := &aurGroup{}
	for _, name := range names {
		g.add(name)
	}
	return g
}

func pkgNames(items []*pkg) []string {
	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, item.Name)
	}
	return names
}

func repoPkgNames(items []repoPkg) []string {
	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, item.Name)
	}
	return names
}
