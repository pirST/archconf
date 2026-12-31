package config

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
	"time"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

// TOML support.
//
// Documents are edited textually: bytes outside the edited expression are
// preserved (comments, blank lines and the quoting style of untouched values).
// Existing key-values are updated in place (only the value span is replaced);
// keys are inserted into the root table, an explicit table, a selected
// array-of-tables element, or as dotted keys in the context that defined an
// implicit table.
//
// Path model:
//   - key segments select tables/keys. [[array.of.tables]] elements are
//     selected with Index (servers[1] is an element table); nested tables under
//     an element use Child (servers[1].limits -> [servers.limits] attached to
//     element 1).
//   - standard array values (key = [...]) are addressed by key for
//     EnsureValue, RemoveValue and Truncate, and by trailing indices for
//     EnsureValue (including nested standard arrays).
//   - arrays-of-tables can be extended at index == count (a new element is
//     appended); a gap is an error. On creation from an empty/missing document
//     only index 0 can be created.
//
// Supported operations:
//   - Ensure: root/explicit/dotted/implicit super-tables, key updates, insertion
//     into array-of-tables elements and nested tables under them, and creation
//     of [[array.of.tables]] blocks for index 0.
//   - EnsureValue: a final key (equivalent to Ensure for that key, including
//     whole array values), and standard array elements by index (semantic
//     comparison; append when index == len; nested arrays supported).
//   - Remove: keys, dotted keys, explicit tables, array-of-tables (all
//     elements) and nested tables/blocks under array elements. Removing a table
//     removes its header and direct key-value lines (so comments inside the
//     header..last-key span go with it); comments and blank lines around the
//     block are preserved, and separator blank lines are adjusted so removing
//     the last table does not leave trailing blank lines.
//   - RemoveValue/Truncate: standard arrays; the whole array value is
//     re-encoded, so comments/formatting inside that value may be normalized
//     while text outside it is preserved. Truncate on an array-of-tables removes
//     trailing element blocks together with their subtables.
//
// Limitations (clear errors are returned):
//   - fields of inline tables cannot be edited in place (including elements of
//     a standard array of inline tables); replace the whole value with
//     EnsureValue or remove it;
//   - EnsureValue cannot replace an array-of-tables element (edit its keys with
//     Ensure/Child, or remove/truncate elements);
//   - RemoveValue is not supported for arrays-of-tables (use Truncate or Remove);
//   - maps are not TOML values, so RemoveValue cannot search for inline-table
//     elements directly (arrays whose elements are maps can still be compared);
//   - new array-of-tables elements are always appended in their parent's region
//     so existing element indices stay stable; SectionAtBeginning does not
//     reorder them;
//   - Remove/RemoveValue/Truncate honor RequireSection when the entry carries it;
//     the public methods take no EntryOption, so currently this is only
//     reachable through internal entry construction.

// encodeTOMLValue encodes v as a single-line TOML value. Scalar values and
// plain arrays are delegated to go-toml; arrays containing tables are encoded
// as arrays of inline tables (go-toml would otherwise turn them into
// [[array.of.tables]] blocks, which is not a value).
func encodeTOMLValue(v any) (string, error) {
	if v != nil && tomlIsMapValue(reflect.ValueOf(v)) {
		return "", fmt.Errorf("TOML values cannot be tables/maps; declare a section instead")
	}
	if v != nil && tomlValueContainsMap(reflect.ValueOf(v)) {
		text, err := encodeTOMLInlineValue(reflect.ValueOf(v))
		if err != nil {
			return "", err
		}
		return validateEncodedTOMLValue(text)
	}
	data, err := toml.Marshal(map[string]any{"v": v})
	if err != nil {
		return "", fmt.Errorf("encoding TOML value: %w", err)
	}
	text := string(data)
	if strings.HasPrefix(text, "[v]") || strings.HasPrefix(text, "[[v]]") {
		return "", fmt.Errorf("TOML values cannot be tables/maps; declare a section instead")
	}
	const prefix = "v = "
	if !strings.HasPrefix(text, prefix) {
		return "", fmt.Errorf("cannot encode TOML value")
	}
	value := strings.TrimSuffix(strings.TrimPrefix(text, prefix), "\n")
	return validateEncodedTOMLValue(value)
}

func validateEncodedTOMLValue(value string) (string, error) {
	if strings.ContainsAny(value, "\r\n") {
		return "", fmt.Errorf("TOML value must serialize to a single line")
	}
	var check map[string]any
	if err := toml.Unmarshal([]byte("v = "+value+"\n"), &check); err != nil {
		return "", fmt.Errorf("invalid TOML value: %w", err)
	}
	return value, nil
}

func tomlIsMapValue(rv reflect.Value) bool {
	for rv.IsValid() && (rv.Kind() == reflect.Interface || rv.Kind() == reflect.Pointer) {
		if rv.IsNil() {
			return false
		}
		rv = rv.Elem()
	}
	return rv.IsValid() && rv.Kind() == reflect.Map
}

