// Package config provides declarative, idempotent edits of configuration files
// in common formats.
//
// A File handle selects a file and its format. Section selects the section,
// table or nested object where entries live, and Ensure declares a key/value
// entry that must be present:
//
//	pacman := config.INI("/etc/pacman.conf")
//	pacman.Section("options").Ensure("Color", "auto", config.AtEnd())
//	pacman.Section("options").Ensure("ILoveCandy", true, config.AtEnd())
//
//	app := config.JSON("/home/alice/.config/app/settings.json")
//	app.Ensure("theme", "dark", config.AtBeginning())
//	app.Section("editor").Ensure("tab_width", 4)
//
// Supported formats are INI, JSON, TOML and YAML. Existing content outside the
// declared entries is preserved: INI and TOML files are edited textually
// (comments and formatting are kept), JSON uses a span-preserving parser
// (formatting of existing values is kept; no comments are supported), and YAML
// is edited through yaml.Node (comments and key order are preserved, while
// whitespace may be normalized).
//
// Each entry is ensured to exist with the declared value; an existing different
// value is updated unless OnlyIfMissing is used. By default missing sections
// are created; use RequireSection to make a missing section an error. Entries
// and new sections can be placed at the beginning or end (AtBeginning/AtEnd,
// SectionAtBeginning/SectionAtEnd; the default is the end).
//
// Files owned by the current user are edited directly. System files and files
// owned by other users are edited through a root hook (sudo); existing file
// mode and ownership are preserved, new root files get mode 0644 owned by root.
// Planning requires the file to be readable by the invoking user. The files
// are changed atomically (temporary file + rename). WithRoot forces the root
// hook for a file.
package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/pirST/archconf"
)

type format string

const (
	formatINI  format = "ini"
	formatJSON format = "json"
	formatTOML format = "toml"
	formatYAML format = "yaml"
)

type position int

const (
	positionEnd position = iota
	positionBeginning
)

// FileOption customizes a configuration file handle.
type FileOption func(*fileOptions)

type fileOptions struct {
	forceRoot bool
}

// WithRoot forces edits of the file through the root hook (sudo). Normally the
// package chooses root automatically when the invoking user does not own the
// file or cannot write its directory.
func WithRoot() FileOption {
	return func(o *fileOptions) {
		o.forceRoot = true
	}
}

// EntryOption customizes one Ensure declaration.
type EntryOption func(*entryOptions)

type entryOptions struct {
	position        position
	sectionPosition position
	onlyIfMissing   bool
	requireSection  bool
}

// AtBeginning places a newly inserted entry before the existing entries of its
// section/object.
func AtBeginning() EntryOption {
	return func(o *entryOptions) { o.position = positionBeginning }
}

// AtEnd places a newly inserted entry after the existing entries of its
// section/object. This is the default.
func AtEnd() EntryOption {
	return func(o *entryOptions) { o.position = positionEnd }
}

// SectionAtBeginning places a newly created section/table/object before existing
// sections.
func SectionAtBeginning() EntryOption {
	return func(o *entryOptions) { o.sectionPosition = positionBeginning }
}

// SectionAtEnd places a newly created section/table/object after existing
// sections. This is the default.
func SectionAtEnd() EntryOption {
	return func(o *entryOptions) { o.sectionPosition = positionEnd }
}

// OnlyIfMissing adds the key when it is absent but leaves an existing value
// untouched.
func OnlyIfMissing() EntryOption {
	return func(o *entryOptions) { o.onlyIfMissing = true }
}

// RequireSection returns an error instead of creating the section/table/object
// when it does not exist.
func RequireSection() EntryOption {
	return func(o *entryOptions) { o.requireSection = true }
}

// File is a handle for a configuration file and a current section path.
// Section returns a new handle, so one file handle can be reused.
type File struct {
	res     *fileResource
	section []string
}

