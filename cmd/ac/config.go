package main

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pirST/archconf/internal/acenv"
)

// archconfModulePath is the canonical module path of the archconf module.
const archconfModulePath = "github.com/pirST/archconf"

// resolveConfigPath returns the absolute path of the configuration file.
// An empty path means ./configuration.go; a directory means configuration.go
// inside that directory.
func resolveConfigPath(path string) (string, error) {
	if path == "" {
		path = "configuration.go"
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolving configuration path %q: %w", path, err)
	}

	info, err := os.Stat(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("configuration file not found: %s", path)
		}
		return "", fmt.Errorf("reading configuration path %q: %w", path, err)
	}
	if info.IsDir() {
		abs = filepath.Join(abs, "configuration.go")
		info, err = os.Stat(abs)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("configuration file not found in directory %s", path)
			}
			return "", fmt.Errorf("reading configuration file %q: %w", abs, err)
		}
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("configuration path is not a regular file: %s", abs)
	}
	if filepath.Ext(abs) != ".go" {
		return "", fmt.Errorf("configuration file must have a .go extension: %s", path)
	}
	return abs, nil
}

// validateConfigSource reads configuration.go and performs the source checks
// that can be done before compiling: Go syntax, package main and func main.
// Type checking and import resolution are done by go build.
func validateConfigSource(path string) error {
	src, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.AllErrors)
	if err != nil {
		return fmt.Errorf("parsing %s: %w", path, err)
	}
	if file.Name.Name != "main" {
		return fmt.Errorf("%s must be package main (found package %s)", path, file.Name.Name)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name.Name == "main" {
			return nil
		}
	}
	return fmt.Errorf("%s must define func main()", path)
}

// buildConfig compiles the configuration package into a temporary executable.
// If the configuration lives in a Go module, the module's own settings are
// used. Otherwise a temporary module is generated that points at the archconf
// module source (see findArchconfSource).
type configBuild struct {
	binary  string
	marker  string
	cleanup func()
}

func buildConfig(ctx context.Context, configPath string) (*configBuild, error) {
	workDir, err := os.MkdirTemp("", "ac-config-*")
	if err != nil {
		return nil, fmt.Errorf("creating build directory: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(workDir) }

	binary := filepath.Join(workDir, "configuration")
	build := &configBuild{
		binary:  binary,
		marker:  filepath.Join(workDir, "applied"),
		cleanup: cleanup,
	}
	configDir := filepath.Dir(configPath)

	if _, ok := findModuleRoot(configDir); ok {
		if err := buildConfigModule(ctx, configDir, binary); err != nil {
			cleanup()
			return nil, err
		}
		return build, nil
	}

	if err := buildConfigStandalone(ctx, configPath, workDir, binary); err != nil {
		cleanup()
		return nil, err
	}
	return build, nil
}

func buildConfigModule(ctx context.Context, configDir, binary string) error {
	goBin, err := goBinary()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, goBin, "build", "-o", binary, ".")
	cmd.Dir = configDir
	if err := runBuild(ctx, cmd); err != nil {
		msg := err.Error()
		if strings.Contains(msg, "go.sum") || strings.Contains(msg, "updates to go.mod") || strings.Contains(msg, "missing go.sum") {
			return fmt.Errorf("%w\nhint: run `go mod tidy` in %s", err, configDir)
		}
		return err
	}
	return nil
}

// buildConfigStandalone compiles a configuration that is not part of a Go
// module. Only the configuration package (configuration.go and sibling files
// declaring package main) is copied into a temporary module; local imports
// outside that package require a real go.mod.
func buildConfigStandalone(ctx context.Context, configPath, workDir, binary string) error {
	goBin, err := goBinary()
	if err != nil {
		return err
	}
	sourceDir, err := findArchconfSource()
	if err != nil {
		return fmt.Errorf("%w\nconfiguration %s is not inside a Go module: add a go.mod (with require/replace %s) or set ARCHCONF_SRC to the archconf source directory", err, configPath, archconfModulePath)
	}

	moduleDir := filepath.Join(workDir, "src")
	if err := os.MkdirAll(moduleDir, 0o700); err != nil {
		return fmt.Errorf("creating temporary module: %w", err)
	}
	if err := copyMainPackage(configPath, moduleDir); err != nil {
		return err
	}

	goMod := fmt.Sprintf("module archconf-config\n\ngo %s\n\nrequire %s v0.0.0\n\nreplace %s => %s\n",
		goDirectiveVersion(sourceDir), archconfModulePath, archconfModulePath, modPath(sourceDir))
	if err := os.WriteFile(filepath.Join(moduleDir, "go.mod"), []byte(goMod), 0o600); err != nil {
		return fmt.Errorf("writing temporary go.mod: %w", err)
	}

	cmd := exec.CommandContext(ctx, goBin, "build", "-mod=mod", "-o", binary, ".")
	cmd.Dir = moduleDir
	return runBuild(ctx, cmd)
}

func goBinary() (string, error) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		return "", errors.New("go toolchain not found in PATH; install Go to compile configuration.go")
	}
	return goBin, nil
}

func runBuild(ctx context.Context, cmd *exec.Cmd) error {
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("compiling configuration: %w", ctxErr)
	}
	output := strings.TrimRight(string(out), "\r\n")
	if output == "" {
		return fmt.Errorf("compiling configuration: %w", err)
	}
	return fmt.Errorf("compiling configuration: %w\n%s", err, output)
}

