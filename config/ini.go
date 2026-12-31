package config

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

func validateINISection(name string) error {
	if name == "" {
		return errors.New("INI section name is empty")
	}
	if strings.TrimSpace(name) != name {
		return fmt.Errorf("INI section name %q has leading or trailing whitespace", name)
	}
	if strings.ContainsAny(name, "[]\x00\r\n") {
		return fmt.Errorf("INI section name %q contains an invalid character", name)
	}
	return nil
}

func validateINIKey(key string) error {
	if key == "" {
		return errors.New("INI key is empty")
	}
	if strings.TrimSpace(key) != key {
		return fmt.Errorf("INI key %q has leading or trailing whitespace", key)
	}
	if strings.ContainsAny(key, "=:#;\x00\r\n") {
		return fmt.Errorf("INI key %q contains an invalid character", key)
	}
	return nil
}

func validateINIPath(e entry) error {
	var errs []error
	for _, step := range e.path {
		if step.isIndex {
			errs = append(errs, errors.New("INI does not support arrays or array indices"))
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	switch e.op {
	case opEnsure:
		switch len(e.path) {
		case 0:
			errs = append(errs, errors.New("Ensure requires a key"))
		case 1:
			if err := validateINIKey(e.path[0].key); err != nil {
				errs = append(errs, err)
			}
		case 2:
			if err := validateINISection(e.path[0].key); err != nil {
				errs = append(errs, err)
			}
			if err := validateINIKey(e.path[1].key); err != nil {
				errs = append(errs, err)
			}
		default:
			errs = append(errs, fmt.Errorf("INI supports exactly one section name, got %d path segments", len(e.path)))
		}
	case opRemove:
		if e.key != "" {
			switch len(e.path) {
			case 1:
				if err := validateINIKey(e.path[0].key); err != nil {
					errs = append(errs, err)
				}
			case 2:
				if err := validateINISection(e.path[0].key); err != nil {
					errs = append(errs, err)
				}
				if err := validateINIKey(e.path[1].key); err != nil {
					errs = append(errs, err)
				}
			default:
				errs = append(errs, fmt.Errorf("INI supports exactly one section name, got %d path segments", len(e.path)))
			}
			return errors.Join(errs...)
		}
		switch len(e.path) {
		case 0:
			errs = append(errs, errors.New("cannot remove the file root"))
		case 1:
			if err := validateINISection(e.path[0].key); err != nil {
				errs = append(errs, err)
			}
		default:
			errs = append(errs, fmt.Errorf("INI supports exactly one section name, got %d path segments", len(e.path)))
		}
	default:
		errs = append(errs, fmt.Errorf("operation %s is not supported for INI files", opName(e.op)))
	}
	return errors.Join(errs...)
}

func encodeINIValue(v any) (string, error) {
	switch x := v.(type) {
	case string:
		if strings.ContainsAny(x, "\x00\r\n") {
			return "", errors.New("INI string value must not contain NUL, CR or LF")
		}
		if strings.TrimSpace(x) != x {
			return "", fmt.Errorf("INI string value %q has leading or trailing whitespace", x)
		}
		if strings.ContainsAny(x, "#;") {
			// INI comments are commonly introduced by '#' or ';'; writing these
			// characters unquoted would make the value ambiguous or corrupt
			// subsequent updates.
			return "", fmt.Errorf("INI string value %q must not contain '#' or ';'", x)
		}
		return x, nil
	case bool:
		return strconv.FormatBool(x), nil
	case int:
		return strconv.FormatInt(int64(x), 10), nil
	case int8:
		return strconv.FormatInt(int64(x), 10), nil
	case int16:
		return strconv.FormatInt(int64(x), 10), nil
	case int32:
		return strconv.FormatInt(int64(x), 10), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case uint:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint8:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint16:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint32:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint64:
		return strconv.FormatUint(x, 10), nil
	case float32:
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return "", errors.New("INI value must be a finite number")
		}
		return strconv.FormatFloat(f, 'g', -1, 32), nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return "", errors.New("INI value must be a finite number")
		}
		return strconv.FormatFloat(x, 'g', -1, 64), nil
	default:
		return "", fmt.Errorf("unsupported INI value type %T (use string, bool or number)", v)
	}
}

