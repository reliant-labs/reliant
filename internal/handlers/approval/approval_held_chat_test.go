// Copyright (c) 2027 Reliant Labs
package approval

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chathold"
	"github.com/reliant-labs/reliant/internal/store"
)

// An approval in a held chat is neither approved nor denied: the card stays
// open, nobody is recorded and the run hears nothing. Afterwards it is decided
// as ever.
func TestApproval_HeldChatDecidesNothing(t *testing.T) {
	service, repo, temporal := setupTestApprovalServiceWithMockClient(t)
	ctx := context.Background()
	chatID, workflowID := createApprovalTestData(t, repo)
	id := createTestApproval(t, repo, chatID, workflowID, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING))
	_, err := repo.ORM().Exec(ctx, `INSERT INTO chat_holds (chat_id, reason) VALUES ($1, 'org_suspended')`, chatID)
	require.NoError(t, err)

	_, approve := service.Approve(approvalTestCtx(), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: id}))
	_, deny := service.Deny(approvalTestCtx(), connect.NewRequest(&reliantv1.DenyRequest{RequestId: id}))
	_, batch := service.BatchApprove(approvalTestCtx(), connect.NewRequest(&reliantv1.BatchApproveRequest{RequestIds: []string{id}}))
	for _, err := range []error{approve, deny, batch} {
		require.Error(t, err)
		assert.True(t, chathold.Held(err), "err = %v", err)
	}
	card, err := store.GetApproval(ctx, repo.ORM(), id)
	require.NoError(t, err)
	assert.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING), card.Status)
	assert.Nil(t, card.DecidedBy)
	assert.Zero(t, temporal.signalCalls)

	_, err = repo.ORM().Exec(ctx, `DELETE FROM chat_holds`)
	require.NoError(t, err)
	_, err = service.Approve(approvalTestCtx(), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: id}))
	require.NoError(t, err)
	assert.Equal(t, 1, temporal.signalCalls)
}
