package config

// XML format support.
//
// Mapping
//
// An XML file contains exactly one root element (with optional XML declaration,
// comments, processing instructions, DOCTYPE and whitespace). An empty path is
// the root element. A key step selects direct child elements with that name; a
// key starting with "@" (only as the final step) addresses an attribute of the
// element selected by the prefix; the key "#text" (only as the final step)
// addresses the element's text content. An index step must follow a key step and
// selects the i-th matching sibling among the elements matched by that key step
// (repeated elements are XML arrays). Index 0 selects the only element when a
// key is not repeated.
//
// Ensure/EnsureValue operate on the first matching element at each key step
// (use Index to pick a specific sibling). Remove, RemoveValue and Truncate
// operate on all elements selected by the path. RemoveValue and Truncate apply
// to the matching children of each selected parent.
//
// Position options: AtBeginning/AtEnd position a newly created target element
// (the element selected by EnsureValue, the element carrying an ensured
// attribute/text, or the child ensured by a plain Ensure key); when the prefix
// itself is missing, SectionAtBeginning/SectionAtEnd position the newly created
// intermediate containers. Elements created for an Index step are appended, as
// required for array growth.
//
// XML has no typed values. Values are scalars: string, bool, integers/uints and
// finite floats. Strings are written as-is, bools as "true"/"false", numbers via
// fmt.Sprint. Text and attribute values are escaped. Attribute values are
// compared after XML attribute-value normalization and entity decoding; text is
// compared after line-end normalization and entity decoding. Existing text that
// already represents the desired value is left byte-for-byte untouched.
// New attributes are written with double quotes; an updated attribute keeps its
// original quote character and all untouched attributes keep their order.
//
// Elements with child elements cannot have a scalar text value ensured for them
// (an error is returned); Remove("#text") clears only the direct text/CDATA
// nodes and keeps child elements, comments and processing instructions.
//
// Existing documents are edited by byte-range splices; untouched bytes
// (declaration, DOCTYPE, comments, processing instructions, CDATA, entity
// references, attribute quotes and order, formatting) are preserved. A document
// is validated as well-formed XML (via our scanner plus encoding/xml) before and
// after edits, and an invalid result is never returned to the writer.
//
// Limitations (rejected with a clear error instead of being handled unsafely):
//   - only UTF-8 encoded XML 1.0 documents are supported (documents declaring
//     another encoding or XML 1.1 are rejected);
//   - entity references other than the five predefined entities and numeric
//     character references are rejected (custom entities declared in a DOCTYPE
//     are not expanded; the DOCTYPE itself is preserved);
//   - conditional DOCTYPE subsets and external entities are not interpreted;
//   - an XML declaration is only accepted at the very start of the document.
//
// New files are written deterministically as
//
//	<?xml version="1.0" encoding="UTF-8"?>
//	<root>
//	  <child>value</child>
//	</root>
//
// with two-space indentation per level and a trailing newline, using the root
// element name from WithRootElement.

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	xmlDeclarationPrefix = "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n"
	xmlMaxNestingDepth   = 1000
)

// ---------------------------------------------------------------------------
// Values, XML characters and XML names
// ---------------------------------------------------------------------------

// xmlScalarString converts a supported scalar value to its XML text form.
func xmlScalarString(v any) (string, error) {
	if v == nil {
		return "", errors.New("XML values must be scalars (string, bool, or number); nil/null is not supported")
	}
	switch x := v.(type) {
	case string:
		return x, nil
	case bool:
		return strconv.FormatBool(x), nil
	case int:
		return fmt.Sprint(x), nil
	case int8:
		return fmt.Sprint(x), nil
	case int16:
		return fmt.Sprint(x), nil
	case int32:
		return fmt.Sprint(x), nil
	case int64:
		return fmt.Sprint(x), nil
	case uint:
		return fmt.Sprint(x), nil
	case uint8:
		return fmt.Sprint(x), nil
	case uint16:
		return fmt.Sprint(x), nil
	case uint32:
		return fmt.Sprint(x), nil
	case uint64:
		return fmt.Sprint(x), nil
	case float32:
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return "", errors.New("XML values must be finite numbers")
		}
		return fmt.Sprint(x), nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return "", errors.New("XML values must be finite numbers")
		}
		return fmt.Sprint(x), nil
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.String:
		return rv.String(), nil
	case reflect.Bool:
		return strconv.FormatBool(rv.Bool()), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return fmt.Sprint(rv.Int()), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return fmt.Sprint(rv.Uint()), nil
	case reflect.Float32:
		f := rv.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return "", errors.New("XML values must be finite numbers")
		}
		return fmt.Sprint(float32(f)), nil
	case reflect.Float64:
		f := rv.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return "", errors.New("XML values must be finite numbers")
		}
		return fmt.Sprint(f), nil
	default:
		return "", fmt.Errorf("unsupported XML value type %T (use string, bool, or number; maps, slices, structs and nil/null are not supported)", v)
	}
}

func validateXMLValue(v any) error {
	s, err := xmlScalarString(v)
	if err != nil {
		return err
	}
	return validateXMLString(s)
}

// xmlScalarForEntry converts and validates a value before editing.
func xmlScalarForEntry(v any) (string, error) {
	s, err := xmlScalarString(v)
	if err != nil {
		return "", fmt.Errorf("value: %w", err)
	}
	if err := validateXMLString(s); err != nil {
		return "", fmt.Errorf("value: %w", err)
	}
	return s, nil
}

func validateXMLString(s string) error {
	if !utf8.ValidString(s) {
		return errors.New("XML value is not valid UTF-8")
	}
	for _, r := range s {
		if !isXMLChar(r) {
			return fmt.Errorf("XML value contains character U+%04X, which is not allowed in XML", r)
		}
	}
	return nil
}

// isXMLChar reports whether r is an XML 1.0 Char.
func isXMLChar(r rune) bool {
	return r == 0x9 || r == 0xA || r == 0xD ||
		(r >= 0x20 && r <= 0xD7FF) ||
		(r >= 0xE000 && r <= 0xFFFD) ||
		(r >= 0x10000 && r <= 0x10FFFF)
}

func isXMLNameStartChar(r rune) bool {
	switch {
	case r == ':' || r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z'):
		return true
	case r >= 0xC0 && r <= 0xD6,
		r >= 0xD8 && r <= 0xF6,
		r >= 0xF8 && r <= 0x2FF,
		r >= 0x370 && r <= 0x37D,
		r >= 0x37F && r <= 0x1FFF,
		r >= 0x200C && r <= 0x200D,
		r >= 0x2070 && r <= 0x218F,
		r >= 0x2C00 && r <= 0x2FEF,
		r >= 0x3001 && r <= 0xD7FF,
		r >= 0xF900 && r <= 0xFDCF,
		r >= 0xFDF0 && r <= 0xFFFD,
		r >= 0x10000 && r <= 0xEFFFF:
		return true
	}
	return false
}

func isXMLNameChar(r rune) bool {
	if isXMLNameStartChar(r) {
		return true
	}
	switch {
	case r == '-' || r == '.' || (r >= '0' && r <= '9') || r == 0xB7:
		return true
	case r >= 0x300 && r <= 0x36F, r >= 0x203F && r <= 0x2040:
		return true
	}
	return false
}

// isXMLName reports whether s is a valid XML 1.0 Name (colons allowed, so
// qualified names such as "ns:item" are accepted and matched literally).
func isXMLName(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	first := true
	for _, r := range s {
		if first {
			if !isXMLNameStartChar(r) {
				return false
			}
			first = false
			continue
		}
		if !isXMLNameChar(r) {
			return false
		}
	}
	return true
}

func xmlIsSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

