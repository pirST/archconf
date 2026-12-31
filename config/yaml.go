package config

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

func validateYAMLValue(v any) error {
	_, err := yaml.Marshal(v)
	return err
}

func applyYAML(content string, entries []entry) (string, bool, error) {
	current := content
	changedAny := false
	for _, e := range entries {
		updated, changed, err := applyYAMLEntry(current, e)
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

func applyYAMLEntry(content string, e entry) (string, bool, error) {
	var desired *yaml.Node
	if e.op == opEnsure || e.op == opEnsureValue {
		var err error
		desired, err = yamlNodeForValue(e.value)
		if err != nil {
			return "", false, fmt.Errorf("encoding YAML value: %w", err)
		}
	}

	hasContent := strings.TrimSpace(content) != ""
	var doc yaml.Node
	var root *yaml.Node
	if hasContent {
		if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
			return "", false, fmt.Errorf("parsing YAML: %w", err)
		}
		if len(doc.Content) > 0 {
			root = doc.Content[0]
		}
	}
	if root == nil {
		// Empty (or comment-only) content: start from an empty mapping. Writes
		// are skipped when the operation turns out to be a no-op.
		root = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{root}}
	} else if root.Kind != yaml.MappingNode {
		return "", false, errors.New("top-level YAML value must be a mapping")
	}

	var changed bool
	var err error
	switch e.op {
	case opEnsure:
		changed, err = yamlEnsureKeyPath(root, e.path, desired, e.value, e, false)
	case opEnsureValue:
		if len(e.path) == 0 {
			err = fmt.Errorf("%s requires a target path", opName(e.op))
			break
		}
		if e.path[len(e.path)-1].isIndex {
			changed, err = yamlEnsureValueIndex(root, e.path, desired, e.value, e)
		} else {
			changed, err = yamlEnsureKeyPath(root, e.path, desired, e.value, e, e.opts.requireSection)
		}
	case opRemove:
		changed, err = yamlRemove(root, e.path, e)
	case opRemoveValue:
		changed, err = yamlRemoveValue(root, e.path, e)
	case opTruncate:
		changed, err = yamlTruncate(root, e.path, e)
	default:
		err = fmt.Errorf("operation %s is not supported for YAML files", opName(e.op))
	}
	if err != nil {
		return "", false, err
	}
	if !changed {
		return content, false, nil
	}

	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(detectYAMLIndent(content))
	if err := enc.Encode(&doc); err != nil {
		_ = enc.Close()
		return "", false, fmt.Errorf("encoding YAML: %w", err)
	}
	if err := enc.Close(); err != nil {
		return "", false, fmt.Errorf("encoding YAML: %w", err)
	}
	text := out.String()
	if err := validateYAMLResult(text); err != nil {
		return "", false, err
	}
	return text, true, nil
}

// yamlEnsureKeyPath handles Ensure and EnsureValue entries whose final path
// segment is a mapping key. Intermediate missing containers are created unless
// RequireSection is set. requireTarget makes a missing final key an error; it is
// used by EnsureValue with RequireSection.
func yamlEnsureKeyPath(root *yaml.Node, path []pathSegment, desired *yaml.Node, desiredValue any, e entry, requireTarget bool) (bool, error) {
	if len(path) == 0 {
		return false, errors.New("Ensure requires a key")
	}
	if path[len(path)-1].isIndex {
		return false, errors.New("Ensure requires a key as the last path segment")
	}
	last := len(path) - 1
	parentPath := path[:last]
	targetKey := path[last].key
	cur := root
	for i, step := range parentPath {
		if step.isIndex {
			if cur.Kind != yaml.SequenceNode {
				return false, yamlKindMismatch(cur, parentPath[:i], "sequence")
			}
			if step.index < 0 {
				return false, fmt.Errorf("YAML sequence index must be non-negative, got %d", step.index)
			}
			switch {
			case step.index < len(cur.Content):
				cur = cur.Content[step.index]
			case step.index == len(cur.Content):
				if e.opts.requireSection {
					return false, fmt.Errorf("YAML sequence element %q does not exist (RequireSection)", yamlPathName(parentPath[:i+1]))
				}
				rest := yamlAppendSegments(parentPath[i+1:], path[last])
				child, err := yamlBuildBelow(rest, desired)
				if err != nil {
					return false, err
				}
				cur.Content = append(cur.Content, child)
				return true, nil
			default:
				return false, fmt.Errorf("YAML sequence %q has %d elements, cannot create index %d", yamlPathName(parentPath[:i]), len(cur.Content), step.index)
			}
			continue
		}
		if cur.Kind != yaml.MappingNode {
			return false, yamlKindMismatch(cur, parentPath[:i], "mapping")
		}
		idx := yamlFindKey(cur, step.key)
		if idx >= 0 {
			cur = cur.Content[idx+1]
			continue
		}
		if e.opts.requireSection {
			return false, fmt.Errorf("YAML mapping %q does not exist (RequireSection)", yamlPathName(parentPath[:i+1]))
		}
		rest := yamlAppendSegments(parentPath[i+1:], path[last])
		nested, err := yamlBuildBelow(rest, desired)
		if err != nil {
			return false, err
		}
		yamlInsertPair(cur, yamlKeyNode(step.key), nested, e.opts.sectionPosition)
		return true, nil
	}
	if cur.Kind != yaml.MappingNode {
		return false, yamlKindMismatch(cur, parentPath, "mapping")
	}
	return yamlEnsureMappingKey(cur, targetKey, desired, desiredValue, e, requireTarget, pathLabel(path))
}

