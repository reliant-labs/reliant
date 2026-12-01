// Copyright (c) 2025 Reliant Labs
package wfyaml

import (
	"fmt"
	"math"
	"strconv"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"gopkg.in/yaml.v3"
)

// placementPriorityHint is the shape placement.priority takes, for errors.
const placementPriorityHint = "an integer (e.g. 10) or a CEL expression over trigger yielding one, e.g. \"'urgent' in trigger.payload.labels ? 10 : 0\""

// unmarshalWorkflowPlacement parses `placement: {priority: <int | CEL>}`
// (reliant#4091). An integer literal is stored in its canonical decimal
// spelling and must fit an int32; a string is a CEL expression, compiled by
// validation.
func unmarshalWorkflowPlacement(node *yaml.Node) (*reliantv1.WorkflowPlacement, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("placement must be a mapping with priority")
	}
	placement := &reliantv1.WorkflowPlacement{}
	seen := map[string]bool{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		name, value := node.Content[i].Value, node.Content[i+1]
		if seen[name] {
			return nil, fmt.Errorf("placement.%s is set twice", name)
		}
		seen[name] = true
		switch name {
		case "priority":
			priority, err := unmarshalPlacementPriority(value)
			if err != nil {
				return nil, err
			}
			placement.Priority = priority
		default:
			return nil, unknownField(name, "unknown placement field %q (priority)", name)
		}
	}
	if !seen["priority"] {
		return nil, fmt.Errorf("placement requires priority: %s", placementPriorityHint)
	}
	return placement, nil
}

func unmarshalPlacementPriority(value *yaml.Node) (string, error) {
	if value.Kind != yaml.ScalarNode {
		return "", fmt.Errorf("placement.priority must be %s", placementPriorityHint)
	}
	switch value.Tag {
	case "!!int":
		n, err := strconv.ParseInt(value.Value, 10, 32)
		if err != nil {
			return "", fmt.Errorf("placement.priority must be a decimal integer between %d and %d, not %s", math.MinInt32, math.MaxInt32, value.Value)
		}
		return strconv.FormatInt(n, 10), nil
	case "!!str":
		if value.Value == "" {
			return "", fmt.Errorf("placement.priority must be %s", placementPriorityHint)
		}
		return value.Value, nil
	}
	return "", fmt.Errorf("placement.priority must be %s", placementPriorityHint)
}

// marshalWorkflowPlacement is the inverse of unmarshalWorkflowPlacement: a
// priority that is an integer literal is emitted as one, anything else as the
// CEL string it is.
func marshalWorkflowPlacement(placement *reliantv1.WorkflowPlacement) (*yaml.Node, error) {
	if placement.GetPriority() == "" {
		return nil, fmt.Errorf("placement requires priority: %s", placementPriorityHint)
	}
	tag := "!!str"
	if _, err := strconv.ParseInt(placement.GetPriority(), 10, 32); err == nil {
		tag = "!!int"
	}
	node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	node.Content = append(node.Content, scalarNode("priority", ""), scalarNode(placement.GetPriority(), tag))
	return node, nil
}
