// Copyright (c) 2026 Reliant Labs
package wfyaml

import (
	"fmt"

	"gopkg.in/yaml.v3"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// unmarshalWorkflowMemory reads `memory: {namespace, read, write}`, the
// namespaces of the person's memory the workflow's runs draw on and file into
// (MEMORY_DESIGN.md §3.6). Whether the names are valid and read contains
// write is validation's call, so a proto caller is held to the same rules;
// this reads its shape.
func unmarshalWorkflowMemory(node *yaml.Node) (*reliantv1.WorkflowMemory, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("memory must be a mapping, e.g. {namespace: gtm}")
	}
	m := &reliantv1.WorkflowMemory{}
	seen := map[string]bool{}
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
			return nil, fmt.Errorf("memory field names must be strings")
		}
		name := key.Value
		if seen[name] {
			return nil, fmt.Errorf("memory.%s is set twice", name)
		}
		seen[name] = true
		switch name {
		case "namespace", "write":
			if value.Kind != yaml.ScalarNode || value.Tag != "!!str" || value.Value == "" {
				return nil, fmt.Errorf("memory.%s must be a namespace name, e.g. gtm", name)
			}
			if name == "namespace" {
				m.Namespace = value.Value
			} else {
				m.Write = value.Value
			}
		case "read":
			if value.Kind != yaml.SequenceNode {
				return nil, fmt.Errorf("memory.read must be a list of namespace names, e.g. [gtm, general]")
			}
			for _, item := range value.Content {
				if item.Kind != yaml.ScalarNode || item.Tag != "!!str" || item.Value == "" {
					return nil, fmt.Errorf("memory.read must be a list of namespace names, e.g. [gtm, general]")
				}
				m.Read = append(m.Read, item.Value)
			}
		default:
			return nil, fmt.Errorf("unknown field memory.%s (the fields are namespace, read and write)", name)
		}
	}
	return m, nil
}

func marshalWorkflowMemory(m *reliantv1.WorkflowMemory) *yaml.Node {
	if m == nil {
		return nil
	}
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if m.GetNamespace() != "" {
		out.Content = append(out.Content, scalarNode("namespace", ""), scalarNode(m.GetNamespace(), ""))
	}
	if len(m.GetRead()) > 0 {
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
		for _, ns := range m.GetRead() {
			seq.Content = append(seq.Content, scalarNode(ns, ""))
		}
		out.Content = append(out.Content, scalarNode("read", ""), seq)
	}
	if m.GetWrite() != "" {
		out.Content = append(out.Content, scalarNode("write", ""), scalarNode(m.GetWrite(), ""))
	}
	return out
}
