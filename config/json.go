package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

type jsonOptions struct {
	comments       bool
	trailingCommas bool
	name           string
}

var (
	jsonStrictOptions = jsonOptions{name: "JSON"}
	jsonCOptions      = jsonOptions{comments: true, trailingCommas: true, name: "JSONC"}
)

type jsonKind int

const (
	jsonObject jsonKind = iota
	jsonArray
	jsonScalar
)

type jsonNode struct {
	kind     jsonKind
	start    int
	end      int
	members  []jsonMember
	elements []*jsonNode
	commas   []int // comma position after the corresponding element, or -1
}

type jsonMember struct {
	key      string
	keyStart int
	keyEnd   int
	value    *jsonNode
	commaPos int // comma position after the member, or -1
}

type jsonParser struct {
	data []byte
	pos  int
	opts jsonOptions
	err  error
}

func parseJSONDocument(data []byte, opts jsonOptions) (*jsonNode, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("invalid %s: empty document", opts.name)
	}
	if !opts.comments && !opts.trailingCommas {
		if !json.Valid(data) {
			var v any
			err := json.Unmarshal(data, &v)
			if err == nil {
				err = errors.New("invalid JSON")
			}
			return nil, fmt.Errorf("invalid %s: %w", opts.name, err)
		}
	}
	p := &jsonParser{data: data, opts: opts}
	node := p.parseValue()
	if p.err != nil {
		return nil, p.err
	}
	if node == nil {
		return nil, p.failf("unexpected end of input")
	}
	p.skipSpace()
	if p.err != nil {
		return nil, p.err
	}
	if p.pos != len(data) {
		return nil, p.failf("unexpected data after top-level value at offset %d", p.pos)
	}
	if node.kind != jsonObject {
		return nil, fmt.Errorf("top-level %s value must be an object", opts.name)
	}
	return node, nil
}

func (p *jsonParser) failf(format string, args ...any) error {
	if p.err == nil {
		p.err = fmt.Errorf("invalid %s: %s", p.opts.name, fmt.Sprintf(format, args...))
	}
	return p.err
}

func (p *jsonParser) skipSpace() {
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			p.pos++
			continue
		}
		if p.opts.comments && c == '/' && p.pos+1 < len(p.data) {
			switch p.data[p.pos+1] {
			case '/':
				p.pos += 2
				for p.pos < len(p.data) && p.data[p.pos] != '\n' {
					p.pos++
				}
				continue
			case '*':
				end := bytes.Index(p.data[p.pos+2:], []byte("*/"))
				if end < 0 {
					p.failf("unterminated block comment at offset %d", p.pos)
					return
				}
				p.pos += 2 + end + 2
				continue
			}
		}
		return
	}
}

func (p *jsonParser) parseValue() *jsonNode {
	p.skipSpace()
	if p.err != nil {
		return nil
	}
	if p.pos >= len(p.data) {
		p.failf("unexpected end of input")
		return nil
	}
	start := p.pos
	switch p.data[p.pos] {
	case '{':
		return p.parseObject()
	case '[':
		return p.parseArray()
	case '"':
		p.scanString()
		return &jsonNode{kind: jsonScalar, start: start, end: p.pos}
	default:
		p.scanScalar()
		return &jsonNode{kind: jsonScalar, start: start, end: p.pos}
	}
}

func (p *jsonParser) parseObject() *jsonNode {
	start := p.pos
	p.pos++
	node := &jsonNode{kind: jsonObject, start: start}
	p.skipSpace()
	if p.err != nil {
		return nil
	}
	if p.pos < len(p.data) && p.data[p.pos] == '}' {
		p.pos++
		node.end = p.pos
		return node
	}
	for {
		p.skipSpace()
		if p.err != nil {
			return nil
		}
		if p.pos >= len(p.data) || p.data[p.pos] != '"' {
			p.failf("expected string key at offset %d", p.pos)
			return nil
		}
		keyStart := p.pos
		p.scanString()
		if p.err != nil {
			return nil
		}
		keyEnd := p.pos
		var key string
		if err := json.Unmarshal(p.data[keyStart:keyEnd], &key); err != nil {
			p.failf("invalid string key at offset %d: %v", keyStart, err)
			return nil
		}
		p.skipSpace()
		if p.err != nil {
			return nil
		}
		if p.pos >= len(p.data) || p.data[p.pos] != ':' {
			p.failf("expected ':' at offset %d", p.pos)
			return nil
		}
		p.pos++
		value := p.parseValue()
		if p.err != nil {
			return nil
		}
		member := jsonMember{key: key, keyStart: keyStart, keyEnd: keyEnd, value: value, commaPos: -1}
		p.skipSpace()
		if p.err != nil {
			return nil
		}
		if p.pos < len(p.data) && p.data[p.pos] == ',' {
			member.commaPos = p.pos
			node.members = append(node.members, member)
			p.pos++
			p.skipSpace()
			if p.err != nil {
				return nil
			}
			if p.pos < len(p.data) && p.data[p.pos] == '}' {
				if !p.opts.trailingCommas {
					p.failf("trailing comma at offset %d", member.commaPos)
					return nil
				}
				p.pos++
				node.end = p.pos
				return node
			}
			continue
		}
		node.members = append(node.members, member)
		if p.pos < len(p.data) && p.data[p.pos] == '}' {
			p.pos++
			node.end = p.pos
			return node
		}
		p.failf("expected ',' or '}' at offset %d", p.pos)
		return nil
	}
}

