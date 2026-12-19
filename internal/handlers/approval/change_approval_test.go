// Copyright (c) 2025 Reliant Labs
package approval

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

var prodLaunch = core.ChangeApprovalCard{ChangeID: "chg-1", Action: "launch", ExpectedRevision: 7, PercentBP: 2500, Project: "shop", Environment: "prod"}

// createToolApproval records a pending tool-call card, as the ApprovalCreate
// activity does; card is its Forge Change approval, or nil for another tool's.
func createToolApproval(t *testing.T, repo *db.TestDB, chatID, workflowID string, card *core.ChangeApprovalCard) string {
	t.Helper()
	meta := map[string]any{"workflow_id": workflowID, "tool_call_id": "call-" + uuid.NewString()}
	if card != nil {
		meta[core.ApprovalMetadataChangeApproval] = card
	}
	raw, err := json.Marshal(meta)
	require.NoError(t, err)
	metadata := string(raw)
	id := uuid.New().String()
	require.NoError(t, approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)).CreateApproval(context.Background(), &db.Approval{
		ID: id, ChatID: chatID, ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL), EntityID: workflowID + ":" + id,
		Status: int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING), Title: "Launch experiment new-checkout in prod to 25% of users?", Metadata: &metadata,
		TemporalWorkflowID: workflowID, CreatedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
	}))
	return id
}

// The card's client reads what to ask the control plane to grant.
func TestChangeApprovalListed(t *testing.T) {
	service, repo, _ := setupProposalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	createToolApproval(t, repo, chatID, workflowID, &core.ChangeApprovalCard{ChangeID: "chg-1", Action: "roll_out", ExpectedRevision: 7, Variant: "treatment", Everyone: true, Environment: "prod"})
	createToolApproval(t, repo, chatID, workflowID, nil)

	resp, err := service.ListApprovalsByChat(approvalTestCtx(), connect.NewRequest(&reliantv1.ListApprovalsByChatRequest{ChatId: chatID}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.Approvals, 2)
	var cards []*reliantv1.ChangeApprovalCard
	for _, a := range resp.Msg.Approvals {
		if a.ChangeApproval != nil {
			cards = append(cards, a.GetChangeApproval())
		}
	}
	require.Len(t, cards, 1, "a card without one shows none")
	got := cards[0]
	require.Equal(t, "chg-1", got.GetChangeId())
	require.Equal(t, "roll_out", got.GetAction())
	require.Equal(t, int64(7), got.GetExpectedRevision())
	require.Equal(t, "treatment", got.GetVariant())
	require.True(t, got.GetEveryone())
	require.Equal(t, "prod", got.GetEnvironment())
}

// Approving with the control plane's grant records it and hands its id to
// the run with the decision.
func TestChangeApprovalApprovedWithTheGrant(t *testing.T) {
	service, repo, mockClient := setupProposalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	id := createToolApproval(t, repo, chatID, workflowID, &prodLaunch)

	grant := " grant-1 "
	_, err := service.Approve(approvalTestCtx(), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: id, ChangeApprovalGrantId: &grant}))
	require.NoError(t, err)
	signal, ok := mockClient.signalArg.(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, "approved", signal["status"])
	require.Equal(t, "grant-1", signal["change_approval_grant_id"])

	approval, err := store.GetApproval(context.Background(), repo.ORM(), id)
	require.NoError(t, err)
	require.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), approval.Status)
	require.Equal(t, "grant-1", approval.ChangeApprovalGrantID())
	require.Equal(t, prodLaunch, *approval.ChangeApproval(), "the card stays on the approval")
}

// Approving without a grant (another surface, an older app) still resumes the
// run, with no grant: the agent's call is refused until the person approves
// with an emailed code.
func TestChangeApprovalApprovedWithoutAGrant(t *testing.T) {
	service, repo, mockClient := setupProposalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	id := createToolApproval(t, repo, chatID, workflowID, &prodLaunch)

	_, err := service.Approve(approvalTestCtx(), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: id}))
	require.NoError(t, err)
	signal := mockClient.signalArg.(map[string]interface{})
	require.Equal(t, "approved", signal["status"])
	require.NotContains(t, signal, "change_approval_grant_id")

	approval, err := store.GetApproval(context.Background(), repo.ORM(), id)
	require.NoError(t, err)
	require.Empty(t, approval.ChangeApprovalGrantID())
}

// A grant is only for a Forge Change card: on any other approval it is
// ignored, and a batch records each card's own.
func TestChangeApprovalGrantOnlyOnItsCard(t *testing.T) {
	service, repo, mockClient := setupProposalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	other := createToolApproval(t, repo, chatID, workflowID, nil)

	grant := "grant-1"
	_, err := service.Approve(approvalTestCtx(), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: other, ChangeApprovalGrantId: &grant}))
	require.NoError(t, err)
	require.NotContains(t, mockClient.signalArg.(map[string]interface{}), "change_approval_grant_id")
	approval, err := store.GetApproval(context.Background(), repo.ORM(), other)
	require.NoError(t, err)
	require.Empty(t, approval.ChangeApprovalGrantID())

	first := createToolApproval(t, repo, chatID, workflowID, &prodLaunch)
	second := createToolApproval(t, repo, chatID, workflowID, &prodLaunch)
	plain := createToolApproval(t, repo, chatID, workflowID, nil)
	_, err = service.BatchApprove(approvalTestCtx(), connect.NewRequest(&reliantv1.BatchApproveRequest{
		RequestIds:           []string{first, second, plain},
		ChangeApprovalGrants: map[string]string{first: "grant-a", plain: "grant-c"},
	}))
	require.NoError(t, err)
	for id, want := range map[string]string{first: "grant-a", second: "", plain: ""} {
		approval, err := store.GetApproval(context.Background(), repo.ORM(), id)
		require.NoError(t, err)
		require.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), approval.Status)
		require.Equal(t, want, approval.ChangeApprovalGrantID(), id)
	}
}
