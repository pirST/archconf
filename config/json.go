package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

type jsonKind int

const (
	jsonObject jsonKind = iota
	jsonArray
	jsonScalar
)

type jsonNode struct {
	kind    jsonKind
	start   int
	end     int
	members []jsonMember
}

type jsonMember struct {
	key      string
	keyStart int
	keyEnd   int
	value    *jsonNode
}

type jsonParser struct {
	data []byte
	pos  int
}

func parseJSON(data []byte) (*jsonNode, error) {
	if !json.Valid(data) {
		var v any
		err := json.Unmarshal(data, &v)
		if err == nil {
			err = errors.New("invalid JSON")
		}
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	p := &jsonParser{data: data}
	p.skipWS()
	node := p.parseValue()
	p.skipWS()
	if p.pos != len(data) || node == nil {
		return nil, errors.New("invalid JSON")
	}
	if node.kind != jsonObject {
		return nil, errors.New("top-level JSON value must be an object")
	}
	return node, nil
}

func (p *jsonParser) skipWS() {
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case ' ', '\t', '\r', '\n':
			p.pos++
		default:
			return
		}
	}
}

func (p *jsonParser) parseValue() *jsonNode {
	p.skipWS()
	if p.pos >= len(p.data) {
		return nil
	}
	start := p.pos
	switch p.data[p.pos] {
	case '{':
		p.pos++
		node := &jsonNode{kind: jsonObject, start: start}
		p.skipWS()
		if p.pos < len(p.data) && p.data[p.pos] == '}' {
			p.pos++
			node.end = p.pos
			return node
		}
		for {
			p.skipWS()
			keyStart := p.pos
			p.scanString()
			keyEnd := p.pos
			var key string
			_ = json.Unmarshal(p.data[keyStart:keyEnd], &key)
			p.skipWS()
			if p.pos < len(p.data) && p.data[p.pos] == ':' {
				p.pos++
			}
			value := p.parseValue()
			node.members = append(node.members, jsonMember{
				key:      key,
				keyStart: keyStart,
				keyEnd:   keyEnd,
				value:    value,
			})
			p.skipWS()
			if p.pos < len(p.data) && p.data[p.pos] == ',' {
				p.pos++
				continue
			}
			if p.pos < len(p.data) && p.data[p.pos] == '}' {
				p.pos++
				node.end = p.pos
				return node
			}
			return node
		}
	case '[':
		p.pos++
		node := &jsonNode{kind: jsonArray, start: start}
		p.skipWS()
		if p.pos < len(p.data) && p.data[p.pos] == ']' {
			p.pos++
			node.end = p.pos
			return node
		}
		for {
			_ = p.parseValue()
			p.skipWS()
			if p.pos < len(p.data) && p.data[p.pos] == ',' {
				p.pos++
				continue
			}
			if p.pos < len(p.data) && p.data[p.pos] == ']' {
				p.pos++
				node.end = p.pos
				return node
			}
			return node
		}
	case '"':
		p.scanString()
		return &jsonNode{kind: jsonScalar, start: start, end: p.pos}
	default:
		for p.pos < len(p.data) {
			switch p.data[p.pos] {
			case ' ', '\t', '\r', '\n', ',', ']', '}':
				return &jsonNode{kind: jsonScalar, start: start, end: p.pos}
			default:
				p.pos++
			}
		}
		return &jsonNode{kind: jsonScalar, start: start, end: p.pos}
	}
}

func (p *jsonParser) scanString() {
	if p.pos >= len(p.data) || p.data[p.pos] != '"' {
		return
	}
	p.pos++
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		p.pos++
		if c == '\\' {
			if p.pos < len(p.data) {
				p.pos++
			}
			continue
		}
		if c == '"' {
			return
		}
	}
}

