// Copyright (c) 2025 Reliant Labs
package approvalwrite_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/pkg/config"
)

func newWriter(t *testing.T, approvals *approvalwrite.MockApprovals, activity *approvalwrite.MockActivity) approvalwrite.Service {
	t.Helper()
	svc, err := approvalwrite.New(approvalwrite.Deps{Logger: testkit.Logger(t), Config: config.Defaults(), Approvals: approvals, Activity: activity})
	require.NoError(t, err)
	return svc
}

// A raised card announces its chat's activity; a card that was not written
// announces nothing.
func TestCreateApprovalAnnouncesItsChat(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	approvals := &approvalwrite.MockApprovals{CreateApprovalIfAbsentFunc: func(context.Context, *core.Approval) error { return nil }}
	activity := &approvalwrite.MockActivity{EmitChatActivityIfChangedFunc: func(context.Context, string) error { return nil }}
	svc := newWriter(t, approvals, activity)

	require.NoError(t, svc.CreateApproval(ctx, &core.Approval{ID: "a-1", ChatID: "chat-1"}))
	require.Len(t, activity.EmitChatActivityIfChangedCalls(), 1)
	require.Equal(t, "chat-1", activity.EmitChatActivityIfChangedCalls()[0].ChatID)

	approvals.CreateApprovalIfAbsentFunc = func(context.Context, *core.Approval) error { return errors.New("insert failed") }
	require.EqualError(t, svc.CreateApproval(ctx, &core.Approval{ID: "a-2", ChatID: "chat-1"}), "insert failed")
	require.Len(t, activity.EmitChatActivityIfChangedCalls(), 1, "a failed write announces nothing")
}

// A resolution is stamped resolved and announces the approval's chat; a
// re-opened (PENDING) approval clears its resolution time.
func TestUpdateApprovalStatusStampsAndAnnounces(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var resolved []*time.Time
	approvals := &approvalwrite.MockApprovals{
		UpdateApprovalStatusFunc: func(_ context.Context, _ string, _ int32, _, _, _ *string, resolvedAt *time.Time) error {
			resolved = append(resolved, resolvedAt)
			return nil
		},
		GetApprovalFunc: func(_ context.Context, id string) (*core.Approval, error) {
			return &core.Approval{ID: id, ChatID: "chat-9"}, nil
		},
	}
	activity := &approvalwrite.MockActivity{EmitChatActivityIfChangedFunc: func(context.Context, string) error { return nil }}
	svc := newWriter(t, approvals, activity)

	require.NoError(t, svc.UpdateApprovalStatus(ctx, "a-1", int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), nil, nil, nil))
	require.NoError(t, svc.UpdateApprovalStatus(ctx, "a-1", int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING), nil, nil, nil))
	require.Len(t, resolved, 2)
	require.NotNil(t, resolved[0], "a decision is stamped resolved")
	require.Nil(t, resolved[1], "a pending approval has no resolution time")
	calls := activity.EmitChatActivityIfChangedCalls()
	require.Len(t, calls, 2)
	require.Equal(t, "chat-9", calls[0].ChatID)
}

func TestNewRequiresItsDeps(t *testing.T) {
	t.Parallel()
	_, err := approvalwrite.New(approvalwrite.Deps{Logger: testkit.Logger(t), Config: config.Defaults(), Approvals: nil, Activity: nil})
	require.Error(t, err)
}