func applyINI(content string, entries []entry) (string, bool, error) {
	current := content
	changedAny := false
	for _, e := range entries {
		updated, changed, err := applyINIEntry(current, e)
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

type iniSectionInfo struct {
	name      string
	header    int
	bodyStart int
	end       int
}

type iniEntryLine struct {
	index      int
	key        string
	value      string
	valueStart int
	valueEnd   int
}

func applyINIEntry(content string, e entry) (string, bool, error) {
	switch e.op {
	case opEnsure:
		return applyINIEnsure(content, e)
	case opRemove:
		return applyINIRemove(content, e)
	default:
		return "", false, fmt.Errorf("operation %s is not supported for INI files", opName(e.op))
	}
}

func applyINIEnsure(content string, e entry) (string, bool, error) {
	if len(e.section) > 1 {
		return "", false, fmt.Errorf("INI supports exactly one section name, got %d segments", len(e.section))
	}
	if err := validateINIKey(e.key); err != nil {
		return "", false, err
	}
	value, err := encodeINIValue(e.value)
	if err != nil {
		return "", false, err
	}
	lines, nl, trailing := splitTextLines(content)
	sections := parseINISections(lines)
	var rootEnd int
	if len(sections) > 0 {
		rootEnd = sections[0].header
	} else {
		rootEnd = len(lines)
	}

	if len(e.section) == 0 {
		entryLine, found := findINIKey(lines, 0, rootEnd, e.key)
		if found {
			if e.opts.onlyIfMissing || entryLine.value == value {
				return content, false, nil
			}
			lines[entryLine.index] = replaceINIValue(lines[entryLine.index], entryLine.valueStart, entryLine.valueEnd, value)
			return joinTextLines(lines, nl, trailing), true, nil
		}
		insertAt := rootEnd
		if e.opts.position == positionBeginning {
			if idx, ok := firstINIKeyIndex(lines, 0, rootEnd); ok {
				insertAt = idx
			}
		} else if idx, ok := lastINIKeyIndex(lines, 0, rootEnd); ok {
			insertAt = idx + 1
		}
		lines = insertLine(lines, insertAt, formatINIKeyLine(lines, 0, rootEnd, e.key, value))
		return joinTextLines(lines, nl, trailing), true, nil
	}

	sectionName := e.section[0]
	if err := validateINISection(sectionName); err != nil {
		return "", false, err
	}
	var sec *iniSectionInfo
	for i := range sections {
		if sections[i].name == sectionName {
			sec = &sections[i]
			break
		}
	}
	if sec == nil {
		if e.opts.requireSection {
			return "", false, fmt.Errorf("INI section [%s] does not exist (RequireSection)", sectionName)
		}
		insertAt := len(lines)
		if e.opts.sectionPosition == positionBeginning && len(sections) > 0 {
			insertAt = sections[0].header
		}
		lines = insertLines(lines, insertAt, []string{"[" + sectionName + "]", iniKeyText("", e.key, value)})
		return joinTextLines(lines, nl, trailing), true, nil
	}
	entryLine, found := findINIKey(lines, sec.bodyStart, sec.end, e.key)
	if found {
		if e.opts.onlyIfMissing || entryLine.value == value {
			return content, false, nil
		}
		lines[entryLine.index] = replaceINIValue(lines[entryLine.index], entryLine.valueStart, entryLine.valueEnd, value)
		return joinTextLines(lines, nl, trailing), true, nil
	}
	insertAt := sec.bodyStart
	if e.opts.position == positionEnd {
		if idx, ok := lastINIKeyIndex(lines, sec.bodyStart, sec.end); ok {
			insertAt = idx + 1
		}
	}
	indent := ""
	if idx, ok := firstINIKeyIndex(lines, sec.bodyStart, sec.end); ok {
		indent = leadingWhitespace(lines[idx])
	}
	lines = insertLine(lines, insertAt, iniKeyText(indent, e.key, value))
	return joinTextLines(lines, nl, trailing), true, nil
}

func applyINIRemove(content string, e entry) (string, bool, error) {
	lines, nl, trailing := splitTextLines(content)
	sections := parseINISections(lines)
	sectionName := ""
	if len(e.section) > 0 {
		sectionName = e.section[0]
	}
	if e.key != "" {
		start, end := 0, len(lines)
		if len(sections) > 0 {
			end = sections[0].header
		}
		if sectionName != "" {
			sec := findINISection(sections, sectionName)
			if sec == nil {
				if e.opts.requireSection {
					return "", false, fmt.Errorf("INI section [%s] does not exist (RequireSection)", sectionName)
				}
				return content, false, nil
			}
			start, end = sec.bodyStart, sec.end
		}
		entryLine, found := findINIKey(lines, start, end, e.key)
		if !found {
			return content, false, nil
		}
		lines = append(lines[:entryLine.index], lines[entryLine.index+1:]...)
		return joinTextLines(lines, nl, trailing), true, nil
	}
	if sectionName == "" {
		return "", false, errors.New("cannot remove the file root")
	}
	sec := findINISection(sections, sectionName)
	if sec == nil {
		if e.opts.requireSection {
			return "", false, fmt.Errorf("INI section [%s] does not exist (RequireSection)", sectionName)
		}
		return content, false, nil
	}
	lines = append(lines[:sec.header], lines[sec.end:]...)
	return joinTextLines(lines, nl, trailing), true, nil
}

func findINISection(sections []iniSectionInfo, name string) *iniSectionInfo {
	for i := range sections {
		if sections[i].name == name {
			return &sections[i]
		}
	}
	return nil
}

func parseINISections(lines []string) []iniSectionInfo {
	var sections []iniSectionInfo
	for i, line := range lines {
		name, ok := parseINIHeader(line)
		if !ok {
			continue
		}
		sections = append(sections, iniSectionInfo{name: name, header: i, bodyStart: i + 1})
	}
	for i := range sections {
		end := len(lines)
		if i+1 < len(sections) {
			end = sections[i+1].header
		}
		sections[i].end = end
	}
	return sections
}

func parseINIHeader(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "[") {
		return "", false
	}
	end := strings.IndexByte(trimmed, ']')
	if end < 0 {
		return "", false
	}
	rest := strings.TrimSpace(trimmed[end+1:])
	if rest != "" && !strings.HasPrefix(rest, "#") && !strings.HasPrefix(rest, ";") {
		return "", false
	}
	name := strings.TrimSpace(trimmed[1:end])
	if name == "" {
		return "", false
	}
	return name, true
}

func parseINIEntryLine(line string, index int) (iniEntryLine, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
		return iniEntryLine{}, false
	}
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
		return iniEntryLine{}, false
	}
	delim := -1
	for i := 0; i < len(line); i++ {
		if line[i] == '=' || line[i] == ':' {
			delim = i
			break
		}
	}
	if delim < 0 {
		return iniEntryLine{}, false
	}
	key := strings.TrimSpace(line[:delim])
	if key == "" {
		return iniEntryLine{}, false
	}
	valueStart := delim + 1
	for valueStart < len(line) && (line[valueStart] == ' ' || line[valueStart] == '\t') {
		valueStart++
	}
	valueEnd, commentStart := scanINIValueEnd(line, valueStart)
	return iniEntryLine{
		index:      index,
		key:        key,
		value:      strings.TrimSpace(line[valueStart:commentStart]),
		valueStart: valueStart,
		valueEnd:   valueEnd,
	}, true
}

