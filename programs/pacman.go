package programs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/pirST/archconf"
	"github.com/pirST/archconf/internal/acenv"
	"github.com/pirST/archconf/internal/cache"
)

// pacmanConfPath is the system pacman configuration copied when a temporary
// cache-enabled configuration is needed. Tests replace it with a fixture.
var pacmanConfPath = "/etc/pacman.conf"

// runPacman invokes pacman through sudo. When a cache URL is configured, it
// passes a temporary pacman configuration with XferCommand set to the internal
// `ac _xfer` helper; the temporary file is removed afterwards.
func runPacman(ctx context.Context, e *archconf.Env, args []string) error {
	var stdout, stderr io.Writer = io.Discard, io.Discard
	cacheURL := ""
	if e != nil {
		cacheURL = e.CacheURL
		if e.Stdout != nil {
			stdout = e.Stdout
		}
		if e.Stderr != nil {
			stderr = e.Stderr
		}
	}
	if cacheURL == "" {
		return runRoot(ctx, "pacman", args, stdout, stderr)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	configPath, cleanup, err := writePacmanCacheConfig(cacheURL)
	if err != nil {
		return err
	}
	defer cleanup()
	full := append([]string{"--config", configPath}, args...)
	return runRoot(ctx, "pacman", full, stdout, stderr)
}

// writePacmanCacheConfig creates a temporary pacman configuration based on
// pacmanConfPath with XferCommand pointing at `ac _xfer --cache URL`.
func writePacmanCacheConfig(cacheURL string) (string, func(), error) {
	base, err := cache.ValidateBaseURL(cacheURL)
	if err != nil {
		return "", func() {}, fmt.Errorf("validating cache URL: %w", err)
	}
	sourceBin, err := cacheHelperBinary()
	if err != nil {
		return "", func() {}, err
	}

	// Pacman 7 runs XferCommand as the unprivileged download user (usually
	// "alpm"), which cannot execute a binary under a private home directory and
	// only has write access to its temporary download directory. Put a
	// world-executable copy of ac next to the temporary config so XferCommand
	// can run it.
	dir, err := os.MkdirTemp(cacheTempBase(), "ac-pacman-*")
	if err != nil {
		return "", func() {}, fmt.Errorf("creating temporary pacman configuration directory: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	if err := os.Chmod(dir, 0o755); err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("setting permissions on temporary directory: %w", err)
	}
	helperBin := filepath.Join(dir, "ac")
	if err := copyHelperBinary(sourceBin, helperBin); err != nil {
		cleanup()
		return "", func() {}, err
	}

	acWord, err := xferWord(helperBin)
	if err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("quoting ac executable path: %w", err)
	}
	urlWord, err := xferWord(base.String())
	if err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("quoting cache URL: %w", err)
	}
	xfer := fmt.Sprintf("%s _xfer --cache %s %%u %%o", acWord, urlWord)

	data, err := os.ReadFile(pacmanConfPath)
	if err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("reading %s: %w", pacmanConfPath, err)
	}
	config, err := injectXferCommand(string(data), xfer)
	if err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("preparing pacman cache configuration: %w", err)
	}
	path := filepath.Join(dir, "pacman.conf")
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("writing temporary pacman configuration: %w", err)
	}
	return path, cleanup, nil
}

// cacheTempBase returns /tmp when it is world-traversable, because the pacman
// download user must be able to execute the helper copy placed there.
func cacheTempBase() string {
	if info, err := os.Stat("/tmp"); err == nil && info.IsDir() && info.Mode().Perm()&0o001 != 0 {
		return "/tmp"
	}
	return ""
}

func copyHelperBinary(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("opening ac executable for cache helper: %w", err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o755)
	if err != nil {
		return fmt.Errorf("creating cache helper executable: %w", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return fmt.Errorf("copying ac executable for cache helper: %w", err)
	}
	if err := out.Chmod(0o755); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return fmt.Errorf("setting cache helper permissions: %w", err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return fmt.Errorf("closing cache helper executable: %w", err)
	}
	return nil
}

func cacheHelperBinary() (string, error) {
	acBin := strings.TrimSpace(os.Getenv(acenv.ACBin))
	if acBin == "" {
		found, err := lookPath("ac")
		if err != nil || found == "" {
			return "", errors.New("cache requires running through `ac update` (ARCHCONF_AC_BIN is not set and ac is not in PATH)")
		}
		acBin = found
	}
	abs, err := filepath.Abs(acBin)
	if err != nil {
		return "", fmt.Errorf("resolving ac executable path for cache helper: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("ac executable for cache helper: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("ac executable for cache helper %s is a directory", abs)
	}
	return abs, nil
}

// xferWord quotes a word for pacman's wordsplit parser. Only whitespace and
// quotes need special treatment; newlines and NUL cannot appear in a config
// line.
func xferWord(word string) (string, error) {
	if word == "" {
		return "", errors.New("empty word")
	}
	if strings.ContainsAny(word, "\r\n\x00") {
		return "", errors.New("contains a newline or NUL byte")
	}
	if !strings.ContainsAny(word, " \t'\"") {
		return word, nil
	}
	return `"` + strings.ReplaceAll(word, `"`, `\"`) + `"`, nil
}

// injectXferCommand places XferCommand in the [options] section of a pacman
// configuration. An active XferCommand in that section is replaced; commented
// examples are preserved. A configuration without [options] gets one
// prepended.
func injectXferCommand(config, xfer string) (string, error) {
	lines := strings.Split(config, "\n")
	out := make([]string, 0, len(lines)+1)
	inOptions := false
	sawOptions := false
	inserted := false
	directive := "XferCommand = " + xfer

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if inOptions && !inserted {
				out = append(out, directive)
				inserted = true
			}
			section := strings.ToLower(strings.TrimSpace(trimmed[1 : len(trimmed)-1]))
			inOptions = section == "options"
			if inOptions {
				sawOptions = true
			}
			out = append(out, line)
			continue
		}
		if inOptions && !strings.HasPrefix(trimmed, "#") {
			key := trimmed
			if idx := strings.IndexByte(key, '='); idx >= 0 {
				key = strings.TrimSpace(key[:idx])
			}
			if strings.EqualFold(key, "XferCommand") {
				if !inserted {
					out = append(out, directive)
					inserted = true
				}
				continue
			}
		}
		out = append(out, line)
	}
	if inOptions && !inserted {
		out = append(out, directive)
		inserted = true
	}
	if !sawOptions {
		out = append([]string{"[options]", directive}, lines...)
	}
	return strings.Join(out, "\n"), nil
}
