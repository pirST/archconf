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
	desired, err := yamlNodeForValue(e.value)
	if err != nil {
		return "", false, fmt.Errorf("encoding YAML value: %w", err)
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
		if len(e.section) > 0 && e.opts.requireSection {
			return "", false, fmt.Errorf("YAML mapping %q does not exist (RequireSection)", strings.Join(e.section, "."))
		}
		root = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{root}}
		hasContent = false
	} else if root.Kind != yaml.MappingNode {
		return "", false, errors.New("top-level YAML value must be a mapping")
	}

	changed, err := yamlEnsure(root, e.section, e.key, desired, e.value, e)
	if err != nil {
		return "", false, err
	}
	if !changed && hasContent {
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

func yamlEnsure(mapping *yaml.Node, section []string, key string, desired *yaml.Node, desiredValue any, e entry) (bool, error) {
	if mapping.Kind != yaml.MappingNode {
		return false, fmt.Errorf("YAML path %q is not a mapping", strings.Join(e.section[:len(e.section)-len(section)], "."))
	}
	if len(section) == 0 {
		return yamlEnsureKey(mapping, key, desired, desiredValue, e)
	}
	seg := section[0]
	if idx := yamlFindKey(mapping, seg); idx >= 0 {
		child := mapping.Content[idx+1]
		if child.Kind != yaml.MappingNode {
			return false, fmt.Errorf("YAML key %q at %q is not a mapping", seg, strings.Join(e.section[:len(e.section)-len(section)], "."))
		}
		return yamlEnsure(child, section[1:], key, desired, desiredValue, e)
	}
	if e.opts.requireSection {
		return false, fmt.Errorf("YAML mapping %q does not exist (RequireSection)", strings.Join(e.section[:len(e.section)-len(section)+1], "."))
	}
	nested := yamlNestedMapping(section[1:], key, desired)
	yamlInsertPair(mapping, yamlKeyNode(seg), nested, e.opts.sectionPosition)
	return true, nil
}

func yamlEnsureKey(mapping *yaml.Node, key string, desired *yaml.Node, desiredValue any, e entry) (bool, error) {
	if idx := yamlFindKey(mapping, key); idx >= 0 {
		if e.opts.onlyIfMissing {
			return false, nil
		}
		existing := mapping.Content[idx+1]
		if yamlValuesEqual(existing, desiredValue) {
			return false, nil
		}
		head, line, foot, anchor := existing.HeadComment, existing.LineComment, existing.FootComment, existing.Anchor
		*existing = *desired
		existing.HeadComment, existing.LineComment, existing.FootComment, existing.Anchor = head, line, foot, anchor
		return true, nil
	}
	yamlInsertPair(mapping, yamlKeyNode(key), desired, e.opts.position)
	return true, nil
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

func yamlNestedMapping(section []string, key string, value *yaml.Node) *yaml.Node {
	mapping := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if len(section) == 0 {
		mapping.Content = []*yaml.Node{yamlKeyNode(key), value}
	} else {
		mapping.Content = []*yaml.Node{yamlKeyNode(section[0]), yamlNestedMapping(section[1:], key, value)}
	}
	return mapping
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