// INI opens an INI file. Section names are a single path segment; keys live
// under that section, or at top level when no section is selected.
func INI(path string, opts ...FileOption) *File {
	return newFileHandle(path, formatINI, opts...)
}

// JSON opens a JSON file. Section segments select nested objects.
func JSON(path string, opts ...FileOption) *File {
	return newFileHandle(path, formatJSON, opts...)
}

// TOML opens a TOML file. Section segments select (possibly nested) tables.
func TOML(path string, opts ...FileOption) *File {
	return newFileHandle(path, formatTOML, opts...)
}

// YAML opens a YAML file. Section segments select nested mappings.
func YAML(path string, opts ...FileOption) *File {
	return newFileHandle(path, formatYAML, opts...)
}

// Section returns a handle for the given section, table or nested object path.
// With no arguments it selects the root (top-level) of the file.
func (f *File) Section(path ...string) *File {
	return &File{
		res:     f.res,
		section: append([]string(nil), path...),
	}
}

// Ensure declares that key under the current section must exist with value.
// It returns f for chaining.
func (f *File) Ensure(key string, value any, opts ...EntryOption) *File {
	eo := entryOptions{
		position:        positionEnd,
		sectionPosition: positionEnd,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&eo)
		}
	}
	f.res.entries = append(f.res.entries, entry{
		section: append([]string(nil), f.section...),
		key:     key,
		value:   value,
		opts:    eo,
	})
	return f
}

type entry struct {
	section []string
	key     string
	value   any
	opts    entryOptions
}

type fileResource struct {
	key       string
	path      string
	format    format
	forceRoot bool
	entries   []entry
	hook      archconf.Hook
	initErr   error
}

func newFileHandle(path string, f format, opts ...FileOption) *File {
	var o fileOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	abs, err := resolvePath(path)
	if err != nil {
		res := &fileResource{
			key:     "config-invalid:" + path,
			format:  f,
			initErr: err,
			entries: nil,
		}
		registered := archconf.Register(res).(*fileResource)
		if registered != res {
			if registered.initErr == nil {
				registered.initErr = err
			}
			res = registered
		}
		return &File{res: res}
	}

	res := &fileResource{
		key:       "config:" + abs,
		path:      abs,
		format:    f,
		forceRoot: o.forceRoot,
	}
	res.hook = archconf.Hook{
		Name: res.key,
		Root: true,
		Fn:   res.writeRoot,
	}
	res.hook.ID = archconf.RootHookID("config", res.key, res.hook.Fn)

	registered := archconf.Register(res).(*fileResource)
	if registered != res {
		if registered.format != f && registered.initErr == nil {
			registered.initErr = fmt.Errorf("file %s is already declared in %s format, cannot also use %s", abs, registered.format, f)
		}
		if o.forceRoot {
			registered.forceRoot = true
		}
		res = registered
	}
	return &File{res: res}
}

func (r *fileResource) Key() string           { return r.key }
func (r *fileResource) Stage() archconf.Stage { return archconf.StageFiles }

// Hooks exposes the root hook used for privileged writes. It is always present
// so an isolated root process can find it; direct user writes never call it.
func (r *fileResource) Hooks() []archconf.Hook { return []archconf.Hook{r.hook} }

func (r *fileResource) Validate() error {
	if r.initErr != nil {
		return r.initErr
	}
	if len(r.entries) == 0 {
		return errors.New("no configuration entries declared")
	}
	var errs []error
	seen := make(map[string]bool, len(r.entries))
	for _, e := range r.entries {
		label := entryLabel(r.format, e)
		if err := validateEntry(r.format, e); err != nil {
			errs = append(errs, fmt.Errorf("entry %s: %w", label, err))
			continue
		}
		sig := entrySignature(e)
		if seen[sig] {
			errs = append(errs, fmt.Errorf("duplicate entry %s", label))
			continue
		}
		seen[sig] = true
	}
	return errors.Join(errs...)
}

