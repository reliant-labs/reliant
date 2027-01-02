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

var publishNotice = core.StatusNoticeCard{Environment: "prod", GrantRequestJSON: `{"incidentId":"si_1"}`}

// createNoticeApproval records a pending status notice card, as the
// ApprovalCreate activity does.
func createNoticeApproval(t *testing.T, repo *db.TestDB, chatID, workflowID string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"workflow_id": workflowID, "tool_call_id": "call-" + uuid.NewString(),
		core.ApprovalMetadataStatusNotice: publishNotice, core.ApprovalMetadataOwnerOnly: true,
	})
	require.NoError(t, err)
	metadata := string(raw)
	id := uuid.New().String()
	require.NoError(t, approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)).CreateApproval(context.Background(), &db.Approval{
		ID: id, ChatID: chatID, ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL), EntityID: workflowID + ":" + id,
		Status: int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING), Title: "Publish a status notice on prod", Metadata: &metadata,
		TemporalWorkflowID: workflowID, CreatedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
	}))
	return id
}

func storedApproval(t *testing.T, repo *db.TestDB, id string) *db.Approval {
	t.Helper()
	a, err := store.GetApproval(context.Background(), repo.ORM(), id)
	require.NoError(t, err)
	return a
}

func requirePending(t *testing.T, repo *db.TestDB, id string) {
	t.Helper()
	require.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING), storedApproval(t, repo, id).Status)
}

func TestStatusNoticeApprovalListed(t *testing.T) {
	service, repo, _ := setupProposalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	createNoticeApproval(t, repo, chatID, workflowID)

	resp, err := service.ListApprovalsByChat(approvalTestCtx(), connect.NewRequest(&reliantv1.ListApprovalsByChatRequest{ChatId: chatID}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.Approvals, 1)
	card := resp.Msg.Approvals[0].GetStatusNotice()
	require.Equal(t, "prod", card.GetEnvironment())
	require.Equal(t, publishNotice.GrantRequestJSON, card.GetGrantRequestJson())
}

// Without a grant there is no approval: an older app, mobile, the API or a
// script leaves the card open.
func TestStatusNoticeApproveWithoutAGrantIsRefused(t *testing.T) {
	service, repo, mockClient := setupProposalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	id := createNoticeApproval(t, repo, chatID, workflowID)

	blank := "  "
	for _, req := range []*reliantv1.ApproveRequest{{RequestId: id}, {RequestId: id, StatusNoticeGrantId: &blank}} {
		_, err := service.Approve(approvalTestCtx(), connect.NewRequest(req))
		requireReason(t, err, connect.CodeFailedPrecondition, ReasonStatusNoticeGrantRequired)
		require.Contains(t, err.Error(), "Update Reliant")
	}
	requirePending(t, repo, id)
	require.Zero(t, mockClient.signalCalls)
}

func TestStatusNoticeApprovedWithTheGrant(t *testing.T) {
	service, repo, mockClient := setupProposalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	id := createNoticeApproval(t, repo, chatID, workflowID)

	grant := " grant-1 "
	_, err := service.Approve(approvalTestCtx(), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: id, StatusNoticeGrantId: &grant}))
	require.NoError(t, err)
	signal := mockClient.signalArg.(map[string]interface{})
	require.Equal(t, "approved", signal["status"])
	require.Equal(t, "grant-1", signal["status_notice_grant_id"])
	a := storedApproval(t, repo, id)
	require.Equal(t, "grant-1", a.StatusNoticeGrantID())
	require.Equal(t, publishNotice, *a.StatusNotice(), "the card stays on the approval")
}

