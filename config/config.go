// Package config provides declarative, idempotent edits of configuration files
// in common formats.
//
// A File handle selects a file and a path inside it. Section selects nested
// objects/tables/sections (or XML elements) from the file root, Child extends
// the current path (useful after Index), Index selects an array or sequence
// element, and Ensure declares a key/value entry that must be present:
//
//	pacman := config.INI("/etc/pacman.conf")
//	pacman.Section("options").Ensure("Color", "auto", config.AtEnd())
//	pacman.Section("options").Ensure("ILoveCandy", true, config.AtEnd())
//
//	app := config.JSON("/home/alice/.config/app/settings.json")
//	app.Ensure("theme", "dark", config.AtBeginning())
//	app.Section("editor").Ensure("tab_width", 4)
//	app.Section("servers").Index(0).Ensure("host", "localhost")
//	app.Section("servers").Index(0).Child("limits").Ensure("port", 8080)
//
// Existing entries can be updated, removed (Remove/Unset), or replaced as a
// whole (EnsureValue); array elements can be ensured by index and removed by
// value (RemoveValue) or truncated (Truncate):
//
//	app.Section("legacy").Remove()
//	app.Section("editor").Remove("tab_width")
//	app.Section("args").Index(0).EnsureValue("--verbose")
//	app.Section("args").RemoveValue("--debug")
//	app.Section("args").Truncate(4)
//
// Ensure, EnsureValue, Remove, RemoveValue and Truncate return the current
// handle; call Section to select another path from the root or Child to extend
// the current path.
//
// Supported formats are INI, JSON, JSONC, TOML, YAML and XML. Existing content
// outside the declared entries is preserved: INI, TOML and XML are edited
// textually (comments and formatting are kept where possible), JSON/JSONC use a
// span-preserving parser (JSONC comments and trailing commas are accepted;
// existing comments are kept), and YAML is edited through yaml.Node (comments
// and key order are preserved, while whitespace may be normalized).
//
// Each entry is ensured to exist with the declared value; an existing different
// value is updated unless OnlyIfMissing is used. By default missing sections
// are created; use RequireSection (with Ensure or EnsureValue) to make a
// missing section an error. Entries and new sections can be placed at the
// beginning or end (AtBeginning/AtEnd, SectionAtBeginning/SectionAtEnd; the
// default is the end). Operations are
// applied in declaration order; array indices are positions in the current
// array. Removing an array element by index is intentionally not supported
// because it would not be idempotent: use RemoveValue, Truncate, or ensure the
// whole array with Ensure.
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
	formatINI   format = "ini"
	formatJSON  format = "json"
	formatJSONC format = "jsonc"
	formatTOML  format = "toml"
	formatYAML  format = "yaml"
	formatXML   format = "xml"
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
	rootName  string
}

// WithRoot forces edits of the file through the root hook (sudo). Normally the
// package chooses root automatically when the invoking user does not own the
// file or cannot write its directory.
func WithRoot() FileOption {
	return func(o *fileOptions) {
		o.forceRoot = true
	}
}

