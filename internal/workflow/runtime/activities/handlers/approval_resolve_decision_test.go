// Copyright (c) 2027 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalclose"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

// A decision saved before the time limit is kept and answered whole. A card that
// the system closed has none.
func TestApprovalResolveActivity_AnswersWithTheDecisionThatWasFirst(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	userID, projectID, chatID, workflowID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	h.CreateTestWorkflow(ctx, workflowID, chatID)
	str := func(s string) *string { return &s }

	for name, tc := range map[string]struct {
		status               reliantv1.ApprovalStatus
		reason, action, meta *string
		want                 *ApprovalDecision
	}{
		"approved": {reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED, nil, str("deploy"),
			str(`{"connection_id":"conn-1","change_approval_grant_id":"grant-1"}`),
			&ApprovalDecision{Status: "approved", ActionTaken: "deploy", ConnectionID: "conn-1", ChangeApprovalGrantID: "grant-1"}},
		"denied": {reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED, str("not today"), nil, nil,
			&ApprovalDecision{Status: "denied", DenialReason: "not today"}},
		"expired":   {reliantv1.ApprovalStatus_APPROVAL_STATUS_EXPIRED, str("nobody"), str("timeout"), nil, nil},
		"cancelled": {reliantv1.ApprovalStatus_APPROVAL_STATUS_CANCELLED, str("run ended"), str("run_ended"), nil, nil},
	} {
		id, at := uuid.NewString(), time.Now().UTC()
		require.NoError(t, store.CreateApprovalIfAbsent(ctx, h.Repo().ORM(), &db.Approval{
			ID: id, ChatID: chatID, ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_WORKFLOW_STEP), EntityID: id,
			Status: int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING), Title: "Deploy?", TemporalWorkflowID: workflowID, CreatedAt: at,
		}))
		require.NoError(t, store.DecideApproval(ctx, h.Repo().ORM(), id, int32(tc.status), tc.reason, tc.action, tc.meta, &at, userID))

		var out ApprovalResolveOutput
		activity := NewApprovalResolveActivity(approvalclose.NewFromRepo(h.Repo()))
		require.NoError(t, h.ExecuteActivity(activity.Execute, ApprovalResolveInput{ApprovalID: id, Status: "timeout"}, &out))

		assert.Equal(t, tc.want, out.Decision, name)
		kept, err := store.GetApproval(ctx, h.Repo().ORM(), id)
		require.NoError(t, err)
		assert.Equal(t, int32(tc.status), kept.Status, name)
	}
}