type jsonStyle struct {
	newline string
	unit    string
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

func applyJSON(content string, entries []entry) (string, bool, error) {
	current := content
	changedAny := false
	for _, e := range entries {
		updated, changed, err := applyJSONEntry(current, e)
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

func applyJSONEntry(content string, e entry) (string, bool, error) {
	rawValue, err := json.Marshal(e.value)
	if err != nil {
		return "", false, fmt.Errorf("encoding JSON value: %w", err)
	}
	style := detectJSONStyle(content)
	if strings.TrimSpace(content) == "" {
		if len(e.section) > 0 && e.opts.requireSection {
			return "", false, fmt.Errorf("JSON object %q does not exist (RequireSection)", strings.Join(e.section, "."))
		}
		compact := buildJSONRaw(e.section, e.key, rawValue)
		var out bytes.Buffer
		if err := json.Indent(&out, compact, "", style.unit); err != nil {
			return "", false, err
		}
		out.WriteString(style.newline)
		return out.String(), true, nil
	}
	root, err := parseJSON([]byte(content))
	if err != nil {
		return "", false, err
	}
	updated, changed, err := jsonEnsureNode([]byte(content), root, e.section, e.key, rawValue, e, style)
	if err != nil {
		return "", false, err
	}
	if changed && !json.Valid(updated) {
		return "", false, errors.New("internal error: edit produced invalid JSON")
	}
	return string(updated), changed, nil
}

func jsonEnsureNode(data []byte, node *jsonNode, section []string, key string, rawValue []byte, e entry, style jsonStyle) ([]byte, bool, error) {
	if node.kind != jsonObject {
		return nil, false, fmt.Errorf("JSON path %q is not an object", strings.Join(e.section, "."))
	}
	if len(section) == 0 {
		return jsonEnsureKey(data, node, key, rawValue, e, style)
	}
	seg := section[0]
	for i := range node.members {
		m := &node.members[i]
		if m.key != seg {
			continue
		}
		if m.value.kind != jsonObject {
			return nil, false, fmt.Errorf("JSON key %q at %q is not an object", seg, strings.Join(e.section[:len(e.section)-len(section)], "."))
		}
		return jsonEnsureNode(data, m.value, section[1:], key, rawValue, e, style)
	}
	if e.opts.requireSection {
		return nil, false, fmt.Errorf("JSON object %q does not exist (RequireSection)", strings.Join(e.section[:len(e.section)-len(section)+1], "."))
	}
	// Create the missing nested object at the requested section position.
	nested := buildJSONRaw(section[1:], key, rawValue)
	updated, _, err := jsonInsertMember(data, node, seg, nested, e.opts.sectionPosition, e, style)
	if err != nil {
		return nil, false, err
	}
	return updated, true, nil
}

func jsonEnsureKey(data []byte, node *jsonNode, key string, rawValue []byte, e entry, style jsonStyle) ([]byte, bool, error) {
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
		updated := make([]byte, 0, len(data)-(m.value.end-m.value.start)+len(formatted))
		updated = append(updated, data[:m.value.start]...)
		updated = append(updated, formatted...)
		updated = append(updated, data[m.value.end:]...)
		return updated, true, nil
	}
	return jsonInsertMember(data, node, key, rawValue, e.opts.position, e, style)
}

func jsonInsertMember(data []byte, node *jsonNode, key string, rawValue []byte, pos position, e entry, style jsonStyle) ([]byte, bool, error) {
	multiline := bytes.Contains(data[node.start:node.end], []byte("\n"))
	keyJSON, err := json.Marshal(key)
	if err != nil {
		return nil, false, err
	}
	if !multiline {
		sep := jsonSeparator(data, node)
		var compactValue bytes.Buffer
		if err := json.Compact(&compactValue, rawValue); err != nil {
			return nil, false, err
		}
		compact := make([]byte, 0, len(keyJSON)+2+len(rawValue))
		compact = append(compact, keyJSON...)
		compact = append(compact, sep...)
		compact = append(compact, compactValue.Bytes()...)
		var updated []byte
		if len(node.members) == 0 {
			updated = make([]byte, 0, len(data)+len(compact))
			updated = append(updated, data[:node.start]...)
			updated = append(updated, '{')
			updated = append(updated, compact...)
			updated = append(updated, '}')
			updated = append(updated, data[node.end:]...)
			return updated, true, nil
		}
		var at int
		var insert []byte
		if pos == positionBeginning {
			at = node.members[0].keyStart
			insert = append(append([]byte{}, compact...), ',')
		} else {
			at = node.members[len(node.members)-1].value.end
			insert = append([]byte{','}, compact...)
		}
		updated = make([]byte, 0, len(data)+len(insert))
		updated = append(updated, data[:at]...)
		updated = append(updated, insert...)
		updated = append(updated, data[at:]...)
		return updated, true, nil
	}

	closeIndent := jsonCloseIndent(data, node)
	memberIndent := jsonMemberIndent(data, node, style)
	formatted := jsonFormatValue(rawValue, memberIndent, style)
	sep := jsonSeparator(data, node)
	entryLine := make([]byte, 0, len(keyJSON)+len(sep)+len(formatted))
	entryLine = append(entryLine, memberIndent...)
	entryLine = append(entryLine, keyJSON...)
	entryLine = append(entryLine, sep...)
	entryLine = append(entryLine, formatted...)
	if len(node.members) == 0 {
		replacement := make([]byte, 0, len(entryLine)+len(closeIndent)+len(style.newline)*2+2)
		replacement = append(replacement, '{')
		replacement = append(replacement, style.newline...)
		replacement = append(replacement, entryLine...)
		replacement = append(replacement, style.newline...)
		replacement = append(replacement, closeIndent...)
		replacement = append(replacement, '}')
		updated := make([]byte, 0, len(data)-(node.end-node.start)+len(replacement))
		updated = append(updated, data[:node.start]...)
		updated = append(updated, replacement...)
		updated = append(updated, data[node.end:]...)
		return updated, true, nil
	}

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
	updated := make([]byte, 0, len(data)+len(insert))
	updated = append(updated, data[:at]...)
	updated = append(updated, insert...)
	updated = append(updated, data[at:]...)
	return updated, true, nil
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
		if m.keyEnd <= m.value.start && m.value.start <= len(data) {
			sep := data[m.keyEnd:m.value.start]
			if len(sep) > 0 {
				return append([]byte(nil), sep...)
			}
		}
	}
	return []byte(": ")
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

func buildJSONRaw(section []string, key string, rawValue []byte) []byte {
	keyJSON, _ := json.Marshal(key)
	raw := make([]byte, 0, len(rawValue)+len(keyJSON)+8)
	raw = append(raw, '{')
	raw = append(raw, keyJSON...)
	raw = append(raw, ':', ' ')
	raw = append(raw, rawValue...)
	raw = append(raw, '}')
	for i := len(section) - 1; i >= 0; i-- {
		seg, _ := json.Marshal(section[i])
		next := make([]byte, 0, len(raw)+len(seg)+8)
		next = append(next, '{')
		next = append(next, seg...)
		next = append(next, ':', ' ')
		next = append(next, raw...)
		next = append(next, '}')
		raw = next
	}
	return raw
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