// isXMLWhitespaceText reports whether s consists only of XML whitespace.
func isXMLWhitespaceText(s string) bool {
	for i := 0; i < len(s); i++ {
		if !xmlIsSpace(s[i]) {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Escaping, encoding and decoding of text and attribute values
// ---------------------------------------------------------------------------

func xmlEscapeText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '\r':
			// A literal CR would be normalized to LF by XML parsers.
			b.WriteString("&#13;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func xmlEscapeAttrValue(s string, quote byte) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '\t':
			b.WriteString("&#9;")
		case '\n':
			b.WriteString("&#10;")
		case '\r':
			b.WriteString("&#13;")
		case '"':
			if quote == '"' {
				b.WriteString("&quot;")
			} else {
				b.WriteByte('"')
			}
		case '\'':
			if quote == '\'' {
				b.WriteString("&apos;")
			} else {
				b.WriteByte('\'')
			}
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// xmlEncodeCDATA wraps s in one or more CDATA sections. Occurrences of "]]>"
// are split across sections so the result is always well-formed.
func xmlEncodeCDATA(s string) string {
	return "<![CDATA[" + strings.ReplaceAll(s, "]]>", "]]]]><![CDATA[>") + "]]>"
}

// xmlNormalizeNewlines applies XML line-end normalization (CRLF and lone CR
// become LF).
func xmlNormalizeNewlines(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\r' {
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
			b.WriteByte('\n')
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// xmlDecodeEntity decodes the entity reference starting at raw[start] ('&') and
// returns the decoded text and the offset after ';'. Only predefined entities
// and numeric character references are supported.
func xmlDecodeEntity(raw string, start int) (string, int, error) {
	semi := strings.IndexByte(raw[start:], ';')
	if semi < 0 {
		return "", start, errors.New("invalid entity reference (missing ';')")
	}
	body := raw[start+1 : start+semi]
	if body == "" {
		return "", start, errors.New("empty entity reference")
	}
	switch body {
	case "amp":
		return "&", start + semi + 1, nil
	case "lt":
		return "<", start + semi + 1, nil
	case "gt":
		return ">", start + semi + 1, nil
	case "quot":
		return "\"", start + semi + 1, nil
	case "apos":
		return "'", start + semi + 1, nil
	}
	if strings.HasPrefix(body, "#") {
		num := body[1:]
		base := 10
		if strings.HasPrefix(num, "x") {
			base = 16
			num = num[1:]
		}
		if num == "" {
			return "", start, errors.New("invalid character reference")
		}
		for i := 0; i < len(num); i++ {
			c := num[i]
			ok := c >= '0' && c <= '9'
			if base == 16 {
				ok = ok || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
			}
			if !ok {
				return "", start, fmt.Errorf("invalid character reference &%s;", body)
			}
		}
		v, err := strconv.ParseUint(num, base, 32)
		if err != nil || v > 0x10FFFF || !isXMLChar(rune(v)) {
			return "", start, fmt.Errorf("invalid character reference &%s;", body)
		}
		return string(rune(v)), start + semi + 1, nil
	}
	return "", start, fmt.Errorf("unsupported entity reference &%s; (only the predefined XML entities and numeric character references are supported)", body)
}

// xmlDecodeText decodes character data: entity references are expanded and
// line ends normalized.
func xmlDecodeText(raw string) (string, error) {
	if !strings.ContainsAny(raw, "&\r") {
		return raw, nil
	}
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); {
		switch raw[i] {
		case '\r':
			if i+1 < len(raw) && raw[i+1] == '\n' {
				i++
			}
			b.WriteByte('\n')
			i++
		case '&':
			val, next, err := xmlDecodeEntity(raw, i)
			if err != nil {
				return "", err
			}
			b.WriteString(val)
			i = next
		default:
			b.WriteByte(raw[i])
			i++
		}
	}
	return b.String(), nil
}

// xmlDecodeAttrValue decodes an attribute value: literal whitespace is
// normalized to spaces (character references are not) and entity references are
// expanded.
func xmlDecodeAttrValue(raw string) (string, error) {
	if !strings.ContainsAny(raw, "&\t\n\r") {
		return raw, nil
	}
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); {
		switch raw[i] {
		case '\t', '\n':
			b.WriteByte(' ')
			i++
		case '\r':
			if i+1 < len(raw) && raw[i+1] == '\n' {
				i++
			}
			b.WriteByte(' ')
			i++
		case '&':
			val, next, err := xmlDecodeEntity(raw, i)
			if err != nil {
				return "", err
			}
			b.WriteString(val)
			i = next
		default:
			b.WriteByte(raw[i])
			i++
		}
	}
	return b.String(), nil
}

// ---------------------------------------------------------------------------
// Document tree with byte offsets
// ---------------------------------------------------------------------------

type xmlDocument struct {
	content string
	root    *xmlElement
}

type xmlContentKind int

const (
	xmlContentElement xmlContentKind = iota
	xmlContentText
	xmlContentCDATA
	xmlContentComment
	xmlContentPI
)

// xmlContent is one direct child node of an element.
type xmlContent struct {
	kind  xmlContentKind
	start int
	end   int
	value string // decoded text/CDATA value for text-like nodes
	elem  *xmlElement
}

type xmlAttr struct {
	name       string
	start      int // offset of the attribute name
	end        int // offset after the closing quote
	wsStart    int // offset just after the previous token (removal span start)
	valueStart int // first byte of the quoted value
	valueEnd   int // offset of the closing quote
	quote      byte
	value      string // decoded/normalized value
}

type xmlElement struct {
	name         string
	start        int // offset of '<'
	nameEnd      int // offset just after the element name
	openEnd      int // offset just after the start tag's '>'
	openTagClose int // offset of the start tag's '>' (the ">/" '>' when self-closing)
	selfClosing  bool
	closeStart   int // offset of "</" for non-self-closing elements, -1 otherwise
	end          int // offset just after the element's final '>'
	attrs        []xmlAttr
	content      []xmlContent
	children     []*xmlElement
}

func xmlSkipSpace(content string, pos int) int {
	for pos < len(content) && xmlIsSpace(content[pos]) {
		pos++
	}
	return pos
}

func xmlLineNumber(content string, offset int) int {
	if offset < 0 {
		offset = 0
	}
	if offset > len(content) {
		offset = len(content)
	}
	return 1 + strings.Count(content[:offset], "\n")
}

func xmlSyntaxError(content string, offset int, format string, args ...any) error {
	return fmt.Errorf("invalid XML at line %d: %s", xmlLineNumber(content, offset), fmt.Sprintf(format, args...))
}

// xmlScanName reads an XML Name starting at pos.
func xmlScanName(content string, pos int) (string, int, error) {
	if pos >= len(content) {
		return "", pos, errors.New("unexpected end of input")
	}
	i := pos
	first := true
	for i < len(content) {
		r, size := utf8.DecodeRuneInString(content[i:])
		if first {
			if !isXMLNameStartChar(r) {
				return "", pos, fmt.Errorf("invalid XML name start character %q", r)
			}
			first = false
		} else if !isXMLNameChar(r) {
			break
		}
		i += size
	}
	if i == pos {
		return "", pos, errors.New("empty XML name")
	}
	return content[pos:i], i, nil
}

func xmlScanComment(content string, pos int) (int, error) {
	// pos is just after "<!--".
	idx := strings.Index(content[pos:], "-->")
	if idx < 0 {
		return 0, xmlSyntaxError(content, pos-4, "unclosed comment")
	}
	inner := content[pos : pos+idx]
	if j := strings.Index(inner, "--"); j >= 0 {
		return 0, xmlSyntaxError(content, pos+j, "\"--\" is not allowed inside a comment")
	}
	if strings.HasSuffix(inner, "-") {
		return 0, xmlSyntaxError(content, pos+len(inner)-1, "comment must not end with '-'")
	}
	return pos + idx + 3, nil
}

// xmlScanPI scans a processing instruction starting at pos (just after "<?").
// It returns the target, the offset after the target, the offset of "?>" and the
// offset after the instruction.
func xmlScanPI(content string, pos int) (target string, targetEnd, contentEnd, end int, err error) {
	target, targetEnd, err = xmlScanName(content, pos)
	if err != nil {
		return "", 0, 0, 0, xmlSyntaxError(content, pos-2, "invalid processing instruction target")
	}
	idx := strings.Index(content[targetEnd:], "?>")
	if idx < 0 {
		return "", 0, 0, 0, xmlSyntaxError(content, pos-2, "unclosed processing instruction <?%s", target)
	}
	contentEnd = targetEnd + idx
	end = contentEnd + 2
	return target, targetEnd, contentEnd, end, nil
}

func xmlScanQuoted(content string, pos int) (int, error) {
	if pos >= len(content) || (content[pos] != '"' && content[pos] != '\'') {
		return 0, xmlSyntaxError(content, pos, "expected a quoted literal")
	}
	q := content[pos]
	i := pos + 1
	for i < len(content) && content[i] != q {
		i++
	}
	if i >= len(content) {
		return 0, xmlSyntaxError(content, pos, "unclosed quoted literal")
	}
	return i + 1, nil
}

// xmlValidateDeclaration validates the pseudo-attributes of an XML declaration.
// dataStart..dataEnd is the text between the "xml" target and "?>".
func xmlValidateDeclaration(content string, dataStart, dataEnd int) error {
	data := content[dataStart:dataEnd]
	i := 0
	skip := func() {
		for i < len(data) && xmlIsSpace(data[i]) {
			i++
		}
	}
	skip()
	if i >= len(data) {
		return xmlSyntaxError(content, dataStart, "XML declaration requires a version attribute")
	}
	seenVersion, seenEncoding, seenStandalone := false, false, false
	for i < len(data) {
		nameStart := i
		name, next, err := xmlScanName(data, i)
		if err != nil {
			return xmlSyntaxError(content, dataStart+i, "invalid XML declaration")
		}
		i = next
		skip()
		if i >= len(data) || data[i] != '=' {
			return xmlSyntaxError(content, dataStart+i, "expected '=' after %q in XML declaration", name)
		}
		i++
		skip()
		if i >= len(data) || (data[i] != '"' && data[i] != '\'') {
			return xmlSyntaxError(content, dataStart+i, "value of %q in XML declaration must be quoted", name)
		}
		q := data[i]
		i++
		valStart := i
		for i < len(data) && data[i] != q {
			i++
		}
		if i >= len(data) {
			return xmlSyntaxError(content, dataStart+valStart-1, "unclosed value of %q in XML declaration", name)
		}
		val := data[valStart:i]
		i++
		switch name {
		case "version":
			if seenVersion || seenEncoding || seenStandalone {
				return xmlSyntaxError(content, dataStart+nameStart, "duplicate or misplaced \"version\" in XML declaration")
			}
			if val != "1.0" {
				if val == "1.1" {
					return xmlSyntaxError(content, dataStart+valStart, "XML version 1.1 is not supported; only version 1.0 is supported")
				}
				return xmlSyntaxError(content, dataStart+valStart, "invalid XML version %q", val)
			}
			seenVersion = true
		case "encoding":
			if !seenVersion || seenEncoding || seenStandalone {
				return xmlSyntaxError(content, dataStart+nameStart, "duplicate or misplaced \"encoding\" in XML declaration")
			}
			if !strings.EqualFold(val, "UTF-8") {
				return xmlSyntaxError(content, dataStart+valStart, "XML encoding %q is not supported; only UTF-8 is supported", val)
			}
			seenEncoding = true
		case "standalone":
			if !seenVersion || seenStandalone {
				return xmlSyntaxError(content, dataStart+nameStart, "duplicate or misplaced \"standalone\" in XML declaration")
			}
			if val != "yes" && val != "no" {
				return xmlSyntaxError(content, dataStart+valStart, "invalid standalone value %q (expected \"yes\" or \"no\")", val)
			}
			seenStandalone = true
		default:
			return xmlSyntaxError(content, dataStart+nameStart, "unknown XML declaration attribute %q", name)
		}
		before := i
		skip()
		if i < len(data) && i == before {
			return xmlSyntaxError(content, dataStart+i, "XML declaration attributes must be separated by whitespace")
		}
	}
	if !seenVersion {
		return xmlSyntaxError(content, dataStart, "XML declaration requires a version attribute")
	}
	return nil
}

// xmlScanDTDInternalSubset scans the internal subset starting just after '[' and
// returns the offset just after the matching ']'. Quotes, comments, PIs and
// nested brackets are skipped so brackets inside declarations do not confuse the
// scan.
func xmlScanDTDInternalSubset(content string, pos int) (int, error) {
	i := pos
	depth := 1
	for i < len(content) {
		switch {
		case strings.HasPrefix(content[i:], "<!--"):
			end, err := xmlScanComment(content, i+4)
			if err != nil {
				return 0, err
			}
			i = end
		case strings.HasPrefix(content[i:], "<?"):
			target, _, _, end, err := xmlScanPI(content, i+2)
			if err != nil {
				return 0, err
			}
			if strings.EqualFold(target, "xml") {
				return 0, xmlSyntaxError(content, i, "reserved processing instruction target %q in DOCTYPE", target)
			}
			i = end
		case content[i] == '"' || content[i] == '\'':
			end, err := xmlScanQuoted(content, i)
			if err != nil {
				return 0, err
			}
			i = end
		case content[i] == '[':
			depth++
			i++
		case content[i] == ']':
			depth--
			i++
			if depth == 0 {
				return i, nil
			}
		default:
			i++
		}
	}
	return 0, xmlSyntaxError(content, pos-1, "unclosed DOCTYPE internal subset")
}

// xmlScanDOCTYPE scans a DOCTYPE declaration starting just after "<!DOCTYPE"
// and returns the offset just after its closing '>'.
func xmlScanDOCTYPE(content string, pos int) (int, error) {
	i := pos
	if i >= len(content) || !xmlIsSpace(content[i]) {
		return 0, xmlSyntaxError(content, pos, "expected whitespace after <!DOCTYPE")
	}
	i = xmlSkipSpace(content, i)
	_, next, err := xmlScanName(content, i)
	if err != nil {
		return 0, xmlSyntaxError(content, i, "invalid DOCTYPE name")
	}
	i = xmlSkipSpace(content, next)
	if i >= len(content) {
		return 0, xmlSyntaxError(content, pos, "unclosed DOCTYPE declaration")
	}
	scanSubset := func() error {
		end, err := xmlScanDTDInternalSubset(content, i+1)
		if err != nil {
			return err
		}
		i = xmlSkipSpace(content, end)
		return nil
	}
	switch {
	case content[i] == '>':
		return i + 1, nil
	case content[i] == '[':
		if err := scanSubset(); err != nil {
			return 0, err
		}
		if i >= len(content) || content[i] != '>' {
			return 0, xmlSyntaxError(content, i, "expected '>' after DOCTYPE internal subset")
		}
		return i + 1, nil
	case strings.HasPrefix(content[i:], "SYSTEM"):
		i += len("SYSTEM")
		if i >= len(content) || !xmlIsSpace(content[i]) {
			return 0, xmlSyntaxError(content, i, "expected whitespace after SYSTEM")
		}
		i = xmlSkipSpace(content, i)
		end, err := xmlScanQuoted(content, i)
		if err != nil {
			return 0, err
		}
		i = xmlSkipSpace(content, end)
		if i < len(content) && content[i] == '[' {
			if err := scanSubset(); err != nil {
				return 0, err
			}
		}
		if i >= len(content) || content[i] != '>' {
			return 0, xmlSyntaxError(content, i, "expected '>' in DOCTYPE declaration")
		}
		return i + 1, nil
	case strings.HasPrefix(content[i:], "PUBLIC"):
		i += len("PUBLIC")
		if i >= len(content) || !xmlIsSpace(content[i]) {
			return 0, xmlSyntaxError(content, i, "expected whitespace after PUBLIC")
		}
		i = xmlSkipSpace(content, i)
		end, err := xmlScanQuoted(content, i)
		if err != nil {
			return 0, err
		}
		i = end
		if i >= len(content) || !xmlIsSpace(content[i]) {
			return 0, xmlSyntaxError(content, i, "expected whitespace after PUBLIC identifier")
		}
		i = xmlSkipSpace(content, i)
		end, err = xmlScanQuoted(content, i)
		if err != nil {
			return 0, err
		}
		i = xmlSkipSpace(content, end)
		if i < len(content) && content[i] == '[' {
			if err := scanSubset(); err != nil {
				return 0, err
			}
		}
		if i >= len(content) || content[i] != '>' {
			return 0, xmlSyntaxError(content, i, "expected '>' in DOCTYPE declaration")
		}
		return i + 1, nil
	default:
		return 0, xmlSyntaxError(content, i, "invalid DOCTYPE declaration")
	}
}

// xmlParseDocument parses and validates content. It rejects malformed input and
// documents that do not contain exactly one root element. It also validates the
// document with encoding/xml as a second line of defence.
func xmlParseDocument(content string) (*xmlDocument, error) {
	bomLen := 0
	if strings.HasPrefix(content, "\ufeff") {
		bomLen = len("\ufeff")
	}
	body := content[bomLen:]
	if !utf8.ValidString(body) {
		return nil, errors.New("invalid XML: document is not valid UTF-8")
	}
	for _, r := range body {
		if !isXMLChar(r) {
			return nil, fmt.Errorf("invalid XML: invalid character U+%04X", r)
		}
	}
	pos := bomLen
	var root *xmlElement
	seenDOCTYPE := false
	seenDecl := false
	for {
		pos = xmlSkipSpace(content, pos)
		if pos >= len(content) {
			break
		}
		if content[pos] != '<' {
			return nil, xmlSyntaxError(content, pos, "unexpected character data outside the root element")
		}
		switch {
		case strings.HasPrefix(content[pos:], "<!--"):
			end, err := xmlScanComment(content, pos+4)
			if err != nil {
				return nil, err
			}
			pos = end
		case strings.HasPrefix(content[pos:], "<![CDATA["):
			return nil, xmlSyntaxError(content, pos, "CDATA section is not allowed outside the root element")
		case strings.HasPrefix(content[pos:], "<!DOCTYPE"):
			if root != nil {
				return nil, xmlSyntaxError(content, pos, "DOCTYPE must appear before the root element")
			}
			if seenDOCTYPE {
				return nil, xmlSyntaxError(content, pos, "multiple DOCTYPE declarations")
			}
			end, err := xmlScanDOCTYPE(content, pos+len("<!DOCTYPE"))
			if err != nil {
				return nil, err
			}
			seenDOCTYPE = true
			pos = end
		case strings.HasPrefix(content[pos:], "<?"):
			target, targetEnd, contentEnd, end, err := xmlScanPI(content, pos+2)
			if err != nil {
				return nil, err
			}
			switch {
			case target == "xml":
				if pos != bomLen {
					return nil, xmlSyntaxError(content, pos, "XML declaration must be at the very start of the document")
				}
				if seenDecl {
					return nil, xmlSyntaxError(content, pos, "duplicate XML declaration")
				}
				if err := xmlValidateDeclaration(content, targetEnd, contentEnd); err != nil {
					return nil, err
				}
				seenDecl = true
			case strings.EqualFold(target, "xml"):
				return nil, xmlSyntaxError(content, pos, "reserved processing instruction target %q", target)
			}
			pos = end
		case strings.HasPrefix(content[pos:], "</"):
			return nil, xmlSyntaxError(content, pos, "unexpected end tag outside the root element")
		case strings.HasPrefix(content[pos:], "<!"):
			return nil, xmlSyntaxError(content, pos, "unexpected markup declaration outside the root element")
		default:
			if root != nil {
				return nil, xmlSyntaxError(content, pos, "multiple root elements")
			}
			el, end, err := xmlParseElement(content, pos, 0)
			if err != nil {
				return nil, err
			}
			root = el
			pos = end
		}
	}
	if root == nil {
		return nil, errors.New("invalid XML: document has no root element")
	}
	if err := xmlCheckWithStdlib(content); err != nil {
		return nil, err
	}
	return &xmlDocument{content: content, root: root}, nil
}

// xmlCheckWithStdlib validates content with encoding/xml. Our scanner already
// enforces structure (single root, matching tags, attributes, entities); this is
// an extra check against subtle lexical corner cases.
func xmlCheckWithStdlib(content string) error {
	dec := xml.NewDecoder(strings.NewReader(content))
	dec.Strict = true
	for {
		_, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("invalid XML: %w", err)
		}
	}
}

// xmlParseElement parses one element starting at pos (which must point at '<')
// and returns it together with the offset just after its end tag.
func xmlParseElement(content string, pos int, depth int) (*xmlElement, int, error) {
	if depth > xmlMaxNestingDepth {
		return nil, 0, xmlSyntaxError(content, pos, "XML nesting is too deep")
	}
	if pos >= len(content) || content[pos] != '<' {
		return nil, 0, xmlSyntaxError(content, pos, "expected an element")
	}
	name, next, err := xmlScanName(content, pos+1)
	if err != nil {
		return nil, 0, xmlSyntaxError(content, pos, "invalid element name")
	}
	el := &xmlElement{name: name, start: pos, nameEnd: next, closeStart: -1}
	i := next
	prevEnd := next
	for {
		if i >= len(content) {
			return nil, 0, xmlSyntaxError(content, pos, "unclosed start tag <%s>", name)
		}
		c := content[i]
		if c == '>' {
			el.openTagClose = i
			el.openEnd = i + 1
			i++
			break
		}
		if c == '/' {
			if i+1 < len(content) && content[i+1] == '>' {
				el.openTagClose = i + 1
				el.openEnd = i + 2
				el.selfClosing = true
				i += 2
				break
			}
			return nil, 0, xmlSyntaxError(content, i, "expected '/>' in start tag <%s>", name)
		}
		if !xmlIsSpace(c) {
			return nil, 0, xmlSyntaxError(content, i, "unexpected character %q in start tag <%s>", string(c), name)
		}
		i = xmlSkipSpace(content, i)
		if i >= len(content) {
			return nil, 0, xmlSyntaxError(content, pos, "unclosed start tag <%s>", name)
		}
		if content[i] == '>' || content[i] == '/' {
			continue
		}
		attrNameStart := i
		attrName, attrNext, err := xmlScanName(content, i)
		if err != nil {
			return nil, 0, xmlSyntaxError(content, i, "invalid attribute name in <%s>", name)
		}
		i = attrNext
		i = xmlSkipSpace(content, i)
		if i >= len(content) || content[i] != '=' {
			return nil, 0, xmlSyntaxError(content, i, "expected '=' after attribute %q", attrName)
		}
		i++
		i = xmlSkipSpace(content, i)
		if i >= len(content) || (content[i] != '"' && content[i] != '\'') {
			return nil, 0, xmlSyntaxError(content, i, "value of attribute %q must be quoted", attrName)
		}
		quote := content[i]
		i++
		valueStart := i
		for i < len(content) && content[i] != quote {
			if content[i] == '<' {
				return nil, 0, xmlSyntaxError(content, i, "unescaped '<' in value of attribute %q", attrName)
			}
			i++
		}
		if i >= len(content) {
			return nil, 0, xmlSyntaxError(content, pos, "unclosed value of attribute %q", attrName)
		}
		valueEnd := i
		decoded, derr := xmlDecodeAttrValue(content[valueStart:valueEnd])
		if derr != nil {
			return nil, 0, xmlSyntaxError(content, valueStart, "value of attribute %q: %v", attrName, derr)
		}
		i++ // closing quote
		for _, prev := range el.attrs {
			if prev.name == attrName {
				return nil, 0, xmlSyntaxError(content, attrNameStart, "duplicate attribute %q on <%s>", attrName, name)
			}
		}
		el.attrs = append(el.attrs, xmlAttr{
			name:       attrName,
			start:      attrNameStart,
			end:        i,
			wsStart:    prevEnd,
			valueStart: valueStart,
			valueEnd:   valueEnd,
			quote:      quote,
			value:      decoded,
		})
		prevEnd = i
		if i < len(content) && !xmlIsSpace(content[i]) && content[i] != '>' && content[i] != '/' {
			return nil, 0, xmlSyntaxError(content, i, "attributes on <%s> must be separated by whitespace", name)
		}
	}
	if el.selfClosing {
		el.end = el.openEnd
		return el, el.end, nil
	}
	for {
		if i >= len(content) {
			return nil, 0, xmlSyntaxError(content, pos, "unclosed element <%s>", name)
		}
		if content[i] == '<' {
			switch {
			case strings.HasPrefix(content[i:], "<!--"):
				end, err := xmlScanComment(content, i+4)
				if err != nil {
					return nil, 0, err
				}
				el.content = append(el.content, xmlContent{kind: xmlContentComment, start: i, end: end})
				i = end
			case strings.HasPrefix(content[i:], "<![CDATA["):
				rawStart := i + len("<![CDATA[")
				idx := strings.Index(content[rawStart:], "]]>")
				if idx < 0 {
					return nil, 0, xmlSyntaxError(content, i, "unclosed CDATA section")
				}
				contentEnd := rawStart + idx
				end := contentEnd + 3
				el.content = append(el.content, xmlContent{
					kind:  xmlContentCDATA,
					start: i,
					end:   end,
					value: xmlNormalizeNewlines(content[rawStart:contentEnd]),
				})
				i = end
			case strings.HasPrefix(content[i:], "<?"):
				target, _, _, end, err := xmlScanPI(content, i+2)
				if err != nil {
					return nil, 0, err
				}
				if strings.EqualFold(target, "xml") {
					return nil, 0, xmlSyntaxError(content, i, "XML declaration or reserved target %q is not allowed here", target)
				}
				el.content = append(el.content, xmlContent{kind: xmlContentPI, start: i, end: end})
				i = end
			case strings.HasPrefix(content[i:], "</"):
				endName, nextPos, err := xmlScanName(content, i+2)
				if err != nil {
					return nil, 0, xmlSyntaxError(content, i, "invalid end tag")
				}
				j := xmlSkipSpace(content, nextPos)
				if j >= len(content) || content[j] != '>' {
					return nil, 0, xmlSyntaxError(content, i, "expected '>' in end tag </%s>", endName)
				}
				if endName != name {
					return nil, 0, xmlSyntaxError(content, i, "mismatched closing tag </%s> for <%s> opened at line %d", endName, name, xmlLineNumber(content, pos))
				}
				el.closeStart = i
				el.end = j + 1
				return el, el.end, nil
			case strings.HasPrefix(content[i:], "<!"):
				return nil, 0, xmlSyntaxError(content, i, "markup declaration is not allowed inside element <%s>", name)
			default:
				child, end, err := xmlParseElement(content, i, depth+1)
				if err != nil {
					return nil, 0, err
				}
				el.children = append(el.children, child)
				el.content = append(el.content, xmlContent{kind: xmlContentElement, start: child.start, end: child.end, elem: child})
				i = end
			}
			continue
		}
		// Character data up to the next '<'.
		start := i
		for i < len(content) && content[i] != '<' {
			i++
		}
		raw := content[start:i]
		if j := strings.Index(raw, "]]>"); j >= 0 {
			return nil, 0, xmlSyntaxError(content, start+j, "']]>' is not allowed in text")
		}
		decoded, err := xmlDecodeText(raw)
		if err != nil {
			return nil, 0, xmlSyntaxError(content, start, "text: %v", err)
		}
		el.content = append(el.content, xmlContent{kind: xmlContentText, start: start, end: i, value: decoded})
	}
}

// ---------------------------------------------------------------------------
// Entry validation
// ---------------------------------------------------------------------------

// validateXMLEntry rejects XML path shapes and root names that the XML handler
// cannot interpret unambiguously.
func validateXMLEntry(e entry) error {
	var errs []error
	last := len(e.path) - 1
	for i, step := range e.path {
		if step.isIndex {
			if i == 0 || e.path[i-1].isIndex {
				errs = append(errs, fmt.Errorf("path segment %d: index %d must follow an element name", i, step.index))
			}
			continue
		}
		isLast := i == last
		key := step.key
		switch {
		case key == "#text":
			if !isLast {
				errs = append(errs, errors.New("XML text step \"#text\" must be the last path segment"))
			}
		case strings.HasPrefix(key, "@"):
			name := key[1:]
			if !isLast {
				errs = append(errs, fmt.Errorf("XML attribute step %q must be the last path segment", key))
				continue
			}
			if name == "" {
				errs = append(errs, errors.New("XML attribute name is empty"))
			} else if !isXMLName(name) {
				errs = append(errs, fmt.Errorf("invalid XML attribute name %q", name))
			}
		default:
			if !isXMLName(key) {
				if key == "" {
					errs = append(errs, errors.New("XML element name is empty"))
				} else {
					errs = append(errs, fmt.Errorf("invalid XML element name %q", key))
				}
			}
		}
	}
	if len(e.path) > 0 {
		lastStep := e.path[last]
		lastKey := ""
		if !lastStep.isIndex {
			lastKey = lastStep.key
		}
		isAttr := !lastStep.isIndex && strings.HasPrefix(lastKey, "@")
		isText := !lastStep.isIndex && lastKey == "#text"
		switch e.op {
		case opEnsureValue:
			if isAttr {
				errs = append(errs, errors.New("EnsureValue targets an element; use Ensure(\"@name\", value) to set an attribute"))
			}
			if isText {
				errs = append(errs, errors.New("EnsureValue targets an element; use Ensure(\"#text\", value) to set text"))
			}
		case opRemoveValue:
			switch {
			case lastStep.isIndex:
				errs = append(errs, errors.New("RemoveValue requires a path ending in an element name (the repeated element), not an index"))
			case isAttr:
				errs = append(errs, errors.New("RemoveValue requires an element path, not an attribute"))
			case isText:
				errs = append(errs, errors.New("RemoveValue requires an element path, not #text"))
			}
		case opTruncate:
			switch {
			case lastStep.isIndex:
				errs = append(errs, errors.New("Truncate requires a path ending in an element name (the repeated element), not an index"))
			case isAttr:
				errs = append(errs, errors.New("Truncate requires an element path, not an attribute"))
			case isText:
				errs = append(errs, errors.New("Truncate requires an element path, not #text"))
			}
		case opRemove:
			if e.key == "" {
				// Remove() without a key removes elements, so it needs an
				// element path. Remove by index is rejected generically.
				switch {
				case isAttr:
					errs = append(errs, fmt.Errorf("Remove() requires an element path; use Remove(%q) to remove an attribute", lastKey))
				case isText:
					errs = append(errs, errors.New("Remove() requires an element path; use Remove(\"#text\") to clear text"))
				}
			}
		}
	}
	if e.rootName != "" && !isXMLName(e.rootName) {
		errs = append(errs, fmt.Errorf("invalid XML root element name %q", e.rootName))
	}
	return errors.Join(errs...)
}

// ---------------------------------------------------------------------------
// Byte-range edits and formatting helpers
// ---------------------------------------------------------------------------

type xmlEdit struct {
	start int
	end   int
	text  string
}

// xmlApplyEdits applies non-overlapping byte-range replacements to content.
func xmlApplyEdits(content string, edits []xmlEdit) (string, error) {
	if len(edits) == 0 {
		return content, nil
	}
	sorted := append([]xmlEdit(nil), edits...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].start != sorted[j].start {
			return sorted[i].start > sorted[j].start
		}
		return sorted[i].end > sorted[j].end
	})
	out := content
	prevStart := len(content) + 1
	for _, ed := range sorted {
		if ed.start < 0 || ed.end < ed.start || ed.end > len(content) {
			return "", fmt.Errorf("internal error: XML edit [%d,%d) is out of range", ed.start, ed.end)
		}
		if ed.end > prevStart {
			return "", errors.New("internal error: overlapping XML edits")
		}
		if ed.start == ed.end && ed.text == "" {
			continue
		}
		out = out[:ed.start] + ed.text + out[ed.end:]
		prevStart = ed.start
	}
	return out, nil
}