// scanINIValueEnd returns the end of the value (trailing whitespace excluded)
// and the start of an inline comment (or len(line)).
func scanINIValueEnd(line string, start int) (valueEnd, commentStart int) {
	var quote byte
	escaped := false
	for i := start; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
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
		if (c == '#' || c == ';') && (i == start || line[i-1] == ' ' || line[i-1] == '\t') {
			commentStart = i
			valueEnd = i
			for valueEnd > start && (line[valueEnd-1] == ' ' || line[valueEnd-1] == '\t') {
				valueEnd--
			}
			return valueEnd, commentStart
		}
	}
	valueEnd = len(line)
	for valueEnd > start && (line[valueEnd-1] == ' ' || line[valueEnd-1] == '\t') {
		valueEnd--
	}
	return valueEnd, len(line)
}

func replaceINIValue(line string, valueStart, valueEnd int, value string) string {
	if valueStart > len(line) {
		valueStart = len(line)
	}
	if valueEnd > len(line) {
		valueEnd = len(line)
	}
	if value == "" {
		// Avoid leaving trailing whitespace ("key = ") when clearing a value.
		prefix := strings.TrimRight(line[:valueStart], " \t")
		rest := line[valueEnd:]
		if rest != "" && !strings.HasPrefix(rest, " ") && !strings.HasPrefix(rest, "\t") {
			// Keep a separating space before an inline comment.
			rest = " " + rest
		}
		return prefix + rest
	}
	if valueEnd < len(line) && (line[valueEnd] == '#' || line[valueEnd] == ';') {
		// The old value was empty and an inline comment followed the
		// delimiter immediately; separate the new value from the comment.
		return line[:valueStart] + value + " " + line[valueEnd:]
	}
	return line[:valueStart] + value + line[valueEnd:]
}

