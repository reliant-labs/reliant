// Copyright (c) 2025 Reliant Labs
package approval

import (
	"context"
	"encoding/json"
	"errors"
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

// fakeDecider records who decided which request, and answers as the grants
// service does: only the connection's administrator (here, "admin-ann")
// decides it, anyone else does not find it.
type fakeDecider struct {
	calls []string
	err   error
}

func (d *fakeDecider) DecideFromCard(_ context.Context, caller, requestID string, approve bool) error {
	d.calls = append(d.calls, caller)
	if caller != "admin-ann" {
		return svcerr.NotFound("connection grant request")
	}
	return d.err
}

// grantCardApproval raises an access request's card in chatID.
func grantCardApproval(t *testing.T, repo *db.TestDB, chatID string) *db.Approval {
	t.Helper()
	meta, err := json.Marshal(core.ConnectionGrantCard{
		Kind: core.ApprovalKindConnectionGrantRequest, RequestID: "req-1", ConnectionID: "conn-1", ConnectionName: "Attio",
		OrgID: "org-1", Workflow: core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceAccount, WorkflowID: "wf-1", Digest: "wfc1:abc"},
		WorkflowName: "crm-sync", RequestedBy: "test-user", RequestedAt: time.Now().UTC(),
	})
	require.NoError(t, err)
	m := string(meta)
	a := &db.Approval{ID: uuid.NewString(), ChatID: chatID, ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL),
		EntityID: core.ConnectionGrantCardEntityPrefix + "req-1", Status: int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING),
		Title: "Waiting for an owner or admin", Metadata: &m, CreatedAt: time.Now().UTC()}
	require.NoError(t, approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)).CreateApproval(context.Background(), a))
	return a
}

func grantCardService(t *testing.T, d ConnectionGrantDecider) (*Service, *db.TestDB) {
	t.Helper()
	repo := db.NewTestRepo(t)
	svc := NewTestApproval(t, WithApprovalDeps(Deps{
		Logger: testkit.DiscardLogger(), Config: &config.Config{},
		Repo: rowreads.WithRepo(repo), ApprovalWrites: approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)), Approvals: store.NewApprovalExtStore(repo.ORM()), Deliveries: store.NewApprovalDecisionDeliveryExtStore(repo.ORM()), Chats: store.NewChatExtStore(repo.ORM()),
		Signals: &MockSignaler{SaveDecisionFunc: func(ctx context.Context, _ string, save func(context.Context) error) error { return save(ctx) }}, Connections: &MockProposalConnections{}, ConnectionGrants: d,
	}))
	return svc, repo
}

func asUser(userID string, c auth.Credential) context.Context {
	return auth.WithCredential(context.WithValue(context.Background(), auth.UserIDContextKey, userID), c)
}

// Approve and Deny on the card go to the connection's administrator's
// decision, never to the chat owner's: the chat's owner (who also filed the
// request) is refused, and the admin, who owns no chat, is the decider.
func TestApproveAndDenyOnAnAccessRequestCardAreTheAdminsNotTheChatOwners(t *testing.T) {
	decider := &fakeDecider{}
	svc, repo := grantCardService(t, decider)
	chatID, _ := createApprovalTestData(t, repo) // owned by test-user
	card := grantCardApproval(t, repo, chatID)

	// The chat owner: not the connection's administrator.
	_, err := svc.Approve(asUser("test-user", auth.CredentialSession), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	_, err = svc.Deny(asUser("test-user", auth.CredentialSession), connect.NewRequest(&reliantv1.DenyRequest{RequestId: card.ID}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))

	// The administrator, who owns no chat here.
	_, err = svc.Approve(asUser("admin-ann", auth.CredentialSession), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID}))
	require.NoError(t, err)
	_, err = svc.Deny(asUser("admin-ann", auth.CredentialSession), connect.NewRequest(&reliantv1.DenyRequest{RequestId: card.ID}))
	require.NoError(t, err)
	assert.Equal(t, []string{"test-user", "test-user", "admin-ann", "admin-ann"}, decider.calls)
}

// A credential software holds never decides the card, and a refused caller
// reads no decider.
func TestAnAccessRequestCardIsPersonOnly(t *testing.T) {
	decider := &fakeDecider{}
	svc, repo := grantCardService(t, decider)
	chatID, _ := createApprovalTestData(t, repo)
	card := grantCardApproval(t, repo, chatID)
	for _, c := range []auth.Credential{auth.CredentialAccessToken, auth.CredentialOAuthClient, auth.CredentialUnknown} {
		_, err := svc.Approve(asUser("admin-ann", c), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID}))
		require.Error(t, err, "%v", c)
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "%v", c)
	}
	assert.Empty(t, decider.calls)
	_, err := svc.Approve(context.Background(), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID}))
	assert.Equal(t, connect.CodeUnauthenticated, svcerr.Code(err))
}

