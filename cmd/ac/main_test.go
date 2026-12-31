package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repository root %s has no go.mod: %v", root, err)
	}
	return root
}

func TestRunHelp(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"-h"}, {"help"}} {
		var out, errOut bytes.Buffer
		if code := run(args, nil, &out, &errOut); code != 0 {
			t.Fatalf("%v: exit code = %d, want 0", args, code)
		}
		text := out.String()
		for _, want := range []string{
			"ac update", "Commands:",
			"Global options:",
			"-f, --file PATH", "configuration file or directory",
			"--dry-run", "validate and print the plan",
			"-y, --yes", "do not ask for confirmation",
			"--no-upgrade", "do not upgrade installed ones",
			"--no-refresh", "do not refresh package databases",
			"--cache URL", "HTTP cache base URL",
			"-h, --help", "show this help",
			"-V, --version", "show version",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%v: help misses %q:\n%s", args, want, text)
			}
		}
		if errOut.Len() != 0 {
			t.Fatalf("%v: stderr = %q", args, errOut.String())
		}
	}
}

func TestRunHelpTopics(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"help", "update"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("help update: exit code = %d, want 0", code)
	}
	for _, want := range []string{"ac update - apply configuration.go", "Options:", "--cache URL", "--no-refresh"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("help update misses %q:\n%s", want, out.String())
		}
	}
	if errOut.Len() != 0 {
		t.Fatalf("help update: stderr = %q", errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run([]string{"help", "nope"}, nil, &out, &errOut); code != 2 {
		t.Fatalf("help nope: exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), `unknown help topic "nope"`) {
		t.Fatalf("help nope: stderr = %q", errOut.String())
	}
	if !strings.Contains(errOut.String(), "Options for \"ac update\"") {
		t.Fatalf("help nope: usage lacks options:\n%s", errOut.String())
	}
}

func TestRunVersion(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"--version"}, nil, &out, &bytes.Buffer{}); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if got := strings.TrimSpace(out.String()); got != "ac "+version {
		t.Fatalf("stdout = %q", got)
	}
}

func TestRunUnknownCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"frobnicate"}, nil, &out, &errOut); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), `unknown command "frobnicate"`) {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestUpdateHelp(t *testing.T) {
	for _, flag := range []string{"-h", "--help"} {
		var out, errOut bytes.Buffer
		if code := run([]string{"update", flag}, nil, &out, &errOut); code != 0 {
			t.Fatalf("%s: exit code = %d, want 0", flag, code)
		}
		if !strings.Contains(out.String(), "ac update - apply configuration.go") {
			t.Fatalf("%s: stdout = %q", flag, out.String())
		}
		if !strings.Contains(out.String(), "--no-refresh") {
			t.Fatalf("%s: stdout lacks --no-refresh:\n%s", flag, out.String())
		}
	}
}

func TestUpdateArgumentErrors(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"update", "a.go", "b.go"}, nil, &out, &errOut); code != 2 {
		t.Fatalf("two paths: exit code = %d, want 2", code)
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"update", "--file", "a.go", "b.go"}, nil, &out, &errOut); code != 2 {
		t.Fatalf("--file plus path: exit code = %d, want 2", code)
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"update", "--bogus"}, nil, &out, &errOut); code != 2 {
		t.Fatalf("unknown flag: exit code = %d, want 2", code)
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"update", "config.go", "--file"}, nil, &out, &errOut); code != 2 {
		t.Fatalf("missing --file value: exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "requires a value") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestUpdateAcceptsFlagsAfterPath(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run([]string{"update", "does-not-exist.go", "--help"}, nil, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "ac update - apply configuration.go") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestSplitUpdateArgsCacheFlag(t *testing.T) {
	flags, positional, err := splitUpdateArgs([]string{"configuration.go", "--cache", "http://cache.local:8080", "--yes"})
	if err != nil {
		t.Fatalf("splitUpdateArgs() error: %v", err)
	}
	if got, want := strings.Join(flags, "|"), "--cache|http://cache.local:8080|--yes"; got != want {
		t.Fatalf("flags = %q, want %q", got, want)
	}
	if got, want := strings.Join(positional, "|"), "configuration.go"; got != want {
		t.Fatalf("positional = %q, want %q", got, want)
	}
}

func TestUpdateRefusesRoot(t *testing.T) {
	old := geteuid
	geteuid = func() int { return 0 }
	t.Cleanup(func() { geteuid = old })

	var out, errOut bytes.Buffer
	if code := run([]string{"update"}, nil, &out, &errOut); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "refusing to run as root") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestUpdateMissingConfig(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"update", "--file", filepath.Join(t.TempDir(), "nope.go")}, nil, &out, &errOut); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "configuration file not found") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestResolveConfigPathDirectoryAndDefault(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "configuration.go"), "package main\nfunc main() {}\n")

	got, err := resolveConfigPath(dir)
	if err != nil {
		t.Fatalf("resolveConfigPath(dir) error = %v", err)
	}
	want := filepath.Join(dir, "configuration.go")
	if got != want {
		t.Fatalf("resolveConfigPath(dir) = %q, want %q", got, want)
	}

	t.Chdir(dir)
	got, err = resolveConfigPath("")
	if err != nil {
		t.Fatalf("resolveConfigPath(\"\") error = %v", err)
	}
	if got != want {
		t.Fatalf("resolveConfigPath(\"\") = %q, want %q", got, want)
	}
}

