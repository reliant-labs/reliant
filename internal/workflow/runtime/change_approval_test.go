// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

func changeCall(id string) *pb.ToolCallMsg {
	return &pb.ToolCallMsg{Id: id, Name: names.ToolManageChange, Input: `{"action":"launch","change_id":"chg-1","percent":25}`}
}

// runChangeCards runs one turn's manage_change calls through their cards;
// with card set, each preview carries it (a protected environment).
func runChangeCards(t *testing.T, calls []*pb.ToolCallMsg, card *core.ChangeApprovalCard, answer map[string]map[string]interface{}) ([]map[string]interface{}, types.RuntimeContext) {
	t.Helper()
	return runCardsWith(t, names.ToolManageChange, calls, answer, func(in types.AutomationApprovalInput) types.AutomationApprovalPreview {
		return types.AutomationApprovalPreview{Hash: "hash-" + in.ToolCallID, Title: "Launch experiment new-checkout in prod to 25% of users?", ChangeApproval: card}
	})
}

// A protected environment's manage_change card records what the Reliant app
// asks the control plane to grant, and approving it with the grant hands the
// call the grant's id beside the approved hash.
func TestChangeApprovalCardApprovedWithAGrant(t *testing.T) {
	card := &core.ChangeApprovalCard{ChangeID: "chg-1", Action: "launch", ExpectedRevision: 7, PercentBP: 2500}
	creates, executed := runChangeCards(t, []*pb.ToolCallMsg{changeCall("a"), changeCall("b")}, card, map[string]map[string]interface{}{
		"a": {"status": "approved", "change_approval_grant_id": "grant-a"},
		"b": {"status": "approved"},
	})
	require.Len(t, creates, 2)
	for _, c := range creates {
		got, err := json.Marshal(c["change_approval"])
		require.NoError(t, err)
		require.JSONEq(t, `{"change_id":"chg-1","action":"launch","expected_revision":7,"percent_bp":2500}`, string(got), "the card records what to grant")
	}
	require.Equal(t, map[string]string{"a": "hash-a", "b": "hash-b"}, executed.ActivationApprovals)
	require.Equal(t, map[string]string{"a": "grant-a"}, executed.ChangeApprovalGrants, "only the card approved with a grant hands one on")
}

// A card without the Forge Change approval (an environment that needs no
// person, or an older preview) records none and hands no grant on, whatever
// the decision carries.
func TestChangeApprovalCardWithoutTheCardHandsNoGrant(t *testing.T) {
	creates, executed := runChangeCards(t, []*pb.ToolCallMsg{changeCall("a")}, nil, map[string]map[string]interface{}{
		"a": {"status": "approved", "change_approval_grant_id": "grant-a"},
	})
	require.Len(t, creates, 1)
	require.NotContains(t, creates[0], "change_approval")
	require.Equal(t, map[string]string{"a": "hash-a"}, executed.ActivationApprovals)
	require.Empty(t, executed.ChangeApprovalGrants)
}

// A denied card hands nothing on.
func TestChangeApprovalCardDenied(t *testing.T) {
	card := &core.ChangeApprovalCard{ChangeID: "chg-1", Action: "launch", ExpectedRevision: 7, PercentBP: 2500}
	_, executed := runChangeCards(t, []*pb.ToolCallMsg{changeCall("a")}, card, map[string]map[string]interface{}{
		"a": {"status": "denied", "change_approval_grant_id": "grant-a"},
	})
	require.Empty(t, executed.ActivationApprovals)
	require.Empty(t, executed.ChangeApprovalGrants)
	require.Contains(t, executed.ActivationRefusals["a"], "did not approve")
}
