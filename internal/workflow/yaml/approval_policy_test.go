// Copyright (c) 2026 Reliant Labs
package wfyaml

import (
	"testing"

	"github.com/stretchr/testify/require"
)

const approvalPolicyNodes = "\nnodes:\n- id: a\n  type: save_message\n  args: {role: assistant, content: hi}\n"

func TestWorkflowApprovalPolicyRoundTrip(t *testing.T) {
	wf, err := ParseWorkflow([]byte("name: w\nentry: [a]\napproval:\n  decider: org_member" + approvalPolicyNodes))
	require.NoError(t, err)
	require.Equal(t, "org_member", wf.GetApproval().GetDecider())
	out, err := MarshalWorkflow(wf)
	require.NoError(t, err)
	require.Contains(t, string(out), "decider: org_member")
	again, err := ParseWorkflow(out)
	require.NoError(t, err)
	require.Equal(t, "org_member", again.GetApproval().GetDecider())

	none, err := ParseWorkflow([]byte("name: w\nentry: [a]" + approvalPolicyNodes))
	require.NoError(t, err)
	require.Nil(t, none.GetApproval(), "absent is today's rules")
	out, err = MarshalWorkflow(none)
	require.NoError(t, err)
	require.NotContains(t, string(out), "approval:")
}

// A malformed `approval:` is a parse error, never ignored: the same as any
// unknown key, which is also what a parser that predates `approval:` answers.
func TestWorkflowApprovalPolicyRejectsBadShapes(t *testing.T) {
	for _, bad := range []string{
		"approval: org_member",
		"approval: {decider: ''}",
		"approval: {decider: [org_member]}",
		"approval: {who: org_member}",
		"approval: {decider: org_member, decider: end_user}",
	} {
		_, err := ParseWorkflow([]byte("name: w\nentry: [a]\n" + bad + approvalPolicyNodes))
		require.Error(t, err, bad)
	}
}
