// Copyright (c) 2025 Reliant Labs
package approval

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// fakeReconciler records who asked to close which card, and handles only
// secret-request cards, as secretrequests.Service does.
type fakeReconciler struct {
	repo  *db.TestDB
	calls []string
}

func (r *fakeReconciler) Reconcile(ctx context.Context, caller, id string, _ bool) (bool, error) {
	a, err := store.NewApprovalExtStore(r.repo.ORM()).GetApproval(ctx, id)
	if err != nil || a == nil || a.SecretRequestCard() == nil {
		return false, nil
	}
	r.calls = append(r.calls, caller)
	if caller != "admin-ann" {
		return true, svcerr.NotFound("approval")
	}
	return true, nil
}

func secretCardApproval(t *testing.T, repo *db.TestDB, chatID string) *db.Approval {
	t.Helper()
	meta, err := json.Marshal(core.SecretRequestCard{
		Kind: core.ApprovalKindSecretRequest, RequestID: "cr-1", OrgID: "org-1", EnvironmentID: "env-1", Environment: "reliant/prod",
		SecretName: "ATTIO_SECRET", RequestKind: "grant", Hosts: []string{"api.attio.com"}, WorkflowName: "crm-sync",
		Workflow:    core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceAccount, WorkflowID: "wf-1", Digest: "wfc1:abc"},
		RequestedBy: "test-user", RequestedAt: time.Now().UTC(), ExpiresAt: time.Now().Add(time.Hour).UTC(),
	})
	require.NoError(t, err)
	m := string(meta)
	a := &db.Approval{ID: uuid.NewString(), ChatID: chatID, ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL),
		EntityID: core.SecretRequestCardEntityPrefix + "cr-1", Status: int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING),
		Title: "Waiting for an owner or admin", Metadata: &m, CreatedAt: time.Now().UTC()}
	require.NoError(t, approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)).CreateApproval(context.Background(), a))
	return a
}

func secretCardService(t *testing.T, withReconciler bool) (*Service, *db.TestDB, *fakeReconciler) {
	t.Helper()
	repo := db.NewTestRepo(t)
	rec := &fakeReconciler{repo: repo}
	deps := Deps{
		Logger: testkit.DiscardLogger(), Config: &config.Config{},
		Repo: rowreads.WithRepo(repo), ApprovalWrites: approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)), Approvals: store.NewApprovalExtStore(repo.ORM()), Deliveries: store.NewApprovalDecisionDeliveryExtStore(repo.ORM()), Chats: store.NewChatExtStore(repo.ORM()),
		Signals: &MockSignaler{SaveDecisionFunc: func(ctx context.Context, _ string, save func(context.Context) error) error { return save(ctx) }}, Connections: &MockProposalConnections{},
	}
	if withReconciler {
		deps.SecretRequests = rec
	}
	return NewTestApproval(t, WithApprovalDeps(deps)), repo, rec
}

// Approve and Deny on a secret-request card go to the reconciler as the
// caller, never through the chat owner's resolve: the chat's owner, who filed
// it, is not found; the org's admin, who owns no chat here, is the one.
func TestSecretRequestCardIsReconciledForTheOrgAdminNotTheChatOwner(t *testing.T) {
	svc, repo, rec := secretCardService(t, true)
	chatID, _ := createApprovalTestData(t, repo)
	card := secretCardApproval(t, repo, chatID)

	_, err := svc.Approve(asUser("test-user", auth.CredentialSession), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	_, err = svc.Approve(asUser("admin-ann", auth.CredentialSession), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID}))
	require.NoError(t, err)
	_, err = svc.Deny(asUser("admin-ann", auth.CredentialSession), connect.NewRequest(&reliantv1.DenyRequest{RequestId: card.ID}))
	require.NoError(t, err)
	assert.Equal(t, []string{"test-user", "admin-ann", "admin-ann"}, rec.calls)
	assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, statusOf(t, repo, card.ID), "the reconciler, not this handler, closes it")
}

// An access token (whatever its scopes) never reaches the reconciler.
func TestSecretRequestCardIsPersonOnly(t *testing.T) {
	svc, repo, rec := secretCardService(t, true)
	chatID, _ := createApprovalTestData(t, repo)
	card := secretCardApproval(t, repo, chatID)
	for _, c := range []auth.Credential{auth.CredentialAccessToken, auth.CredentialOAuthClient, auth.CredentialUnknown} {
		_, err := svc.Approve(asUser("admin-ann", c), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID}))
		require.Error(t, err, "%v", c)
	}
	assert.Empty(t, rec.calls)
	assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, statusOf(t, repo, card.ID))
}

// "Approve all" leaves the card pending, alone or among others.
func TestBatchLeavesASecretRequestCardPending(t *testing.T) {
	svc, repo, rec := secretCardService(t, true)
	chatID, workflowID := createApprovalTestData(t, repo)
	card := secretCardApproval(t, repo, chatID)
	plain := createTestApproval(t, repo, chatID, workflowID, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING))
	ctx := asUser("test-user", auth.CredentialSession)

	_, err := svc.BatchApprove(ctx, connect.NewRequest(&reliantv1.BatchApproveRequest{RequestIds: []string{card.ID}}))
	require.Error(t, err)
	assert.Equal(t, ReasonGrantApprovedAlone, reasonOf(err))

	resp, err := svc.BatchApprove(ctx, connect.NewRequest(&reliantv1.BatchApproveRequest{RequestIds: []string{card.ID, plain}}))
	require.NoError(t, err)
	assert.EqualValues(t, 1, resp.Msg.Approved)
	assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, statusOf(t, repo, card.ID))
	assert.Empty(t, rec.calls)
}

// Without secret requests on this server the card is refused, never resolved
// as a plain approval by the chat's owner.
func TestSecretRequestCardWithoutTheServiceIsRefused(t *testing.T) {
	svc, repo, _ := secretCardService(t, false)
	chatID, _ := createApprovalTestData(t, repo)
	card := secretCardApproval(t, repo, chatID)
	_, err := svc.Approve(asUser("test-user", auth.CredentialSession), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID}))
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, statusOf(t, repo, card.ID))

	got := approvalToProto(mustApproval(t, repo, card.ID))
	require.NotNil(t, got.SecretRequest)
	assert.Equal(t, []string{"api.attio.com"}, got.SecretRequest.Hosts)
	assert.Equal(t, "env-1", got.SecretRequest.EnvironmentId)
	assert.Equal(t, reliantv1.SecretRequestCardStatus_SECRET_REQUEST_CARD_STATUS_PENDING, got.SecretRequest.Status)
}
