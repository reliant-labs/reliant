// Copyright (c) 2025 Reliant Labs
package validation

import (
	"testing"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/stretchr/testify/require"
)

func TestWorkflowPlacementPriorityForProtoCallers(t *testing.T) {
	for _, tc := range []struct {
		name     string
		priority string
		ok       bool
	}{
		{"literal", "10", true},
		{"negative literal", "-3", true},
		{"int32 max", "2147483647", true},
		{"out of int32 range", "2147483648", false},
		{"expression", "'main-red:fix' in trigger.payload.labels ? 10 : 0", true},
		{"not numeric", "'high'", false},
		{"does not compile", "trigger.payload.", false},
		{"template", "{{ 1 }}", false},
		{"empty", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := StaticAnalysis(&reliantv1.Workflow{Name: "placed", Placement: &reliantv1.WorkflowPlacement{Priority: tc.priority}}, nil)
			found := false
			for _, issue := range result.Errors() {
				if issue.Field == "placement.priority" {
					found = true
				}
			}
			require.Equal(t, !tc.ok, found, "errors: %v", result.Errors())
		})
	}
}