func TestValidateConfigSource(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			name:    "valid",
			content: "package main\n\nfunc main() {}\n",
		},
		{
			name:    "wrong package",
			content: "package config\n\nfunc main() {}\n",
			wantErr: "must be package main",
		},
		{
			name:    "no main",
			content: "package main\n\nfunc helper() {}\n",
			wantErr: "must define func main()",
		},
		{
			name:    "syntax error",
			content: "package main\n\nfunc main( {\n",
			wantErr: "parsing",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(tt.name, " ", "_")+".go")
			writeFile(t, path, tt.content)
			err := validateConfigSource(path)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("validateConfigSource() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("validateConfigSource() error = %v, want substring %q", err, tt.wantErr)
			}
		})
	}
}

func TestWithEnvOverrides(t *testing.T) {
	env := withEnv([]string{"A=1", "ARCHCONF_DRY_RUN=1", "B=2"}, map[string]string{
		"ARCHCONF_DRY_RUN": "0",
		"ARCHCONF_YES":     "1",
	})
	got := strings.Join(env, "\n")
	if strings.Contains(got, "ARCHCONF_DRY_RUN=1") {
		t.Fatalf("old value not removed: %v", env)
	}
	for _, want := range []string{"A=1", "B=2", "ARCHCONF_DRY_RUN=0", "ARCHCONF_YES=1"} {
		if !strings.Contains(got, want) {
			t.Errorf("env missing %q: %v", want, env)
		}
	}
}

func TestUpdateRunsModuleConfigAndForwardsFlags(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping go build integration test in short mode")
	}
	dir := t.TempDir()
	goMod := "module testconf\n\ngo 1.26\n\nrequire github.com/pirST/archconf v0.0.0\n\nreplace github.com/pirST/archconf => " + repoRoot(t) + "\n"
	writeFile(t, filepath.Join(dir, "go.mod"), goMod)
	writeFile(t, filepath.Join(dir, "configuration.go"), `package main

import (
	"fmt"
	"os"

	"github.com/pirST/archconf"
)

func main() {
	defer archconf.Apply()

	fmt.Println("config ran")
	fmt.Printf("dry=%s yes=%s noup=%s norefresh=%s cache=%s acbin=%s\n",
		os.Getenv("ARCHCONF_DRY_RUN"),
		os.Getenv("ARCHCONF_YES"),
		os.Getenv("ARCHCONF_NO_UPGRADE"),
		os.Getenv("ARCHCONF_NO_REFRESH"),
		os.Getenv("ARCHCONF_CACHE_URL"),
		os.Getenv("ARCHCONF_AC_BIN"))
}
`)

	t.Chdir(dir)
	var out, errOut bytes.Buffer
	code := run([]string{"update", "--dry-run", "--yes", "--no-upgrade", "--no-refresh", "--cache", "http://cache.example:8080"}, nil, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, errOut.String())
	}
	for _, want := range []string{"config ran", "dry=1 yes=1 noup=1 norefresh=1 cache=http://cache.example:8080 acbin="} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout missing %q:\n%s", want, out.String())
		}
	}
}

