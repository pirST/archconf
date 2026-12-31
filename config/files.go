package config

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/pirST/archconf"
)

// System-facing operations are variables so tests can replace them.
var (
	geteuid       = os.Geteuid
	accessPath    = syscall.Access
	chownPath     = os.Chown
	runConfigHook = func(ctx context.Context, env *archconf.Env, h archconf.Hook) error {
		if env == nil {
			env = &archconf.Env{}
		}
		return env.RunHook(ctx, h)
	}
)

type fileMeta struct {
	mode os.FileMode
	uid  int
	gid  int
}

func writeFileAtomic(path string, content []byte, asRoot bool) error {
	meta := fileMeta{mode: 0o644, uid: 0, gid: 0}
	existing := false
	if info, err := os.Stat(path); err == nil {
		existing = true
		meta.mode = info.Mode().Perm()
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			meta.uid = int(st.Uid)
			meta.gid = int(st.Gid)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("stat %s: %w", path, err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("creating temporary file for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(content); err != nil {
		cleanup()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := tmp.Chmod(meta.mode); err != nil {
		cleanup()
		return fmt.Errorf("setting permissions on %s: %w", path, err)
	}
	if asRoot {
		uid, gid := meta.uid, meta.gid
		if !existing {
			uid, gid = 0, 0
		}
		if err := chownPath(tmpName, uid, gid); err != nil {
			cleanup()
			return fmt.Errorf("setting owner of %s: %w", path, err)
		}
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("closing %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("replacing %s: %w", path, err)
	}
	return nil
}