func (r *fileResource) Plan(ctx context.Context, _ *archconf.Env) (archconf.Plan, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	content, _, err := readConfigFile(r.path)
	if err != nil {
		return nil, err
	}
	updated, changed, err := applyFormat(r.format, content, r.entries)
	if err != nil {
		return nil, err
	}
	root, err := r.needsRoot()
	if err != nil {
		return nil, err
	}
	if !changed && updated == content {
		return &filePlan{
			path:    r.path,
			format:  r.format,
			entries: r.entries,
			changed: false,
			root:    root,
		}, nil
	}
	return &filePlan{
		path:    r.path,
		format:  r.format,
		entries: r.entries,
		changed: true,
		root:    root,
	}, nil
}

func (r *fileResource) Apply(ctx context.Context, env *archconf.Env, p archconf.Plan) error {
	if _, ok := p.(*filePlan); !ok {
		return fmt.Errorf("unexpected plan type %T", p)
	}
	if env != nil && env.DryRun {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := r.needsRoot()
	if err != nil {
		return err
	}
	if root {
		return runConfigHook(ctx, env, r.hook)
	}
	return r.writeFile(ctx, false)
}

// writeRoot is the hook body executed in the isolated root process.
func (r *fileResource) writeRoot(ctx context.Context) error {
	return r.writeFile(ctx, true)
}

func (r *fileResource) writeFile(ctx context.Context, asRoot bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	content, _, err := readConfigFile(r.path)
	if err != nil {
		return err
	}
	updated, changed, err := applyFormat(r.format, content, r.entries)
	if err != nil {
		return err
	}
	if !changed && updated == content {
		return nil
	}
	return writeFileAtomic(r.path, []byte(updated), asRoot)
}

type filePlan struct {
	path    string
	format  format
	entries []entry
	changed bool
	root    bool
}

func (p *filePlan) Empty() bool { return p == nil || !p.changed }

func (p *filePlan) Title() string {
	return fmt.Sprintf("Configuration file (%s)", strings.ToUpper(string(p.format)))
}

func (p *filePlan) Summary() string {
	return fmt.Sprintf("ensure %s in %s",
		countLabel(len(p.entries), "entry", "entries"), p.path)
}

func (p *filePlan) Details() []string {
	lines := make([]string, 0, len(p.entries)+1)
	for _, e := range p.entries {
		lines = append(lines, entryLabel(p.format, e))
	}
	if p.root {
		lines = append(lines, "requires root (sudo)")
	}
	return lines
}

func countLabel(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func entrySignature(e entry) string {
	return strings.Join(e.section, "\x00") + "\x01" + e.key
}

func entryLabel(f format, e entry) string {
	section := strings.Join(e.section, ".")
	var prefix string
	if section != "" {
		if f == formatINI {
			prefix = "[" + section + "] "
		} else {
			prefix = section + "."
		}
	}
	label := prefix + e.key + " = " + displayValue(e.value)
	var flags []string
	if e.opts.position == positionBeginning {
		flags = append(flags, "beginning")
	}
	if e.opts.sectionPosition == positionBeginning {
		flags = append(flags, "section at beginning")
	}
	if e.opts.onlyIfMissing {
		flags = append(flags, "only if missing")
	}
	if e.opts.requireSection {
		flags = append(flags, "section required")
	}
	if len(flags) > 0 {
		label += " (" + strings.Join(flags, ", ") + ")"
	}
	return label
}

func displayValue(v any) string {
	switch x := v.(type) {
	case string:
		return strconv.Quote(x)
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(x)
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return fmt.Sprint(x)
	default:
		if b, err := json.Marshal(x); err == nil {
			return string(b)
		}
		return fmt.Sprint(x)
	}
}

func validateEntry(f format, e entry) error {
	var errs []error
	if len(e.section) > 0 {
		if err := validateSectionPath(f, e.section); err != nil {
			errs = append(errs, err)
		}
	}
	if err := validateKey(f, e.key); err != nil {
		errs = append(errs, err)
	}
	if err := validateValueForFormat(f, e.value); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func validateSectionPath(f format, section []string) error {
	if f == formatINI {
		if len(section) != 1 {
			return fmt.Errorf("INI supports exactly one section name, got %d segments", len(section))
		}
		if err := validateINISection(section[0]); err != nil {
			return err
		}
		return nil
	}
	for _, seg := range section {
		if err := validateStructuralName("section", seg); err != nil {
			return err
		}
	}
	return nil
}

func validateKey(f format, key string) error {
	if f == formatINI {
		return validateINIKey(key)
	}
	return validateStructuralName("key", key)
}

func validateStructuralName(kind, name string) error {
	if name == "" {
		return fmt.Errorf("%s name is empty", kind)
	}
	if strings.ContainsAny(name, "\x00\r\n") {
		return fmt.Errorf("%s name %q contains a control character", kind, name)
	}
	return nil
}

func validateValueForFormat(f format, v any) error {
	var err error
	switch f {
	case formatINI:
		_, err = encodeINIValue(v)
	case formatJSON:
		_, err = json.Marshal(v)
	case formatTOML:
		_, err = encodeTOMLValue(v)
	case formatYAML:
		err = validateYAMLValue(v)
	default:
		err = fmt.Errorf("unsupported format %q", f)
	}
	if err != nil {
		return fmt.Errorf("value: %w", err)
	}
	return nil
}

func applyFormat(f format, content string, entries []entry) (string, bool, error) {
	switch f {
	case formatINI:
		return applyINI(content, entries)
	case formatJSON:
		return applyJSON(content, entries)
	case formatTOML:
		return applyTOML(content, entries)
	case formatYAML:
		return applyYAML(content, entries)
	default:
		return "", false, fmt.Errorf("unsupported format %q", f)
	}
}

func readConfigFile(path string) (string, bool, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return string(data), true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	return "", false, fmt.Errorf("reading %s: %w", path, err)
}

// resolvePath expands a leading "~/" using HOME and returns a clean absolute
// path. Existing symlinks are resolved so edits apply to the target file.
func resolvePath(path string) (string, error) {
	if path == "" {
		return "", errors.New("file path is empty")
	}
	if strings.ContainsAny(path, "\x00\r\n") {
		return "", fmt.Errorf("file path %q contains a control character", path)
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home := os.Getenv("HOME")
		if home == "" {
			return "", fmt.Errorf("cannot expand %q: HOME is not set", path)
		}
		if path == "~" {
			path = home
		} else {
			path = filepath.Join(home, strings.TrimPrefix(path, "~/"))
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolving path %q: %w", path, err)
	}
	abs = filepath.Clean(abs)
	return resolveExistingPrefix(abs), nil
}

// resolveExistingPrefix resolves symlinks in the longest existing prefix of
// path and resolves a symlink at the final component even when its target does
// not exist yet. This keeps writes on the target instead of replacing the
// symlink.
func resolveExistingPrefix(path string) string {
	for i := 0; i < 40; i++ {
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			return resolved
		}
		target, err := os.Readlink(path)
		if err != nil {
			break
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		path = filepath.Clean(target)
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(resolveExistingPrefix(parent), filepath.Base(path))
}

// rootRequired checks whether an exclusive owner or directory write check
// points at root. It is defined in files.go and wrapped here for Plan/Apply.
func (r *fileResource) needsRoot() (bool, error) {
	euid := geteuid()
	if euid == 0 {
		return false, nil
	}
	if r.forceRoot {
		return true, nil
	}
	info, err := os.Stat(r.path)
	if err == nil {
		if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != euid {
			return true, nil
		}
		return accessPath(filepath.Dir(r.path), 2) != nil, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	dir := filepath.Dir(r.path)
	for {
		if _, statErr := os.Stat(dir); statErr == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return accessPath(dir, 2) != nil, nil
}
