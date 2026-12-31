package programs

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"time"

	aurrpc "github.com/Jguer/aur/rpc"

	"github.com/pirST/archconf"
	"github.com/pirST/archconf/internal/sys"
)

// System-facing operations are variables so tests can replace them. Tests
// replace them through the shared hooks helper; production code never
// reassigns them.
var (
	euid              = os.Geteuid
	lookPath          = exec.LookPath
	runRoot           = sys.RunRoot
	openCatalog       = newPacmanRepo
	newAURClient      = defaultAURClient
	prepareBuildUnit  = prepareUnit
	buildPreparedUnit = buildUnitFiles
)

func defaultAURClient() (aurClient, error) {
	return aurrpc.NewClient(aurrpc.WithHTTPClient(&http.Client{Timeout: 30 * time.Second}))
}

// environment returns a normalized copy of env: nil streams are redirected to
// io.Discard so resources can also be used directly as a library. The caller's
// Env is never modified.
func environment(env *archconf.Env) *archconf.Env {
	e := &archconf.Env{}
	if env != nil {
		*e = *env
	}
	if e.Stdout == nil {
		e.Stdout = io.Discard
	}
	if e.Stderr == nil {
		e.Stderr = io.Discard
	}
	return e
}

// runHooks executes the hooks in order and stops at the first error.
func runHooks(ctx context.Context, env *archconf.Env, hooks []archconf.Hook) error {
	for _, h := range hooks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := env.RunHook(ctx, h); err != nil {
			return err
		}
	}
	return nil
}

// collectHooks returns the pre- and post-install hooks of the handles that are
// part of the plan, in handle registration order.
func collectHooks(handles []*Package, planned map[string]bool) (pre, post []archconf.Hook) {
	for _, p := range handles {
		if !planned[p.name] {
			continue
		}
		for _, entry := range p.pre {
			pre = append(pre, entry.hook)
		}
		for _, entry := range p.post {
			post = append(post, entry.hook)
		}
	}
	return pre, post
}
