// Copyright (c) 2026 Reliant Labs
package wfyaml

import (
	"fmt"

	"gopkg.in/yaml.v3"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// unmarshalWorkflowApproval reads `approval: {decider: end_user|org_member}`:
// who may decide the run's approvals (Reliant Engine §4.4). Which values
// exist is validation's call, so a proto caller is held to the same list;
// this reads its shape.
func unmarshalWorkflowApproval(node *yaml.Node) (*reliantv1.WorkflowApprovalPolicy, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("approval must be a mapping, e.g. {decider: org_member}")
	}
	policy := &reliantv1.WorkflowApprovalPolicy{}
	seen := map[string]bool{}
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
			return nil, fmt.Errorf("approval field names must be strings")
		}
		name := key.Value
		if seen[name] {
			return nil, fmt.Errorf("approval.%s is set twice", name)
		}
		seen[name] = true
		switch name {
		case "decider":
			if value.Kind != yaml.ScalarNode || value.Tag != "!!str" || value.Value == "" {
				return nil, fmt.Errorf("approval.decider must be end_user or org_member")
			}
			policy.Decider = value.Value
		default:
			return nil, fmt.Errorf("unknown field approval.%s (the only field is decider)", name)
		}
	}
	return policy, nil
}

func marshalWorkflowApproval(policy *reliantv1.WorkflowApprovalPolicy) *yaml.Node {
	if policy == nil {
		return nil
	}
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if policy.GetDecider() != "" {
		m.Content = append(m.Content, scalarNode("decider", ""), scalarNode(policy.GetDecider(), ""))
	}
	return m
}