func xmlNewlineFor(content string) string {
	if strings.Contains(content, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func xmlLineStartAt(content string, offset int) int {
	if offset < 0 {
		offset = 0
	}
	if offset > len(content) {
		offset = len(content)
	}
	if i := strings.LastIndexByte(content[:offset], '\n'); i >= 0 {
		return i + 1
	}
	return 0
}

func xmlLineEndAt(content string, offset int) int {
	if offset < 0 {
		offset = 0
	}
	if offset > len(content) {
		offset = len(content)
	}
	if i := strings.IndexByte(content[offset:], '\n'); i >= 0 {
		return offset + i
	}
	return len(content)
}

// xmlLinePrefixAt returns the whitespace before offset on its line and whether
// everything before offset on that line is whitespace. A leading UTF-8 BOM is
// ignored so it does not hide the indentation of the first line.
func xmlLinePrefixAt(content string, offset int) (prefix string, ok bool) {
	ls := xmlLineStartAt(content, offset)
	start := ls
	if start == 0 {
		if bom, body := xmlSplitBOM(content); bom != "" {
			start = len(content) - len(body)
		}
	}
	if start > offset {
		return "", false
	}
	segment := content[start:offset]
	if !isXMLWhitespaceText(segment) {
		return "", false
	}
	return segment, true
}

// xmlIndentUnit guesses the indentation unit used by an existing document.
func xmlIndentUnit(content string) string {
	minSpaces := 0
	hasTab := false
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimLeft(line, " \t")
		if trimmed == "" {
			continue
		}
		prefix := line[:len(line)-len(trimmed)]
		if strings.Contains(prefix, "\t") {
			hasTab = true
			continue
		}
		if len(prefix) > 0 && (minSpaces == 0 || len(prefix) < minSpaces) {
			minSpaces = len(prefix)
		}
	}
	if hasTab {
		return "\t"
	}
	if minSpaces > 0 && minSpaces <= 8 {
		return strings.Repeat(" ", minSpaces)
	}
	return "  "
}

// xmlUnitBelowParent returns the indentation step to use for children of parent
// given the already indented childIndent of existing siblings.
func xmlUnitBelowParent(content string, parent *xmlElement, childIndent string) string {
	prefix, ok := xmlLinePrefixAt(content, parent.start)
	if !ok {
		prefix = ""
	}
	if childIndent != "" && strings.HasPrefix(childIndent, prefix) && len(childIndent) > len(prefix) {
		return childIndent[len(prefix):]
	}
	return xmlIndentUnit(content)
}

// xmlParentCloseIndent returns the indentation to use for a closing tag placed
// on its own line for parent.
func xmlParentCloseIndent(content string, parent *xmlElement, childIndent, unit string) string {
	if prefix, ok := xmlLinePrefixAt(content, parent.start); ok {
		return prefix
	}
	if unit != "" && strings.HasSuffix(childIndent, unit) {
		return strings.TrimSuffix(childIndent, unit)
	}
	return ""
}

// ---------------------------------------------------------------------------
// New element trees and serialization
// ---------------------------------------------------------------------------

type xmlNewAttr struct {
	name  string
	value string
}

type xmlNewNode struct {
	name     string
	attrs    []xmlNewAttr
	hasText  bool
	text     string
	children []*xmlNewNode
}

func xmlSerializeCompact(n *xmlNewNode) string {
	var b strings.Builder
	xmlWriteCompact(&b, n)
	return b.String()
}

func xmlWriteCompact(b *strings.Builder, n *xmlNewNode) {
	b.WriteByte('<')
	b.WriteString(n.name)
	for _, a := range n.attrs {
		b.WriteByte(' ')
		b.WriteString(a.name)
		b.WriteString("=\"")
		b.WriteString(xmlEscapeAttrValue(a.value, '"'))
		b.WriteByte('"')
	}
	if len(n.children) == 0 {
		if n.hasText && n.text != "" {
			b.WriteByte('>')
			b.WriteString(xmlEscapeText(n.text))
			b.WriteString("</")
			b.WriteString(n.name)
			b.WriteByte('>')
			return
		}
		b.WriteString("/>")
		return
	}
	b.WriteByte('>')
	for _, c := range n.children {
		xmlWriteCompact(b, c)
	}
	b.WriteString("</")
	b.WriteString(n.name)
	b.WriteByte('>')
}

// xmlSerializeBlock serializes n at indentation indent; every line (including
// the first) is prefixed so the result can be inserted at the start of a line.
func xmlSerializeBlock(n *xmlNewNode, indent, unit, newline string) string {
	var b strings.Builder
	xmlWriteBlock(&b, n, indent, unit, newline)
	return b.String()
}

func xmlWriteBlock(b *strings.Builder, n *xmlNewNode, indent, unit, newline string) {
	b.WriteString(indent)
	b.WriteByte('<')
	b.WriteString(n.name)
	for _, a := range n.attrs {
		b.WriteByte(' ')
		b.WriteString(a.name)
		b.WriteString("=\"")
		b.WriteString(xmlEscapeAttrValue(a.value, '"'))
		b.WriteByte('"')
	}
	if len(n.children) == 0 {
		if n.hasText && n.text != "" {
			b.WriteByte('>')
			b.WriteString(xmlEscapeText(n.text))
			b.WriteString("</")
			b.WriteString(n.name)
			b.WriteByte('>')
			return
		}
		b.WriteString("/>")
		return
	}
	b.WriteByte('>')
	childIndent := indent + unit
	for _, c := range n.children {
		b.WriteString(newline)
		xmlWriteBlock(b, c, childIndent, unit, newline)
	}
	b.WriteString(newline)
	b.WriteString(indent)
	b.WriteString("</")
	b.WriteString(n.name)
	b.WriteByte('>')
}

// xmlElementRawName returns the element name exactly as written in content.
func xmlElementRawName(content string, el *xmlElement) string {
	return content[el.start+1 : el.nameEnd]
}

// ---------------------------------------------------------------------------
// Child insertion planning
// ---------------------------------------------------------------------------

// xmlPlanChildInsertion plans the insertion of a new child element into parent.
// It infers formatting from the parent and its siblings: line-based parents get
// a new indented line, inline/compact parents get a compact element inserted
// adjacent to the existing inline content. Parentheses: comments and processing
// instructions are never removed.
func xmlPlanChildInsertion(content string, parent *xmlElement, child *xmlNewNode, pos position) ([]xmlEdit, error) {
	newline := xmlNewlineFor(content)

	// Existing element children: follow their layout.
	if len(parent.children) > 0 {
		first := parent.children[0]
		lineStart := xmlLineStartAt(content, first.start)
		indent, indentOK := xmlLinePrefixAt(content, first.start)
		pretty := lineStart > parent.openEnd && indentOK
		if pretty {
			unit := xmlUnitBelowParent(content, parent, indent)
			block := xmlSerializeBlock(child, indent, unit, newline)
			if pos == positionBeginning {
				rest := content[parent.openEnd:parent.closeStart]
				idx := strings.IndexByte(rest, '\n')
				if idx < 0 {
					return []xmlEdit{{start: parent.openEnd, end: parent.openEnd, text: xmlSerializeCompact(child)}}, nil
				}
				at := parent.openEnd + idx + 1
				return []xmlEdit{{start: at, end: at, text: block + newline}}, nil
			}
			last := parent.children[len(parent.children)-1]
			lineEnd := xmlLineEndAt(content, last.end)
			if lineEnd < parent.closeStart {
				at := lineEnd + 1
				return []xmlEdit{{start: at, end: at, text: block + newline}}, nil
			}
			parentIndent := xmlParentCloseIndent(content, parent, indent, unit)
			return []xmlEdit{{start: parent.closeStart, end: parent.closeStart, text: newline + block + newline + parentIndent}}, nil
		}
		var at int
		if pos == positionBeginning {
			at = parent.openEnd
		} else {
			at = parent.children[len(parent.children)-1].end
		}
		return []xmlEdit{{start: at, end: at, text: xmlSerializeCompact(child)}}, nil
	}

	// No element children. Non-whitespace text or CDATA means mixed content:
	// insert compactly so existing text is not disturbed.
	hasNonWS := false
	for _, node := range parent.content {
		if (node.kind == xmlContentText || node.kind == xmlContentCDATA) && !isXMLWhitespaceText(node.value) {
			hasNonWS = true
			break
		}
	}
	if hasNonWS {
		var at int
		if pos == positionBeginning {
			at = parent.openEnd
		} else {
			at = parent.closeStart
		}
		return []xmlEdit{{start: at, end: at, text: xmlSerializeCompact(child)}}, nil
	}

	// Empty or comments/PIs only.
	if parent.selfClosing {
		slash := parent.openTagClose - 1
		rawName := xmlElementRawName(content, parent)
		prefix, prefixOK := xmlLinePrefixAt(content, parent.start)
		le := xmlLineEndAt(content, parent.end)
		suffix := strings.TrimSuffix(content[parent.end:le], "\r")
		if prefixOK && isXMLWhitespaceText(suffix) {
			parentIndent := prefix
			unit := xmlIndentUnit(content)
			childIndent := parentIndent + unit
			block := xmlSerializeBlock(child, childIndent, unit, newline)
			replacement := ">" + newline + block + newline + parentIndent + "</" + rawName + ">"
			return []xmlEdit{{start: slash, end: parent.openEnd, text: replacement}}, nil
		}
		replacement := ">" + xmlSerializeCompact(child) + "</" + rawName + ">"
		return []xmlEdit{{start: slash, end: parent.openEnd, text: replacement}}, nil
	}

	region := content[parent.openEnd:parent.closeStart]
	regionHasNewline := strings.Contains(region, "\n")
	prefix, prefixOK := xmlLinePrefixAt(content, parent.start)
	standaloneStart := prefixOK
	le := xmlLineEndAt(content, parent.end)
	suffix := strings.TrimSuffix(content[parent.end:le], "\r")
	standaloneEnd := isXMLWhitespaceText(suffix)
	closeLineStart := xmlLineStartAt(content, parent.closeStart)
	closePrefix := content[closeLineStart:parent.closeStart]
	closeOnOwnLine := closeLineStart > parent.openEnd && isXMLWhitespaceText(closePrefix)
	onlyWhitespaceRegion := isXMLWhitespaceText(region)
	pretty := standaloneStart && standaloneEnd && (onlyWhitespaceRegion || (regionHasNewline && closeOnOwnLine))
	if pretty {
		parentIndent := prefix
		childIndent := parentIndent + xmlIndentUnit(content)
		for _, node := range parent.content {
			nls := xmlLineStartAt(content, node.start)
			if nls > parent.openEnd {
				ind := content[nls:node.start]
				if ind != "" && isXMLWhitespaceText(ind) {
					childIndent = ind
					break
				}
			}
		}
		unit := xmlIndentUnit(content)
		if childIndent != parentIndent && strings.HasPrefix(childIndent, parentIndent) && len(childIndent) > len(parentIndent) {
			unit = childIndent[len(parentIndent):]
		}
		block := xmlSerializeBlock(child, childIndent, unit, newline)
		if onlyWhitespaceRegion {
			replacement := newline + block + newline + parentIndent
			return []xmlEdit{{start: parent.openEnd, end: parent.closeStart, text: replacement}}, nil
		}
		if pos == positionBeginning {
			idx := strings.IndexByte(region, '\n')
			if idx < 0 {
				return []xmlEdit{{start: parent.openEnd, end: parent.openEnd, text: newline + block}}, nil
			}
			at := parent.openEnd + idx + 1
			return []xmlEdit{{start: at, end: at, text: block + newline}}, nil
		}
		return []xmlEdit{{start: closeLineStart, end: closeLineStart, text: block + newline}}, nil
	}

	var at int
	if pos == positionBeginning {
		at = parent.openEnd
	} else {
		at = parent.closeStart
	}
	return []xmlEdit{{start: at, end: at, text: xmlSerializeCompact(child)}}, nil
}

// ---------------------------------------------------------------------------
// Selection and ensure-path resolution
// ---------------------------------------------------------------------------

func xmlChildElements(parent *xmlElement, name string) []*xmlElement {
	if parent == nil {
		return nil
	}
	var matches []*xmlElement
	for _, child := range parent.children {
		if child.name == name {
			matches = append(matches, child)
		}
	}
	return matches
}

func xmlFirstChild(parent *xmlElement, name string) *xmlElement {
	if parent == nil {
		return nil
	}
	for _, child := range parent.children {
		if child.name == name {
			return child
		}
	}
	return nil
}

// xmlSelectElements returns all elements selected by path. An empty path selects
// the root. Key steps are flattened across all currently selected parents in
// document order; an index step selects from the matches of the immediately
// preceding key step.
func xmlSelectElements(root *xmlElement, path []pathSegment) []*xmlElement {
	current := []*xmlElement{root}
	for i := 0; i < len(path) && len(current) > 0; {
		step := path[i]
		if step.isIndex {
			return nil
		}
		var matches []*xmlElement
		for _, parent := range current {
			matches = append(matches, xmlChildElements(parent, step.key)...)
		}
		consumed := 1
		if i+1 < len(path) && path[i+1].isIndex {
			idx := path[i+1].index
			if idx >= 0 && idx < len(matches) {
				current = []*xmlElement{matches[idx]}
			} else {
				current = nil
			}
			consumed = 2
		} else {
			current = matches
		}
		i += consumed
	}
	return current
}

type xmlCreation struct {
	parent   *xmlElement
	top      *xmlNewNode
	target   *xmlNewNode
	position position
}

// xmlBuildSubtree builds new element nodes for steps. Index steps after a key
// step are validated: a single new element is created for a new repeated set,
// and only index 0 can create one (a first index equal to the current count is
// appended by the caller and therefore allowed).
func xmlBuildSubtree(steps []pathSegment) (*xmlNewNode, *xmlNewNode, error) {
	var top, parent, target *xmlNewNode
	for i := 0; i < len(steps); {
		step := steps[i]
		if step.isIndex {
			return nil, nil, errors.New("invalid XML path: index does not follow an element name")
		}
		hasIndex := i+1 < len(steps) && steps[i+1].isIndex
		idx := 0
		consumed := 1
		if hasIndex {
			idx = steps[i+1].index
			consumed = 2
			if idx < 0 {
				return nil, nil, fmt.Errorf("XML index must be non-negative, got %d", idx)
			}
		}
		if hasIndex && i > 0 && idx != 0 {
			return nil, nil, fmt.Errorf("XML element %q cannot be created at index %d of a new repeated set (only index 0 can create a new repeated element)", step.key, idx)
		}
		node := &xmlNewNode{name: step.key}
		if parent == nil {
			top = node
		} else {
			parent.children = append(parent.children, node)
		}
		parent = node
		target = node
		i += consumed
	}
	if top == nil {
		return nil, nil, errors.New("empty XML path")
	}
	return top, target, nil
}

// xmlResolveEnsureTarget resolves the element selected by path for Ensure-like
// operations. Ensure/EnsureValue use the first matching element at key steps
// (Index selects a sibling under the current element). Missing elements are
// planned as new subtrees unless RequireSection forbids their creation.
//
// allowCreateTarget permits creating the final target element even when
// RequireSection is set (used for ordinary Ensure, whose final child is created
// like JSON/YAML keys).
func xmlResolveEnsureTarget(root *xmlElement, path []pathSegment, e entry, allowCreateTarget bool) (*xmlElement, *xmlCreation, error) {
	current := root
	for i := 0; i < len(path); {
		step := path[i]
		if step.isIndex {
			return nil, nil, fmt.Errorf("invalid XML path: index %d does not follow an element name", step.index)
		}
		name := step.key
		if i+1 < len(path) && path[i+1].isIndex {
			idx := path[i+1].index
			if idx < 0 {
				return nil, nil, fmt.Errorf("XML index must be non-negative, got %d", idx)
			}
			matches := xmlChildElements(current, name)
			if idx < len(matches) {
				current = matches[idx]
				i += 2
				continue
			}
			if idx > len(matches) {
				return nil, nil, fmt.Errorf("%s: cannot select XML element %q at index %d: index out of range (only %d matching child element(s) exist)", opName(e.op), name, idx, len(matches))
			}
			// idx == len(matches): append a new sibling.
			if e.opts.requireSection {
				return nil, nil, fmt.Errorf("%s: XML element %q at index %d does not exist (RequireSection)", opName(e.op), name, idx)
			}
			top, target, err := xmlBuildSubtree(path[i:])
			if err != nil {
				return nil, nil, err
			}
			return nil, &xmlCreation{parent: current, top: top, target: target, position: positionEnd}, nil
		}
		if child := xmlFirstChild(current, name); child != nil {
			current = child
			i++
			continue
		}
		isTarget := i == len(path)-1
		if isTarget {
			if e.opts.requireSection && !allowCreateTarget {
				return nil, nil, fmt.Errorf("%s: XML element %q does not exist (RequireSection)", opName(e.op), name)
			}
			top, target, err := xmlBuildSubtree(path[i:])
			if err != nil {
				return nil, nil, err
			}
			return nil, &xmlCreation{parent: current, top: top, target: target, position: e.opts.position}, nil
		}
		if e.opts.requireSection {
			return nil, nil, fmt.Errorf("%s: XML element %q does not exist (RequireSection)", opName(e.op), name)
		}
		top, target, err := xmlBuildSubtree(path[i:])
		if err != nil {
			return nil, nil, err
		}
		return nil, &xmlCreation{parent: current, top: top, target: target, position: e.opts.sectionPosition}, nil
	}
	return current, nil, nil
}

// xmlApplyCreation mutates the newly created target and plans its insertion.
func xmlApplyCreation(content string, creation *xmlCreation, mutate func(*xmlNewNode)) ([]xmlEdit, error) {
	mutate(creation.target)
	return xmlPlanChildInsertion(content, creation.parent, creation.top, creation.position)
}

// ---------------------------------------------------------------------------
// Text and attribute edits
// ---------------------------------------------------------------------------

// xmlElementTextContent returns the concatenated decoded direct text and CDATA
// content of el. Comments and processing instructions are ignored.
func xmlElementTextContent(el *xmlElement) string {
	var b strings.Builder
	for _, node := range el.content {
		if node.kind == xmlContentText || node.kind == xmlContentCDATA {
			b.WriteString(node.value)
		}
	}
	return b.String()
}

// xmlEnsureTextEdit plans setting el's text content to desired. Existing text
// equal to desired (after decoding) is left untouched. Elements with child
// elements are rejected. Comments and PIs are preserved; CDATA is preserved when
// the changed text node is a CDATA section and desired can be represented in it.
func xmlEnsureTextEdit(content string, el *xmlElement, desired string) ([]xmlEdit, error) {
	if len(el.children) > 0 {
		return nil, fmt.Errorf("XML element %q has child elements; cannot set its text to a scalar (declare the children separately)", el.name)
	}
	if el.selfClosing {
		if desired == "" {
			return nil, nil
		}
		slash := el.openTagClose - 1
		rawName := xmlElementRawName(content, el)
		replacement := ">" + xmlEscapeText(desired) + "</" + rawName + ">"
		return []xmlEdit{{start: slash, end: el.openEnd, text: replacement}}, nil
	}
	var textNodes []xmlContent
	for _, node := range el.content {
		if node.kind == xmlContentText || node.kind == xmlContentCDATA {
			textNodes = append(textNodes, node)
		}
	}
	if len(textNodes) == 0 {
		if desired == "" {
			return nil, nil
		}
		return []xmlEdit{{start: el.openEnd, end: el.openEnd, text: xmlEscapeText(desired)}}, nil
	}
	if xmlElementTextContent(el) == desired {
		return nil, nil
	}
	// Replace one text/CDATA node with the new value and drop the other
	// text/CDATA nodes, keeping comments and PIs intact. Prefer the first
	// non-whitespace node so indentation around CDATA is not mistaken for the
	// value.
	targetIdx := 0
	for i, node := range textNodes {
		if !isXMLWhitespaceText(node.value) {
			targetIdx = i
			break
		}
	}
	edits := make([]xmlEdit, 0, len(textNodes))
	for i, node := range textNodes {
		if i == targetIdx {
			replacement := xmlEscapeText(desired)
			if node.kind == xmlContentCDATA && !strings.ContainsRune(desired, '\r') {
				replacement = xmlEncodeCDATA(desired)
			}
			edits = append(edits, xmlEdit{start: node.start, end: node.end, text: replacement})
			continue
		}
		edits = append(edits, xmlEdit{start: node.start, end: node.end})
	}
	return edits, nil
}

// xmlRemoveTextEdits plans clearing all direct text and CDATA nodes of el,
// keeping attributes, child elements, comments and PIs.
func xmlRemoveTextEdits(el *xmlElement) []xmlEdit {
	var edits []xmlEdit
	for _, node := range el.content {
		if node.kind == xmlContentText || node.kind == xmlContentCDATA {
			edits = append(edits, xmlEdit{start: node.start, end: node.end})
		}
	}
	return edits
}

// xmlEnsureAttrEdit plans ensuring an attribute on el. Existing attributes are
// updated in place using their original quote character; new attributes are
// appended before the end of the start tag using double quotes.
func xmlEnsureAttrEdit(content string, el *xmlElement, name, desired string, onlyIfMissing bool) ([]xmlEdit, error) {
	for _, attr := range el.attrs {
		if attr.name != name {
			continue
		}
		if onlyIfMissing || attr.value == desired {
			return nil, nil
		}
		return []xmlEdit{{start: attr.valueStart, end: attr.valueEnd, text: xmlEscapeAttrValue(desired, attr.quote)}}, nil
	}
	insertAt := el.openTagClose
	if el.selfClosing {
		insertAt = el.openTagClose - 1
	}
	for insertAt > el.nameEnd && xmlIsSpace(content[insertAt-1]) {
		insertAt--
	}
	text := " " + name + "=\"" + xmlEscapeAttrValue(desired, '"') + "\""
	return []xmlEdit{{start: insertAt, end: insertAt, text: text}}, nil
}

// xmlRemoveAttrEdit plans removing an attribute (including the whitespace before
// it) from el.
func xmlRemoveAttrEdit(el *xmlElement, name string) (xmlEdit, bool) {
	for _, attr := range el.attrs {
		if attr.name != name {
			continue
		}
		return xmlEdit{start: attr.wsStart, end: attr.end}, true
	}
	return xmlEdit{}, false
}

// xmlElementRemovalEdit plans removing el. Elements that occupy their own line
// are removed together with their indentation and trailing newline; inline
// elements are removed by span so surrounding comments and content survive.
func xmlElementRemovalEdit(content string, el *xmlElement) xmlEdit {
	lineStart := xmlLineStartAt(content, el.start)
	prefix := content[lineStart:el.start]
	lineEnd := xmlLineEndAt(content, el.end)
	suffix := strings.TrimSuffix(content[el.end:lineEnd], "\r")
	if isXMLWhitespaceText(prefix) && isXMLWhitespaceText(suffix) {
		end := lineEnd
		if end < len(content) && content[end] == '\n' {
			end++
		}
		return xmlEdit{start: lineStart, end: end}
	}
	return xmlEdit{start: el.start, end: el.end}
}

// ---------------------------------------------------------------------------
// Operations
// ---------------------------------------------------------------------------

func xmlApplyEnsure(content string, root *xmlElement, e entry) ([]xmlEdit, error) {
	desired, err := xmlScalarForEntry(e.value)
	if err != nil {
		return nil, err
	}
	switch {
	case strings.HasPrefix(e.key, "@"):
		attrName := e.key[1:]
		elemPath := e.path[:len(e.path)-1]
		target, creation, err := xmlResolveEnsureTarget(root, elemPath, e, false)
		if err != nil {
			return nil, err
		}
		if creation != nil {
			return xmlApplyCreation(content, creation, func(n *xmlNewNode) {
				n.attrs = append(n.attrs, xmlNewAttr{name: attrName, value: desired})
			})
		}
		return xmlEnsureAttrEdit(content, target, attrName, desired, e.opts.onlyIfMissing)
	case e.key == "#text":
		elemPath := e.path[:len(e.path)-1]
		target, creation, err := xmlResolveEnsureTarget(root, elemPath, e, false)
		if err != nil {
			return nil, err
		}
		if creation != nil {
			return xmlApplyCreation(content, creation, func(n *xmlNewNode) {
				n.hasText = true
				n.text = desired
			})
		}
		if e.opts.onlyIfMissing {
			return nil, nil
		}
		return xmlEnsureTextEdit(content, target, desired)
	default:
		target, creation, err := xmlResolveEnsureTarget(root, e.path, e, true)
		if err != nil {
			return nil, err
		}
		if creation != nil {
			return xmlApplyCreation(content, creation, func(n *xmlNewNode) {
				n.hasText = true
				n.text = desired
			})
		}
		if e.opts.onlyIfMissing {
			return nil, nil
		}
		return xmlEnsureTextEdit(content, target, desired)
	}
}

func xmlApplyEnsureValue(content string, root *xmlElement, e entry) ([]xmlEdit, error) {
	desired, err := xmlScalarForEntry(e.value)
	if err != nil {
		return nil, err
	}
	target, creation, err := xmlResolveEnsureTarget(root, e.path, e, false)
	if err != nil {
		return nil, err
	}
	if creation != nil {
		return xmlApplyCreation(content, creation, func(n *xmlNewNode) {
			n.hasText = true
			n.text = desired
		})
	}
	if e.opts.onlyIfMissing {
		return nil, nil
	}
	return xmlEnsureTextEdit(content, target, desired)
}

func xmlApplyRemove(content string, root *xmlElement, e entry) ([]xmlEdit, error) {
	if e.key != "" {
		switch {
		case strings.HasPrefix(e.key, "@"):
			attrName := e.key[1:]
			prefix := e.path[:len(e.path)-1]
			elems := xmlSelectElements(root, prefix)
			if len(elems) == 0 {
				if e.opts.requireSection {
					return nil, fmt.Errorf("XML element %q does not exist (RequireSection)", xmlPathLabel(prefix))
				}
				return nil, nil
			}
			var edits []xmlEdit
			for _, el := range elems {
				if ed, ok := xmlRemoveAttrEdit(el, attrName); ok {
					edits = append(edits, ed)
				}
			}
			return edits, nil
		case e.key == "#text":
			prefix := e.path[:len(e.path)-1]
			elems := xmlSelectElements(root, prefix)
			if len(elems) == 0 {
				if e.opts.requireSection {
					return nil, fmt.Errorf("XML element %q does not exist (RequireSection)", xmlPathLabel(prefix))
				}
				return nil, nil
			}
			var edits []xmlEdit
			for _, el := range elems {
				edits = append(edits, xmlRemoveTextEdits(el)...)
			}
			return edits, nil
		default:
			prefix := e.path[:len(e.path)-1]
			parents := xmlSelectElements(root, prefix)
			if len(parents) == 0 {
				if e.opts.requireSection {
					return nil, fmt.Errorf("XML element %q does not exist (RequireSection)", xmlPathLabel(prefix))
				}
				return nil, nil
			}
			var edits []xmlEdit
			for _, parent := range parents {
				for _, child := range xmlChildElements(parent, e.key) {
					edits = append(edits, xmlElementRemovalEdit(content, child))
				}
			}
			return edits, nil
		}
	}
	// Remove() without a key removes elements.
	if len(e.path) == 0 {
		return nil, errors.New("cannot remove the file root")
	}
	last := e.path[len(e.path)-1]
	if last.isIndex {
		return nil, errors.New("removing an XML element by index is positional and not idempotent; use RemoveValue, Truncate, or Ensure with the whole element")
	}
	if strings.HasPrefix(last.key, "@") || last.key == "#text" {
		return nil, fmt.Errorf("Remove() requires an element path; use Remove(%q) instead", last.key)
	}
	prefix := e.path[:len(e.path)-1]
	parents := xmlSelectElements(root, prefix)
	if len(parents) == 0 {
		if e.opts.requireSection {
			return nil, fmt.Errorf("XML element %q does not exist (RequireSection)", xmlPathLabel(prefix))
		}
		return nil, nil
	}
	var edits []xmlEdit
	found := false
	for _, parent := range parents {
		for _, child := range xmlChildElements(parent, last.key) {
			found = true
			edits = append(edits, xmlElementRemovalEdit(content, child))
		}
	}
	if !found && e.opts.requireSection {
		return nil, fmt.Errorf("XML element %q does not exist (RequireSection)", xmlPathLabel(e.path))
	}
	return edits, nil
}

// xmlRepeatedTargetPath validates that path selects an implicit array of
// repeated sibling elements: it must end in an element name.
func xmlRepeatedTargetPath(path []pathSegment, op string) (string, []pathSegment, error) {
	if len(path) == 0 {
		return "", nil, fmt.Errorf("%s requires a path ending in an element name", op)
	}
	last := path[len(path)-1]
	if last.isIndex {
		return "", nil, fmt.Errorf("%s requires a path ending in an element name (the repeated element), not an index", op)
	}
	if strings.HasPrefix(last.key, "@") {
		return "", nil, fmt.Errorf("%s requires an element path, not an attribute", op)
	}
	if last.key == "#text" {
		return "", nil, fmt.Errorf("%s requires an element path, not #text", op)
	}
	return last.key, path[:len(path)-1], nil
}

func xmlApplyRemoveValue(content string, root *xmlElement, e entry) ([]xmlEdit, error) {
	desired, err := xmlScalarForEntry(e.value)
	if err != nil {
		return nil, err
	}
	key, parentPath, err := xmlRepeatedTargetPath(e.path, "RemoveValue")
	if err != nil {
		return nil, err
	}
	parents := xmlSelectElements(root, parentPath)
	if len(parents) == 0 {
		if e.opts.requireSection {
			return nil, fmt.Errorf("XML element %q does not exist (RequireSection)", xmlPathLabel(parentPath))
		}
		return nil, nil
	}
	var edits []xmlEdit
	found := false
	for _, parent := range parents {
		for _, child := range xmlChildElements(parent, key) {
			found = true
			// Elements with child elements have complex content and are never
			// equal to a scalar value.
			if len(child.children) > 0 {
				continue
			}
			if xmlElementTextContent(child) == desired {
				edits = append(edits, xmlElementRemovalEdit(content, child))
			}
		}
	}
	if !found && e.opts.requireSection {
		return nil, fmt.Errorf("XML element %q does not exist (RequireSection)", xmlPathLabel(e.path))
	}
	return edits, nil
}

func xmlApplyTruncate(content string, root *xmlElement, e entry) ([]xmlEdit, error) {
	n, ok := e.value.(int)
	if !ok || n < 0 {
		return nil, errors.New("Truncate length must be a non-negative int")
	}
	key, parentPath, err := xmlRepeatedTargetPath(e.path, "Truncate")
	if err != nil {
		return nil, err
	}
	parents := xmlSelectElements(root, parentPath)
	if len(parents) == 0 {
		if e.opts.requireSection {
			return nil, fmt.Errorf("XML element %q does not exist (RequireSection)", xmlPathLabel(parentPath))
		}
		return nil, nil
	}
	var edits []xmlEdit
	found := false
	for _, parent := range parents {
		matches := xmlChildElements(parent, key)
		if len(matches) > 0 {
			found = true
		}
		if len(matches) > n {
			for _, child := range matches[n:] {
				edits = append(edits, xmlElementRemovalEdit(content, child))
			}
		}
	}
	if !found && e.opts.requireSection {
		return nil, fmt.Errorf("XML element %q does not exist (RequireSection)", xmlPathLabel(e.path))
	}
	return edits, nil
}

func xmlApplyOp(content string, root *xmlElement, e entry) ([]xmlEdit, error) {
	switch e.op {
	case opEnsure:
		return xmlApplyEnsure(content, root, e)
	case opEnsureValue:
		return xmlApplyEnsureValue(content, root, e)
	case opRemove:
		return xmlApplyRemove(content, root, e)
	case opRemoveValue:
		return xmlApplyRemoveValue(content, root, e)
	case opTruncate:
		return xmlApplyTruncate(content, root, e)
	default:
		return nil, fmt.Errorf("unsupported XML operation %s", opName(e.op))
	}
}

func xmlPathLabel(path []pathSegment) string {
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

// ---------------------------------------------------------------------------
// Entry and document application
// ---------------------------------------------------------------------------

func xmlSplitBOM(content string) (bom, body string) {
	if strings.HasPrefix(content, "\ufeff") {
		return "\ufeff", content[len("\ufeff"):]
	}
	return "", content
}

// applyXMLEntry applies one entry. content may be empty/whitespace-only (a new
// file); in that case Ensure/EnsureValue create a new document rooted at
// rootName, while Remove/RemoveValue/Truncate have nothing to remove.
func applyXMLEntry(content string, e entry, rootName string) (string, bool, error) {
	bom, body := xmlSplitBOM(content)
	if strings.TrimSpace(body) == "" {
		if e.op != opEnsure && e.op != opEnsureValue {
			if e.opts.requireSection {
				return "", false, fmt.Errorf("%s: XML document does not exist (RequireSection)", opName(e.op))
			}
			return content, false, nil
		}
		if rootName == "" {
			return "", false, errors.New("creating a new XML file requires a root element name; pass config.WithRootElement(\"name\")")
		}
		if !isXMLName(rootName) {
			return "", false, fmt.Errorf("invalid XML root element name %q", rootName)
		}
		base := bom + xmlDeclarationPrefix + "<" + rootName + "/>\n"
		doc, err := xmlParseDocument(base)
		if err != nil {
			return "", false, fmt.Errorf("internal error: generated XML root is invalid: %w", err)
		}
		edits, err := xmlApplyOp(base, doc.root, e)
		if err != nil {
			return "", false, err
		}
		updated := base
		if len(edits) > 0 {
			updated, err = xmlApplyEdits(base, edits)
			if err != nil {
				return "", false, err
			}
			if _, err := xmlParseDocument(updated); err != nil {
				return "", false, fmt.Errorf("resulting XML is invalid: %w", err)
			}
		}
		// The root document was created, even if the entry itself only ensured
		// the empty text value.
		return updated, true, nil
	}
	doc, err := xmlParseDocument(content)
	if err != nil {
		return "", false, err
	}
	edits, err := xmlApplyOp(content, doc.root, e)
	if err != nil {
		return "", false, err
	}
	if len(edits) == 0 {
		return content, false, nil
	}
	updated, err := xmlApplyEdits(content, edits)
	if err != nil {
		return "", false, err
	}
	if _, err := xmlParseDocument(updated); err != nil {
		return "", false, fmt.Errorf("resulting XML is invalid: %w", err)
	}
	return updated, true, nil
}

// applyXML applies entries in declaration order. The resulting document is
// validated before it is returned; on any error the original content is left
// untouched (the caller does not write).
func applyXML(content string, entries []entry) (string, bool, error) {
	rootName := ""
	for _, e := range entries {
		if e.rootName != "" {
			rootName = e.rootName
			break
		}
	}
	current := content
	changedAny := false
	for _, e := range entries {
		updated, changed, err := applyXMLEntry(current, e, rootName)
		if err != nil {
			return "", false, err
		}
		if changed {
			changedAny = true
			current = updated
		}
	}
	if changedAny {
		if _, err := xmlParseDocument(current); err != nil {
			return "", false, fmt.Errorf("resulting XML is invalid: %w", err)
		}
	}
	return current, changedAny, nil
}
