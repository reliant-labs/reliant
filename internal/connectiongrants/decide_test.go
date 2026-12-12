// Copyright (c) 2025 Reliant Labs
package connectiongrants_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/connectiongrants"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// requested is a pending request for d on conn, filed by a run of mel's.
func (f *fixture) requested(conn *core.Connection, d *core.WorkflowDraft) (*core.ConnectionGrantRequest, string) {
	f.t.Helper()
	chatID, runID := f.run("mel")
	_, pv, err := f.svc.PreviewWorkflow(f.person("ada"), f.access("ada"), conn.ID, account(d.ID), "")
	if err != nil {
		// A private workflow with no request yet: take its digest from the
		// owner's own request, as a run's record would carry it.
		pv = nil
	}
	p := account(d.ID)
	if pv != nil {
		p.Digest = pv.Closure.Digest
	} else {
		cl, err := f.svc.DigestForTest(f.person("ada"), p)
		require.NoError(f.t, err)
		p.Digest = cl
	}
	req, err := f.svc.File(context.Background(), conn.ID, p, runID, chatID)
	require.NoError(f.t, err)
	return req, chatID
}

func (f *fixture) cardsOf(chatID string) []*core.Approval {
	f.t.Helper()
	all, err := store.NewApprovalExtStore(f.repo.ORM()).(interface {
		ListApprovalsByChat(ctx context.Context, chatID string) ([]*core.Approval, error)
	}).ListApprovalsByChat(context.Background(), chatID)
	require.NoError(f.t, err)
	return all
}

// A run refused the connection files a request: idempotent per
// (connection, workflow, digest), and one informational card in its chat.
func TestFileIsIdempotentAndRaisesOneCard(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	first, chatID := f.requested(conn, d)
	again, err := f.svc.File(context.Background(), conn.ID, first.Workflow, first.RunID, chatID)
	require.NoError(t, err)
	assert.Equal(t, first.ID, again.ID, "the same version asked twice is one request")
	cards := f.cardsOf(chatID)
	require.Len(t, cards, 1, "one card per request")
	card := cards[0].ConnectionGrantCard()
	require.NotNil(t, card)
	assert.Equal(t, first.ID, card.RequestID)
	assert.Equal(t, "Attio", card.ConnectionName)
	assert.Equal(t, orgA, card.OrgID)
	assert.Equal(t, "mel", card.RequestedBy, "asked on behalf of the chat's person")
	assert.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING), cards[0].Status)
	assert.Contains(t, cards[0].Title, "Settings → Integrations → Attio → Requests")
	assert.NotContains(t, cards[0].Title, "\n\n\n")
}

// A run and a chat that disagree name no chat: nothing is filed for a chat
// that is not the run's.
func TestFileNeedsTheRunsOwnChat(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	otherChat, _ := f.run("wes")
	_, runID := f.run("mel")
	p := account(d.ID)
	p.Digest = "wfc1:abc"
	_, err := f.svc.File(context.Background(), conn.ID, p, runID, otherChat)
	requireCode(t, err, connect.CodeFailedPrecondition)
	// A connection that is gone files nothing.
	_, err = f.svc.File(context.Background(), "nope", p, runID, "")
	requireCode(t, err, connect.CodeNotFound)
}

// Approving re-computes the digest now and binds the grant to it: the old
// version is replaced, the request is approved and its card closes.
func TestDecideApprovesAtTheCurrentDigestAndClosesTheCard(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	req, chatID := f.requested(conn, d)

	got, grant, err := f.svc.Decide(f.person("ada"), f.access("ada"), connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: req.Workflow.Digest})
	require.NoError(t, err)
	assert.Equal(t, core.GrantRequestApproved, got.Status)
	assert.Equal(t, "ada", got.DecidedBy)
	require.NotNil(t, grant)
	assert.Equal(t, req.Workflow.Digest, grant.Principal.Digest)
	assert.Equal(t, req.ID, grant.RequestID)
	_, err = f.matchGrant(conn.ID, req.Workflow)
	require.NoError(t, err)
	cards := f.cardsOf(chatID)
	require.Len(t, cards, 1)
	assert.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), cards[0].Status)

	// Decided once.
	_, _, err = f.svc.Decide(f.person("ada"), f.access("ada"), connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: req.Workflow.Digest})
	requireCode(t, err, connect.CodeFailedPrecondition)
}