func TestUpdateRejectsInvalidCacheURL(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run([]string{"update", "--cache", "ftp://cache.example"}, nil, &out, &errOut)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr: %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "--cache") {
		t.Fatalf("stderr = %q, want --cache error", errOut.String())
	}
}

func TestUpdateRejectsConfigWithoutApply(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping go build integration test in short mode")
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module testconf\n\ngo 1.26\n")
	writeFile(t, filepath.Join(dir, "configuration.go"), "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"no apply\") }\n")

	var out, errOut bytes.Buffer
	code := run([]string{"update", "--yes", "--file", dir}, strings.NewReader(""), &out, &errOut)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr: %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "did not complete archconf.Apply") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestUpdateReturnsChildExitCode(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping go build integration test in short mode")
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module testconf\n\ngo 1.26\n")
	writeFile(t, filepath.Join(dir, "configuration.go"), "package main\n\nimport \"os\"\n\nfunc main() { os.Exit(7) }\n")

	var out, errOut bytes.Buffer
	code := run([]string{"update", "--file", dir}, nil, &out, &errOut)
	if code != 7 {
		t.Fatalf("exit code = %d, want 7; stderr: %s", code, errOut.String())
	}
}

func TestUpdateReportsCompileErrors(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping go build integration test in short mode")
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module testconf\n\ngo 1.26\n")
	writeFile(t, filepath.Join(dir, "configuration.go"), "package main\n\nvar _ int = \"not an int\"\n\nfunc main() {}\n")

	var out, errOut bytes.Buffer
	code := run([]string{"update", "--file", dir}, nil, &out, &errOut)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr: %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "compiling configuration") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

const archconfSmokeConfig = `package main

import (
	"context"
	"fmt"

	"github.com/pirST/archconf"
)

func main() {
	defer archconf.Apply()

	archconf.Always(func(context.Context) error {
		fmt.Println("hook ran")
		return nil
	}, archconf.WithName("smoke"))
}
`

func TestUpdateBuildsStandaloneArchconfConfig(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping go build integration test in short mode")
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "configuration.go"), archconfSmokeConfig)

	var out, errOut bytes.Buffer
	code := run([]string{"update", "--dry-run", "--file", dir}, nil, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, errOut.String())
	}
	for _, want := range []string{"Update plan:", `run "smoke"`, "Dry run: no changes were applied."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout missing %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "hook ran") {
		t.Fatal("hook ran during dry-run")
	}
}

func TestUpdateAppliesArchconfConfigFromModule(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping go build integration test in short mode")
	}
	dir := t.TempDir()
	goMod := "module testconf\n\ngo 1.26\n\nrequire github.com/pirST/archconf v0.0.0\n\nreplace github.com/pirST/archconf => " + repoRoot(t) + "\n"
	writeFile(t, filepath.Join(dir, "go.mod"), goMod)
	writeFile(t, filepath.Join(dir, "configuration.go"), archconfSmokeConfig)

	var out, errOut bytes.Buffer
	code := run([]string{"update", dir, "--yes"}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, errOut.String())
	}
	for _, want := range []string{`run "smoke"`, "hook ran", "Update complete."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout missing %q:\n%s", want, out.String())
		}
	}
}