func (p *jsonParser) parseArray() *jsonNode {
	start := p.pos
	p.pos++
	node := &jsonNode{kind: jsonArray, start: start}
	p.skipSpace()
	if p.err != nil {
		return nil
	}
	if p.pos < len(p.data) && p.data[p.pos] == ']' {
		p.pos++
		node.end = p.pos
		return node
	}
	for {
		el := p.parseValue()
		if p.err != nil {
			return nil
		}
		node.elements = append(node.elements, el)
		node.commas = append(node.commas, -1)
		p.skipSpace()
		if p.err != nil {
			return nil
		}
		if p.pos < len(p.data) && p.data[p.pos] == ',' {
			node.commas[len(node.commas)-1] = p.pos
			p.pos++
			p.skipSpace()
			if p.err != nil {
				return nil
			}
			if p.pos < len(p.data) && p.data[p.pos] == ']' {
				if !p.opts.trailingCommas {
					p.failf("trailing comma at offset %d", node.commas[len(node.commas)-1])
					return nil
				}
				p.pos++
				node.end = p.pos
				return node
			}
			continue
		}
		if p.pos < len(p.data) && p.data[p.pos] == ']' {
			p.pos++
			node.end = p.pos
			return node
		}
		p.failf("expected ',' or ']' at offset %d", p.pos)
		return nil
	}
}

func (p *jsonParser) scanString() {
	start := p.pos
	p.pos++
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case '\\':
			p.pos += 2
			continue
		case '"':
			p.pos++
			if !json.Valid(p.data[start:p.pos]) {
				p.failf("invalid string at offset %d", start)
			}
			return
		}
		p.pos++
	}
	p.failf("unterminated string starting at offset %d", start)
}

func (p *jsonParser) scanScalar() {
	start := p.pos
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		switch c {
		case ' ', '\t', '\r', '\n', ',', ']', '}':
			goto done
		case '/':
			if p.opts.comments && p.pos+1 < len(p.data) && (p.data[p.pos+1] == '/' || p.data[p.pos+1] == '*') {
				goto done
			}
			p.pos++
		default:
			p.pos++
		}
	}
done:
	if p.pos == start {
		p.failf("unexpected character %q at offset %d", p.data[p.pos], p.pos)
		return
	}
	token := p.data[start:p.pos]
	if !json.Valid(token) {
		p.failf("invalid value %q at offset %d", token, start)
	}
}

func detectJSONStyle(content string) jsonStyle {
	style := jsonStyle{newline: "\n", unit: "  "}
	if strings.Contains(content, "\r\n") {
		style.newline = "\r\n"
	}
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimLeft(line, " \t")
		if len(trimmed) == len(line) || trimmed == "" {
			continue
		}
		prefix := line[:len(line)-len(trimmed)]
		if strings.Contains(prefix, "\t") {
			style.unit = "\t"
		} else if n := len(prefix); n > 0 && n <= 8 {
			style.unit = prefix
		}
		break
	}
	return style
}

type jsonStyle struct {
	newline string
	unit    string
}

func applyJSON(content string, entries []entry) (string, bool, error) {
	return applyJSONWithOptions(content, entries, jsonStrictOptions)
}