// Nothing in the notice can be changed on approval, so Approve takes the grant
// and nothing else.
func TestStatusNoticeApproveTakesNothingElse(t *testing.T) {
	service, repo, mockClient := setupProposalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	id := createNoticeApproval(t, repo, chatID, workflowID)

	grant, edited := "grant-1", `{"body":"something else"}`
	for name, req := range map[string]*reliantv1.ApproveRequest{
		"an action":             {RequestId: id, StatusNoticeGrantId: &grant, ActionTaken: &edited},
		"a connection":          {RequestId: id, StatusNoticeGrantId: &grant, ConnectionId: &grant},
		"a change's grant also": {RequestId: id, StatusNoticeGrantId: &grant, ChangeApprovalGrantId: &grant},
	} {
		_, err := service.Approve(approvalTestCtx(), connect.NewRequest(req))
		requireReason(t, err, connect.CodeInvalidArgument, "")
		requirePending(t, repo, id)
		require.Zero(t, mockClient.signalCalls, name)
	}
}

// A batch never approves the card, alone or with others; the others are
// approved.
func TestStatusNoticeNeverApprovedInABatch(t *testing.T) {
	service, repo, _ := setupProposalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	notice := createNoticeApproval(t, repo, chatID, workflowID)
	second := createNoticeApproval(t, repo, chatID, workflowID)
	other := createToolApproval(t, repo, chatID, workflowID, nil)

	resp, err := service.BatchApprove(approvalTestCtx(), connect.NewRequest(&reliantv1.BatchApproveRequest{RequestIds: []string{notice, other}}))
	require.NoError(t, err)
	require.EqualValues(t, 1, resp.Msg.Approved)
	requirePending(t, repo, notice)

	_, err = service.BatchApprove(approvalTestCtx(), connect.NewRequest(&reliantv1.BatchApproveRequest{RequestIds: []string{notice, second}}))
	requireReason(t, err, connect.CodeFailedPrecondition, ReasonStatusNoticeApprovedAlone)
	// A batch of one has no grant to give it.
	_, err = service.BatchApprove(approvalTestCtx(), connect.NewRequest(&reliantv1.BatchApproveRequest{RequestIds: []string{notice}}))
	requireReason(t, err, connect.CodeFailedPrecondition, ReasonStatusNoticeGrantRequired)
	requirePending(t, repo, notice)
	requirePending(t, repo, second)
}

func TestStatusNoticeCanBeDeniedWithoutAGrant(t *testing.T) {
	service, repo, mockClient := setupProposalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	id := createNoticeApproval(t, repo, chatID, workflowID)

	_, err := service.Deny(approvalTestCtx(), connect.NewRequest(&reliantv1.DenyRequest{RequestId: id}))
	require.NoError(t, err)
	require.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED), storedApproval(t, repo, id).Status)
	require.Equal(t, "denied", mockClient.signalArg.(map[string]interface{})["status"])
}

// Only the chat's owner: not a colleague the chat is shared with, even where
// the run lets an org member decide, and no Engine end user.
func TestStatusNoticeIsItsOwnersAlone(t *testing.T) {
	f := newEngineFixture(t)
	card := func(id string) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{core.ApprovalMetadataStatusNotice: publishNotice, core.ApprovalMetadataOwnerOnly: true})
		require.NoError(t, err)
		_, err = f.repo.ORM().Exec(context.Background(), `UPDATE approvals SET metadata = $2 WHERE id = $1`, id, string(raw))
		require.NoError(t, err)
	}
	grant := "grant-1"
	approve := func(user, id string) error {
		_, err := f.svc.Approve(person(user), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: id, StatusNoticeGrantId: &grant}))
		return err
	}
	shared, _ := f.run(t, svcA, acme, "", decider("org_member"))
	card(shared)
	requireReason(t, approve("member-1", shared), connect.CodeNotFound, "")
	require.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, f.status(t, shared))

	forEndUser, _ := f.run(t, svcA, acme, f.euA, decider("end_user"))
	card(forEndUser)
	_, _, err := f.svc.DecideAsEndUser(f.endUser(t, f.acmeKey, acme, f.euA), forEndUser, true, "", "")
	require.Error(t, err)
	require.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, f.status(t, forEndUser))

	owned, _ := f.run(t, "member-1", acme, "", decider("org_member"))
	card(owned)
	require.NoError(t, approve("member-1", owned))
}