func TestUpdateRootHookForwardsUserEnvAndKeepsArgsClean(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping go build integration test in short mode")
	}
	home := os.Getenv("HOME")
	user := os.Getenv("USER")
	if home == "" {
		t.Skip("HOME is not set")
	}

	fakeBin := t.TempDir()
	sudo := filepath.Join(fakeBin, "sudo")
	// Simulate sudo's env_reset: the configuration only sees the environment
	// explicitly passed by the runtime through env(1).
	writeFile(t, sudo, "#!/bin/sh\nif [ \"$1\" = \"--\" ]; then shift; fi\nexec /usr/bin/env -i \"$@\"\n")
	if err := os.Chmod(sudo, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	dir := t.TempDir()
	goMod := "module testconf\n\ngo 1.26\n\nrequire github.com/pirST/archconf v0.0.0\n\nreplace github.com/pirST/archconf => " + repoRoot(t) + "\n"
	writeFile(t, filepath.Join(dir, "go.mod"), goMod)
	writeFile(t, filepath.Join(dir, "configuration.go"), `package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/pirST/archconf"
)

func main() {
	flag.Parse()
	defer archconf.Apply()

	archconf.Always(func(context.Context) error {
		fmt.Printf("root-hook home=%q user=%q args=%d\n", os.Getenv("HOME"), os.Getenv("USER"), len(os.Args))
		return nil
	}, archconf.WithRoot(), archconf.WithName("env and args"))
}
`)

	var out, errOut bytes.Buffer
	code := run([]string{"update", "--yes", "--file", dir}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s; stdout: %s", code, errOut.String(), out.String())
	}
	text := out.String()
	if !strings.Contains(text, `root-hook home="`+home+`"`) {
		t.Fatalf("root hook did not receive HOME=%q:\n%s", home, text)
	}
	if user != "" && !strings.Contains(text, `user="`+user+`"`) {
		t.Fatalf("root hook did not receive USER=%q:\n%s", user, text)
	}
	if !strings.Contains(text, "args=1") {
		t.Fatalf("root hook received unexpected os.Args:\n%s", text)
	}
}

func TestUpdateRejectsIgnoredRunError(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping go build integration test in short mode")
	}
	dir := t.TempDir()
	goMod := "module testconf\n\ngo 1.26\n\nrequire github.com/pirST/archconf v0.0.0\n\nreplace github.com/pirST/archconf => " + repoRoot(t) + "\n"
	writeFile(t, filepath.Join(dir, "go.mod"), goMod)
	writeFile(t, filepath.Join(dir, "configuration.go"), `package main

import (
	"context"

	"github.com/pirST/archconf"
)

func main() {
	archconf.Always(nil) // invalid hook; Run returns a validation error
	_ = archconf.Run(context.Background(), archconf.Options{Yes: true})
}
`)

	var out, errOut bytes.Buffer
	code := run([]string{"update", "--yes", "--file", dir}, strings.NewReader(""), &out, &errOut)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr: %s; stdout: %s", code, errOut.String(), out.String())
	}
	if !strings.Contains(errOut.String(), "did not complete archconf.Apply") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestUpdateHintsGoModTidyForInstallDependencies(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping go build integration test in short mode")
	}
	dir := t.TempDir()
	goMod := "module tidyconf\n\ngo 1.26\n\nrequire github.com/pirST/archconf v0.0.0\n\nreplace github.com/pirST/archconf => " + repoRoot(t) + "\n"
	writeFile(t, filepath.Join(dir, "go.mod"), goMod)
	writeFile(t, filepath.Join(dir, "configuration.go"), `package main

import (
	"context"

	"github.com/pirST/archconf"
	_ "github.com/pirST/archconf/programs"
)

func main() {
	defer archconf.Apply()
	archconf.Always(func(context.Context) error { return nil }, archconf.WithName("tidy"))
}
`)

	var out, errOut bytes.Buffer
	code := run([]string{"update", "--dry-run", "--file", dir}, nil, &out, &errOut)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr: %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "go mod tidy") {
		t.Fatalf("stderr = %q, want go mod tidy hint", errOut.String())
	}
}

