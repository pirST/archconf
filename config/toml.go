package config

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

func encodeTOMLValue(v any) (string, error) {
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
	if strings.ContainsAny(value, "\r\n") {
		return "", fmt.Errorf("TOML value must serialize to a single line")
	}
	var check map[string]any
	if err := toml.Unmarshal([]byte("v = "+value+"\n"), &check); err != nil {
		return "", fmt.Errorf("invalid TOML value: %w", err)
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

type tomlExprKind int

const (
	tomlTableExpr tomlExprKind = iota
	tomlArrayTableExpr
	tomlKeyValueExpr
)

type tomlExprInfo struct {
	kind       tomlExprKind
	path       []string // table path or full key-value path
	context    []string // table path for key-value
	startLine  int
	endLine    int
	rawStart   int
	rawEnd     int
	valueStart int
	valueEnd   int
}

type tomlInfo struct {
	exprs      []tomlExprInfo
	tableLines []int // sorted table/array-table header lines
}

func applyTOMLEntry(content string, e entry) (string, bool, error) {
	value, err := encodeTOMLValue(e.value)
	if err != nil {
		return "", false, err
	}
	if strings.TrimSpace(content) == "" {
		if len(e.section) > 0 && e.opts.requireSection {
			return "", false, fmt.Errorf("TOML table %q does not exist (RequireSection)", strings.Join(e.section, "."))
		}
		return newTOMLDocument(e.section, e.key, value)
	}
	info, lines, nl, trailing, err := parseTOMLDocument(content)
	if err != nil {
		return "", false, err
	}
	targetPath := append(append([]string(nil), e.section...), e.key)

	// Update an existing key, including keys declared through dotted keys.
	for _, expr := range info.exprs {
		if expr.kind != tomlKeyValueExpr || !samePath(expr.path, targetPath) {
			continue
		}
		if e.opts.onlyIfMissing {
			return content, false, nil
		}
		existing := content[expr.valueStart:expr.valueEnd]
		if strings.TrimSpace(existing) == value {
			return content, false, nil
		}
		updated := content[:expr.valueStart] + value + content[expr.valueEnd:]
		if err := validateTOMLResult(updated); err != nil {
			return "", false, err
		}
		return updated, true, nil
	}

	// Reject array-of-tables contexts that we cannot safely insert into.
	for _, expr := range info.exprs {
		if expr.kind != tomlArrayTableExpr {
			continue
		}
		if len(e.section) > 0 && (hasPathPrefix(e.section, expr.path) || hasPathPrefix(expr.path, e.section)) {
			return "", false, fmt.Errorf("TOML array-of-tables section [%s] is not supported", strings.Join(expr.path, "."))
		}
	}

	// Also reject a path that is already a value (including an inline table).
	for _, expr := range info.exprs {
		if expr.kind == tomlKeyValueExpr && samePath(expr.path, e.section) {
			return "", false, fmt.Errorf("TOML path %q is a value, not a table", strings.Join(e.section, "."))
		}
	}

	// Explicit table selected by the entry.
	if len(e.section) == 0 {
		return tomlInsertKeyline(content, info, lines, nl, trailing, nil, e, value, "")
	}
	if table := findExplicitTable(info, e.section); table != nil {
		return tomlInsertKeyline(content, info, lines, nl, trailing, table, e, value, "")
	}

	// The table may exist only through dotted keys (for example
	// "a.b = 1"). In that case add another dotted key in the same table context.
	for _, expr := range info.exprs {
		if expr.kind != tomlKeyValueExpr || len(expr.path) <= len(e.section) {
			continue
		}
		if !hasPathPrefix(expr.path, e.section) {
			continue
		}
		if len(expr.context) > len(e.section) || !hasPathPrefix(e.section, expr.context) {
			continue
		}
		suffix := append(append([]string(nil), e.section[len(expr.context):]...), e.key)
		keyExpr, err := encodeTOMLPath(suffix)
		if err != nil {
			return "", false, err
		}
		contextTable := findExplicitTable(info, expr.context)
		if len(expr.context) > 0 && contextTable == nil {
			return "", false, fmt.Errorf("cannot locate TOML table %q", strings.Join(expr.context, "."))
		}
		return tomlInsertKeyline(content, info, lines, nl, trailing, contextTable, e, value, keyExpr)
	}

	exists := tomlSectionExists(info, e.section)
	if !exists && e.opts.requireSection {
		return "", false, fmt.Errorf("TOML table %q does not exist (RequireSection)", strings.Join(e.section, "."))
	}
	return tomlCreateTable(content, info, lines, nl, trailing, e, value)
}

func newTOMLDocument(section []string, key, value string) (string, bool, error) {
	keyExpr, err := encodeTOMLKeySegment(key)
	if err != nil {
		return "", false, err
	}
	var b strings.Builder
	if len(section) > 0 {
		tableExpr, err := encodeTOMLPath(section)
		if err != nil {
			return "", false, err
		}
		b.WriteString("[" + tableExpr + "]\n")
	}
	b.WriteString(keyExpr + " = " + value + "\n")
	content := b.String()
	if err := validateTOMLResult(content); err != nil {
		return "", false, err
	}
	return content, true, nil
}

func parseTOMLDocument(content string) (tomlInfo, []string, string, bool, error) {
	var parsed map[string]any
	if err := toml.Unmarshal([]byte(content), &parsed); err != nil {
		return tomlInfo{}, nil, "", false, fmt.Errorf("parsing TOML: %w", err)
	}
	lines, nl, trailing := splitTextLines(content)
	info := tomlInfo{}
	p := unstable.Parser{KeepComments: true}
	p.Reset([]byte(content))
	var currentTable []string
	for p.NextExpression() {
		n := p.Expression()
		switch n.Kind {
		case unstable.Table, unstable.ArrayTable:
			parts := tomlNodeKeyParts(n)
			start := tomlTableKeyOffset(n)
			line := tomlLineAt(content, start)
			kind := tomlTableExpr
			if n.Kind == unstable.ArrayTable {
				kind = tomlArrayTableExpr
			}
			info.exprs = append(info.exprs, tomlExprInfo{
				kind:      kind,
				path:      parts,
				startLine: line,
				endLine:   line,
			})
			info.tableLines = append(info.tableLines, line)
			currentTable = parts
		case unstable.KeyValue:
			raw := p.Raw(n.Raw)
			start := int(n.Raw.Offset)
			end := start + len(raw)
			eq := tomlEqualsIndex(raw)
			if eq < 0 {
				return tomlInfo{}, nil, "", false, errors.New("invalid TOML key-value expression")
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
			full := append(append([]string(nil), currentTable...), keys...)
			info.exprs = append(info.exprs, tomlExprInfo{
				kind:       tomlKeyValueExpr,
				path:       full,
				context:    append([]string(nil), currentTable...),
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
		return tomlInfo{}, nil, "", false, fmt.Errorf("parsing TOML: %w", err)
	}
	sort.Ints(info.tableLines)
	return info, lines, nl, trailing, nil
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

func samePath(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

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

type tomlTableInfo struct {
	path       []string
	headerLine int
	endLine    int
}

func findExplicitTable(info tomlInfo, path []string) *tomlTableInfo {
	var tables []tomlTableInfo
	for _, expr := range info.exprs {
		if expr.kind == tomlTableExpr || expr.kind == tomlArrayTableExpr {
			tables = append(tables, tomlTableInfo{path: expr.path, headerLine: expr.startLine})
		}
	}
	for i := range tables {
		next := -1
		for _, line := range info.tableLines {
			if line > tables[i].headerLine && (next == -1 || line < next) {
				next = line
			}
		}
		if next == -1 {
			tables[i].endLine = int(^uint(0) >> 1)
		} else {
			tables[i].endLine = next
		}
	}
	for i := range tables {
		// Array tables are never returned as writable explicit tables.
		if samePath(tables[i].path, path) {
			if tomlIsArrayTable(info, path) {
				return nil
			}
			return &tables[i]
		}
	}
	return nil
}

func tomlIsArrayTable(info tomlInfo, path []string) bool {
	for _, expr := range info.exprs {
		if expr.kind == tomlArrayTableExpr && samePath(expr.path, path) {
			return true
		}
	}
	return false
}

func tomlSectionExists(info tomlInfo, path []string) bool {
	if len(path) == 0 {
		return true
	}
	for _, expr := range info.exprs {
		switch expr.kind {
		case tomlTableExpr, tomlArrayTableExpr:
			if hasPathPrefix(expr.path, path) {
				return true
			}
		case tomlKeyValueExpr:
			if len(expr.path) > len(path) && hasPathPrefix(expr.path, path) {
				return true
			}
		}
	}
	return false
}

func tomlInsertKeyline(content string, info tomlInfo, lines []string, nl string, trailing bool, table *tomlTableInfo, e entry, value, keyExprOverride string) (string, bool, error) {
	keyExpr := keyExprOverride
	if keyExpr == "" {
		var err error
		keyExpr, err = encodeTOMLKeySegment(e.key)
		if err != nil {
			return "", false, err
		}
	}
	lineText := keyExpr + " = " + value
	var insertAt int
	if table == nil {
		// Root table insert.
		firstTable := len(lines)
		if len(info.tableLines) > 0 {
			firstTable = info.tableLines[0]
		}
		var rootStartLines []int
		var rootEndLines []int
		for _, expr := range info.exprs {
			if expr.kind == tomlKeyValueExpr && len(expr.context) == 0 {
				rootStartLines = append(rootStartLines, expr.startLine)
				rootEndLines = append(rootEndLines, expr.endLine)
			}
		}
		insertAt = firstTable
		if e.opts.position == positionBeginning {
			if len(rootStartLines) > 0 {
				insertAt = rootStartLines[0]
			}
		} else if len(rootEndLines) > 0 {
			insertAt = rootEndLines[len(rootEndLines)-1] + 1
		}
	} else {
		header := table.headerLine
		end := table.endLine
		if end > len(lines) {
			end = len(lines)
		}
		lastKey := -1
		for _, expr := range info.exprs {
			if expr.kind == tomlKeyValueExpr && samePath(expr.context, table.path) {
				if expr.endLine > lastKey {
					lastKey = expr.endLine
				}
			}
		}
		if e.opts.position == positionBeginning || lastKey < 0 {
			insertAt = header + 1
		} else {
			insertAt = lastKey + 1
		}
		if insertAt > end {
			insertAt = end
		}
	}
	lines = insertLine(lines, insertAt, lineText)
	updated := joinTextLines(lines, nl, trailing)
	if err := validateTOMLResult(updated); err != nil {
		return "", false, err
	}
	return updated, true, nil
}

func tomlCreateTable(content string, info tomlInfo, lines []string, nl string, trailing bool, e entry, value string) (string, bool, error) {
	tableExpr, err := encodeTOMLPath(e.section)
	if err != nil {
		return "", false, err
	}
	keyExpr, err := encodeTOMLKeySegment(e.key)
	if err != nil {
		return "", false, err
	}
	newLines := []string{"[" + tableExpr + "]", keyExpr + " = " + value}
	insertAt := len(lines)
	if e.opts.sectionPosition == positionBeginning && len(info.tableLines) > 0 {
		insertAt = info.tableLines[0]
	}
	lines = insertLines(lines, insertAt, newLines)
	updated := joinTextLines(lines, nl, trailing)
	if err := validateTOMLResult(updated); err != nil {
		return "", false, err
	}
	return updated, true, nil
}

func validateTOMLResult(content string) error {
	var parsed map[string]any
	if err := toml.Unmarshal([]byte(content), &parsed); err != nil {
		return fmt.Errorf("resulting TOML is invalid: %w", err)
	}
	return nil
}