// A workflow that changed since the request: the request is marked stale, the
// approval is refused with connection_grant_request_stale, and nothing is
// granted. The next run files a new request for the new version.
func TestDecideRefusesAndMarksAStaleRequest(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	req, chatID := f.requested(conn, d)
	f.editDraft(d.ID, workflowYAML("crm-sync", conn.ID)+"# edited\n")

	_, _, err := f.svc.Decide(f.person("ada"), f.access("ada"), connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: req.Workflow.Digest})
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.Equal(t, connectiongrants.ReasonRequestStale, reasonOf(err))
	assert.Contains(t, svcMessage(err), "the workflow changed since this request; the next run will file a new one")
	stored, err := store.GetGrantRequest(context.Background(), f.repo.ORM(), conn.ID, req.ID)
	require.NoError(t, err)
	assert.Equal(t, core.GrantRequestStale, stored.Status)
	all, err := f.svc.ListGrantsForTest(context.Background(), conn.ID)
	require.NoError(t, err)
	assert.Empty(t, all, "nothing is granted")
	cards := f.cardsOf(chatID)
	require.Len(t, cards, 1)
	assert.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED), cards[0].Status, "the card closes")
	// A fresh run files a new request for the new version.
	_, runID := f.run("mel")
	newP := account(d.ID)
	cl, err := f.svc.DigestForTest(f.person("ada"), newP)
	require.NoError(t, err)
	require.NotEmpty(t, cl, "the edited workflow has a digest: %s", f.svc.ReasonForTest(f.person("ada"), newP))
	newP.Digest = cl
	req2, err := f.svc.File(f.person("ada"), conn.ID, newP, runID, "")
	require.NoError(t, err)
	assert.NotEqual(t, req.ID, req2.ID)
}

func svcMessage(err error) string { return svcerrMessage(err) }

// reviewed_digest must be both the request's and the workflow's current one.
func TestDecideChecksTheReviewedDigest(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	req, _ := f.requested(conn, d)

	_, _, err := f.svc.Decide(f.person("ada"), f.access("ada"), connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: "wfc1:somethingelse"})
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.Equal(t, connectiongrants.ReasonReviewedDigestMismatch, reasonOf(err))
	stored, err := store.GetGrantRequest(context.Background(), f.repo.ORM(), conn.ID, req.ID)
	require.NoError(t, err)
	assert.Equal(t, core.GrantRequestPending, stored.Status, "a refused review leaves the request pending")
	// Denying needs no review.
	got, grant, err := f.svc.Decide(f.person("ada"), f.access("ada"), connectiongrants.Decision{RequestID: req.ID, Approve: false, ReviewedDigest: "wfc1:x"})
	require.NoError(t, err)
	assert.Nil(t, grant)
	assert.Equal(t, core.GrantRequestDenied, got.Status)
	kinds := f.eventKinds(conn.ID)
	assert.Contains(t, kinds, core.ConnectionEventGrantDenied, "a denial is recorded")
}

func (f *fixture) eventKinds(connID string) []string {
	f.t.Helper()
	evs, err := store.QueryConnectionEvents(context.Background(), f.repo.ORM(), core.ConnectionEventFilter{ConnectionID: connID, Limit: 500})
	require.NoError(f.t, err)
	var out []string
	for _, e := range evs {
		out = append(out, e.Kind)
	}
	return out
}