func findINIKey(lines []string, start, end int, key string) (iniEntryLine, bool) {
	if start < 0 {
		start = 0
	}
	if end > len(lines) {
		end = len(lines)
	}
	for i := start; i < end; i++ {
		entry, ok := parseINIEntryLine(lines[i], i)
		if ok && entry.key == key {
			return entry, true
		}
	}
	return iniEntryLine{}, false
}

func firstINIKeyIndex(lines []string, start, end int) (int, bool) {
	for i := start; i < end && i < len(lines); i++ {
		if _, ok := parseINIEntryLine(lines[i], i); ok {
			return i, true
		}
	}
	return 0, false
}

func lastINIKeyIndex(lines []string, start, end int) (int, bool) {
	if end > len(lines) {
		end = len(lines)
	}
	for i := end - 1; i >= start; i-- {
		if _, ok := parseINIEntryLine(lines[i], i); ok {
			return i, true
		}
	}
	return 0, false
}

func formatINIKeyLine(lines []string, start, end int, key, value string) string {
	indent := ""
	if idx, ok := firstINIKeyIndex(lines, start, end); ok {
		indent = leadingWhitespace(lines[idx])
	}
	return iniKeyText(indent, key, value)
}

// iniKeyText formats a key/value line. Empty string values are written as
// "key =" without trailing whitespace.
func iniKeyText(indent, key, value string) string {
	if value == "" {
		return indent + key + " ="
	}
	return indent + key + " = " + value
}

func leadingWhitespace(line string) string {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	return line[:i]
}

func insertLine(lines []string, at int, line string) []string {
	return insertLines(lines, at, []string{line})
}

func insertLines(lines []string, at int, newLines []string) []string {
	if at < 0 {
		at = 0
	}
	if at > len(lines) {
		at = len(lines)
	}
	result := make([]string, 0, len(lines)+len(newLines))
	result = append(result, lines[:at]...)
	result = append(result, newLines...)
	result = append(result, lines[at:]...)
	return result
}

func splitTextLines(content string) (lines []string, newline string, trailing bool) {
	newline = "\n"
	if strings.Contains(content, "\r\n") {
		newline = "\r\n"
	}
	if content == "" {
		return nil, newline, true
	}
	trailing = strings.HasSuffix(content, newline)
	body := content
	if trailing {
		body = strings.TrimSuffix(content, newline)
	}
	lines = strings.Split(body, newline)
	return lines, newline, trailing
}

func joinTextLines(lines []string, newline string, trailing bool) string {
	if len(lines) == 0 {
		return ""
	}
	result := strings.Join(lines, newline)
	if trailing {
		result += newline
	}
	return result
}
