// Package env provides declarative environment variable settings.
//
// Set declares a variable for all users by default, or for one user with
// ForUser:
//
//	func main() {
//		defer archconf.Apply()
//
//		env.Set("EDITOR", "nvim")                         // /etc/environment.d/80-archconf.conf
//		env.Set("EDITOR", "vim", env.ForUser("alice"))    // alice's ~/.config/environment.d/90-archconf.conf
//	}
//
// Variables are written to environment.d drop-ins, which are read by the
// systemd user manager. They affect services started by the user manager (for
// example, graphical applications and user units), not arbitrary login shells
// or ssh sessions; a new user session or "systemctl --user daemon-reload" may be
// needed for existing services to pick up changes.
//
// The managed file contains exactly the variables declared for its scope:
// removing a Set call removes the variable on the next update (as long as at
// least one variable remains for that scope). Global variables are written to
// /etc/environment.d and user variables to ~<user>/.config/environment.d; a
// user file has a later name and therefore overrides global values for the same
// variable.
//
// Values are literal: "$" is escaped and is not expanded, and empty values are
// not supported by environment.d. The files are created with mode 0644, so do
// not put secrets in them. Global settings and settings for another user are
// applied through sudo; settings for the current user are written directly.
package env

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/pirST/archconf"
)

const (
	globalResourceKey  = "env/global"
	userResourcePrefix = "env/user/"
)

// Option customizes Set.
type Option func(*setOptions)

type setOptions struct {
	user     string
	targeted bool
}

// ForUser makes Set affect only the named user instead of all users. The user
// must exist; setting a variable for another user requires root (sudo).
func ForUser(username string) Option {
	return func(o *setOptions) {
		o.user = username
		o.targeted = true
	}
}

// Set declares environment variable name=value. By default the variable is set
// globally for all users; pass ForUser to set it for a specific user.
//
// The same variable may be set globally and for a user: the user value takes
// precedence. Setting the same variable twice in one scope is a validation
// error. The value is literal (no variable expansion); empty values and values
// containing newlines are rejected.
func Set(name, value string, opts ...Option) {
	var o setOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	resource := newResource(o.user, o.targeted)
	registered := archconf.Register(resource).(*envResource)
	registered.assignments = append(registered.assignments, assignment{name: name, value: value})
}

type assignment struct {
	name  string
	value string
}

type envResource struct {
	key         string
	targetUser  string
	targeted    bool
	assignments []assignment
	hook        archconf.Hook
}

func newResource(targetUser string, targeted bool) *envResource {
	key := globalResourceKey
	if targeted {
		key = userResourcePrefix + targetUser
	}
	r := &envResource{
		key:        key,
		targetUser: targetUser,
		targeted:   targeted,
	}
	r.hook = archconf.Hook{
		Name: key,
		Root: true,
		Fn:   r.writeAsRoot,
	}
	r.hook.ID = archconf.RootHookID("env", key, r.hook.Fn)
	return r
}

func (r *envResource) Key() string           { return r.key }
func (r *envResource) Stage() archconf.Stage { return archconf.StageFiles }

// Hooks exposes the root hook that writes the managed file. It is always
// present so a root-hook process can find it; for a current-user scope Apply
// writes directly and never invokes it.
func (r *envResource) Hooks() []archconf.Hook { return []archconf.Hook{r.hook} }

func (r *envResource) Validate() error {
	var errs []error
	if r.targeted {
		if err := validateUserName(r.targetUser); err != nil {
			errs = append(errs, err)
		}
	}
	if len(r.assignments) == 0 {
		errs = append(errs, errors.New("no environment variables declared"))
	}
	seen := make(map[string]bool, len(r.assignments))
	for _, a := range r.assignments {
		if err := validateEnvName(a.name); err != nil {
			errs = append(errs, err)
		}
		if err := validateEnvValue(a.value); err != nil {
			errs = append(errs, fmt.Errorf("environment variable %q: %w", a.name, err))
		}
		if seen[a.name] {
			errs = append(errs, fmt.Errorf("environment variable %q is set more than once", a.name))
		}
		seen[a.name] = true
	}
	return errors.Join(errs...)
}

