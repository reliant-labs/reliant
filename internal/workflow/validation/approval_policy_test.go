// Copyright (c) 2026 Reliant Labs
package validation

import (
	"testing"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

func TestWorkflowApprovalDeciderIsChecked(t *testing.T) {
	for name, tc := range map[string]struct {
		policy *reliantv1.WorkflowApprovalPolicy
		ok     bool
	}{
		"absent":     {nil, true},
		"end_user":   {&reliantv1.WorkflowApprovalPolicy{Decider: "end_user"}, true},
		"org_member": {&reliantv1.WorkflowApprovalPolicy{Decider: "org_member"}, true},
		"unknown":    {&reliantv1.WorkflowApprovalPolicy{Decider: "anyone"}, false},
		"empty":      {&reliantv1.WorkflowApprovalPolicy{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			result := StaticAnalysis(&reliantv1.Workflow{Name: "w", Approval: tc.policy}, nil)
			found := false
			for _, issue := range result.Errors() {
				if issue.Field == "approval.decider" {
					found = true
				}
			}
			require.Equal(t, !tc.ok, found)
		})
	}
}