// tomlValueContainsMap reports whether rv is or contains a map value. Maps are
// only supported inside arrays/inline tables; a top-level map is rejected.
func tomlValueContainsMap(rv reflect.Value) bool {
	for rv.IsValid() && (rv.Kind() == reflect.Interface || rv.Kind() == reflect.Pointer) {
		if rv.IsNil() {
			return false
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() {
		return false
	}
	switch rv.Kind() {
	case reflect.Map:
		return true
	case reflect.Slice, reflect.Array:
		for i := 0; i < rv.Len(); i++ {
			if tomlValueContainsMap(rv.Index(i)) {
				return true
			}
		}
	}
	return false
}

func encodeTOMLInlineValue(rv reflect.Value) (string, error) {
	for rv.IsValid() && (rv.Kind() == reflect.Interface || rv.Kind() == reflect.Pointer) {
		if rv.IsNil() {
			return "", fmt.Errorf("TOML values cannot contain nil")
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() {
		return "", fmt.Errorf("TOML values cannot contain nil")
	}
	switch rv.Kind() {
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			return "", fmt.Errorf("TOML inline tables require string keys")
		}
		type tableField struct {
			key   string
			value string
		}
		fields := make([]tableField, 0, rv.Len())
		it := rv.MapRange()
		for it.Next() {
			key := it.Key().String()
			keyText, err := encodeTOMLKeySegment(key)
			if err != nil {
				return "", err
			}
			valText, err := encodeTOMLInlineValue(it.Value())
			if err != nil {
				return "", err
			}
			fields = append(fields, tableField{key: key, value: keyText + " = " + valText})
		}
		sort.Slice(fields, func(i, j int) bool { return fields[i].key < fields[j].key })
		parts := make([]string, len(fields))
		for i, f := range fields {
			parts[i] = f.value
		}
		return "{" + strings.Join(parts, ", ") + "}", nil
	case reflect.Slice, reflect.Array:
		parts := make([]string, 0, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			part, err := encodeTOMLInlineValue(rv.Index(i))
			if err != nil {
				return "", err
			}
			parts = append(parts, part)
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	default:
		return encodeTOMLScalarValue(rv.Interface())
	}
}

func encodeTOMLScalarValue(v any) (string, error) {
	data, err := toml.Marshal(map[string]any{"v": v})
	if err != nil {
		return "", fmt.Errorf("encoding TOML value: %w", err)
	}
	text := string(data)
	if strings.HasPrefix(text, "[v]") || strings.HasPrefix(text, "[[v]]") {
		return "", fmt.Errorf("TOML values cannot contain non-scalar values inside arrays; use maps or scalar values")
	}
	const prefix = "v = "
	if !strings.HasPrefix(text, prefix) {
		return "", fmt.Errorf("cannot encode TOML value")
	}
	value := strings.TrimSuffix(strings.TrimPrefix(text, prefix), "\n")
	if strings.ContainsAny(value, "\r\n") {
		return "", fmt.Errorf("TOML value must serialize to a single line")
	}
	return value, nil
}

func encodeTOMLKeySegment(seg string) (string, error) {
	data, err := toml.Marshal(map[string]any{seg: 1})
	if err != nil {
		return "", err
	}
	text := strings.TrimSuffix(string(data), "\n")
	const suffix = " = 1"
	if !strings.HasSuffix(text, suffix) {
		return "", fmt.Errorf("cannot encode TOML key %q", seg)
	}
	return strings.TrimSuffix(text, suffix), nil
}

func encodeTOMLPath(parts []string) (string, error) {
	encoded := make([]string, len(parts))
	for i, part := range parts {
		seg, err := encodeTOMLKeySegment(part)
		if err != nil {
			return "", err
		}
		encoded[i] = seg
	}
	return strings.Join(encoded, "."), nil
}

// tomlValueEqual compares two TOML values semantically (numbers are compared
// by value, arrays/maps recursively, timestamps by instant).
func tomlValueEqual(a, b any) bool {
	return tomlValuesEqual(normalizeTOMLValue(a), normalizeTOMLValue(b))
}

func normalizeTOMLValue(v any) any {
	if v == nil {
		return nil
	}
	rv := reflect.ValueOf(v)
	for rv.IsValid() && (rv.Kind() == reflect.Interface || rv.Kind() == reflect.Pointer) {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() {
		return nil
	}
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return rv.Uint()
	case reflect.Float32, reflect.Float64:
		return rv.Float()
	case reflect.Bool:
		return rv.Bool()
	case reflect.String:
		return rv.String()
	case reflect.Slice, reflect.Array:
		out := make([]any, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			out[i] = normalizeTOMLValue(rv.Index(i).Interface())
		}
		return out
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			return rv.Interface()
		}
		out := make(map[string]any, rv.Len())
		it := rv.MapRange()
		for it.Next() {
			out[it.Key().String()] = normalizeTOMLValue(it.Value().Interface())
		}
		return out
	default:
		return rv.Interface()
	}
}

func tomlValuesEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if na, ok := tomlNumber(a); ok {
		nb, ok := tomlNumber(b)
		return ok && tomlNumbersEqual(na, nb)
	}
	switch av := a.(type) {
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !tomlValuesEqual(av[i], bv[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for k, v := range av {
			bvv, ok := bv[k]
			if !ok || !tomlValuesEqual(v, bvv) {
				return false
			}
		}
		return true
	case time.Time:
		bv, ok := b.(time.Time)
		return ok && av.Equal(bv)
	default:
		return reflect.DeepEqual(a, b)
	}
}

func tomlNumber(v any) (any, bool) {
	switch v.(type) {
	case int64, uint64, float64:
		return v, true
	}
	return nil, false
}

func tomlNumbersEqual(a, b any) bool {
	switch av := a.(type) {
	case int64:
		switch bv := b.(type) {
		case int64:
			return av == bv
		case uint64:
			return av >= 0 && uint64(av) == bv
		case float64:
			if math.IsNaN(bv) {
				return false
			}
			return float64(av) == bv
		}
	case uint64:
		switch bv := b.(type) {
		case int64:
			return bv >= 0 && av == uint64(bv)
		case uint64:
			return av == bv
		case float64:
			if math.IsNaN(bv) {
				return false
			}
			return float64(av) == bv
		}
	case float64:
		if math.IsNaN(av) {
			bv, ok := b.(float64)
			return ok && math.IsNaN(bv)
		}
		switch bv := b.(type) {
		case int64:
			return av == float64(bv)
		case uint64:
			return av == float64(bv)
		case float64:
			return av == bv
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Path helpers
// ---------------------------------------------------------------------------

func tomlKeySeg(key string) pathSegment {
	return pathSegment{key: key}
}

func tomlIndexSeg(index int) pathSegment {
	return pathSegment{index: index, isIndex: true}
}

func tomlIndexedFromKeys(keys []string) []pathSegment {
	out := make([]pathSegment, len(keys))
	for i, key := range keys {
		out[i] = pathSegment{key: key}
	}
	return out
}

func tomlIndexedKeys(path []pathSegment) ([]string, bool) {
	keys := make([]string, len(path))
	for i, step := range path {
		if step.isIndex {
			return nil, false
		}
		keys[i] = step.key
	}
	return keys, true
}

func tomlSameIndexed(a, b []pathSegment) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].isIndex != b[i].isIndex {
			return false
		}
		if a[i].isIndex {
			if a[i].index != b[i].index {
				return false
			}
		} else if a[i].key != b[i].key {
			return false
		}
	}
	return true
}

// tomlHasIndexedPrefix reports whether prefix is a prefix of path.
func tomlHasIndexedPrefix(path, prefix []pathSegment) bool {
	if len(prefix) > len(path) {
		return false
	}
	for i := range prefix {
		if path[i].isIndex != prefix[i].isIndex {
			return false
		}
		if prefix[i].isIndex {
			if path[i].index != prefix[i].index {
				return false
			}
		} else if path[i].key != prefix[i].key {
			return false
		}
	}
	return true
}

func tomlIndexedHasIndex(path []pathSegment) bool {
	for _, step := range path {
		if step.isIndex {
			return true
		}
	}
	return false
}

func tomlPathContainsIndex(path []pathSegment) bool {
	return tomlIndexedHasIndex(path)
}

func tomlPathName(path []pathSegment) string {
	if len(path) == 0 {
		return "root"
	}
	return pathLabel(path)
}

func tomlMissingError(path []pathSegment) error {
	return fmt.Errorf("TOML path %q does not exist (RequireSection)", tomlPathName(path))
}

// ---------------------------------------------------------------------------
// Parsed document model
// ---------------------------------------------------------------------------

type tomlExprKind int

const (
	tomlTableExpr tomlExprKind = iota
	tomlArrayTableExpr
	tomlKeyValueExpr
)

type tomlExprInfo struct {
	kind       tomlExprKind
	path       []string      // key-only path (table path or full key-value path)
	indexed    []pathSegment // path with array-of-tables indices resolved
	context    []string      // key-only table context for key-values
	ctxIndexed []pathSegment // indexed table context for key-values
	startLine  int
	endLine    int
	rawStart   int
	rawEnd     int
	valueStart int
	valueEnd   int
}

// tomlTableBlock describes an explicit [table] or [[array-of-tables]] element
// block: the header line, the key-value expressions that belong directly to it,
// and the line of the next table header (used as an insertion boundary).
type tomlTableBlock struct {
	path           []string
	indexed        []pathSegment
	isArrayTable   bool
	headerLine     int
	nextHeaderLine int
	firstOwnedLine int
	lastOwnedLine  int
}

// endLine is the last line owned by the block (its header when it has no
// direct keys).
func (b *tomlTableBlock) endLine() int {
	if b.lastOwnedLine > b.headerLine {
		return b.lastOwnedLine
	}
	return b.headerLine
}

// insertLine returns the line at which a new key/value line is inserted so that
// it belongs to this block. The root block is represented by headerLine == -1.
func (b *tomlTableBlock) insertLine(pos position) int {
	if b.headerLine < 0 {
		if pos == positionBeginning && b.firstOwnedLine >= 0 {
			return b.firstOwnedLine
		}
		if b.lastOwnedLine >= 0 {
			return b.lastOwnedLine + 1
		}
		return b.nextHeaderLine
	}
	if pos == positionBeginning || b.lastOwnedLine < 0 {
		return b.headerLine + 1
	}
	return b.lastOwnedLine + 1
}

type tomlAoTArray struct {
	indexed  []pathSegment // indexed path of the array itself (last segment is a key)
	keyPath  []string      // key-only header path
	elements []int         // header line of every element, in order
}

func (a *tomlAoTArray) count() int { return len(a.elements) }

type tomlInfo struct {
	content    string
	lines      []string
	nl         string
	trailing   bool
	exprs      []tomlExprInfo
	tableLines []int
	root       map[string]any

	aots     map[string]*tomlAoTArray
	aotOrder []*tomlAoTArray

	kvs    map[string]int // indexed path signature -> expr index
	blocks []tomlTableBlock
	// blockIndex maps indexed path signatures of explicit table/element headers
	// to indices in blocks.
	blockIndex map[string]int
	rootBlock  tomlTableBlock
}

func parseTOMLDocument(content string) (*tomlInfo, error) {
	var parsed map[string]any
	if err := toml.Unmarshal([]byte(content), &parsed); err != nil {
		return nil, fmt.Errorf("parsing TOML: %w", err)
	}
	if parsed == nil {
		parsed = map[string]any{}
	}
	lines, nl, trailing := splitTextLines(content)
	info := &tomlInfo{
		content:    content,
		lines:      lines,
		nl:         nl,
		trailing:   trailing,
		root:       parsed,
		aots:       make(map[string]*tomlAoTArray),
		kvs:        make(map[string]int),
		blockIndex: make(map[string]int),
	}
	p := unstable.Parser{KeepComments: true}
	p.Reset([]byte(content))
	curKeys := []string{}
	curIndexed := []pathSegment{}
	for p.NextExpression() {
		n := p.Expression()
		switch n.Kind {
		case unstable.Table, unstable.ArrayTable:
			parts := tomlNodeKeyParts(n)
			start := tomlTableKeyOffset(n)
			line := tomlLineAt(content, start)
			kind := tomlTableExpr
			var indexed []pathSegment
			if n.Kind == unstable.ArrayTable {
				kind = tomlArrayTableExpr
				var arr *tomlAoTArray
				indexed, arr = info.addAoTElement(parts)
				arr.elements = append(arr.elements, line)
			} else {
				indexed = info.resolveTableHeader(parts)
			}
			info.exprs = append(info.exprs, tomlExprInfo{
				kind:      kind,
				path:      parts,
				indexed:   indexed,
				startLine: line,
				endLine:   line,
			})
			info.tableLines = append(info.tableLines, line)
			curKeys = parts
			curIndexed = indexed
		case unstable.KeyValue:
			raw := p.Raw(n.Raw)
			start := int(n.Raw.Offset)
			end := start + len(raw)
			eq := tomlEqualsIndex(raw)
			if eq < 0 {
				return nil, errors.New("invalid TOML key-value expression")
			}
			valueStart := start + eq + 1
			for valueStart < end && (content[valueStart] == ' ' || content[valueStart] == '\t') {
				valueStart++
			}
			valueEnd := end
			for valueEnd > valueStart && (content[valueEnd-1] == ' ' || content[valueEnd-1] == '\t') {
				valueEnd--
			}
			keys := tomlNodeKeyParts(n)
			full := append(append([]string{}, curKeys...), keys...)
			indexed := append(append([]pathSegment{}, curIndexed...), tomlIndexedFromKeys(keys)...)
			info.exprs = append(info.exprs, tomlExprInfo{
				kind:       tomlKeyValueExpr,
				path:       full,
				indexed:    indexed,
				context:    append([]string{}, curKeys...),
				ctxIndexed: append([]pathSegment{}, curIndexed...),
				startLine:  tomlLineAt(content, start),
				endLine:    tomlLineAt(content, end-1),
				rawStart:   start,
				rawEnd:     end,
				valueStart: valueStart,
				valueEnd:   valueEnd,
			})
		}
	}
	if err := p.Error(); err != nil {
		return nil, fmt.Errorf("parsing TOML: %w", err)
	}
	sort.Ints(info.tableLines)
	info.buildIndexes()
	return info, nil
}

// addAoTElement registers a new element of an array-of-tables and returns the
// indexed path of the new element (e.g. a[0].b) and the array itself.
func (info *tomlInfo) addAoTElement(keyParts []string) ([]pathSegment, *tomlAoTArray) {
	parent := []pathSegment{}
	for _, key := range keyParts[:len(keyParts)-1] {
		cand := append(append([]pathSegment{}, parent...), tomlKeySeg(key))
		if arr := info.aotAt(cand); arr != nil && arr.count() > 0 {
			parent = append(cand, tomlIndexSeg(arr.count()-1))
		} else {
			parent = cand
		}
	}
	arrPath := append(append([]pathSegment{}, parent...), tomlKeySeg(keyParts[len(keyParts)-1]))
	arr := info.aotAt(arrPath)
	if arr == nil {
		arr = &tomlAoTArray{indexed: arrPath, keyPath: append([]string{}, keyParts...)}
		info.aots[pathSignature(arrPath)] = arr
		info.aotOrder = append(info.aotOrder, arr)
	}
	idx := arr.count()
	elem := append(append([]pathSegment{}, arrPath...), tomlIndexSeg(idx))
	return elem, arr
}

// resolveTableHeader resolves a [table] header key path to its indexed path,
// descending to the last element of every array-of-tables it traverses.
func (info *tomlInfo) resolveTableHeader(keyParts []string) []pathSegment {
	cur := []pathSegment{}
	for _, key := range keyParts {
		cand := append(append([]pathSegment{}, cur...), tomlKeySeg(key))
		if arr := info.aotAt(cand); arr != nil && arr.count() > 0 {
			cur = append(cand, tomlIndexSeg(arr.count()-1))
		} else {
			cur = cand
		}
	}
	return cur
}

func (info *tomlInfo) buildIndexes() {
	info.rootBlock = tomlTableBlock{
		headerLine:     -1,
		nextHeaderLine: len(info.lines),
		firstOwnedLine: -1,
		lastOwnedLine:  -1,
	}
	if len(info.tableLines) > 0 {
		info.rootBlock.nextHeaderLine = info.tableLines[0]
	}
	for i := range info.exprs {
		expr := &info.exprs[i]
		if expr.kind == tomlKeyValueExpr {
			info.kvs[pathSignature(expr.indexed)] = i
			continue
		}
		blk := tomlTableBlock{
			path:           append([]string{}, expr.path...),
			indexed:        append([]pathSegment{}, expr.indexed...),
			isArrayTable:   expr.kind == tomlArrayTableExpr,
			headerLine:     expr.startLine,
			nextHeaderLine: len(info.lines),
			firstOwnedLine: -1,
			lastOwnedLine:  -1,
		}
		for _, line := range info.tableLines {
			if line > expr.startLine {
				blk.nextHeaderLine = line
				break
			}
		}
		for j := range info.exprs {
			kv := &info.exprs[j]
			if kv.kind != tomlKeyValueExpr || !tomlSameIndexed(kv.ctxIndexed, expr.indexed) {
				continue
			}
			if blk.firstOwnedLine < 0 || kv.startLine < blk.firstOwnedLine {
				blk.firstOwnedLine = kv.startLine
			}
			if kv.endLine > blk.lastOwnedLine {
				blk.lastOwnedLine = kv.endLine
			}
		}
		info.blockIndex[pathSignature(expr.indexed)] = len(info.blocks)
		info.blocks = append(info.blocks, blk)
	}
	for i := range info.exprs {
		kv := &info.exprs[i]
		if kv.kind != tomlKeyValueExpr || len(kv.ctxIndexed) != 0 {
			continue
		}
		if info.rootBlock.firstOwnedLine < 0 || kv.startLine < info.rootBlock.firstOwnedLine {
			info.rootBlock.firstOwnedLine = kv.startLine
		}
		if kv.endLine > info.rootBlock.lastOwnedLine {
			info.rootBlock.lastOwnedLine = kv.endLine
		}
	}
}

func (info *tomlInfo) kvAt(indexed []pathSegment) *tomlExprInfo {
	if idx, ok := info.kvs[pathSignature(indexed)]; ok {
		return &info.exprs[idx]
	}
	return nil
}

func (info *tomlInfo) blockAt(indexed []pathSegment) *tomlTableBlock {
	if len(indexed) == 0 {
		return &info.rootBlock
	}
	if idx, ok := info.blockIndex[pathSignature(indexed)]; ok {
		return &info.blocks[idx]
	}
	return nil
}

func (info *tomlInfo) aotAt(indexed []pathSegment) *tomlAoTArray {
	if arr, ok := info.aots[pathSignature(indexed)]; ok {
		return arr
	}
	return nil
}

// attachLimit returns the line before which new content must be inserted so
// that it attaches to the table/element at indexed instead of a later sibling
// element of an enclosing array-of-tables. For locations outside array-of-tables
// it is the end of the document.
func (info *tomlInfo) attachLimit(indexed []pathSegment) int {
	limit := len(info.lines)
	for _, arr := range info.aotOrder {
		if len(indexed) <= len(arr.indexed) || !tomlHasIndexedPrefix(indexed, arr.indexed) {
			continue
		}
		step := indexed[len(arr.indexed)]
		if !step.isIndex || step.index < 0 {
			continue
		}
		if step.index+1 < len(arr.elements) {
			if line := arr.elements[step.index+1]; line < limit {
				limit = line
			}
		}
	}
	return limit
}

// deepestAoTElementBlock returns the innermost array-of-tables element block
// whose indexed path is a prefix of indexed.
func (info *tomlInfo) deepestAoTElementBlock(indexed []pathSegment) *tomlTableBlock {
	var best *tomlTableBlock
	for i := range info.blocks {
		blk := &info.blocks[i]
		if !blk.isArrayTable {
			continue
		}
		if len(blk.indexed) > len(indexed) || !tomlHasIndexedPrefix(indexed, blk.indexed) {
			continue
		}
		if best == nil || len(blk.indexed) > len(best.indexed) {
			best = blk
		}
	}
	return best
}

func (info *tomlInfo) insertLinesAt(at int, newLines []string) (string, bool, error) {
	lines := insertLines(append([]string(nil), info.lines...), at, newLines)
	updated := joinTextLines(lines, info.nl, info.trailing)
	if err := validateTOMLResult(updated); err != nil {
		return "", false, err
	}
	return updated, true, nil
}

func (info *tomlInfo) replaceValue(kv *tomlExprInfo, valueText string) (string, bool, error) {
	updated := info.content[:kv.valueStart] + valueText + info.content[kv.valueEnd:]
	if err := validateTOMLResult(updated); err != nil {
		return "", false, err
	}
	return updated, true, nil
}

func (info *tomlInfo) replaceKVValue(kv *tomlExprInfo, newValue any) (string, bool, error) {
	text, err := encodeTOMLValue(newValue)
	if err != nil {
		return "", false, err
	}
	return info.replaceValue(kv, text)
}

// tomlLookupValue resolves an indexed path in the semantic document.
func tomlLookupValue(root any, path []pathSegment) (any, bool) {
	cur := root
	for _, step := range path {
		if step.isIndex {
			arr, ok := cur.([]any)
			if !ok || step.index < 0 || step.index >= len(arr) {
				return nil, false
			}
			cur = arr[step.index]
			continue
		}
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		v, ok := m[step.key]
		if !ok {
			return nil, false
		}
		cur = v
	}
	return cur, true
}

func tomlNodeKeyParts(n *unstable.Node) []string {
	var parts []string
	it := n.Key()
	for it.Next() {
		parts = append(parts, string(it.Node().Data))
	}
	return parts
}

func tomlTableKeyOffset(n *unstable.Node) int {
	it := n.Key()
	if it.Next() {
		return int(it.Node().Raw.Offset)
	}
	return 0
}

func tomlLineAt(content string, offset int) int {
	if offset < 0 {
		offset = 0
	}
	if offset > len(content) {
		offset = len(content)
	}
	return strings.Count(content[:offset], "\n")
}

func tomlEqualsIndex(raw []byte) int {
	var quote byte
	escaped := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if quote != 0 {
			if quote == '"' && escaped {
				escaped = false
				continue
			}
			if quote == '"' && c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == '=' {
			return i
		}
	}
	return -1
}

// hasPathPrefix reports whether prefix is a prefix of path (key-only paths).
func hasPathPrefix(path, prefix []string) bool {
	if len(prefix) > len(path) {
		return false
	}
	for i := range prefix {
		if path[i] != prefix[i] {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Path walking
// ---------------------------------------------------------------------------

type tomlLocKind int

const (
	tomlLocRoot tomlLocKind = iota
	tomlLocTable
	tomlLocAoTArray
	tomlLocAoTElement
	tomlLocStdArray
	tomlLocValue
	tomlLocInlineTable
)

func (k tomlLocKind) name() string {
	switch k {
	case tomlLocRoot:
		return "root"
	case tomlLocTable:
		return "table"
	case tomlLocAoTArray:
		return "array-of-tables"
	case tomlLocAoTElement:
		return "array-of-tables element"
	case tomlLocStdArray:
		return "standard array"
	case tomlLocValue:
		return "value"
	case tomlLocInlineTable:
		return "inline table"
	default:
		return "unknown"
	}
}

type tomlLoc struct {
	kind       tomlLocKind
	indexed    []pathSegment
	keys       []string // key-only path of the location
	value      any
	aot        *tomlAoTArray
	kv         *tomlExprInfo
	relIndexes []int // indices from kv's value to this standard array
	elementIdx int
}

type tomlWalk struct {
	loc           tomlLoc
	found         bool
	missingAt     int
	missingParent tomlLoc
	missingSeg    pathSegment
	appendable    bool // missing index equals the current array length
	aot           *tomlAoTArray
}

func tomlNotArrayError(prefix []pathSegment, kind tomlLocKind) error {
	if len(prefix) == 0 {
		return fmt.Errorf("TOML root is a table, not an array; array indices cannot be used at the top level")
	}
	return fmt.Errorf("TOML path %q is a %s, not an array", pathLabel(prefix), kind.name())
}

func (info *tomlInfo) walkTOML(path []pathSegment) (tomlWalk, error) {
	cur := tomlLoc{kind: tomlLocRoot, value: info.root}
	for i, step := range path {
		if step.isIndex {
			switch cur.kind {
			case tomlLocAoTArray:
				arr := cur.aot
				if step.index < arr.count() {
					elemIndexed := append(append([]pathSegment{}, arr.indexed...), tomlIndexSeg(step.index))
					elemValue, _ := tomlLookupValue(info.root, elemIndexed)
					cur = tomlLoc{
						kind:       tomlLocAoTElement,
						indexed:    elemIndexed,
						keys:       append([]string{}, arr.keyPath...),
						value:      elemValue,
						aot:        arr,
						elementIdx: step.index,
					}
					continue
				}
				return tomlWalk{
					loc:           cur,
					missingAt:     i,
					missingParent: cur,
					missingSeg:    step,
					appendable:    step.index == arr.count(),
					aot:           arr,
				}, nil
			case tomlLocStdArray:
				arr, ok := cur.value.([]any)
				if !ok {
					return tomlWalk{}, tomlNotArrayError(path[:i], cur.kind)
				}
				if step.index >= 0 && step.index < len(arr) {
					elem := arr[step.index]
					rel := append(append([]int{}, cur.relIndexes...), step.index)
					elemIndexed := append(append([]pathSegment{}, cur.indexed...), tomlIndexSeg(step.index))
					switch ev := elem.(type) {
					case []any:
						cur = tomlLoc{kind: tomlLocStdArray, indexed: elemIndexed, keys: cur.keys, value: ev, kv: cur.kv, relIndexes: rel}
					case map[string]any:
						cur = tomlLoc{kind: tomlLocInlineTable, indexed: elemIndexed, keys: cur.keys, value: elem, kv: cur.kv, relIndexes: rel}
					default:
						cur = tomlLoc{kind: tomlLocValue, indexed: elemIndexed, keys: cur.keys, value: elem, kv: cur.kv, relIndexes: rel}
					}
					continue
				}
				return tomlWalk{
					loc:           cur,
					missingAt:     i,
					missingParent: cur,
					missingSeg:    step,
					appendable:    step.index == len(arr),
				}, nil
			default:
				return tomlWalk{}, tomlNotArrayError(path[:i], cur.kind)
			}
		}

		switch cur.kind {
		case tomlLocRoot, tomlLocTable, tomlLocAoTElement:
			m, ok := cur.value.(map[string]any)
			if !ok {
				m = map[string]any{}
			}
			child, ok := m[step.key]
			if !ok {
				return tomlWalk{
					loc:           cur,
					missingAt:     i,
					missingParent: cur,
					missingSeg:    step,
				}, nil
			}
			candIndexed := append(append([]pathSegment{}, cur.indexed...), tomlKeySeg(step.key))
			candKeys := append(append([]string{}, cur.keys...), step.key)
			if arr := info.aotAt(candIndexed); arr != nil {
				cur = tomlLoc{kind: tomlLocAoTArray, indexed: candIndexed, keys: candKeys, value: child, aot: arr}
				continue
			}
			if kv := info.kvAt(candIndexed); kv != nil {
				switch cv := child.(type) {
				case []any:
					cur = tomlLoc{kind: tomlLocStdArray, indexed: candIndexed, keys: candKeys, value: cv, kv: kv}
				case map[string]any:
					cur = tomlLoc{kind: tomlLocInlineTable, indexed: candIndexed, keys: candKeys, value: cv, kv: kv}
				default:
					cur = tomlLoc{kind: tomlLocValue, indexed: candIndexed, keys: candKeys, value: child, kv: kv}
				}
				continue
			}
			switch child.(type) {
			case map[string]any:
				cur = tomlLoc{kind: tomlLocTable, indexed: candIndexed, keys: candKeys, value: child}
			case []any:
				cur = tomlLoc{kind: tomlLocStdArray, indexed: candIndexed, keys: candKeys, value: child}
			default:
				cur = tomlLoc{kind: tomlLocValue, indexed: candIndexed, keys: candKeys, value: child}
			}
			continue
		case tomlLocAoTArray:
			return tomlWalk{}, fmt.Errorf("TOML path %q traverses array-of-tables %q without an index; use Index to select an element", pathLabel(path), pathLabel(cur.indexed))
		case tomlLocStdArray:
			return tomlWalk{}, fmt.Errorf("TOML path %q traverses standard array %q without an index; editing inline tables inside standard arrays is not supported; replace the whole array with EnsureValue", pathLabel(path), pathLabel(cur.indexed))
		case tomlLocInlineTable:
			return tomlWalk{}, fmt.Errorf("TOML path %q is an inline table, not a table; inline tables (including elements of standard arrays of inline tables) cannot be edited in place; replace the whole array with EnsureValue", pathLabel(path))
		default:
			return tomlWalk{}, fmt.Errorf("TOML path %q is a value, not a table", pathLabel(path))
		}
	}
	return tomlWalk{loc: cur, found: true}, nil
}

// ---------------------------------------------------------------------------
// Creation helpers
// ---------------------------------------------------------------------------

// buildTOMLCreateLines builds the headers needed to create the path segments
// rem below the anchor table and finally the key/value line. Key segments
// directly followed by an index become array-of-tables; only index 0 can be
// created. Consecutive indices without an intervening key are rejected.
func buildTOMLCreateLines(anchorKeys []string, rem []pathSegment, keyLine string) ([]string, error) {
	var out []string
	headerKeys := append([]string{}, anchorKeys...)
	pending := []string{}
	for i := 0; i < len(rem); i++ {
		step := rem[i]
		if step.isIndex {
			if len(pending) == 0 {
				return nil, fmt.Errorf("cannot create nested TOML arrays in path %q", pathLabel(rem))
			}
			if step.index != 0 {
				return nil, fmt.Errorf("cannot create TOML array-of-tables element at index %d: only index 0 can be created", step.index)
			}
			aotPath := append(append([]string{}, headerKeys...), pending...)
			encoded, err := encodeTOMLPath(aotPath)
			if err != nil {
				return nil, err
			}
			out = append(out, "[["+encoded+"]]")
			headerKeys = aotPath
			pending = nil
			continue
		}
		pending = append(pending, step.key)
	}
	if len(pending) > 0 {
		tablePath := append(append([]string{}, headerKeys...), pending...)
		encoded, err := encodeTOMLPath(tablePath)
		if err != nil {
			return nil, err
		}
		out = append(out, "["+encoded+"]")
	}
	out = append(out, keyLine)
	return out, nil
}

// buildTOMLAppendElementLines builds a new [[array.of.tables]] element for arr
// followed by the nested tables/keys for rem.
func buildTOMLAppendElementLines(arr *tomlAoTArray, rem []pathSegment, keyLine string) ([]string, error) {
	encoded, err := encodeTOMLPath(arr.keyPath)
	if err != nil {
		return nil, err
	}
	lines := []string{"[[" + encoded + "]]"}
	rest, err := buildTOMLCreateLines(arr.keyPath, rem, keyLine)
	if err != nil {
		return nil, err
	}
	return append(lines, rest...), nil
}

// creationInsertLine returns the line at which a newly created table/chain
// under anchor must be inserted.
func (info *tomlInfo) creationInsertLine(e entry, anchor tomlLoc, hasIndexInRem bool) int {
	anchorHasIndex := tomlIndexedHasIndex(anchor.indexed)
	if hasIndexInRem {
		// New array-of-tables elements are appended in their parent's region so
		// existing element indices stay stable; SectionAtBeginning is ignored.
		return info.attachLimit(anchor.indexed)
	}
	if e.opts.sectionPosition == positionBeginning {
		if anchorHasIndex {
			if block := info.blockAt(anchor.indexed); block != nil {
				return block.endLine() + 1
			}
			return info.attachLimit(anchor.indexed)
		}
		if len(info.tableLines) > 0 {
			return info.tableLines[0]
		}
		return len(info.lines)
	}
	if anchorHasIndex {
		return info.attachLimit(anchor.indexed)
	}
	return len(info.lines)
}

// createForMissingParent creates the missing part of parentPath (which the walk
// reported as missing) together with keyLine.
func (info *tomlInfo) createForMissingParent(e entry, walk tomlWalk, parentPath []pathSegment, keyLine string) (string, bool, error) {
	if walk.missingSeg.isIndex {
		parent := walk.missingParent
		switch parent.kind {
		case tomlLocAoTArray:
			arr := walk.aot
			if !walk.appendable {
				return "", false, fmt.Errorf("TOML array-of-tables %q index %d is out of range (length %d)", pathLabel(arr.indexed), walk.missingSeg.index, arr.count())
			}
			rem := parentPath[walk.missingAt+1:]
			lines, err := buildTOMLAppendElementLines(arr, rem, keyLine)
			if err != nil {
				return "", false, err
			}
			parentIndexed := arr.indexed[:len(arr.indexed)-1]
			return info.insertLinesAt(info.attachLimit(parentIndexed), lines)
		case tomlLocStdArray:
			return "", false, fmt.Errorf("TOML path %q selects an element of standard array %q; editing inline tables inside standard arrays is not supported; replace the whole array with EnsureValue", pathLabel(parentPath), pathLabel(parent.indexed))
		default:
			return "", false, fmt.Errorf("TOML path %q is not an array", pathLabel(parent.indexed))
		}
	}
	anchor := walk.missingParent
	rem := parentPath[walk.missingAt:]
	lines, err := buildTOMLCreateLines(anchor.keys, rem, keyLine)
	if err != nil {
		return "", false, err
	}
	line := info.creationInsertLine(e, anchor, tomlPathContainsIndex(rem))
	return info.insertLinesAt(line, lines)
}

// findDottedInsertContext finds a dotted-key expression whose table context is
// an ancestor of parent and whose key path lies below parent, allowing a new
// key to be added as another dotted key in the same context.
func (info *tomlInfo) findDottedInsertContext(parent []pathSegment) (*tomlExprInfo, *tomlTableBlock, []string, bool) {
	bestIdx := -1
	var bestSuffix []string
	for i := range info.exprs {
		expr := &info.exprs[i]
		if expr.kind != tomlKeyValueExpr {
			continue
		}
		if len(expr.indexed) <= len(parent) || !tomlHasIndexedPrefix(expr.indexed, parent) {
			continue
		}
		if !tomlHasIndexedPrefix(parent, expr.ctxIndexed) {
			continue
		}
		suffix := parent[len(expr.ctxIndexed):]
		suffixKeys, ok := tomlIndexedKeys(suffix)
		if !ok {
			continue
		}
		if bestIdx < 0 || len(expr.ctxIndexed) > len(info.exprs[bestIdx].ctxIndexed) {
			bestIdx = i
			bestSuffix = suffixKeys
		}
	}
	if bestIdx < 0 {
		return nil, nil, nil, false
	}
	expr := &info.exprs[bestIdx]
	block := info.blockAt(expr.ctxIndexed)
	if block == nil {
		return nil, nil, nil, false
	}
	return expr, block, bestSuffix, true
}

// createImplicitTable creates an explicit table block for a table that exists
// only implicitly (through subtables or dotted keys' super-tables) and adds
// keyLine to it.
func (info *tomlInfo) createImplicitTable(e entry, loc tomlLoc, keyLine string) (string, bool, error) {
	tableExpr, err := encodeTOMLPath(loc.keys)
	if err != nil {
		return "", false, err
	}
	lines := []string{"[" + tableExpr + "]", keyLine}
	var line int
	if tomlIndexedHasIndex(loc.indexed) {
		if e.opts.sectionPosition == positionBeginning {
			if block := info.deepestAoTElementBlock(loc.indexed); block != nil {
				line = block.endLine() + 1
			} else {
				line = info.attachLimit(loc.indexed)
			}
		} else {
			line = info.attachLimit(loc.indexed)
		}
	} else {
		if e.opts.sectionPosition == positionBeginning && len(info.tableLines) > 0 {
			line = info.tableLines[0]
		} else {
			line = len(info.lines)
		}
	}
	return info.insertLinesAt(line, lines)
}

// ---------------------------------------------------------------------------
// Ensure / EnsureValue
// ---------------------------------------------------------------------------

// tomlEnsureKey ensures targetPath (ending in a key) has valueText. It is used
// by Ensure, by EnsureValue for key paths, and by EnsureValue for creating a
// missing array key. requireTarget makes a missing final key an error (used by
// EnsureValue with RequireSection).
func tomlEnsureKey(content string, info *tomlInfo, e entry, targetPath []pathSegment, valueText string, requireTarget bool) (string, bool, error) {
	if len(targetPath) == 0 || targetPath[len(targetPath)-1].isIndex {
		return "", false, errors.New("Ensure requires a key as the last path segment")
	}
	targetKey := targetPath[len(targetPath)-1].key
	parentPath := targetPath[:len(targetPath)-1]
	keyText, err := encodeTOMLKeySegment(targetKey)
	if err != nil {
		return "", false, err
	}
	keyLine := keyText + " = " + valueText
	walk, err := info.walkTOML(parentPath)
	if err != nil {
		return "", false, err
	}
	if !walk.found {
		if e.opts.requireSection {
			return "", false, tomlMissingError(parentPath[:walk.missingAt+1])
		}
		return info.createForMissingParent(e, walk, parentPath, keyLine)
	}
	loc := walk.loc
	switch loc.kind {
	case tomlLocRoot, tomlLocTable, tomlLocAoTElement:
	case tomlLocAoTArray:
		return "", false, fmt.Errorf("TOML path %q is an array-of-tables, not a table; use Index to select an element", pathLabel(parentPath))
	case tomlLocStdArray:
		return "", false, fmt.Errorf("TOML path %q is a standard array, not a table; nested keys inside TOML arrays (including arrays of inline tables) are not supported; replace the whole array with EnsureValue", pathLabel(parentPath))
	case tomlLocInlineTable:
		return "", false, fmt.Errorf("TOML path %q is an inline table, not a table; inline tables (including elements of standard arrays of inline tables) cannot be edited in place; replace the whole array with EnsureValue", pathLabel(parentPath))
	default:
		return "", false, fmt.Errorf("TOML path %q is a value, not a table", pathLabel(parentPath))
	}

	targetIndexed := append(append([]pathSegment{}, loc.indexed...), tomlKeySeg(targetKey))
	if kv := info.kvAt(targetIndexed); kv != nil {
		if e.opts.onlyIfMissing {
			return content, false, nil
		}
		existing := content[kv.valueStart:kv.valueEnd]
		if strings.TrimSpace(existing) == valueText {
			return content, false, nil
		}
		return info.replaceValue(kv, valueText)
	}
	parentMap, _ := loc.value.(map[string]any)
	if e.opts.onlyIfMissing {
		// OnlyIfMissing leaves any existing node untouched, including tables and
		// arrays-of-tables (which cannot be replaced by a value anyway).
		if _, exists := parentMap[targetKey]; exists {
			return content, false, nil
		}
	}
	if arr := info.aotAt(targetIndexed); arr != nil {
		return "", false, fmt.Errorf("TOML path %q is an array-of-tables, not a value; use Index to select an element", pathLabel(targetPath))
	}
	if parentMap != nil {
		if existing, exists := parentMap[targetKey]; exists {
			if _, isTable := existing.(map[string]any); isTable {
				return "", false, fmt.Errorf("TOML path %q is a table, not a value; declare a section instead", pathLabel(targetPath))
			}
			return "", false, fmt.Errorf("TOML path %q already exists as a value that cannot be updated", pathLabel(targetPath))
		}
	}
	if requireTarget {
		return "", false, tomlMissingError(targetPath)
	}
	if block := info.blockAt(loc.indexed); block != nil {
		return info.insertLinesAt(block.insertLine(e.opts.position), []string{keyLine})
	}
	// The parent table exists only implicitly. If it is defined through dotted
	// keys, add another dotted key in the same context.
	if _, ctxBlock, suffix, ok := info.findDottedInsertContext(loc.indexed); ok {
		suffixKeys := append(append([]string{}, suffix...), targetKey)
		keyExpr, err := encodeTOMLPath(suffixKeys)
		if err != nil {
			return "", false, err
		}
		line := keyExpr + " = " + valueText
		return info.insertLinesAt(ctxBlock.insertLine(e.opts.position), []string{line})
	}
	// Implicit super-table without any dotted-key context: declare it
	// explicitly (TOML allows defining a super-table after its subtables).
	return info.createImplicitTable(e, loc, keyLine)
}

// tomlEnsureValue implements EnsureValue. A key path is handled like Ensure for
// that key (with RequireSection additionally requiring the key to exist); an
// index path replaces/appends an element of a standard array (or of a nested
// array inside one). Replacing an array-of-tables element is not supported.
func tomlEnsureValue(content string, info *tomlInfo, e entry, valueText string) (string, bool, error) {
	if len(e.path) == 0 {
		return "", false, errors.New("EnsureValue requires a target path")
	}
	if !e.path[len(e.path)-1].isIndex {
		return tomlEnsureKey(content, info, e, e.path, valueText, e.opts.requireSection)
	}
	trailingCount := 0
	for i := len(e.path) - 1; i >= 0 && e.path[i].isIndex; i-- {
		trailingCount++
	}
	basePos := len(e.path) - 1 - trailingCount
	if basePos < 0 || e.path[basePos].isIndex {
		return "", false, fmt.Errorf("TOML path %q cannot start with an array index", pathLabel(e.path))
	}
	basePath := e.path[:basePos+1]
	trailing := e.path[basePos+1:]

	walk, err := info.walkTOML(basePath)
	if err != nil {
		return "", false, err
	}
	if !walk.found {
		if e.opts.requireSection {
			return "", false, tomlMissingError(e.path)
		}
		if walk.missingSeg.isIndex {
			switch walk.missingParent.kind {
			case tomlLocAoTArray:
				if !walk.appendable {
					return "", false, fmt.Errorf("TOML array-of-tables %q index %d is out of range (length %d)", pathLabel(walk.missingParent.indexed), walk.missingSeg.index, walk.aot.count())
				}
			case tomlLocStdArray:
				return "", false, fmt.Errorf("TOML path %q traverses standard array %q; editing elements below a nested index is not supported", pathLabel(basePath), pathLabel(walk.missingParent.indexed))
			default:
				return "", false, fmt.Errorf("TOML path %q is not an array", pathLabel(basePath))
			}
		}
		for _, step := range trailing {
			if step.index != 0 {
				return "", false, fmt.Errorf("cannot create TOML array element at index %d in new array %q: only index 0 can be created", step.index, pathLabel(basePath))
			}
		}
		wrapped := e.value
		for range trailing {
			wrapped = []any{wrapped}
		}
		baseText, err := encodeTOMLValue(wrapped)
		if err != nil {
			return "", false, err
		}
		createEntry := e
		createEntry.opts.requireSection = false
		createEntry.opts.onlyIfMissing = false
		return tomlEnsureKey(content, info, createEntry, basePath, baseText, false)
	}

	loc := walk.loc
	switch loc.kind {
	case tomlLocAoTArray:
		return "", false, fmt.Errorf("TOML EnsureValue on an array-of-tables element %q is not supported; edit its keys with Ensure/Child or replace the array-of-tables", pathLabel(e.path))
	case tomlLocStdArray:
		// Supported: base array (and possibly nested arrays within it).
	case tomlLocTable, tomlLocAoTElement:
		return "", false, fmt.Errorf("TOML path %q is a table, not an array", pathLabel(basePath))
	case tomlLocInlineTable:
		return "", false, fmt.Errorf("TOML path %q is an inline table, not an array", pathLabel(basePath))
	default:
		return "", false, fmt.Errorf("TOML path %q is not an array", pathLabel(basePath))
	}
	kv := loc.kv
	if kv == nil {
		return "", false, fmt.Errorf("TOML path %q is not an array", pathLabel(basePath))
	}
	baseValue, ok := tomlLookupValue(info.root, kv.indexed)
	if !ok {
		return "", false, fmt.Errorf("TOML path %q is not an array", pathLabel(basePath))
	}
	finalIndex := trailing[len(trailing)-1].index
	intermediate := trailing[:len(trailing)-1]
	label := pathLabel(e.path)
	var newBase any
	var changed bool
	if len(intermediate) == 0 {
		arr, ok := baseValue.([]any)
		if !ok {
			return "", false, fmt.Errorf("TOML path %q is not an array", pathLabel(basePath))
		}
		newArr, c, err := tomlEnsureArrayElement(arr, finalIndex, e.value, e, label)
		if err != nil {
			return "", false, err
		}
		newBase, changed = newArr, c
	} else {
		newBase, changed, err = tomlEnsureNestedArrayElement(baseValue, intermediate, finalIndex, e.value, e, label)
		if err != nil {
			return "", false, err
		}
	}
	if !changed {
		return content, false, nil
	}
	return info.replaceKVValue(kv, newBase)
}

func tomlEnsureArrayElement(arr []any, index int, value any, e entry, label string) ([]any, bool, error) {
	if index < 0 {
		return nil, false, fmt.Errorf("TOML array index must be non-negative, got %d", index)
	}
	switch {
	case index < len(arr):
		if e.opts.onlyIfMissing {
			return arr, false, nil
		}
		if tomlValueEqual(arr[index], value) {
			return arr, false, nil
		}
		out := append([]any{}, arr...)
		out[index] = value
		return out, true, nil
	case index == len(arr):
		if e.opts.requireSection {
			return nil, false, tomlMissingError(e.path)
		}
		out := append(append([]any{}, arr...), value)
		return out, true, nil
	default:
		return nil, false, fmt.Errorf("TOML array index %d is out of range (length %d) at %q", index, len(arr), label)
	}
}

func tomlEnsureNestedArrayElement(base any, intermediate []pathSegment, finalIndex int, value any, e entry, label string) (any, bool, error) {
	if len(intermediate) == 0 {
		arr, ok := base.([]any)
		if !ok {
			return nil, false, fmt.Errorf("TOML path %q is not an array", label)
		}
		newArr, changed, err := tomlEnsureArrayElement(arr, finalIndex, value, e, label)
		if err != nil || !changed {
			return base, changed, err
		}
		return newArr, true, nil
	}
	arr, ok := base.([]any)
	if !ok {
		return nil, false, fmt.Errorf("TOML path %q is not an array", label)
	}
	idx := intermediate[0].index
	if idx < 0 || idx >= len(arr) {
		if e.opts.requireSection {
			return nil, false, tomlMissingError(e.path)
		}
		return nil, false, fmt.Errorf("TOML array index %d is out of range (length %d) at %q", idx, len(arr), label)
	}
	child, changed, err := tomlEnsureNestedArrayElement(arr[idx], intermediate[1:], finalIndex, value, e, label)
	if err != nil || !changed {
		return base, changed, err
	}
	out := append([]any{}, arr...)
	out[idx] = child
	return out, true, nil
}

// ---------------------------------------------------------------------------
// Remove
// ---------------------------------------------------------------------------

func tomlRemove(content string, info *tomlInfo, e entry) (string, bool, error) {
	path := e.path
	if len(path) == 0 {
		return "", false, errors.New("cannot remove the file root")
	}
	if path[len(path)-1].isIndex {
		return "", false, errors.New("removing an array element by index is positional and not idempotent; use RemoveValue, Truncate, or Ensure with the whole array")
	}
	walk, err := info.walkTOML(path)
	if err != nil {
		return "", false, err
	}
	if !walk.found {
		lastMissing := walk.missingAt == len(path)-1
		if e.key != "" && lastMissing {
			// Remove(key): the parent exists, a missing key is a no-op even with
			// RequireSection.
			return content, false, nil
		}
		if e.opts.requireSection {
			label := path
			if e.key != "" {
				label = path[:walk.missingAt+1]
			}
			return "", false, tomlMissingError(label)
		}
		return content, false, nil
	}
	removed := map[int]bool{}
	loc := walk.loc
	switch loc.kind {
	case tomlLocAoTArray, tomlLocAoTElement:
		// Remove the whole array-of-tables (all elements) or the selected
		// element, including nested tables/elements.
		info.markSubtreeIndexed(removed, loc.indexed)
	case tomlLocTable:
		if tomlIndexedHasIndex(loc.indexed) {
			info.markSubtreeIndexed(removed, loc.indexed)
		} else {
			info.markSubtreeByKeys(removed, loc.keys)
		}
	case tomlLocStdArray, tomlLocInlineTable, tomlLocValue:
		if loc.kv == nil {
			return content, false, nil
		}
		info.markKVLines(removed, loc.kv)
	default:
		return content, false, nil
	}
	return info.applyRemovedLines(removed)
}

func (info *tomlInfo) markKVLines(removed map[int]bool, kv *tomlExprInfo) {
	for line := kv.startLine; line <= kv.endLine; line++ {
		removed[line] = true
	}
}

// markSubtreeIndexed marks every key-value expression and table/element block
// whose indexed path is prefix or equal to prefix.
func (info *tomlInfo) markSubtreeIndexed(removed map[int]bool, prefix []pathSegment) {
	for i := range info.exprs {
		expr := &info.exprs[i]
		if expr.kind == tomlKeyValueExpr {
			if tomlHasIndexedPrefix(expr.indexed, prefix) {
				info.markKVLines(removed, expr)
			}
			continue
		}
		if tomlHasIndexedPrefix(expr.indexed, prefix) {
			if blk := info.blockAt(expr.indexed); blk != nil {
				info.markBlockLines(removed, blk)
			}
		}
	}
}

// markSubtreeByKeys marks key-value expressions and table/element blocks whose
// key-only path has prefixKeys as a prefix. Used for targets without indices.
func (info *tomlInfo) markSubtreeByKeys(removed map[int]bool, prefixKeys []string) {
	for i := range info.exprs {
		expr := &info.exprs[i]
		if !hasPathPrefix(expr.path, prefixKeys) {
			continue
		}
		if expr.kind == tomlKeyValueExpr {
			info.markKVLines(removed, expr)
			continue
		}
		if blk := info.blockAt(expr.indexed); blk != nil {
			info.markBlockLines(removed, blk)
		}
	}
}

// markBlockLines marks the header and directly owned key-value lines of a
// block, plus blank lines that separate it from the next header. A block at the
// end of the file also absorbs the blank lines immediately before it so that
// removing the last table does not leave trailing blank lines. Comments that
// are not inside the block's expression range are preserved.
func (info *tomlInfo) markBlockLines(removed map[int]bool, blk *tomlTableBlock) {
	start := blk.headerLine
	end := blk.endLine()
	for line := end + 1; line < blk.nextHeaderLine && line < len(info.lines); line++ {
		if strings.TrimSpace(info.lines[line]) != "" {
			break
		}
		end = line
	}
	if blk.nextHeaderLine >= len(info.lines) {
		for start-1 >= 0 && !removed[start-1] && strings.TrimSpace(info.lines[start-1]) == "" {
			start--
		}
	}
	for line := start; line <= end; line++ {
		removed[line] = true
	}
}

func (info *tomlInfo) applyRemovedLines(removed map[int]bool) (string, bool, error) {
	if len(removed) == 0 {
		return info.content, false, nil
	}
	newLines := make([]string, 0, len(info.lines))
	for i, line := range info.lines {
		if !removed[i] {
			newLines = append(newLines, line)
		}
	}
	updated := joinTextLines(newLines, info.nl, info.trailing)
	if err := validateTOMLResult(updated); err != nil {
		return "", false, err
	}
	return updated, true, nil
}

// ---------------------------------------------------------------------------
// RemoveValue / Truncate
// ---------------------------------------------------------------------------

func tomlTrim(content string, info *tomlInfo, e entry) (string, bool, error) {
	path := e.path
	if len(path) == 0 {
		return "", false, fmt.Errorf("%s requires a target path", opName(e.op))
	}
	walk, err := info.walkTOML(path)
	if err != nil {
		return "", false, err
	}
	if !walk.found {
		if e.opts.requireSection {
			return "", false, tomlMissingError(path)
		}
		return content, false, nil
	}
	loc := walk.loc
	switch loc.kind {
	case tomlLocAoTArray:
		if e.op == opRemoveValue {
			return "", false, fmt.Errorf("TOML RemoveValue is not supported for array-of-tables %q; use Truncate or Remove", pathLabel(path))
		}
		return info.truncateAoT(loc.aot, e)
	case tomlLocStdArray:
		return info.trimStandardArray(loc, e)
	case tomlLocTable, tomlLocAoTElement:
		return "", false, fmt.Errorf("TOML path %q is a table, not an array", pathLabel(path))
	case tomlLocInlineTable:
		return "", false, fmt.Errorf("TOML path %q is an inline table, not an array", pathLabel(path))
	default:
		return "", false, fmt.Errorf("TOML path %q is not an array", pathLabel(path))
	}
}

func tomlTrimArray(arr []any, e entry, label string) ([]any, bool, error) {
	switch e.op {
	case opRemoveValue:
		kept := make([]any, 0, len(arr))
		changed := false
		for _, elem := range arr {
			if tomlValueEqual(elem, e.value) {
				changed = true
				continue
			}
			kept = append(kept, elem)
		}
		if !changed {
			return arr, false, nil
		}
		return kept, true, nil
	case opTruncate:
		n, ok := e.value.(int)
		if !ok || n < 0 {
			return nil, false, fmt.Errorf("Truncate length must be a non-negative int, got %v", e.value)
		}
		if len(arr) <= n {
			return arr, false, nil
		}
		return append([]any{}, arr[:n]...), true, nil
	default:
		return nil, false, fmt.Errorf("operation %s is not supported for TOML files", opName(e.op))
	}
}

// trimStandardArray rewrites the (possibly nested) standard array selected by
// loc. The whole top-level value is re-encoded, so comments/formatting inside
// that array value may be normalized; text outside the value is preserved.
func (info *tomlInfo) trimStandardArray(loc tomlLoc, e entry) (string, bool, error) {
	kv := loc.kv
	if kv == nil {
		return "", false, fmt.Errorf("TOML path %q is not an array", pathLabel(e.path))
	}
	baseValue, ok := tomlLookupValue(info.root, kv.indexed)
	if !ok {
		return "", false, fmt.Errorf("TOML path %q is not an array", pathLabel(e.path))
	}
	label := pathLabel(e.path)
	newBase, changed, err := tomlModifyNestedArray(baseValue, loc.relIndexes, func(arr []any) ([]any, bool, error) {
		return tomlTrimArray(arr, e, label)
	})
	if err != nil {
		return "", false, err
	}
	if !changed {
		return info.content, false, nil
	}
	return info.replaceKVValue(kv, newBase)
}

func tomlModifyNestedArray(v any, idxs []int, fn func([]any) ([]any, bool, error)) (any, bool, error) {
	if len(idxs) == 0 {
		arr, ok := v.([]any)
		if !ok {
			return v, false, errors.New("TOML value is not an array")
		}
		newArr, changed, err := fn(arr)
		if err != nil || !changed {
			return v, changed, err
		}
		return newArr, true, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return v, false, errors.New("TOML value is not an array")
	}
	idx := idxs[0]
	if idx < 0 || idx >= len(arr) {
		return v, false, fmt.Errorf("TOML array index %d is out of range (length %d)", idx, len(arr))
	}
	child, changed, err := tomlModifyNestedArray(arr[idx], idxs[1:], fn)
	if err != nil || !changed {
		return v, changed, err
	}
	out := append([]any{}, arr...)
	out[idx] = child
	return out, true, nil
}

// truncateAoT removes array-of-tables elements with index >= n together with
// their subtables and nested array-of-tables. Comments outside those blocks are
// preserved.
func (info *tomlInfo) truncateAoT(arr *tomlAoTArray, e entry) (string, bool, error) {
	n, ok := e.value.(int)
	if !ok || n < 0 {
		return "", false, fmt.Errorf("Truncate length must be a non-negative int, got %v", e.value)
	}
	if len(arr.elements) <= n {
		return info.content, false, nil
	}
	removed := map[int]bool{}
	for k := n; k < len(arr.elements); k++ {
		prefix := append(append([]pathSegment{}, arr.indexed...), tomlIndexSeg(k))
		info.markSubtreeIndexed(removed, prefix)
	}
	return info.applyRemovedLines(removed)
}

// ---------------------------------------------------------------------------
// Entry dispatch
// ---------------------------------------------------------------------------

func applyTOML(content string, entries []entry) (string, bool, error) {
	current := content
	changedAny := false
	for _, e := range entries {
		updated, changed, err := applyTOMLEntry(current, e)
		if err != nil {
			return "", false, err
		}
		if changed {
			changedAny = true
			current = updated
		}
	}
	return current, changedAny, nil
}

func applyTOMLEntry(content string, e entry) (string, bool, error) {
	var valueText string
	var err error
	switch e.op {
	case opEnsure, opEnsureValue:
		valueText, err = encodeTOMLValue(e.value)
		if err != nil {
			return "", false, err
		}
	}
	if strings.TrimSpace(content) == "" {
		return applyTOMLEmptyEntry(content, e, valueText)
	}
	info, err := parseTOMLDocument(content)
	if err != nil {
		return "", false, err
	}
	switch e.op {
	case opEnsure:
		return tomlEnsureKey(content, info, e, e.path, valueText, false)
	case opEnsureValue:
		return tomlEnsureValue(content, info, e, valueText)
	case opRemove:
		return tomlRemove(content, info, e)
	case opRemoveValue, opTruncate:
		return tomlTrim(content, info, e)
	default:
		return "", false, fmt.Errorf("operation %s is not supported for TOML files", opName(e.op))
	}
}

// applyTOMLEmptyEntry handles empty/whitespace-only files. Ensure/EnsureValue
// build a new document from the target path; removals are no-ops (or errors
// with RequireSection). Only index 0 can be created; array-of-tables are created
// as needed.
func applyTOMLEmptyEntry(content string, e entry, valueText string) (string, bool, error) {
	switch e.op {
	case opEnsure, opEnsureValue:
		targetPath := e.path
		buildValue := valueText
		if e.op == opEnsureValue {
			if len(targetPath) == 0 {
				return "", false, errors.New("EnsureValue requires a target path")
			}
			if targetPath[len(targetPath)-1].isIndex {
				trailingCount := 0
				for i := len(targetPath) - 1; i >= 0 && targetPath[i].isIndex; i-- {
					trailingCount++
				}
				basePos := len(targetPath) - 1 - trailingCount
				if basePos < 0 || targetPath[basePos].isIndex {
					return "", false, fmt.Errorf("TOML path %q cannot start with an array index", pathLabel(targetPath))
				}
				if e.opts.requireSection {
					return "", false, tomlMissingError(targetPath)
				}
				for _, step := range targetPath[basePos+1:] {
					if step.index != 0 {
						return "", false, fmt.Errorf("cannot create TOML array element at index %d in new array: only index 0 can be created", step.index)
					}
				}
				wrapped := e.value
				for i := 0; i < trailingCount; i++ {
					wrapped = []any{wrapped}
				}
				baseText, err := encodeTOMLValue(wrapped)
				if err != nil {
					return "", false, err
				}
				targetPath = targetPath[:basePos+1]
				buildValue = baseText
			} else if e.opts.requireSection {
				return "", false, tomlMissingError(targetPath)
			}
		} else {
			parentPath := targetPath[:len(targetPath)-1]
			if e.opts.requireSection && len(parentPath) > 0 {
				return "", false, tomlMissingError(parentPath)
			}
		}
		if len(targetPath) == 0 || targetPath[len(targetPath)-1].isIndex {
			return "", false, errors.New("Ensure requires a key as the last path segment")
		}
		keyText, err := encodeTOMLKeySegment(targetPath[len(targetPath)-1].key)
		if err != nil {
			return "", false, err
		}
		keyLine := keyText + " = " + buildValue
		lines, err := buildTOMLCreateLines(nil, targetPath[:len(targetPath)-1], keyLine)
		if err != nil {
			return "", false, err
		}
		updated := strings.Join(lines, "\n") + "\n"
		if err := validateTOMLResult(updated); err != nil {
			return "", false, err
		}
		return updated, true, nil
	case opRemove:
		if len(e.path) == 0 {
			return "", false, errors.New("cannot remove the file root")
		}
		parentLen := len(e.path) - 1
		if e.key != "" {
			// Remove(key): the root table exists, so a missing key is a no-op even
			// with RequireSection; a missing parent is an error with RequireSection.
			if parentLen == 0 {
				return content, false, nil
			}
			if e.opts.requireSection {
				return "", false, tomlMissingError(e.path[:parentLen])
			}
			return content, false, nil
		}
		if e.opts.requireSection {
			return "", false, tomlMissingError(e.path)
		}
		return content, false, nil
	case opRemoveValue, opTruncate:
		if e.opts.requireSection {
			return "", false, tomlMissingError(e.path)
		}
		return content, false, nil
	default:
		return "", false, fmt.Errorf("operation %s is not supported for TOML files", opName(e.op))
	}
}

func validateTOMLResult(content string) error {
	var parsed map[string]any
	if err := toml.Unmarshal([]byte(content), &parsed); err != nil {
		return fmt.Errorf("resulting TOML is invalid: %w", err)
	}
	return nil
}