// Deciding is for a person who administers the connection's own org. Another
// org's admin, a member, the requester, an agent credential and a request id
// named with the wrong org all fail; and the request stays pending.
func TestDecideIsAdminPersonOnlyAndScopedToTheConnection(t *testing.T) {
	f := newFixture(t)
	connA := f.connection(orgA, "ada", "A's")
	f.connection(orgB, "bob", "Bs")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", connA.ID), true)
	req, _ := f.requested(connA, d)
	approve := connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: req.Workflow.Digest}

	// bob administers B: A's request is not found for him, whatever he names.
	for _, hint := range []string{"", orgA, orgB} {
		_, _, err := f.svc.Decide(f.person("bob"), connectiongrants.Access{Caller: "bob", OrgHint: hint}, approve)
		requireCode(t, err, connect.CodeNotFound)
	}
	// The requester, a plain member of A.
	_, _, err := f.svc.Decide(f.person("mel"), f.access("mel"), approve)
	requireCode(t, err, connect.CodeNotFound)
	// ada through an agent's credential: human_only, and not found is not
	// said instead.
	for _, c := range []auth.Credential{auth.CredentialAccessToken, auth.CredentialOAuthClient, auth.CredentialUnknown} {
		_, _, err = f.svc.Decide(f.as("ada", c), f.access("ada"), approve)
		requireCode(t, err, connect.CodePermissionDenied)
		assert.Equal(t, "human_only", reasonOf(err))
	}
	// ada, naming the wrong org: not found.
	_, _, err = f.svc.Decide(f.person("ada"), connectiongrants.Access{Caller: "ada", OrgHint: orgB}, approve)
	requireCode(t, err, connect.CodeNotFound)
	// A request that does not exist.
	_, _, err = f.svc.Decide(f.person("ada"), f.access("ada"), connectiongrants.Decision{RequestID: "nope", Approve: true})
	requireCode(t, err, connect.CodeNotFound)

	stored, err := store.GetGrantRequest(context.Background(), f.repo.ORM(), connA.ID, req.ID)
	require.NoError(t, err)
	assert.Equal(t, core.GrantRequestPending, stored.Status)
	all, err := f.svc.ListGrantsForTest(context.Background(), connA.ID)
	require.NoError(t, err)
	assert.Empty(t, all)
	// The org's owner, a person, is an administrator too.
	_, _, err = f.svc.Decide(f.person("olga"), f.access("olga"), approve)
	require.NoError(t, err)
}

// An outage while reading the decider's role is Unavailable, not an allow and
// not a denial that hides the request.
func TestDecideFailsClosedOnAnOutage(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	req, _ := f.requested(conn, d)
	ctx := connectiongrants.WithMembership(f.person("ada"), outage{})
	_, _, err := f.svc.Decide(ctx, f.access("ada"), connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: req.Workflow.Digest})
	requireCode(t, err, connect.CodeUnavailable)
}

// The card carries no review of the workflow: its Approve is refused with
// connection_grant_review_required, for the administrator as for anyone, and
// its Deny is the same decision as the settings page's.
func TestDecideFromCardApproveNeedsAReviewAndDenyDoesNot(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	req, chatID := f.requested(conn, d)

	// mel owns the chat and filed the request; she cannot decide it.
	err := f.svc.DecideFromCard(f.person("mel"), "mel", req.ID, true)
	requireCode(t, err, connect.CodeNotFound)
	// ada administers the connection, but the card shows her no workflow.
	err = f.svc.DecideFromCard(f.person("ada"), "ada", req.ID, true)
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.Equal(t, connectiongrants.ReasonReviewRequired, reasonOf(err))
	stored, err := store.GetGrantRequest(context.Background(), f.repo.ORM(), conn.ID, req.ID)
	require.NoError(t, err)
	assert.Equal(t, core.GrantRequestPending, stored.Status)
	all, err := f.svc.ListGrantsForTest(context.Background(), conn.ID)
	require.NoError(t, err)
	assert.Empty(t, all)

	require.NoError(t, f.svc.DecideFromCard(f.person("ada"), "ada", req.ID, false))
	cards := f.cardsOf(chatID)
	require.Len(t, cards, 1)
	assert.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED), cards[0].Status)
}

// An approval names the digest the administrator reviewed: none is refused
// with connection_grant_review_required, leaving the request pending.
func TestDecideApproveNeedsAReviewedDigest(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	req, _ := f.requested(conn, d)
	_, _, err := f.svc.Decide(f.person("ada"), f.access("ada"), connectiongrants.Decision{RequestID: req.ID, Approve: true})
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.Equal(t, connectiongrants.ReasonReviewRequired, reasonOf(err))
	stored, err := store.GetGrantRequest(context.Background(), f.repo.ORM(), conn.ID, req.ID)
	require.NoError(t, err)
	assert.Equal(t, core.GrantRequestPending, stored.Status)
}