// yamlEnsureValueIndex handles EnsureValue entries whose final path segment is a
// sequence index.
func yamlEnsureValueIndex(root *yaml.Node, path []pathSegment, desired *yaml.Node, desiredValue any, e entry) (bool, error) {
	last := len(path) - 1
	finalStep := path[last]
	parentPath := path[:last]
	cur := root
	for i, step := range parentPath {
		if step.isIndex {
			if cur.Kind != yaml.SequenceNode {
				return false, yamlKindMismatch(cur, parentPath[:i], "sequence")
			}
			if step.index < 0 {
				return false, fmt.Errorf("YAML sequence index must be non-negative, got %d", step.index)
			}
			switch {
			case step.index < len(cur.Content):
				cur = cur.Content[step.index]
			case step.index == len(cur.Content):
				if e.opts.requireSection {
					return false, fmt.Errorf("YAML sequence element %q does not exist (RequireSection)", yamlPathName(parentPath[:i+1]))
				}
				rest := yamlAppendSegments(parentPath[i+1:], finalStep)
				child, err := yamlBuildBelow(rest, desired)
				if err != nil {
					return false, err
				}
				cur.Content = append(cur.Content, child)
				return true, nil
			default:
				return false, fmt.Errorf("YAML sequence %q has %d elements, cannot create index %d", yamlPathName(parentPath[:i]), len(cur.Content), step.index)
			}
			continue
		}
		if cur.Kind != yaml.MappingNode {
			return false, yamlKindMismatch(cur, parentPath[:i], "mapping")
		}
		idx := yamlFindKey(cur, step.key)
		if idx >= 0 {
			cur = cur.Content[idx+1]
			continue
		}
		if e.opts.requireSection {
			return false, fmt.Errorf("YAML mapping %q does not exist (RequireSection)", yamlPathName(parentPath[:i+1]))
		}
		rest := yamlAppendSegments(parentPath[i+1:], finalStep)
		nested, err := yamlBuildBelow(rest, desired)
		if err != nil {
			return false, err
		}
		yamlInsertPair(cur, yamlKeyNode(step.key), nested, e.opts.sectionPosition)
		return true, nil
	}
	if cur.Kind != yaml.SequenceNode {
		return false, yamlKindMismatch(cur, parentPath, "sequence")
	}
	if finalStep.index < 0 {
		return false, fmt.Errorf("YAML sequence index must be non-negative, got %d", finalStep.index)
	}
	switch {
	case finalStep.index < len(cur.Content):
		existing := cur.Content[finalStep.index]
		if e.opts.onlyIfMissing {
			return false, nil
		}
		if yamlValuesEqual(existing, desiredValue) {
			return false, nil
		}
		yamlReplaceNode(existing, desired)
		return true, nil
	case finalStep.index == len(cur.Content):
		if e.opts.requireSection {
			return false, fmt.Errorf("YAML path %q does not exist (RequireSection)", pathLabel(path))
		}
		cur.Content = append(cur.Content, desired)
		return true, nil
	default:
		return false, fmt.Errorf("YAML sequence %q has %d elements, cannot access index %d", yamlPathName(parentPath), len(cur.Content), finalStep.index)
	}
}

