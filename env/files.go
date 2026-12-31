package env

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pirST/archconf"
)

const (
	globalFileName = "80-archconf.conf"
	userFileName   = "90-archconf.conf"
	managedHeader  = "# Managed by archconf env package; do not edit.\n"
)

// System-facing operations are variables so tests can replace them.
var (
	globalEnvironmentDir = "/etc/environment.d"
	lookupUser           = user.Lookup
	geteuid              = os.Geteuid
	chownPath            = os.Chown
	runEnvHook           = func(ctx context.Context, env *archconf.Env, h archconf.Hook) error {
		if env == nil {
			env = &archconf.Env{}
		}
		return env.RunHook(ctx, h)
	}
)

type envTarget struct {
	global bool
	user   string
	home   string
	uid    int
	gid    int
	path   string
}

func (t envTarget) rootRequired(euid int) bool {
	if t.global {
		return euid != 0
	}
	return euid != t.uid
}

func (r *envResource) resolveTarget() (envTarget, error) {
	if !r.targeted {
		return envTarget{
			global: true,
			uid:    0,
			gid:    0,
			path:   filepath.Join(globalEnvironmentDir, globalFileName),
		}, nil
	}
	info, err := lookupUser(r.targetUser)
	if err != nil {
		return envTarget{}, fmt.Errorf("user %q: %w", r.targetUser, err)
	}
	uid, err := strconv.Atoi(info.Uid)
	if err != nil {
		return envTarget{}, fmt.Errorf("user %q: invalid uid %q", r.targetUser, info.Uid)
	}
	gid, err := strconv.Atoi(info.Gid)
	if err != nil {
		return envTarget{}, fmt.Errorf("user %q: invalid gid %q", r.targetUser, info.Gid)
	}
	if info.HomeDir == "" || !filepath.IsAbs(info.HomeDir) {
		return envTarget{}, fmt.Errorf("user %q has no absolute home directory", r.targetUser)
	}
	home := filepath.Clean(info.HomeDir)
	return envTarget{
		user: r.targetUser,
		home: home,
		uid:  uid,
		gid:  gid,
		path: filepath.Join(home, ".config", "environment.d", userFileName),
	}, nil
}

// formatAssignment renders one environment.d assignment. Values are always
// double-quoted so whitespace and special characters survive parsing. The
// environment.d format expands "$" even inside quotes, so a literal dollar is
// represented as "$$"; backslash, double quote and backtick are escaped with a
// backslash.
func formatAssignment(a assignment) (string, error) {
	if err := validateEnvName(a.name); err != nil {
		return "", err
	}
	if err := validateEnvValue(a.value); err != nil {
		return "", fmt.Errorf("environment variable %q: %w", a.name, err)
	}
	var b strings.Builder
	b.WriteString(a.name)
	b.WriteString(`="`)
	for _, r := range a.value {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '$':
			b.WriteString(`$$`)
		case '`':
			b.WriteString("\\`")
		default:
			b.WriteRune(r)
		}
	}
	b.WriteString("\"\n")
	return b.String(), nil
}

func renderEnvFile(assignments []assignment) (string, error) {
	var b strings.Builder
	b.WriteString(managedHeader)
	for _, a := range assignments {
		line, err := formatAssignment(a)
		if err != nil {
			return "", err
		}
		b.WriteString(line)
	}
	return b.String(), nil
}

// writeEnvFile writes content to target if it differs from the current file.
// When asRoot is true, newly created directories and the file are chowned to
// the target (root for global, the target user for a user scope).
func writeEnvFile(t envTarget, content string, asRoot bool) error {
	if data, err := os.ReadFile(t.path); err == nil {
		if string(data) == content {
			return nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("reading %s: %w", t.path, err)
	}
	dir := filepath.Dir(t.path)
	if asRoot {
		if t.global {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return fmt.Errorf("creating %s: %w", dir, err)
			}
		} else {
			if err := ensureUserDir(dir, t.home, t.uid, t.gid); err != nil {
				return err
			}
		}
	} else {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("creating %s: %w", dir, err)
		}
	}

	tmp, err := os.CreateTemp(dir, "."+filepath.Base(t.path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("creating temporary file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.WriteString(content); err != nil {
		cleanup()
		return fmt.Errorf("writing %s: %w", t.path, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return fmt.Errorf("setting permissions on %s: %w", t.path, err)
	}
	if asRoot {
		uid, gid := 0, 0
		if !t.global {
			uid, gid = t.uid, t.gid
		}
		if err := chownPath(tmpName, uid, gid); err != nil {
			cleanup()
			return fmt.Errorf("setting owner of %s: %w", t.path, err)
		}
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("closing %s: %w", t.path, err)
	}
	if err := os.Rename(tmpName, t.path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("replacing %s: %w", t.path, err)
	}
	return nil
}

// ensureUserDir creates missing directories between home and dir, owning them
// by the target user. Existing directories are left untouched.
func ensureUserDir(dir, home string, uid, gid int) error {
	homeInfo, err := os.Stat(home)
	if err != nil {
		return fmt.Errorf("accessing home directory %s: %w", home, err)
	}
	if !homeInfo.IsDir() {
		return fmt.Errorf("home path %s is not a directory", home)
	}
	rel, err := filepath.Rel(home, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("refusing to create directory %s outside home %s", dir, home)
	}
	current := home
	for _, part := range strings.Split(rel, string(os.PathSeparator)) {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Stat(current)
		if err == nil {
			if !info.IsDir() {
				return fmt.Errorf("%s is not a directory", current)
			}
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("checking %s: %w", current, err)
		}
		if err := os.Mkdir(current, 0o755); err != nil {
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			return fmt.Errorf("creating %s: %w", current, err)
		}
		if err := chownPath(current, uid, gid); err != nil {
			return fmt.Errorf("setting owner of %s: %w", current, err)
		}
		if err := os.Chmod(current, 0o755); err != nil {
			return fmt.Errorf("setting permissions on %s: %w", current, err)
		}
	}
	return nil
}