// WithRootElement sets the root element name used when an XML file is created
// from scratch. It is ignored for other formats and for existing XML files.
func WithRootElement(name string) FileOption {
	return func(o *fileOptions) {
		o.rootName = name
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

// pathSegment is one step of a File path: either an object key or an array
// index.
type pathSegment struct {
	key     string
	index   int
	isIndex bool
}

// File is a handle for a configuration file and a current path inside it.
// Section and Index return new handles, so one file handle can be reused.
type File struct {
	res  *fileResource
	path []pathSegment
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

// JSONC opens a JSON file that may contain // and /* */ comments and trailing
// commas. Comments outside changed parts of the file are preserved.
func JSONC(path string, opts ...FileOption) *File {
	return newFileHandle(path, formatJSONC, opts...)
}

// TOML opens a TOML file. Section segments select (possibly nested) tables.
func TOML(path string, opts ...FileOption) *File {
	return newFileHandle(path, formatTOML, opts...)
}

// YAML opens a YAML file. Section segments select nested mappings.
func YAML(path string, opts ...FileOption) *File {
	return newFileHandle(path, formatYAML, opts...)
}

// XML opens an XML file. A Section segment selects a child element by name;
// keys starting with "@" address attributes and "#text" addresses the text
// content. Index selects the i-th matching repeated element.
func XML(path string, opts ...FileOption) *File {
	return newFileHandle(path, formatXML, opts...)
}

// Section selects the given key path from the file root, replacing the
// current path. With no arguments it selects the root. To extend the current
// path (for example, after Index), use Child.
func (f *File) Section(path ...string) *File {
	next := make([]pathSegment, 0, len(path))
	for _, key := range path {
		next = append(next, pathSegment{key: key})
	}
	return &File{
		res:  f.res,
		path: next,
	}
}

// Child descends into the given keys relative to the current handle. It is
// especially useful after Index, where Section would start over from the root:
//
//	app.Section("servers").Index(0).Child("limits").Ensure("port", 8080)
func (f *File) Child(path ...string) *File {
	next := append([]pathSegment(nil), f.path...)
	for _, key := range path {
		next = append(next, pathSegment{key: key})
	}
	return &File{res: f.res, path: next}
}

// Index descends into the array or sequence element at index i of the current
// path. The index is zero-based and refers to the array at the moment the
// operation is applied.
func (f *File) Index(i int) *File {
	next := append([]pathSegment(nil), f.path...)
	next = append(next, pathSegment{index: i, isIndex: true})
	return &File{res: f.res, path: next}
}

// Ensure declares that key under the current section must exist with value.
// It returns f for chaining.
func (f *File) Ensure(key string, value any, opts ...EntryOption) *File {
	target := append(append([]pathSegment(nil), f.path...), pathSegment{key: key})
	e := entry{
		path:     target,
		op:       opEnsure,
		key:      key,
		value:    value,
		opts:     newEntryOptions(opts),
		rootName: f.res.rootName,
	}
	if keys, ok := keyOnlyPath(f.path); ok {
		e.section = keys
	}
	f.res.entries = append(f.res.entries, e)
	return f
}

// EnsureValue declares that the node at the current path must have the given
// value. With an indexed path it sets the array element; with a key path it is
// equivalent to Ensure on the parent for that key.
func (f *File) EnsureValue(value any, opts ...EntryOption) *File {
	e := entry{
		path:     append([]pathSegment(nil), f.path...),
		op:       opEnsureValue,
		value:    value,
		opts:     newEntryOptions(opts),
		rootName: f.res.rootName,
	}
	if n := len(e.path); n > 0 && !e.path[n-1].isIndex {
		e.key = e.path[n-1].key
		if keys, ok := keyOnlyPath(e.path[:n-1]); ok {
			e.section = keys
		}
	}
	f.res.entries = append(f.res.entries, e)
	return f
}

// Remove removes an entry from the current object/section. With no key it
// removes the node selected by the current path (a section/table/object). With
// one key it removes that key from the current object. Removing a missing entry
// is a no-op, so the operation is idempotent. Removing an array element by
// index is not supported; use RemoveValue, Truncate, or Ensure with the whole
// array.
func (f *File) Remove(key ...string) *File {
	switch len(key) {
	case 0:
		e := entry{
			path:     append([]pathSegment(nil), f.path...),
			op:       opRemove,
			rootName: f.res.rootName,
		}
		if keys, ok := keyOnlyPath(f.path); ok {
			e.section = keys
		}
		f.res.entries = append(f.res.entries, e)
	case 1:
		target := append(append([]pathSegment(nil), f.path...), pathSegment{key: key[0]})
		e := entry{
			path:     target,
			op:       opRemove,
			key:      key[0],
			rootName: f.res.rootName,
		}
		if keys, ok := keyOnlyPath(f.path); ok {
			e.section = keys
		}
		f.res.entries = append(f.res.entries, e)
	default:
		f.res.entries = append(f.res.entries, entry{
			path:     append([]pathSegment(nil), f.path...),
			op:       opRemove,
			rootName: f.res.rootName,
			err:      fmt.Errorf("Remove/Unset accepts at most one key, got %d", len(key)),
		})
	}
	return f
}

// Unset is an alias for Remove.
func (f *File) Unset(key ...string) *File {
	return f.Remove(key...)
}

// RemoveValue removes every element equal to value from the array at the
// current path. The comparison is semantic (like Ensure). If the target is
// missing the operation is a no-op, so the operation is idempotent.
func (f *File) RemoveValue(value any) *File {
	e := entry{
		path:     append([]pathSegment(nil), f.path...),
		op:       opRemoveValue,
		value:    value,
		rootName: f.res.rootName,
	}
	if keys, ok := keyOnlyPath(f.path); ok {
		e.section = keys
	}
	f.res.entries = append(f.res.entries, e)
	return f
}

// Truncate keeps at most the first n elements of the array at the current path
// and removes the rest. Truncating to a length that is already satisfied is a
// no-op. If the target is missing the operation is a no-op.
func (f *File) Truncate(n int) *File {
	e := entry{
		path:     append([]pathSegment(nil), f.path...),
		op:       opTruncate,
		value:    n,
		rootName: f.res.rootName,
	}
	if keys, ok := keyOnlyPath(f.path); ok {
		e.section = keys
	}
	f.res.entries = append(f.res.entries, e)
	return f
}

func newEntryOptions(opts []EntryOption) entryOptions {
	eo := entryOptions{
		position:        positionEnd,
		sectionPosition: positionEnd,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&eo)
		}
	}
	return eo
}

// keyOnlyPath returns the keys of path if it contains no array indices.
func keyOnlyPath(path []pathSegment) ([]string, bool) {
	keys := make([]string, 0, len(path))
	for _, step := range path {
		if step.isIndex {
			return nil, false
		}
		keys = append(keys, step.key)
	}
	return keys, true
}

type entryOp int

const (
	opEnsure entryOp = iota
	opEnsureValue
	opRemove
	opRemoveValue
	opTruncate
)

func opName(op entryOp) string {
	switch op {
	case opEnsure:
		return "Ensure"
	case opEnsureValue:
		return "EnsureValue"
	case opRemove:
		return "Remove"
	case opRemoveValue:
		return "RemoveValue"
	case opTruncate:
		return "Truncate"
	default:
		return fmt.Sprintf("operation(%d)", int(op))
	}
}

type entry struct {
	path     []pathSegment
	op       entryOp
	key      string
	value    any
	opts     entryOptions
	err      error
	rootName string   // XML root element name for new files
	section  []string // legacy key-only prefix, kept for handlers that predate paths
}

type fileResource struct {
	key       string
	path      string
	format    format
	forceRoot bool
	rootName  string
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
		rootName:  o.rootName,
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
		if o.rootName != "" {
			registered.rootName = o.rootName
			for i := range registered.entries {
				registered.entries[i].rootName = o.rootName
			}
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
		sig := entrySignature(r.format, e)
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
	ensureCount, removeCount := 0, 0
	for _, e := range p.entries {
		switch e.op {
		case opEnsure, opEnsureValue:
			ensureCount++
		default:
			removeCount++
		}
	}
	switch {
	case ensureCount > 0 && removeCount == 0:
		return fmt.Sprintf("ensure %s in %s", countLabel(ensureCount, "entry", "entries"), p.path)
	case ensureCount == 0 && removeCount > 0:
		return fmt.Sprintf("remove %s in %s", countLabel(removeCount, "entry", "entries"), p.path)
	default:
		return fmt.Sprintf("ensure %s, remove %s in %s",
			countLabel(ensureCount, "entry", "entries"),
			countLabel(removeCount, "entry", "entries"), p.path)
	}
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

func entrySignature(f format, e entry) string {
	if f == formatINI {
		kind := "key"
		if e.key == "" {
			kind = "section"
		}
		return kind + "\x00" + pathSignature(e.path)
	}
	// RemoveValue and Truncate can both be applied to the same array (in
	// declaration order), so they distinguish themselves from each other and
	// from whole-value operations on the same path.
	if e.op == opRemoveValue || e.op == opTruncate {
		return opName(e.op) + "\x00" + pathSignature(e.path)
	}
	return pathSignature(e.path)
}

func pathSignature(path []pathSegment) string {
	var b strings.Builder
	for _, step := range path {
		if step.isIndex {
			fmt.Fprintf(&b, "i%d\x00", step.index)
		} else {
			b.WriteString("k")
			b.WriteString(step.key)
			b.WriteString("\x00")
		}
	}
	return b.String()
}

func pathLabel(path []pathSegment) string {
	var b strings.Builder
	for _, step := range path {
		if step.isIndex {
			fmt.Fprintf(&b, "[%d]", step.index)
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(step.key)
	}
	return b.String()
}

func entryTargetLabel(f format, e entry) string {
	if f == formatINI {
		section := strings.Join(e.section, ".")
		switch {
		case e.key != "" && section != "":
			return "[" + section + "] " + e.key
		case e.key != "":
			return e.key
		case section != "":
			return "[" + section + "]"
		}
	}
	return pathLabel(e.path)
}

func entryLabel(f format, e entry) string {
	target := entryTargetLabel(f, e)
	var label string
	switch e.op {
	case opEnsure, opEnsureValue:
		label = target + " = " + displayValue(e.value)
	case opRemove:
		label = "remove " + target
	case opRemoveValue:
		label = "remove " + displayValue(e.value) + " from " + target
	case opTruncate:
		label = fmt.Sprintf("truncate %s to %s", target, displayValue(e.value))
	default:
		label = target
	}
	var flags []string
	if e.op == opEnsure || e.op == opEnsureValue {
		if e.opts.position == positionBeginning {
			flags = append(flags, "beginning")
		}
		if e.opts.sectionPosition == positionBeginning {
			flags = append(flags, "section at beginning")
		}
		if e.opts.onlyIfMissing {
			flags = append(flags, "only if missing")
		}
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
	if e.err != nil {
		return e.err
	}
	var errs []error
	switch e.op {
	case opEnsure, opEnsureValue, opRemove, opRemoveValue, opTruncate:
	default:
		errs = append(errs, fmt.Errorf("unknown operation %s", opName(e.op)))
	}
	if err := validateEntryPath(f, e); err != nil {
		errs = append(errs, err)
	}
	if err := validateEntryOptions(e); err != nil {
		errs = append(errs, err)
	}
	if err := validateEntryValue(f, e); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func validateEntryPath(f format, e entry) error {
	if f == formatINI {
		return validateINIPath(e)
	}
	var errs []error
	for _, step := range e.path {
		if step.isIndex {
			if step.index < 0 {
				errs = append(errs, fmt.Errorf("array index must be non-negative, got %d", step.index))
			}
			continue
		}
		if err := validateStructuralName("key", step.key); err != nil {
			errs = append(errs, err)
		}
	}
	switch e.op {
	case opEnsure:
		if len(e.path) == 0 {
			errs = append(errs, errors.New("Ensure requires a key"))
		} else if e.path[len(e.path)-1].isIndex {
			errs = append(errs, errors.New("Ensure requires a key as the last path segment"))
		}
	case opEnsureValue, opRemoveValue, opTruncate:
		if len(e.path) == 0 {
			errs = append(errs, fmt.Errorf("%s requires a target path", opName(e.op)))
		}
	case opRemove:
		if len(e.path) == 0 {
			errs = append(errs, errors.New("cannot remove the file root"))
		} else if e.path[len(e.path)-1].isIndex {
			errs = append(errs, errors.New("removing an array element by index is positional and not idempotent; use RemoveValue, Truncate, or Ensure with the whole array"))
		}
	}
	if f == formatXML {
		if err := validateXMLEntry(e); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func validateEntryOptions(e entry) error {
	if e.opts.onlyIfMissing && e.op != opEnsure && e.op != opEnsureValue {
		return errors.New("OnlyIfMissing is only valid for Ensure/EnsureValue")
	}
	return nil
}

func validateEntryValue(f format, e entry) error {
	switch e.op {
	case opEnsure, opEnsureValue, opRemoveValue:
		return validateValueForFormat(f, e.value)
	case opTruncate:
		n, ok := e.value.(int)
		if !ok {
			return fmt.Errorf("Truncate length must be int, got %T", e.value)
		}
		if n < 0 {
			return fmt.Errorf("Truncate length must be non-negative, got %d", n)
		}
	}
	return nil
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
	case formatJSON, formatJSONC:
		_, err = json.Marshal(v)
	case formatTOML:
		_, err = encodeTOMLValue(v)
	case formatYAML:
		err = validateYAMLValue(v)
	case formatXML:
		err = validateXMLValue(v)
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
	case formatJSONC:
		return applyJSONC(content, entries)
	case formatTOML:
		return applyTOML(content, entries)
	case formatYAML:
		return applyYAML(content, entries)
	case formatXML:
		return applyXML(content, entries)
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