func yamlEnsureMappingKey(mapping *yaml.Node, key string, desired *yaml.Node, desiredValue any, e entry, requireTarget bool, targetLabel string) (bool, error) {
	if idx := yamlFindKey(mapping, key); idx >= 0 {
		if e.opts.onlyIfMissing {
			return false, nil
		}
		existing := mapping.Content[idx+1]
		if yamlValuesEqual(existing, desiredValue) {
			return false, nil
		}
		yamlReplaceNode(existing, desired)
		return true, nil
	}
	if requireTarget {
		return false, fmt.Errorf("YAML path %q does not exist (RequireSection)", targetLabel)
	}
	yamlInsertPair(mapping, yamlKeyNode(key), desired, e.opts.position)
	return true, nil
}

// yamlRemove removes a mapping entry. For Remove(key) (e.key != "") the missing
// final key is a no-op; for Remove() (e.key == "") RequireSection makes the
// missing target an error.
func yamlRemove(root *yaml.Node, path []pathSegment, e entry) (bool, error) {
	if len(path) == 0 {
		return false, errors.New("cannot remove the file root")
	}
	if path[len(path)-1].isIndex {
		return false, errors.New("removing an array element by index is positional and not idempotent; use RemoveValue, Truncate, or Ensure with the whole array")
	}
	parentPath := path[:len(path)-1]
	targetKey := path[len(path)-1].key
	parent, err := yamlLookup(root, parentPath)
	if err != nil {
		if errors.Is(err, errYAMLNotFound) {
			if e.opts.requireSection {
				return false, fmt.Errorf("YAML path %q does not exist (RequireSection)", yamlPathName(parentPath))
			}
			return false, nil
		}
		return false, err
	}
	if parent.Kind != yaml.MappingNode {
		return false, yamlKindMismatch(parent, parentPath, "mapping")
	}
	idx := yamlFindKey(parent, targetKey)
	if idx < 0 {
		if e.key == "" && e.opts.requireSection {
			return false, fmt.Errorf("YAML path %q does not exist (RequireSection)", pathLabel(path))
		}
		return false, nil
	}
	parent.Content = append(parent.Content[:idx], parent.Content[idx+2:]...)
	return true, nil
}

func yamlRemoveValue(root *yaml.Node, path []pathSegment, e entry) (bool, error) {
	seq, err := yamlSequenceTarget(root, path, e)
	if err != nil || seq == nil {
		return false, err
	}
	kept := make([]*yaml.Node, 0, len(seq.Content))
	changed := false
	for _, elem := range seq.Content {
		if yamlValuesEqual(elem, e.value) {
			changed = true
			continue
		}
		kept = append(kept, elem)
	}
	if changed {
		seq.Content = kept
	}
	return changed, nil
}

func yamlTruncate(root *yaml.Node, path []pathSegment, e entry) (bool, error) {
	seq, err := yamlSequenceTarget(root, path, e)
	if err != nil || seq == nil {
		return false, err
	}
	n, ok := e.value.(int)
	if !ok || n < 0 {
		return false, fmt.Errorf("Truncate length must be a non-negative int, got %v", e.value)
	}
	if len(seq.Content) <= n {
		return false, nil
	}
	seq.Content = append([]*yaml.Node(nil), seq.Content[:n]...)
	return true, nil
}

// yamlSequenceTarget resolves path to an existing sequence node. A missing
// target is reported as (nil, nil) unless RequireSection is set.
func yamlSequenceTarget(root *yaml.Node, path []pathSegment, e entry) (*yaml.Node, error) {
	if len(path) == 0 {
		return nil, fmt.Errorf("%s requires a target path", opName(e.op))
	}
	target, err := yamlLookup(root, path)
	if err != nil {
		if errors.Is(err, errYAMLNotFound) {
			if e.opts.requireSection {
				return nil, fmt.Errorf("YAML path %q does not exist (RequireSection)", pathLabel(path))
			}
			return nil, nil
		}
		return nil, err
	}
	if target.Kind != yaml.SequenceNode {
		return nil, yamlKindMismatch(target, path, "sequence")
	}
	return target, nil
}

var errYAMLNotFound = errors.New("YAML path not found")

