// Copyright (c) 2026 Reliant Labs
package validation

import (
	"testing"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

func TestWorkflowMemoryPolicyIsChecked(t *testing.T) {
	for name, tc := range map[string]struct {
		memory *reliantv1.WorkflowMemory
		ok     bool
	}{
		"absent":              {nil, true},
		"shorthand":           {&reliantv1.WorkflowMemory{Namespace: "gtm"}, true},
		"strict isolation":    {&reliantv1.WorkflowMemory{Read: []string{"gtm"}, Write: "gtm"}, true},
		"custom namespace":    {&reliantv1.WorkflowMemory{Namespace: "my-team"}, true},
		"empty":               {&reliantv1.WorkflowMemory{}, false},
		"bad name":            {&reliantv1.WorkflowMemory{Namespace: "GTM"}, false},
		"write not in read":   {&reliantv1.WorkflowMemory{Read: []string{"general"}, Write: "gtm"}, false},
		"namespace and write": {&reliantv1.WorkflowMemory{Namespace: "gtm", Write: "seo"}, false},
		"read named twice":    {&reliantv1.WorkflowMemory{Read: []string{"gtm", "gtm"}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			result := StaticAnalysis(&reliantv1.Workflow{Name: "w", Memory: tc.memory}, nil)
			found := false
			for _, issue := range result.Errors() {
				if issue.Field == "memory" {
					found = true
				}
			}
			require.Equal(t, !tc.ok, found)
		})
	}
}

func TestWorkflowMemoryOnAnInlineBodyIsAnError(t *testing.T) {
	for _, node := range []*reliantv1.Node{
		{Id: "sub", Type: "workflow", Args: &reliantv1.Node_Workflow{Workflow: &reliantv1.SubWorkflowArgs{Inline: &reliantv1.Workflow{Memory: &reliantv1.WorkflowMemory{Namespace: "gtm"}}}}},
		{Id: "each", Type: "loop", Args: &reliantv1.Node_Loop{Loop: &reliantv1.LoopArgs{Inline: &reliantv1.Workflow{Memory: &reliantv1.WorkflowMemory{Namespace: "gtm"}}}}},
	} {
		result := StaticAnalysis(&reliantv1.Workflow{Name: "w", Nodes: []*reliantv1.Node{node}}, nil)
		found := false
		for _, issue := range result.Errors() {
			if issue.Field == "inline.memory" {
				found = true
			}
		}
		require.True(t, found, node.GetId())
	}
}
