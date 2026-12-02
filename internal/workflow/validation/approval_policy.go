// Copyright (c) 2026 Reliant Labs
package validation

import (
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// approvalDeciders are the values of a workflow's `approval.decider`
// (db.ApprovalDeciderEndUser, db.ApprovalDeciderOrgMember).
var approvalDeciders = map[string]bool{"end_user": true, "org_member": true}

// validateApprovalPolicy checks the declared `approval:`: a known decider.
// The YAML parser reads its shape; this holds proto and builder callers to
// the same values.
func validateApprovalPolicy(wf *reliantv1.Workflow, result *Result) {
	p := wf.GetApproval()
	if p == nil {
		return
	}
	if !approvalDeciders[p.GetDecider()] {
		result.AddErrorWithSuggestion(CategoryStructure, nil, "approval.decider",
			"unknown approval decider "+quote(p.GetDecider()),
			"approval.decider is end_user (the default) or org_member")
	}
}