// yamlLookup resolves path from root without creating anything. Missing path
// segments return an error wrapping errYAMLNotFound; kind mismatches return a
// descriptive error.
func yamlLookup(root *yaml.Node, path []pathSegment) (*yaml.Node, error) {
	cur := root
	for i, step := range path {
		prefix := path[:i]
		if step.isIndex {
			if cur.Kind != yaml.SequenceNode {
				return nil, yamlKindMismatch(cur, prefix, "sequence")
			}
			if step.index < 0 || step.index >= len(cur.Content) {
				return nil, fmt.Errorf("%w: YAML sequence %q has no element at index %d", errYAMLNotFound, yamlPathName(prefix), step.index)
			}
			cur = cur.Content[step.index]
			continue
		}
		if cur.Kind != yaml.MappingNode {
			return nil, yamlKindMismatch(cur, prefix, "mapping")
		}
		idx := yamlFindKey(cur, step.key)
		if idx < 0 {
			return nil, fmt.Errorf("%w: YAML key %q is missing under %q", errYAMLNotFound, step.key, yamlPathName(prefix))
		}
		cur = cur.Content[idx+1]
	}
	return cur, nil
}

// yamlBuildBelow builds the container structure for the path steps that follow
// a missing (or appended) node, ending in value. Mappings are created for key
// steps and sequences for index steps; a newly created sequence can only
// address index 0.
func yamlBuildBelow(segments []pathSegment, value *yaml.Node) (*yaml.Node, error) {
	if len(segments) == 0 {
		return value, nil
	}
	step := segments[0]
	if step.isIndex {
		if step.index != 0 {
			return nil, fmt.Errorf("cannot create YAML sequence element at index %d in a new sequence: only index 0 can be created", step.index)
		}
		child, err := yamlBuildBelow(segments[1:], value)
		if err != nil {
			return nil, err
		}
		return &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{child}}, nil
	}
	child, err := yamlBuildBelow(segments[1:], value)
	if err != nil {
		return nil, err
	}
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{yamlKeyNode(step.key), child}}, nil
}

func yamlAppendSegments(prefix []pathSegment, extra ...pathSegment) []pathSegment {
	out := make([]pathSegment, 0, len(prefix)+len(extra))
	out = append(out, prefix...)
	out = append(out, extra...)
	return out
}

func yamlReplaceNode(existing, desired *yaml.Node) {
	head, line, foot, anchor := existing.HeadComment, existing.LineComment, existing.FootComment, existing.Anchor
	*existing = *desired
	existing.HeadComment, existing.LineComment, existing.FootComment, existing.Anchor = head, line, foot, anchor
}

func yamlKindMismatch(node *yaml.Node, path []pathSegment, want string) error {
	return fmt.Errorf("YAML path %q is not a %s (found %s)", yamlPathName(path), want, yamlKindName(node.Kind))
}

func yamlKindName(kind yaml.Kind) string {
	switch kind {
	case yaml.DocumentNode:
		return "document"
	case yaml.SequenceNode:
		return "sequence"
	case yaml.MappingNode:
		return "mapping"
	case yaml.ScalarNode:
		return "scalar"
	case yaml.AliasNode:
		return "alias"
	default:
		return "node"
	}
}

func yamlPathName(path []pathSegment) string {
	if len(path) == 0 {
		return "<root>"
	}
	return pathLabel(path)
}

func yamlFindKey(mapping *yaml.Node, key string) int {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		k := mapping.Content[i]
		if k.Kind == yaml.ScalarNode && k.Value == key {
			return i
		}
	}
	return -1
}

func yamlInsertPair(mapping *yaml.Node, key, value *yaml.Node, pos position) {
	pair := []*yaml.Node{key, value}
	if pos == positionBeginning {
		mapping.Content = append(pair, mapping.Content...)
	} else {
		mapping.Content = append(mapping.Content, pair...)
	}
}

func yamlKeyNode(key string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}
}

func yamlNodeForValue(v any) (*yaml.Node, error) {
	data, err := yaml.Marshal(v)
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}, nil
	}
	return doc.Content[0], nil
}

func yamlValuesEqual(node *yaml.Node, desired any) bool {
	var existing any
	if err := node.Decode(&existing); err != nil {
		return false
	}
	data, err := yaml.Marshal(desired)
	if err != nil {
		return false
	}
	var wanted any
	if err := yaml.Unmarshal(data, &wanted); err != nil {
		return false
	}
	return reflect.DeepEqual(existing, wanted)
}

func detectYAMLIndent(content string) int {
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		if trimmed == "" || len(trimmed) == len(line) {
			continue
		}
		n := len(line) - len(trimmed)
		if n >= 2 && n <= 8 {
			return n
		}
	}
	return 2
}

func validateYAMLResult(content string) error {
	var v any
	if err := yaml.Unmarshal([]byte(content), &v); err != nil {
		return fmt.Errorf("resulting YAML is invalid: %w", err)
	}
	return nil
}