func (r *envResource) Plan(ctx context.Context, _ *archconf.Env) (archconf.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	target, err := r.resolveTarget()
	if err != nil {
		return nil, err
	}
	assignments := r.sortedAssignments()
	content, err := renderEnvFile(assignments)
	if err != nil {
		return nil, err
	}

	plan := &envPlan{
		target:      target,
		assignments: assignments,
		root:        target.rootRequired(geteuid()),
	}
	if target.global {
		plan.title = "Environment variables (global)"
	} else {
		plan.title = fmt.Sprintf("Environment variables (user %s)", target.user)
	}
	plan.summary = fmt.Sprintf("set %s in %s",
		countLabel(len(assignments), "environment variable", "environment variables"), target.path)

	current, err := os.ReadFile(target.path)
	switch {
	case err == nil:
		plan.changed = string(current) != content
	case errors.Is(err, fs.ErrNotExist):
		plan.changed = true
	case errors.Is(err, fs.ErrPermission):
		plan.changed = true
		plan.unreadable = true
	default:
		return nil, fmt.Errorf("reading %s: %w", target.path, err)
	}
	return plan, nil
}

func (r *envResource) Apply(ctx context.Context, env *archconf.Env, p archconf.Plan) error {
	if _, ok := p.(*envPlan); !ok {
		return fmt.Errorf("unexpected plan type %T", p)
	}
	if env != nil && env.DryRun {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := r.resolveTarget()
	if err != nil {
		return err
	}
	content, err := renderEnvFile(r.sortedAssignments())
	if err != nil {
		return err
	}
	if target.rootRequired(geteuid()) {
		return runEnvHook(ctx, env, r.hook)
	}
	return writeEnvFile(target, content, false)
}

// writeAsRoot is the hook body executed in the isolated root process.
func (r *envResource) writeAsRoot(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := r.resolveTarget()
	if err != nil {
		return err
	}
	content, err := renderEnvFile(r.sortedAssignments())
	if err != nil {
		return err
	}
	return writeEnvFile(target, content, true)
}

func (r *envResource) sortedAssignments() []assignment {
	result := append([]assignment(nil), r.assignments...)
	sort.Slice(result, func(i, j int) bool {
		return result[i].name < result[j].name
	})
	return result
}

type envPlan struct {
	title       string
	summary     string
	target      envTarget
	assignments []assignment
	changed     bool
	root        bool
	unreadable  bool
}

func (p *envPlan) Empty() bool     { return p == nil || !p.changed }
func (p *envPlan) Title() string   { return p.title }
func (p *envPlan) Summary() string { return p.summary }

func (p *envPlan) Details() []string {
	lines := make([]string, 0, len(p.assignments)+2)
	for _, a := range p.assignments {
		line, err := formatAssignment(a)
		if err == nil {
			lines = append(lines, line)
		}
	}
	if p.unreadable {
		lines = append(lines, "current file is not readable by this user; it will be checked and updated via sudo")
	}
	if p.root {
		lines = append(lines, "requires root (sudo)")
	}
	return lines
}

func validateUserName(name string) error {
	if name == "" {
		return errors.New("user name is empty")
	}
	if len(name) > 255 {
		return fmt.Errorf("user name %q is too long", name)
	}
	for _, r := range name {
		if r <= ' ' || r == 0x7f || r == '/' || r == ':' || r == '\\' {
			return fmt.Errorf("invalid user name %q", name)
		}
	}
	return nil
}

func validateEnvName(name string) error {
	if name == "" {
		return errors.New("environment variable name is empty")
	}
	for i, r := range name {
		valid := r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(i > 0 && r >= '0' && r <= '9')
		if !valid {
			return fmt.Errorf("invalid environment variable name %q", name)
		}
	}
	return nil
}

func validateEnvValue(value string) error {
	if value == "" {
		return errors.New("empty values are not supported by environment.d")
	}
	if !utf8.ValidString(value) {
		return errors.New("value is not valid UTF-8")
	}
	if strings.ContainsAny(value, "\x00\r\n") {
		return errors.New("value must not contain NUL, CR or LF")
	}
	return nil
}

func countLabel(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}