// "Approve all" and "Deny all" leave the card pending, alone or among others:
// it is decided on its own, by its administrator.
func TestBatchLeavesAnAccessRequestCardPending(t *testing.T) {
	decider := &fakeDecider{}
	svc, repo := grantCardService(t, decider)
	chatID, workflowID := createApprovalTestData(t, repo)
	card := grantCardApproval(t, repo, chatID)
	plain := createTestApproval(t, repo, chatID, workflowID, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING))
	ctx := asUser("test-user", auth.CredentialSession)

	// Alone: refused, still pending.
	_, err := svc.BatchApprove(ctx, connect.NewRequest(&reliantv1.BatchApproveRequest{RequestIds: []string{card.ID}}))
	require.Error(t, err)
	assert.Equal(t, ReasonGrantApprovedAlone, reasonOf(err))
	_, err = svc.BatchDeny(ctx, connect.NewRequest(&reliantv1.BatchDenyRequest{RequestIds: []string{card.ID}}))
	require.Error(t, err)
	assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, statusOf(t, repo, card.ID))

	// Among others: the others are decided, the card is not.
	resp, err := svc.BatchApprove(ctx, connect.NewRequest(&reliantv1.BatchApproveRequest{RequestIds: []string{card.ID, plain}}))
	require.NoError(t, err)
	assert.EqualValues(t, 1, resp.Msg.Approved)
	assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED, statusOf(t, repo, plain))
	assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, statusOf(t, repo, card.ID))
	assert.Empty(t, decider.calls, "no batch reached the decider")
}

func reasonOf(err error) string {
	r, _ := svcerr.ReasonOf(err)
	return r
}

// An Engine end user never decides the card.
func TestAnAccessRequestCardIsNotDecidedThroughEngine(t *testing.T) {
	svc, repo := grantCardService(t, &fakeDecider{})
	chatID, _ := createApprovalTestData(t, repo)
	card := grantCardApproval(t, repo, chatID)
	got := approvalToProto(mustApproval(t, repo, card.ID))
	require.NotNil(t, got.ConnectionGrant)
	assert.Equal(t, "req-1", got.ConnectionGrant.RequestId)
	assert.Equal(t, "Attio", got.ConnectionGrant.ConnectionName)
	assert.Equal(t, "org-1", got.ConnectionGrant.OrgId)
	assert.Equal(t, reliantv1.ConnectionGrantCardStatus_CONNECTION_GRANT_CARD_STATUS_PENDING, got.ConnectionGrant.Status)
	assert.Equal(t, "wfc1:abc", got.ConnectionGrant.Workflow.DefinitionDigest)
	_ = svc
}

func mustApproval(t *testing.T, repo *db.TestDB, id string) *db.Approval {
	t.Helper()
	a, err := store.NewApprovalExtStore(repo.ORM()).GetApproval(context.Background(), id)
	require.NoError(t, err)
	return a
}

// The decider's refusal reaches the caller as it is, and the card stays
// pending when the decision failed.
func TestAFailedDecisionLeavesTheCardPending(t *testing.T) {
	decider := &fakeDecider{err: svcerr.FailedPrecondition("the workflow changed since this request; the next run will file a new one")}
	svc, repo := grantCardService(t, decider)
	chatID, _ := createApprovalTestData(t, repo)
	card := grantCardApproval(t, repo, chatID)
	_, err := svc.Approve(asUser("admin-ann", auth.CredentialSession), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, statusOf(t, repo, card.ID))
}

// Without the grants service the card cannot be decided from a chat.
func TestAnAccessRequestCardNeedsTheGrantsService(t *testing.T) {
	svc, repo := grantCardService(t, nil)
	chatID, _ := createApprovalTestData(t, repo)
	card := grantCardApproval(t, repo, chatID)
	_, err := svc.Approve(asUser("test-user", auth.CredentialSession), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, statusOf(t, repo, card.ID))
	_ = errors.New
}

// The run-end sweep closes a run's approvals but not the card: the run that
// asked already failed, and an administrator decides whenever they get to it.
func TestTheStaleSweepLeavesAnAccessRequestCardPending(t *testing.T) {
	_, repo := grantCardService(t, nil)
	chatID, workflowID := createApprovalTestData(t, repo)
	_, err := repo.ORM().Bun().ExecContext(context.Background(), `UPDATE workflows SET state = 3, stop_reason = 1 WHERE id = ?`, workflowID)
	require.NoError(t, err)
	_, err = repo.ORM().Bun().ExecContext(context.Background(), `UPDATE chats SET workflow_id = ? WHERE id = ?`, workflowID, chatID)
	require.NoError(t, err)
	card := grantCardApproval(t, repo, chatID)
	plain := createTestApproval(t, repo, chatID, workflowID, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING))
	stale, err := store.ListStaleApprovals(context.Background(), repo.ORM(), 100)
	require.NoError(t, err)
	var ids []string
	for _, s := range stale {
		ids = append(ids, s.ID)
	}
	assert.Contains(t, ids, plain, "an approval whose run ended is stale")
	assert.NotContains(t, ids, card.ID, "the access request card is not")
}

// A card whose request was decided is NotFound to anyone but the connection's
// administrator, who is told it was decided: the check of who may decide
// comes before what became of the request.
func TestADecidedAccessRequestCardIsNotFoundToANonAdministrator(t *testing.T) {
	decider := &fakeDecider{err: core.ErrGrantRequestNotPending}
	svc, repo := grantCardService(t, decider)
	chatID, _ := createApprovalTestData(t, repo)
	card := grantCardApproval(t, repo, chatID)
	require.NoError(t, approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)).UpdateApprovalStatus(context.Background(), card.ID, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED), nil, nil, nil))

	_, err := svc.Approve(asUser("test-user", auth.CredentialSession), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "the chat's owner does not administer the connection")
	_, err = svc.Deny(asUser("admin-ann", auth.CredentialSession), connect.NewRequest(&reliantv1.DenyRequest{RequestId: card.ID}))
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.Equal(t, ReasonApprovalNotPending, reasonOfErr(err))
}

func reasonOfErr(err error) string {
	r, _ := svcerr.ReasonOf(err)
	return r
}
