package programs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pirST/archconf"
	"github.com/pirST/archconf/internal/acenv"
)

func fixturePacmanConf(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pacman.conf")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	old := pacmanConfPath
	pacmanConfPath = path
	t.Cleanup(func() { pacmanConfPath = old })
	return path
}

func fakeACBin(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunPacmanCacheConfigGeneratedAndCleanedUp(t *testing.T) {
	h := newTestHooks(t)
	fixturePacmanConf(t, `[options]
Architecture = x86_64
#XferCommand = /usr/bin/curl -L -C - -f -o %o %u
XferCommand = /bin/false

[core]
Include = /etc/pacman.d/mirrorlist
`)
	acBin := fakeACBin(t, "ac binary")
	t.Setenv(acenv.ACBin, acBin)

	var configPath, helperPath, configText string
	var helperMode os.FileMode
	var helperText []byte
	h.onRunRoot = func(args []string) {
		if len(args) >= 2 && args[0] == "--config" {
			configPath = args[1]
			helperPath = filepath.Join(filepath.Dir(configPath), "ac")
			if info, err := os.Stat(helperPath); err != nil {
				t.Errorf("stat cache helper copy: %v", err)
			} else {
				helperMode = info.Mode().Perm()
			}
			if data, err := os.ReadFile(helperPath); err == nil {
				helperText = data
			} else {
				t.Errorf("reading cache helper copy: %v", err)
			}
			data, err := os.ReadFile(configPath)
			if err != nil {
				t.Errorf("reading temporary pacman config: %v", err)
				return
			}
			configText = string(data)
		}
	}
	var out, errOut bytes.Buffer
	env := &archconf.Env{CacheURL: "http://cache.local:8080/", Stdout: &out, Stderr: &errOut}
	if err := runPacman(context.Background(), env, []string{"-Sy", "--noconfirm"}); err != nil {
		t.Fatalf("runPacman() error: %v", err)
	}

	if len(h.runCalls) != 1 {
		t.Fatalf("runRoot calls = %d, want 1", len(h.runCalls))
	}
	gotArgs := strings.Join(h.runCalls[0].args, "|")
	wantArgs := "--config|" + configPath + "|-Sy|--noconfirm"
	if gotArgs != wantArgs {
		t.Fatalf("pacman args = %q, want %q", gotArgs, wantArgs)
	}
	if configPath == "" || configText == "" {
		t.Fatalf("temporary config was not read (path=%q)", configPath)
	}
	// The original ac binary is in a private directory; a world-executable copy
	// next to the temporary config must be used so pacman's download user can
	// execute it.
	if helperPath == "" || helperMode&0o111 == 0 {
		t.Fatalf("cache helper copy missing or not executable: path=%q mode=%v", helperPath, helperMode)
	}
	if !bytes.Equal(helperText, []byte("#!/bin/sh\nexit 0\n")) {
		t.Fatalf("cache helper copy does not match source: %q", helperText)
	}
	wantXfer := "XferCommand = " + helperPath + " _xfer --cache http://cache.local:8080 %u %o"
	if !strings.Contains(configText, wantXfer) {
		t.Fatalf("config lacks expected XferCommand %q:\n%s", wantXfer, configText)
	}
	if strings.Contains(configText, "XferCommand = /bin/false") {
		t.Fatalf("old active XferCommand was not replaced:\n%s", configText)
	}
	if !strings.Contains(configText, "#XferCommand = /usr/bin/curl") {
		t.Fatalf("commented XferCommand was not preserved:\n%s", configText)
	}
	if !strings.Contains(configText, "Include = /etc/pacman.d/mirrorlist") {
		t.Fatalf("repository section was not preserved:\n%s", configText)
	}
	if _, err := os.Stat(configPath); !os.IsNotExist(err) {
		t.Fatalf("temporary config still exists after runPacman: %v", err)
	}
	if _, err := os.Stat(helperPath); !os.IsNotExist(err) {
		t.Fatalf("cache helper copy still exists after runPacman: %v", err)
	}
}

func TestRunPacmanWithoutCacheUsesPlainArgs(t *testing.T) {
	h := newTestHooks(t)
	oldConf := pacmanConfPath
	pacmanConfPath = filepath.Join(t.TempDir(), "does-not-exist.conf")
	t.Cleanup(func() { pacmanConfPath = oldConf })
	var out, errOut bytes.Buffer
	env := &archconf.Env{Stdout: &out, Stderr: &errOut}
	if err := runPacman(context.Background(), env, []string{"-S", "--noconfirm", "--needed", "jq"}); err != nil {
		t.Fatalf("runPacman() error: %v", err)
	}
	args := strings.Join(h.runCalls[0].args, "|")
	if args != "-S|--noconfirm|--needed|jq" {
		t.Fatalf("pacman args = %q, want plain args without --config", args)
	}
}

func TestRunPacmanRejectsInvalidCacheURL(t *testing.T) {
	h := newTestHooks(t)
	fixturePacmanConf(t, "[options]\n")
	t.Setenv(acenv.ACBin, fakeACBin(t, "ac"))
	env := &archconf.Env{CacheURL: "ftp://cache.local", Stdout: io.Discard, Stderr: io.Discard}
	err := runPacman(context.Background(), env, []string{"-Sy"})
	if err == nil || !strings.Contains(err.Error(), "validating cache URL") {
		t.Fatalf("runPacman() error = %v, want cache URL validation error", err)
	}
	if len(h.runCalls) != 0 {
		t.Fatalf("pacman ran despite invalid cache URL: %v", h.runCalls)
	}
}

func TestRunPacmanCacheRequiresACBinary(t *testing.T) {
	h := newTestHooks(t)
	fixturePacmanConf(t, "[options]\n")
	t.Setenv(acenv.ACBin, "")
	oldLookPath := lookPath
	lookPath = func(string) (string, error) { return "", errors.New("not found") }
	t.Cleanup(func() { lookPath = oldLookPath })
	env := &archconf.Env{CacheURL: "http://cache.local", Stdout: io.Discard, Stderr: io.Discard}
	err := runPacman(context.Background(), env, []string{"-Sy"})
	if err == nil || !strings.Contains(err.Error(), "requires running through") {
		t.Fatalf("runPacman() error = %v, want missing ac helper error", err)
	}
	if len(h.runCalls) != 0 {
		t.Fatalf("pacman ran without a cache helper: %v", h.runCalls)
	}
}

func TestXferWord(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"/usr/bin/ac", "/usr/bin/ac"},
		{"http://cache.local:8080", "http://cache.local:8080"},
		{"/path with space/ac", `"/path with space/ac"`},
		{`/path/with"quote/ac`, `"/path/with\"quote/ac"`},
	} {
		got, err := xferWord(tc.in)
		if err != nil {
			t.Errorf("xferWord(%q) error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("xferWord(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{"", "line\nbreak", "nul\x00byte"} {
		if got, err := xferWord(bad); err == nil {
			t.Errorf("xferWord(%q) = %q, want error", bad, got)
		}
	}
}

func TestInjectXferCommand(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{
			name: "no options section",
			in:   "[core]\nInclude = /etc/pacman.d/mirrorlist\n",
			want: []string{"[options]\nXferCommand = helper", "Include = /etc/pacman.d/mirrorlist"},
		},
		{
			name: "inserted at end of options",
			in:   "[options]\nArchitecture = x86_64\n\n[core]\nServer = x\n",
			want: []string{"Architecture = x86_64\n\nXferCommand = helper\n[core]", "Server = x"},
		},
		{
			name: "replaces active directive and keeps comments",
			in:   "[options]\n#XferCommand = old\nXferCommand = /bin/false\nXferCommand = /bin/other\n[core]\n",
			want: []string{"#XferCommand = old\nXferCommand = helper\n[core]"},
		},
		{
			name: "options at end without newline",
			in:   "[core]\nServer = x\n[options]\nArchitecture = x86_64",
			want: []string{"[options]\nArchitecture = x86_64\nXferCommand = helper"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := injectXferCommand(tt.in, "helper")
			if err != nil {
				t.Fatalf("injectXferCommand() error: %v", err)
			}
			if count := strings.Count(got, "XferCommand = helper"); count != 1 {
				t.Errorf("XferCommand inserted %d times, want 1:\n%s", count, got)
			}
			for _, want := range tt.want {
				if !strings.Contains(got, want) {
					t.Errorf("result missing %q:\n%s", want, got)
				}
			}
			if strings.Contains(got, "/bin/false") || strings.Contains(got, "/bin/other") {
				t.Errorf("old active XferCommand survived:\n%s", got)
			}
		})
	}
}

func TestRepoRunPassesCacheConfigToAllPacmanCalls(t *testing.T) {
	cleanQueue(t)
	h := newTestHooks(t)
	fixturePacmanConf(t, "[options]\nArchitecture = x86_64\n\n[core]\nServer = https://mirror/$repo/os/$arch\n")
	acBin := fakeACBin(t, "ac")
	t.Setenv(acenv.ACBin, acBin)
	h.repo.targets["jq"] = []repoPkg{{Name: "jq", Version: "1.0-1", Repo: "extra"}}
	App("jq")

	var configs []string
	h.onRunRoot = func(args []string) {
		if len(args) < 2 || args[0] != "--config" {
			t.Errorf("pacman call without --config: %v", args)
			return
		}
		data, err := os.ReadFile(args[1])
		if err != nil {
			t.Errorf("reading config %s: %v", args[1], err)
			return
		}
		helper := filepath.Join(filepath.Dir(args[1]), "ac")
		if info, err := os.Stat(helper); err != nil || info.Mode().Perm()&0o111 == 0 {
			t.Errorf("cache helper %s missing or not executable: %v", helper, err)
		}
		configs = append(configs, string(data))
		if !strings.Contains(string(data), "XferCommand = "+helper+" _xfer --cache http://cache.local:8080 %u %o") {
			t.Errorf("config lacks cache XferCommand:\n%s", data)
		}
	}
	var out, errOut bytes.Buffer
	err := archconf.Run(context.Background(), archconf.Options{
		Yes:      true,
		CacheURL: "http://cache.local:8080",
		Stdout:   &out,
		Stderr:   &errOut,
	})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if len(h.runCalls) != 2 {
		t.Fatalf("pacman calls = %d, want 2 (refresh + install): %v", len(h.runCalls), h.runCalls)
	}
	for i, call := range h.runCalls {
		if call.args[0] != "--config" {
			t.Fatalf("call %d args = %v, want --config first", i, call.args)
		}
		if _, err := os.Stat(call.args[1]); !os.IsNotExist(err) {
			t.Fatalf("call %d left temporary config %s: %v", i, call.args[1], err)
		}
	}
	gotFirst := strings.Join(h.runCalls[0].args[2:], " ")
	gotSecond := strings.Join(h.runCalls[1].args[2:], " ")
	if gotFirst != "-Sy --noconfirm" {
		t.Fatalf("first pacman call = %q, want -Sy --noconfirm", gotFirst)
	}
	if gotSecond != "-S --noconfirm --needed jq" {
		t.Fatalf("second pacman call = %q, want -S --noconfirm --needed jq", gotSecond)
	}
	if len(configs) != 2 {
		t.Fatalf("captured configs = %d, want 2", len(configs))
	}
	if !strings.Contains(errOut.String(), ":: Refreshing package databases...") {
		t.Fatalf("stderr = %q, want refresh message", errOut.String())
	}
}