func applyJSONWithOptions(content string, entries []entry, opts jsonOptions) (string, bool, error) {
	current := content
	changedAny := false
	for _, e := range entries {
		updated, changed, err := applyJSONEntry(current, e, opts)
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

func applyJSONEntry(content string, e entry, opts jsonOptions) (string, bool, error) {
	style := detectJSONStyle(content)
	var rawValue []byte
	var err error
	switch e.op {
	case opEnsure, opEnsureValue, opRemoveValue:
		rawValue, err = json.Marshal(e.value)
		if err != nil {
			return "", false, fmt.Errorf("encoding %s value: %w", opts.name, err)
		}
	}
	if strings.TrimSpace(content) == "" {
		return jsonApplyToEmpty(content, e, rawValue, style, opts)
	}
	if opts.comments && jsonOnlyTrivia([]byte(content), opts) {
		return jsonApplyToCommentOnly(content, e, rawValue, style, opts)
	}
	root, err := parseJSONDocument([]byte(content), opts)
	if err != nil {
		return "", false, err
	}
	data := []byte(content)
	var updated []byte
	var changed bool
	switch e.op {
	case opEnsure, opEnsureValue:
		updated, changed, err = jsonEnsurePath(data, root, nil, e.path, rawValue, e, style, opts)
	case opRemove:
		updated, changed, err = jsonRemovePath(data, root, e.path, e, style, opts)
	case opRemoveValue, opTruncate:
		updated, changed, err = jsonTrimPath(data, e, style, opts, rawValue)
	default:
		return "", false, fmt.Errorf("operation %s is not supported for %s files", opName(e.op), opts.name)
	}
	if err != nil {
		return "", false, err
	}
	if !changed {
		return content, false, nil
	}
	if err := validateJSONDocument(updated, opts); err != nil {
		return "", false, fmt.Errorf("resulting %s is invalid: %w", opts.name, err)
	}
	return string(updated), true, nil
}

func jsonOnlyTrivia(data []byte, opts jsonOptions) bool {
	p := &jsonParser{data: data, opts: opts}
	p.skipSpace()
	return p.err == nil && p.pos == len(data)
}

// jsonApplyToCommentOnly handles a JSONC file that contains only comments and
// whitespace: the comments are kept and a new root object is appended.
func jsonApplyToCommentOnly(content string, e entry, rawValue []byte, style jsonStyle, opts jsonOptions) (string, bool, error) {
	if e.op != opEnsure && e.op != opEnsureValue {
		if e.opts.requireSection {
			return "", false, jsonMissingError(opts.name, e.path)
		}
		return content, false, nil
	}
	doc, changed, err := jsonApplyToEmpty("", e, rawValue, style, opts)
	if err != nil || !changed {
		return content, changed, err
	}
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return content + doc, true, nil
}

func validateJSONDocument(data []byte, opts jsonOptions) error {
	if !opts.comments && !opts.trailingCommas {
		if !json.Valid(data) {
			return errors.New("not valid JSON")
		}
		return nil
	}
	_, err := parseJSONDocument(data, opts)
	return err
}

func jsonApplyToEmpty(content string, e entry, rawValue []byte, style jsonStyle, opts jsonOptions) (string, bool, error) {
	switch e.op {
	case opEnsure, opEnsureValue:
		if e.opts.requireSection {
			var err error
			if e.op == opEnsure && len(e.path) == 1 {
				err = nil // the root object does not exist yet, but the key is created
			} else if e.op == opEnsure {
				err = jsonMissingError(opts.name, e.path[:len(e.path)-1])
			} else {
				err = jsonMissingError(opts.name, e.path)
			}
			if err != nil {
				return "", false, err
			}
		}
		raw, err := jsonBuildPathRaw(e.path, rawValue)
		if err != nil {
			return "", false, err
		}
		var out bytes.Buffer
		if err := json.Indent(&out, raw, "", style.unit); err != nil {
			return "", false, err
		}
		out.WriteString(style.newline)
		return out.String(), true, nil
	case opRemove:
		if e.opts.requireSection {
			if (e.key != "" && len(e.path) > 1) || e.key == "" {
				return "", false, jsonMissingError(opts.name, e.path)
			}
		}
		return content, false, nil
	case opRemoveValue, opTruncate:
		if e.opts.requireSection {
			return "", false, jsonMissingError(opts.name, e.path)
		}
		return content, false, nil
	default:
		return "", false, fmt.Errorf("operation %s is not supported for %s files", opName(e.op), opts.name)
	}
}

func jsonBuildPathRaw(path []pathSegment, rawValue []byte) ([]byte, error) {
	if len(path) == 0 {
		return nil, errors.New("empty JSON path")
	}
	if path[0].isIndex {
		return nil, errors.New("top-level JSON value must be an object")
	}
	raw := append([]byte(nil), rawValue...)
	for i := len(path) - 1; i >= 0; i-- {
		step := path[i]
		if step.isIndex {
			if step.index != 0 {
				return nil, fmt.Errorf("cannot create array element at index %d: the array does not exist", step.index)
			}
			next := make([]byte, 0, len(raw)+2)
			next = append(next, '[')
			next = append(next, raw...)
			next = append(next, ']')
			raw = next
			continue
		}
		keyJSON, err := json.Marshal(step.key)
		if err != nil {
			return nil, err
		}
		next := make([]byte, 0, len(raw)+len(keyJSON)+6)
		next = append(next, '{')
		next = append(next, keyJSON...)
		next = append(next, ':', ' ')
		next = append(next, raw...)
		next = append(next, '}')
		raw = next
	}
	return raw, nil
}

func jsonEnsurePath(data []byte, node *jsonNode, loc, path []pathSegment, rawValue []byte, e entry, style jsonStyle, opts jsonOptions) ([]byte, bool, error) {
	if len(path) == 0 {
		return nil, false, errors.New("empty JSON target path")
	}
	if len(path) == 1 {
		last := path[0]
		if last.isIndex {
			if last.index < 0 {
				return nil, false, fmt.Errorf("JSON array index must be non-negative, got %d", last.index)
			}
			if node.kind != jsonArray {
				return nil, false, jsonPathError(opts.name, loc, "an array")
			}
			return jsonEnsureElement(data, node, loc, last.index, rawValue, e, style, opts)
		}
		if node.kind != jsonObject {
			return nil, false, jsonPathError(opts.name, loc, "an object")
		}
		return jsonEnsureMember(data, node, loc, last.key, rawValue, e, style, opts)
	}
	step := path[0]
	rest := path[1:]
	nextLoc := appendPath(loc, step)
	if step.isIndex {
		if step.index < 0 {
			return nil, false, fmt.Errorf("JSON array index must be non-negative, got %d", step.index)
		}
		if node.kind != jsonArray {
			return nil, false, jsonPathError(opts.name, loc, "an array")
		}
		if step.index < len(node.elements) {
			return jsonEnsurePath(data, node.elements[step.index], nextLoc, rest, rawValue, e, style, opts)
		}
		if step.index == len(node.elements) {
			if e.opts.requireSection {
				return nil, false, jsonMissingError(opts.name, nextLoc)
			}
			nested, err := jsonBuildPathRaw(rest, rawValue)
			if err != nil {
				return nil, false, err
			}
			return jsonAppendElement(data, node, loc, nested, style, opts)
		}
		return nil, false, fmt.Errorf("JSON array index %d is out of range (length %d) at %q", step.index, len(node.elements), jsonLoc(opts.name, loc))
	}
	if node.kind != jsonObject {
		return nil, false, jsonPathError(opts.name, loc, "an object")
	}
	for i := range node.members {
		m := &node.members[i]
		if m.key != step.key {
			continue
		}
		return jsonEnsurePath(data, m.value, nextLoc, rest, rawValue, e, style, opts)
	}
	if e.opts.requireSection {
		return nil, false, jsonMissingError(opts.name, nextLoc)
	}
	nested, err := jsonBuildPathRaw(rest, rawValue)
	if err != nil {
		return nil, false, err
	}
	return jsonInsertMember(data, node, step.key, nested, e.opts.sectionPosition, e, style, opts)
}

func jsonEnsureMember(data []byte, node *jsonNode, loc []pathSegment, key string, rawValue []byte, e entry, style jsonStyle, opts jsonOptions) ([]byte, bool, error) {
	for i := range node.members {
		m := &node.members[i]
		if m.key != key {
			continue
		}
		if e.opts.onlyIfMissing {
			return data, false, nil
		}
		if jsonValuesEqual(data[m.value.start:m.value.end], rawValue) {
			return data, false, nil
		}
		formatted := jsonFormatValue(rawValue, jsonMemberIndent(data, node, style), style)
		return replaceSpan(data, m.value.start, m.value.end, formatted), true, nil
	}
	if e.op == opEnsureValue && e.opts.requireSection {
		return nil, false, jsonMissingError(opts.name, appendPath(loc, pathSegment{key: key}))
	}
	return jsonInsertMember(data, node, key, rawValue, e.opts.position, e, style, opts)
}

func jsonEnsureElement(data []byte, node *jsonNode, loc []pathSegment, index int, rawValue []byte, e entry, style jsonStyle, opts jsonOptions) ([]byte, bool, error) {
	if index < len(node.elements) {
		el := node.elements[index]
		if e.opts.onlyIfMissing {
			return data, false, nil
		}
		if jsonValuesEqual(data[el.start:el.end], rawValue) {
			return data, false, nil
		}
		formatted := jsonFormatValue(rawValue, jsonArrayElementIndent(data, node, style), style)
		return replaceSpan(data, el.start, el.end, formatted), true, nil
	}
	if index == len(node.elements) {
		if e.opts.requireSection {
			return nil, false, jsonMissingError(opts.name, appendPath(loc, pathSegment{index: index, isIndex: true}))
		}
		return jsonAppendElement(data, node, loc, rawValue, style, opts)
	}
	return nil, false, fmt.Errorf("JSON array index %d is out of range (length %d) at %q", index, len(node.elements), jsonLoc(opts.name, loc))
}

func jsonRemovePath(data []byte, root *jsonNode, path []pathSegment, e entry, style jsonStyle, opts jsonOptions) ([]byte, bool, error) {
	if len(path) == 0 {
		return nil, false, errors.New("cannot remove the file root")
	}
	last := path[len(path)-1]
	if last.isIndex {
		return nil, false, errors.New("removing an array element by index is not supported")
	}
	parentPath := path[:len(path)-1]
	parent, found, err := jsonFindNode(opts.name, root, parentPath)
	if err != nil {
		return nil, false, err
	}
	if !found {
		if e.opts.requireSection {
			return nil, false, jsonMissingError(opts.name, parentPath)
		}
		return data, false, nil
	}
	if parent.kind != jsonObject {
		return nil, false, jsonPathError(opts.name, parentPath, "an object")
	}
	for i := range parent.members {
		if parent.members[i].key != last.key {
			continue
		}
		updated, ok := jsonRemoveMemberAt(data, parent, i)
		if !ok {
			return nil, false, errors.New("internal error: cannot remove JSON member")
		}
		return updated, true, nil
	}
	if e.key == "" && e.opts.requireSection {
		return nil, false, jsonMissingError(opts.name, path)
	}
	return data, false, nil
}

func jsonTrimPath(data []byte, e entry, style jsonStyle, opts jsonOptions, rawValue []byte) ([]byte, bool, error) {
	current := data
	changedAny := false
	first := true
	for {
		root, err := parseJSONDocument(current, opts)
		if err != nil {
			return nil, false, err
		}
		target, found, err := jsonFindNode(opts.name, root, e.path)
		if err != nil {
			return nil, false, err
		}
		if !found {
			if first && e.opts.requireSection {
				return nil, false, jsonMissingError(opts.name, e.path)
			}
			return current, changedAny, nil
		}
		if target.kind != jsonArray {
			return nil, false, jsonPathError(opts.name, e.path, "an array")
		}
		removeIdx := -1
		switch e.op {
		case opRemoveValue:
			for i := len(target.elements) - 1; i >= 0; i-- {
				el := target.elements[i]
				if jsonValuesEqual(current[el.start:el.end], rawValue) {
					removeIdx = i
					break
				}
			}
		case opTruncate:
			n, ok := e.value.(int)
			if !ok {
				return nil, false, fmt.Errorf("Truncate length must be int, got %T", e.value)
			}
			if len(target.elements) > n {
				removeIdx = len(target.elements) - 1
			}
		}
		if removeIdx < 0 {
			return current, changedAny, nil
		}
		updated, ok := jsonRemoveElementAt(current, target, removeIdx)
		if !ok {
			return nil, false, errors.New("internal error: cannot remove JSON array element")
		}
		current = updated
		changedAny = true
		first = false
	}
}

func jsonFindNode(name string, node *jsonNode, path []pathSegment) (*jsonNode, bool, error) {
	for i, step := range path {
		if step.isIndex {
			if step.index < 0 {
				return nil, false, fmt.Errorf("array index must be non-negative, got %d", step.index)
			}
			if node.kind != jsonArray {
				return nil, false, jsonPathError(name, path[:i], "an array")
			}
			if step.index >= len(node.elements) {
				return nil, false, nil
			}
			node = node.elements[step.index]
			continue
		}
		if node.kind != jsonObject {
			return nil, false, jsonPathError(name, path[:i], "an object")
		}
		found := false
		for j := range node.members {
			if node.members[j].key == step.key {
				node = node.members[j].value
				found = true
				break
			}
		}
		if !found {
			return nil, false, nil
		}
	}
	return node, true, nil
}

func jsonInsertMember(data []byte, node *jsonNode, key string, rawValue []byte, pos position, e entry, style jsonStyle, opts jsonOptions) ([]byte, bool, error) {
	multiline := bytes.Contains(data[node.start:node.end], []byte("\n"))
	keyJSON, err := json.Marshal(key)
	if err != nil {
		return nil, false, err
	}
	if len(node.members) == 0 {
		if opts.comments && jsonContainerHasComments(data, node) {
			return jsonInsertIntoCommentedEmpty(data, node, key, rawValue, style, true)
		}
		closeIndent := jsonCloseIndent(data, node)
		memberIndent := append(append([]byte(nil), closeIndent...), style.unit...)
		formatted := jsonFormatValue(rawValue, memberIndent, style)
		sep := []byte(": ")
		entryLine := make([]byte, 0, len(memberIndent)+len(keyJSON)+len(sep)+len(formatted))
		entryLine = append(entryLine, memberIndent...)
		entryLine = append(entryLine, keyJSON...)
		entryLine = append(entryLine, sep...)
		entryLine = append(entryLine, formatted...)
		if multiline {
			replacement := make([]byte, 0, len(entryLine)+len(closeIndent)+len(style.newline)*2+2)
			replacement = append(replacement, '{')
			replacement = append(replacement, style.newline...)
			replacement = append(replacement, entryLine...)
			replacement = append(replacement, style.newline...)
			replacement = append(replacement, closeIndent...)
			replacement = append(replacement, '}')
			return replaceSpan(data, node.start, node.end, replacement), true, nil
		}
		compact, err := jsonCompactValue(rawValue)
		if err != nil {
			return nil, false, err
		}
		replacement := make([]byte, 0, len(keyJSON)+len(compact)+4)
		replacement = append(replacement, '{')
		replacement = append(replacement, keyJSON...)
		replacement = append(replacement, ':')
		replacement = append(replacement, compact...)
		replacement = append(replacement, '}')
		return replaceSpan(data, node.start, node.end, replacement), true, nil
	}
	if !multiline {
		sep := jsonSeparator(data, node)
		var compactValue bytes.Buffer
		if err := json.Compact(&compactValue, rawValue); err != nil {
			return nil, false, err
		}
		compact := make([]byte, 0, len(keyJSON)+len(sep)+compactValue.Len())
		compact = append(compact, keyJSON...)
		compact = append(compact, sep...)
		compact = append(compact, compactValue.Bytes()...)
		if pos == positionBeginning {
			at := node.members[0].keyStart
			insert := append(append([]byte{}, compact...), ',')
			return insertAt(data, at, insert), true, nil
		}
		at := node.members[len(node.members)-1].value.end
		insert := append([]byte{','}, compact...)
		return insertAt(data, at, insert), true, nil
	}

	memberIndent := jsonMemberIndent(data, node, style)
	formatted := jsonFormatValue(rawValue, memberIndent, style)
	sep := jsonSeparator(data, node)
	entryLine := make([]byte, 0, len(keyJSON)+len(sep)+len(formatted))
	entryLine = append(entryLine, memberIndent...)
	entryLine = append(entryLine, keyJSON...)
	entryLine = append(entryLine, sep...)
	entryLine = append(entryLine, formatted...)

	var at int
	var insert []byte
	if pos == positionBeginning {
		keyStart := node.members[0].keyStart
		lineStart := bytes.LastIndexByte(data[:keyStart], '\n') + 1
		prefix := data[lineStart:keyStart]
		if len(bytes.Trim(prefix, " \t")) == 0 {
			at = lineStart
			insert = append(insert, entryLine...)
			insert = append(insert, ',')
			insert = append(insert, style.newline...)
		} else {
			at = keyStart
			entryNoIndent := entryLine[len(memberIndent):]
			insert = append(insert, entryNoIndent...)
			insert = append(insert, ',')
			insert = append(insert, style.newline...)
			insert = append(insert, memberIndent...)
		}
	} else {
		at = node.members[len(node.members)-1].value.end
		insert = append(insert, ',')
		insert = append(insert, style.newline...)
		insert = append(insert, entryLine...)
	}
	return insertAt(data, at, insert), true, nil
}

func jsonAppendElement(data []byte, node *jsonNode, loc []pathSegment, rawValue []byte, style jsonStyle, opts jsonOptions) ([]byte, bool, error) {
	if len(node.elements) == 0 {
		if opts.comments && jsonContainerHasComments(data, node) {
			return jsonInsertIntoCommentedEmpty(data, node, "", rawValue, style, false)
		}
		closeIndent := jsonCloseIndent(data, node)
		multiline := bytes.Contains(data[node.start:node.end], []byte("\n"))
		if multiline {
			elemIndent := append(append([]byte(nil), closeIndent...), style.unit...)
			formatted := jsonFormatValue(rawValue, elemIndent, style)
			replacement := make([]byte, 0, len(formatted)+len(elemIndent)+len(closeIndent)+len(style.newline)*2+2)
			replacement = append(replacement, '[')
			replacement = append(replacement, style.newline...)
			replacement = append(replacement, elemIndent...)
			replacement = append(replacement, formatted...)
			replacement = append(replacement, style.newline...)
			replacement = append(replacement, closeIndent...)
			replacement = append(replacement, ']')
			return replaceSpan(data, node.start, node.end, replacement), true, nil
		}
		compact, err := jsonCompactValue(rawValue)
		if err != nil {
			return nil, false, err
		}
		replacement := make([]byte, 0, len(compact)+2)
		replacement = append(replacement, '[')
		replacement = append(replacement, compact...)
		replacement = append(replacement, ']')
		return replaceSpan(data, node.start, node.end, replacement), true, nil
	}
	multiline := bytes.Contains(data[node.start:node.end], []byte("\n"))
	trailing := node.commas[len(node.commas)-1] >= 0
	if trailing {
		if multiline {
			closePos := node.end - 1
			lineStart := bytes.LastIndexByte(data[:closePos], '\n') + 1
			prefix := data[lineStart:closePos]
			if len(bytes.Trim(prefix, " \t")) == 0 {
				elemIndent := append(append([]byte(nil), prefix...), style.unit...)
				formatted := jsonFormatValue(rawValue, elemIndent, style)
				insert := make([]byte, 0, len(elemIndent)+len(formatted)+2)
				insert = append(insert, elemIndent...)
				insert = append(insert, formatted...)
				insert = append(insert, ',')
				insert = append(insert, style.newline...)
				return insertAt(data, lineStart, insert), true, nil
			}
		}
		compact, err := jsonCompactValue(rawValue)
		if err != nil {
			return nil, false, err
		}
		insert := append(append([]byte(nil), compact...), ',')
		return insertAt(data, node.end-1, insert), true, nil
	}
	if !multiline {
		compact, err := jsonCompactValue(rawValue)
		if err != nil {
			return nil, false, err
		}
		insert := append([]byte{','}, compact...)
		return insertAt(data, node.elements[len(node.elements)-1].end, insert), true, nil
	}
	elemIndent := jsonArrayElementIndent(data, node, style)
	formatted := jsonFormatValue(rawValue, elemIndent, style)
	insert := make([]byte, 0, 1+len(style.newline)+len(elemIndent)+len(formatted))
	insert = append(insert, ',')
	insert = append(insert, style.newline...)
	insert = append(insert, elemIndent...)
	insert = append(insert, formatted...)
	return insertAt(data, node.elements[len(node.elements)-1].end, insert), true, nil
}

func jsonInsertIntoCommentedEmpty(data []byte, node *jsonNode, key string, rawValue []byte, style jsonStyle, isObject bool) ([]byte, bool, error) {
	multiline := bytes.Contains(data[node.start:node.end], []byte("\n"))
	if multiline {
		closePos := node.end - 1
		lineStart := bytes.LastIndexByte(data[:closePos], '\n') + 1
		prefix := data[lineStart:closePos]
		if len(bytes.Trim(prefix, " \t")) == 0 {
			memberIndent := append(append([]byte(nil), prefix...), style.unit...)
			formatted := jsonFormatValue(rawValue, memberIndent, style)
			var entryLine []byte
			if isObject {
				keyJSON, err := json.Marshal(key)
				if err != nil {
					return nil, false, err
				}
				entryLine = append(entryLine, memberIndent...)
				entryLine = append(entryLine, keyJSON...)
				entryLine = append(entryLine, ':', ' ')
				entryLine = append(entryLine, formatted...)
			} else {
				entryLine = append(entryLine, memberIndent...)
				entryLine = append(entryLine, formatted...)
			}
			insert := append(append([]byte(nil), entryLine...), style.newline...)
			return insertAt(data, lineStart, insert), true, nil
		}
	}
	var entryLine []byte
	compact, err := jsonCompactValue(rawValue)
	if err != nil {
		return nil, false, err
	}
	if isObject {
		keyJSON, err := json.Marshal(key)
		if err != nil {
			return nil, false, err
		}
		entryLine = append(entryLine, keyJSON...)
		entryLine = append(entryLine, ':', ' ')
		entryLine = append(entryLine, compact...)
	} else {
		entryLine = append(entryLine, compact...)
	}
	return insertAt(data, node.end-1, entryLine), true, nil
}

func jsonRemoveMemberAt(data []byte, node *jsonNode, index int) ([]byte, bool) {
	if index < 0 || index >= len(node.members) {
		return data, false
	}
	m := node.members[index]
	multiline := bytes.Contains(data[node.start:node.end], []byte("\n"))
	if !multiline {
		switch {
		case m.commaPos >= 0:
			return removeSpan(data, m.keyStart, m.commaPos+1), true
		case index > 0 && node.members[index-1].commaPos >= 0:
			return removeSpan(data, node.members[index-1].commaPos, m.value.end), true
		default:
			return removeSpan(data, m.keyStart, m.value.end), true
		}
	}
	keyLineStart := bytes.LastIndexByte(data[:m.keyStart], '\n') + 1
	if len(bytes.Trim(data[keyLineStart:m.keyStart], " \t")) == 0 {
		switch {
		case m.commaPos >= 0:
			return removeSpan(data, keyLineStart, jsonAfterLineEnd(data, m.commaPos+1)), true
		case index > 0 && node.members[index-1].commaPos >= 0:
			return removeSpan(data, node.members[index-1].commaPos, jsonAfterLineEnd(data, m.value.end)), true
		default:
			return removeSpan(data, keyLineStart, jsonAfterLineEnd(data, m.value.end)), true
		}
	}
	switch {
	case m.commaPos >= 0:
		return removeSpan(data, m.keyStart, m.commaPos+1), true
	case index > 0 && node.members[index-1].commaPos >= 0:
		return removeSpan(data, node.members[index-1].commaPos, m.value.end), true
	default:
		return removeSpan(data, m.keyStart, m.value.end), true
	}
}

func jsonRemoveElementAt(data []byte, node *jsonNode, index int) ([]byte, bool) {
	if index < 0 || index >= len(node.elements) {
		return data, false
	}
	el := node.elements[index]
	comma := node.commas[index]
	multiline := bytes.Contains(data[node.start:node.end], []byte("\n"))
	if !multiline {
		switch {
		case comma >= 0:
			start := el.start
			if index > 0 && node.commas[index-1] >= 0 {
				start = node.commas[index-1] + 1
			}
			end := comma + 1
			if index == 0 {
				for end < len(data) && (data[end] == ' ' || data[end] == '\t') {
					end++
				}
			}
			if index == len(node.elements)-1 {
				last := end
				for last < len(data) && (data[last] == ' ' || data[last] == '\t') {
					last++
				}
				if last < len(data) && data[last] == ']' {
					end = last
				}
			}
			return removeSpan(data, start, end), true
		case index > 0 && node.commas[index-1] >= 0:
			return removeSpan(data, node.commas[index-1], el.end), true
		default:
			start, end := el.start, el.end
			for start > 0 && (data[start-1] == ' ' || data[start-1] == '\t') {
				start--
			}
			for end < len(data) && (data[end] == ' ' || data[end] == '\t') {
				end++
			}
			return removeSpan(data, start, end), true
		}
	}
	lineStart := bytes.LastIndexByte(data[:el.start], '\n') + 1
	if len(bytes.Trim(data[lineStart:el.start], " \t")) == 0 {
		switch {
		case comma >= 0:
			return removeSpan(data, lineStart, jsonAfterLineEnd(data, comma+1)), true
		case index > 0 && node.commas[index-1] >= 0:
			return removeSpan(data, node.commas[index-1], jsonAfterLineEnd(data, el.end)), true
		default:
			return removeSpan(data, lineStart, jsonAfterLineEnd(data, el.end)), true
		}
	}
	switch {
	case comma >= 0:
		return removeSpan(data, el.start, comma+1), true
	case index > 0 && node.commas[index-1] >= 0:
		return removeSpan(data, node.commas[index-1], el.end), true
	default:
		return removeSpan(data, el.start, el.end), true
	}
}

func jsonAfterLineEnd(data []byte, pos int) int {
	if pos < 0 {
		pos = 0
	}
	if pos >= len(data) {
		return len(data)
	}
	if i := bytes.IndexByte(data[pos:], '\n'); i >= 0 {
		return pos + i + 1
	}
	return len(data)
}

func jsonContainerHasComments(data []byte, node *jsonNode) bool {
	if node.end-node.start <= 2 {
		return false
	}
	return len(bytes.TrimSpace(data[node.start+1:node.end-1])) > 0
}

func jsonCompactValue(raw []byte) ([]byte, error) {
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func jsonFormatValue(raw []byte, indent []byte, style jsonStyle) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return raw
	}
	var out bytes.Buffer
	if err := json.Indent(&out, raw, string(indent), style.unit); err != nil {
		return raw
	}
	return out.Bytes()
}

func jsonCloseIndent(data []byte, node *jsonNode) []byte {
	if node.end == 0 {
		return nil
	}
	pos := node.end - 1
	lineStart := bytes.LastIndexByte(data[:pos], '\n') + 1
	prefix := data[lineStart:pos]
	if len(bytes.Trim(prefix, " \t")) == 0 {
		return append([]byte(nil), prefix...)
	}
	// Inline object: use indentation of the line where the object starts.
	startLine := bytes.LastIndexByte(data[:node.start], '\n') + 1
	line := data[startLine:node.start]
	var ws []byte
	for _, c := range line {
		if c == ' ' || c == '\t' {
			ws = append(ws, c)
		} else {
			break
		}
	}
	return ws
}

func jsonSeparator(data []byte, node *jsonNode) []byte {
	if len(node.members) > 0 {
		m := node.members[0]
		i := jsonSkipTrivia(data, m.keyEnd)
		if i < len(data) && data[i] == ':' {
			j := i + 1
			for j < len(data) && (data[j] == ' ' || data[j] == '\t') {
				j++
			}
			return append([]byte(nil), data[i:j]...)
		}
	}
	return []byte(": ")
}

func jsonSkipTrivia(data []byte, i int) int {
	for i < len(data) {
		switch data[i] {
		case ' ', '\t', '\r', '\n':
			i++
		case '/':
			if i+1 < len(data) && data[i+1] == '/' {
				i += 2
				for i < len(data) && data[i] != '\n' {
					i++
				}
				continue
			}
			if i+1 < len(data) && data[i+1] == '*' {
				end := bytes.Index(data[i+2:], []byte("*/"))
				if end < 0 {
					return len(data)
				}
				i += 2 + end + 2
				continue
			}
			return i
		default:
			return i
		}
	}
	return i
}

func jsonMemberIndent(data []byte, node *jsonNode, style jsonStyle) []byte {
	closeIndent := jsonCloseIndent(data, node)
	if len(node.members) > 0 {
		keyStart := node.members[0].keyStart
		lineStart := bytes.LastIndexByte(data[:keyStart], '\n') + 1
		prefix := data[lineStart:keyStart]
		if len(bytes.Trim(prefix, " \t")) == 0 {
			return append([]byte(nil), prefix...)
		}
	}
	return append(append([]byte(nil), closeIndent...), style.unit...)
}

func jsonArrayElementIndent(data []byte, node *jsonNode, style jsonStyle) []byte {
	closeIndent := jsonCloseIndent(data, node)
	if len(node.elements) > 0 {
		first := node.elements[0].start
		lineStart := bytes.LastIndexByte(data[:first], '\n') + 1
		prefix := data[lineStart:first]
		if len(bytes.Trim(prefix, " \t")) == 0 {
			return append([]byte(nil), prefix...)
		}
	}
	return append(append([]byte(nil), closeIndent...), style.unit...)
}

func jsonValuesEqual(a, b []byte) bool {
	decode := func(data []byte) (any, error) {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		return v, nil
	}
	av, err := decode(a)
	if err != nil {
		return false
	}
	bv, err := decode(b)
	if err != nil {
		return false
	}
	return reflect.DeepEqual(av, bv)
}

func jsonMissingError(name string, path []pathSegment) error {
	return fmt.Errorf("%s path %q does not exist (RequireSection)", name, jsonLoc(name, path))
}

func jsonPathError(name string, loc []pathSegment, want string) error {
	return fmt.Errorf("%s path %q is not %s", name, jsonLoc(name, loc), want)
}

func jsonLoc(name string, loc []pathSegment) string {
	label := pathLabel(loc)
	if label == "" {
		return "root"
	}
	return label
}

func appendPath(path []pathSegment, step pathSegment) []pathSegment {
	out := make([]pathSegment, len(path), len(path)+1)
	copy(out, path)
	return append(out, step)
}

func insertAt(data []byte, at int, insert []byte) []byte {
	if at < 0 {
		at = 0
	}
	if at > len(data) {
		at = len(data)
	}
	out := make([]byte, 0, len(data)+len(insert))
	out = append(out, data[:at]...)
	out = append(out, insert...)
	out = append(out, data[at:]...)
	return out
}

func replaceSpan(data []byte, start, end int, replacement []byte) []byte {
	if start < 0 {
		start = 0
	}
	if end > len(data) {
		end = len(data)
	}
	if end < start {
		end = start
	}
	out := make([]byte, 0, len(data)-(end-start)+len(replacement))
	out = append(out, data[:start]...)
	out = append(out, replacement...)
	out = append(out, data[end:]...)
	return out
}

func removeSpan(data []byte, start, end int) []byte {
	if start < 0 {
		start = 0
	}
	if end > len(data) {
		end = len(data)
	}
	if end < start {
		end = start
	}
	out := make([]byte, 0, len(data)-(end-start))
	out = append(out, data[:start]...)
	out = append(out, data[end:]...)
	return out
}