func TestUpdateReentrantApplyDoesNotDeadlock(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping go build integration test in short mode")
	}
	dir := t.TempDir()
	goMod := "module testconf\n\ngo 1.26\n\nrequire github.com/pirST/archconf v0.0.0\n\nreplace github.com/pirST/archconf => " + repoRoot(t) + "\n"
	writeFile(t, filepath.Join(dir, "go.mod"), goMod)
	writeFile(t, filepath.Join(dir, "configuration.go"), `package main

import (
	"context"
	"fmt"

	"github.com/pirST/archconf"
)

func main() {
	defer archconf.Apply()

	archconf.Always(func(context.Context) error {
		archconf.Apply() // must be ignored, not deadlock
		fmt.Println("reentrant hook finished")
		return nil
	}, archconf.WithName("reentrant"))
}
`)

	var out, errOut bytes.Buffer
	code := run([]string{"update", "--yes", "--file", dir}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s; stdout: %s", code, errOut.String(), out.String())
	}
	if !strings.Contains(out.String(), "reentrant hook finished") || !strings.Contains(out.String(), "Update complete.") {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestUpdateRunWithDeferredApplyRunsRootHookOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping go build integration test in short mode")
	}
	fakeBin := t.TempDir()
	sudo := filepath.Join(fakeBin, "sudo")
	writeFile(t, sudo, "#!/bin/sh\nif [ \"$1\" = \"--\" ]; then shift; fi\nexec /usr/bin/env -i \"$@\"\n")
	if err := os.Chmod(sudo, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	dir := t.TempDir()
	goMod := "module testconf\n\ngo 1.26\n\nrequire github.com/pirST/archconf v0.0.0\n\nreplace github.com/pirST/archconf => " + repoRoot(t) + "\n"
	writeFile(t, filepath.Join(dir, "go.mod"), goMod)
	writeFile(t, filepath.Join(dir, "configuration.go"), `package main

import (
	"context"
	"fmt"

	"github.com/pirST/archconf"
)

func main() {
	defer archconf.Apply()

	archconf.Always(func(context.Context) error {
		fmt.Println("root hook ran")
		return nil
	}, archconf.WithRoot(), archconf.WithName("root run+apply"))

	_ = archconf.Run(context.Background(), archconf.Options{Yes: true})
}
`)

	var out, errOut bytes.Buffer
	code := run([]string{"update", "--yes", "--file", dir}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s; stdout: %s", code, errOut.String(), out.String())
	}
	text := out.String()
	if got := strings.Count(text, "root hook ran"); got != 1 {
		t.Fatalf("root hook ran %d times, want 1:\n%s", got, text)
	}
	if strings.Contains(text, "Nothing to do") {
		t.Fatalf("deferred Apply ran a second empty update:\n%s", text)
	}
}

func TestUpdateRootHookFailureIsNotMaskedByIgnoredRun(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping go build integration test in short mode")
	}
	fakeBin := t.TempDir()
	sudo := filepath.Join(fakeBin, "sudo")
	writeFile(t, sudo, "#!/bin/sh\nif [ \"$1\" = \"--\" ]; then shift; fi\nexec /usr/bin/env -i \"$@\"\n")
	if err := os.Chmod(sudo, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	dir := t.TempDir()
	goMod := "module testconf\n\ngo 1.26\n\nrequire github.com/pirST/archconf v0.0.0\n\nreplace github.com/pirST/archconf => " + repoRoot(t) + "\n"
	writeFile(t, filepath.Join(dir, "go.mod"), goMod)
	writeFile(t, filepath.Join(dir, "configuration.go"), `package main

import (
	"context"
	"errors"

	"github.com/pirST/archconf"
)

func main() {
	archconf.Always(func(context.Context) error {
		return errors.New("root hook failed")
	}, archconf.WithRoot(), archconf.WithName("failing root hook"))

	// The error from Run is deliberately ignored and there is no deferred
	// Apply; the root-hook result marker must still make ac fail.
	_ = archconf.Run(context.Background(), archconf.Options{Yes: true})
}
`)

	var out, errOut bytes.Buffer
	code := run([]string{"update", "--yes", "--file", dir}, strings.NewReader(""), &out, &errOut)
	if code == 0 {
		t.Fatalf("exit code = 0, want failure; stdout: %s; stderr: %s", out.String(), errOut.String())
	}
	if strings.Contains(out.String(), "Update complete.") {
		t.Fatalf("failed update printed completion:\n%s", out.String())
	}
}

