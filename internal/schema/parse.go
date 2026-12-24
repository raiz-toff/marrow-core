package schema

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	maxYAMLBytes    = 1 << 20
	maxYAMLDepth    = 32
	maxYAMLNodes    = 20000
	maxYAMLAliases  = 16
	maxYAMLExpanded = 1024
)

var (
	apiVersionLineRe  = regexp.MustCompile(`(?m)^\s*api_version:\s*["']?([^\s"'#]+)`)
	allowedUIHintKeys = map[string]bool{
		"display_field": true, "list_columns": true, "field_sections": true,
		"status_mapping": true, "unit_suffix": true, "default_sort": true,
	}
)

func decodeYAMLStrict(fileLabel string, raw []byte, out any, checkUIHints bool) []Diagnostic {
	if len(raw) > maxYAMLBytes {
		return []Diagnostic{newError("YAML_SIZE_LIMIT_EXCEEDED", fileLabel, "yaml_parse",
			fmt.Sprintf("YAML file has %d bytes; limit is %d.", len(raw), maxYAMLBytes),
			"Reduce manifest size to at most 1 MiB.", map[string]any{"bytes": len(raw), "max_bytes": maxYAMLBytes})}
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return []Diagnostic{newError("YAML_SYNTAX_ERROR", fileLabel, "yaml_parse",
			fmt.Sprintf("YAML parse failed: %s.", err.Error()), "Fix YAML syntax errors.", nil)}
	}
	if diags := inspectYAMLNodeLimits(fileLabel, &doc); len(diags) > 0 {
		return diags
	}
	var diags []Diagnostic
	if checkUIHints {
		diags = append(diags, inspectUIHintKeys(fileLabel, &doc)...)
	}
	hasUIHintErr := len(diags) > 0
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		msg := err.Error()
		if hasUIHintErr && strings.Contains(msg, "not found in type schema.uiHintsSpec") {
			return diags
		}
		diags = append(diags, newError("MANIFEST_UNKNOWN_FIELD", fileLabel, "schema_manifest",
			fmt.Sprintf("Strict YAML decode failed: %s.", msg), "Remove unknown keys or fix field types.", nil))
	}
	return diags
}

func inspectYAMLNodeLimits(fileLabel string, root *yaml.Node) []Diagnostic {
	limitErr := func(msg, hint string, w map[string]any) *Diagnostic {
		d := newError("YAML_ALIAS_BOMB", fileLabel, "yaml_parse", msg, hint, w)
		return &d
	}
	nodes, aliases := 0, 0
	var walk func(n *yaml.Node, depth int) *Diagnostic
	walk = func(n *yaml.Node, depth int) *Diagnostic {
		if n == nil {
			return nil
		}
		if depth > maxYAMLDepth {
			return limitErr(fmt.Sprintf("YAML nesting depth exceeds %d.", maxYAMLDepth), "Flatten nested YAML structures.", map[string]any{"max_depth": maxYAMLDepth})
		}
		if nodes++; nodes > maxYAMLNodes {
			return limitErr(fmt.Sprintf("YAML node count exceeds %d.", maxYAMLNodes), "Simplify the YAML document.", map[string]any{"max_nodes": maxYAMLNodes})
		}
		if n.Kind == yaml.AliasNode {
			if aliases++; aliases > maxYAMLAliases {
				return limitErr(fmt.Sprintf("YAML alias count exceeds %d.", maxYAMLAliases), "Replace repeated anchors with explicit values.", map[string]any{"max_aliases": maxYAMLAliases})
			}
		}
		for _, child := range n.Content {
			if d := walk(child, depth+1); d != nil {
				return d
			}
		}
		return nil
	}
	if d := walk(root, 0); d != nil {
		return []Diagnostic{*d}
	}
	if aliases == 0 {
		return nil
	}
	expanded := 0
	var expand func(n *yaml.Node, depth int) bool
	expand = func(n *yaml.Node, depth int) bool {
		if n == nil {
			return true
		}
		if expanded++; expanded > maxYAMLExpanded || depth > maxYAMLDepth {
			return false
		}
		if n.Kind == yaml.AliasNode && n.Alias != nil {
			return expand(n.Alias, depth+1)
		}
		for _, child := range n.Content {
			if !expand(child, depth+1) {
				return false
			}
		}
		return true
	}
	if !expand(root, 0) {
		return []Diagnostic{*limitErr(fmt.Sprintf("Expanded YAML alias tree exceeds %d nodes.", maxYAMLExpanded), "Remove nested YAML anchors and aliases.", map[string]any{"max_expanded_nodes": maxYAMLExpanded})}
	}
	return nil
}

func inspectUIHintKeys(fileLabel string, doc *yaml.Node) []Diagnostic {
	if doc == nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	kindsNode := mapValue(doc.Content[0], "schema_kinds")
	if kindsNode == nil || kindsNode.Kind != yaml.SequenceNode {
		return nil
	}
	var diags []Diagnostic
	for i, kindNode := range kindsNode.Content {
		if kindNode.Kind != yaml.MappingNode {
			continue
		}
		hintsNode := mapValue(kindNode, "ui_hints")
		if hintsNode == nil || hintsNode.Kind != yaml.MappingNode {
			continue
		}
		for j := 0; j+1 < len(hintsNode.Content); j += 2 {
			key := hintsNode.Content[j].Value
			if !allowedUIHintKeys[key] {
				diags = append(diags, newError("UNKNOWN_UI_HINT_KEY",
					fmt.Sprintf("%s:schema_kinds[%d].ui_hints.%s", fileLabel, i, key), "ui_hints",
					fmt.Sprintf("Key %q is not in the closed 6-key ui_hints schema.", key),
					"Use only display_field, list_columns, field_sections, status_mapping, unit_suffix, or default_sort.",
					map[string]any{"key": key}))
			}
		}
	}
	return diags
}

func mapValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func peekAPIVersion(raw []byte) string {
	if len(raw) > maxYAMLBytes {
		return ""
	}
	if m := apiVersionLineRe.FindSubmatch(raw); len(m) >= 2 {
		return string(m[1])
	}
	return ""
}