// copyMainPackage copies configPath and sibling files of package main into
// dst. Test files and files of other packages are ignored.
func copyMainPackage(configPath, dst string) error {
	configDir := filepath.Dir(configPath)
	entries, err := os.ReadDir(configDir)
	if err != nil {
		return fmt.Errorf("reading configuration directory: %w", err)
	}
	copied := false
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		srcPath := filepath.Join(configDir, name)
		src, err := os.ReadFile(srcPath)
		if err != nil {
			return fmt.Errorf("reading %s: %w", srcPath, err)
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, srcPath, src, parser.PackageClauseOnly)
		if err != nil {
			if srcPath != configPath {
				continue
			}
			return fmt.Errorf("parsing %s: %w", srcPath, err)
		}
		if file.Name.Name != "main" {
			continue
		}
		if err := os.WriteFile(filepath.Join(dst, name), src, 0o600); err != nil {
			return fmt.Errorf("copying %s: %w", srcPath, err)
		}
		if srcPath == configPath {
			copied = true
		}
	}
	if !copied {
		src, err := os.ReadFile(configPath)
		if err != nil {
			return fmt.Errorf("reading %s: %w", configPath, err)
		}
		if err := os.WriteFile(filepath.Join(dst, filepath.Base(configPath)), src, 0o600); err != nil {
			return fmt.Errorf("copying %s: %w", configPath, err)
		}
	}
	return nil
}

func findModuleRoot(dir string) (string, bool) {
	for {
		if info, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil && !info.IsDir() {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// findArchconfSource locates the archconf module source so a configuration
// without a go.mod can be compiled against it. It checks ARCHCONF_SRC first,
// then the source path recorded in this binary at build time.
func findArchconfSource() (string, error) {
	if src := strings.TrimSpace(os.Getenv("ARCHCONF_SRC")); src != "" {
		abs, err := filepath.Abs(src)
		if err != nil {
			return "", fmt.Errorf("resolving ARCHCONF_SRC: %w", err)
		}
		if !isArchconfModule(abs) {
			return "", fmt.Errorf("ARCHCONF_SRC=%s is not an archconf module source directory", src)
		}
		return abs, nil
	}

	if _, file, _, ok := runtime.Caller(0); ok {
		root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
		if isArchconfModule(root) {
			return root, nil
		}
	}
	return "", errors.New("cannot locate archconf module source")
}

func isArchconfModule(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module ")) == archconfModulePath
		}
	}
	return false
}

var goVersionRE = regexp.MustCompile(`^1\.\d+`)

func goDirectiveVersion(sourceDir string) string {
	if match := goVersionRE.FindString(strings.TrimPrefix(runtime.Version(), "go")); match != "" {
		return match
	}
	// Fall back to the go directive in archconf's own go.mod.
	if data, err := os.ReadFile(filepath.Join(sourceDir, "go.mod")); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[0] == "go" && goVersionRE.MatchString(fields[1]) {
				return fields[1]
			}
		}
	}
	return "1.26"
}

func modPath(path string) string {
	if strings.ContainsAny(path, " \t\"'`") {
		return strconv.Quote(path)
	}
	return path
}

func runConfig(ctx context.Context, build *configBuild, opts updateOptions, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	cmd := exec.Command(build.binary)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	acBin, err := os.Executable()
	if err != nil && opts.cacheURL != "" {
		return 0, fmt.Errorf("locating ac executable for cache helper: %w", err)
	}
	cmd.Env = withEnv(os.Environ(), map[string]string{
		acenv.DryRun:        boolEnv(opts.dryRun),
		acenv.Yes:           boolEnv(opts.yes),
		acenv.NoUpgrade:     boolEnv(opts.noUpgrade),
		acenv.NoRefresh:     boolEnv(opts.noRefresh),
		acenv.CacheURL:      opts.cacheURL,
		acenv.ACBin:         acBin,
		acenv.AppliedMarker: build.marker,
		acenv.RootHookID:    "",
	})
	if cwd, err := os.Getwd(); err == nil {
		cmd.Dir = cwd
	}

	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("starting compiled configuration: %w", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	select {
	case err := <-done:
		return finishConfigRun(ctx, err)
	case <-ctx.Done():
		// Forward an interrupt so the configuration can cancel its context and
		// stop its own children (pacman, makepkg, sudo, hooks). Escalate to
		// SIGKILL if it does not exit in time.
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		return 130, nil
	}
}

func finishConfigRun(ctx context.Context, err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	if ctx.Err() != nil {
		return 130, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return 128 + int(status.Signal()), fmt.Errorf("configuration terminated by signal %s", status.Signal())
		}
		if code := exitErr.ExitCode(); code >= 0 {
			return code, nil
		}
		return 1, nil
	}
	return 0, fmt.Errorf("running compiled configuration: %w", err)
}

func boolEnv(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func withEnv(env []string, overrides map[string]string) []string {
	result := make([]string, 0, len(env)+len(overrides))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if _, replaced := overrides[key]; replaced {
			continue
		}
		result = append(result, entry)
	}
	for key, value := range overrides {
		result = append(result, key+"="+value)
	}
	return result
}