func TestUpdateRunsRootHookThroughSudo(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping go build integration test in short mode")
	}

	fakeBin := t.TempDir()
	sudo := filepath.Join(fakeBin, "sudo")
	writeFile(t, sudo, "#!/bin/sh\nif [ \"$1\" = \"--\" ]; then shift; fi\nexec \"$@\"\n")
	if err := os.Chmod(sudo, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	dir := t.TempDir()
	goMod := "module testconf\n\ngo 1.26\n\nrequire github.com/pirST/archconf v0.0.0\n\nreplace github.com/pirST/archconf => " + repoRoot(t) + "\n"
	writeFile(t, filepath.Join(dir, "go.mod"), goMod)
	writeFile(t, filepath.Join(dir, "configuration.go"), `package main

import (
	"context"
	"fmt"

	"github.com/pirST/archconf"
)

func main() {
	defer archconf.Apply()

	archconf.Always(func(context.Context) error {
		fmt.Println("root hook ran")
		return nil
	}, archconf.WithRoot(), archconf.WithName("root work"))
}
`)

	var out, errOut bytes.Buffer
	code := run([]string{"update", "--yes", "--file", dir}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s; stdout: %s", code, errOut.String(), out.String())
	}
	text := out.String()
	if strings.Count(text, "root hook ran") != 1 {
		t.Fatalf("root hook output count = %d, want 1:\n%s", strings.Count(text, "root hook ran"), text)
	}
	for _, want := range []string{"requires root (sudo)", "root hook ran", "Update complete."} {
		if !strings.Contains(text, want) {
			t.Errorf("stdout missing %q:\n%s", want, text)
		}
	}
}

func TestUpdateRunsDuplicateApplyRootHookOnce(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping go build integration test in short mode")
	}

	fakeBin := t.TempDir()
	sudo := filepath.Join(fakeBin, "sudo")
	writeFile(t, sudo, "#!/bin/sh\nif [ \"$1\" = \"--\" ]; then shift; fi\nexec \"$@\"\n")
	if err := os.Chmod(sudo, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	dir := t.TempDir()
	goMod := "module testconf\n\ngo 1.26\n\nrequire github.com/pirST/archconf v0.0.0\n\nreplace github.com/pirST/archconf => " + repoRoot(t) + "\n"
	writeFile(t, filepath.Join(dir, "go.mod"), goMod)
	writeFile(t, filepath.Join(dir, "configuration.go"), `package main

import (
	"context"
	"fmt"

	"github.com/pirST/archconf"
)

func main() {
	defer archconf.Apply()

	archconf.Always(func(context.Context) error {
		fmt.Println("root hook ran")
		return nil
	}, archconf.WithRoot(), archconf.WithName("root work"))

	// Both an explicit Apply and the deferred Apply must run the root hook
	// only once (including in the re-executed root process).
	archconf.Apply()
}
`)

	var out, errOut bytes.Buffer
	code := run([]string{"update", "--yes", "--file", dir}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s; stdout: %s", code, errOut.String(), out.String())
	}
	if got := strings.Count(out.String(), "root hook ran"); got != 1 {
		t.Fatalf("root hook ran %d times, want 1:\n%s", got, out.String())
	}
}
