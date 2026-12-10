// Copyright (c) 2025 Reliant Labs
package connectiongrants_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cfg "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/connectiongrants"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

const senderFile = ".reliant/workflows/sender.yaml"

const parentRunsSender = `name: parent
description: runs a sender
nodes:
  - id: send
    type: workflow
    ref: sender
entry: [send]
`

// runIn makes a chat of user in projectID, started as origin, and a run of it.
func (f *fixture) runIn(user, projectID string, origin core.ChatOrigin) (chatID, runID string) {
	f.t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	chatID, runID = uuid.NewString(), uuid.NewString()
	require.NoError(f.t, f.repo.CreateChat(ctx, &db.Chat{ID: chatID, Title: "chat", ProjectID: projectID, UserID: user, Origin: origin, CreatedAt: now, UpdatedAt: now}))
	require.NoError(f.t, f.repo.CreateWorkflow(ctx, &db.Workflow{ID: runID, ChatID: chatID, WorkflowName: "w", Thread: runID, Status: db.Active(), CreatedAt: now, OwnerUserID: &user}))
	return chatID, runID
}

// collision is an account workflow that runs `sender`, where both the owner's
// account and the project hold a workflow of that name.
func (f *fixture) collision(conn *core.Connection) (parent *core.WorkflowDraft, projectID string) {
	f.t.Helper()
	f.draft("mel", orgA, "sender", workflowYAML("sender", conn.ID), true)
	parent = f.draft("mel", orgA, "parent", parentRunsSender, true)
	projectID = f.project("mel", orgA)
	f.syncProject(projectID, cfg.StoredWorkflow{Slug: "sender", Name: "sender", RelativePath: senderFile, YAMLContent: workflowYAML("sender", conn.ID) + "# the project's\n"})
	return parent, projectID
}

// A run started by an automation resolves the project's workflow before the
// owner's own of the same name; a request filed from it is approved against
// the digest that run computed, not the account-first one.
func TestAnAutomationRunsRequestIsDigestedProjectFirstAndApprovable(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	parent, projectID := f.collision(conn)
	chatID, runID := f.runIn("mel", projectID, core.ChatOriginAutomation)
	_, userRunID := f.runIn("mel", projectID, core.ChatOriginUser)

	p := account(parent.ID)
	automation, err := f.svc.DigestInRunForTest(context.Background(), p, runID)
	require.NoError(t, err)
	byHand, err := f.svc.DigestInRunForTest(context.Background(), p, userRunID)
	require.NoError(t, err)
	require.NotEmpty(t, automation)
	require.NotEmpty(t, byHand)
	require.NotEqual(t, automation, byHand, "the two orders resolve `sender` to different definitions")

	p.Digest = automation
	req, err := f.svc.File(context.Background(), conn.ID, p, runID, chatID)
	require.NoError(t, err)
	assert.Equal(t, core.GrantRequestContext{UserID: "mel", ProjectID: projectID, ProjectFirst: true}, req.Context)

	ctx, a := f.person("ada"), f.access("ada")
	_, pv, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), req.ID)
	require.NoError(t, err)
	assert.Equal(t, automation, pv.Closure.Digest, "the preview of a request is in the request's context")
	_, grant, err := f.svc.Decide(ctx, a, connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: pv.Closure.Digest})
	require.NoError(t, err)
	assert.Equal(t, automation, grant.Principal.Digest)
}

// The same collision from a person's chat resolves account-first: the request
// digest and the recompute agree there too.
func TestAPersonsRunsRequestIsDigestedAccountFirstAndApprovable(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	parent, projectID := f.collision(conn)
	chatID, runID := f.runIn("mel", projectID, core.ChatOriginUser)
	p := account(parent.ID)
	digest, err := f.svc.DigestInRunForTest(context.Background(), p, runID)
	require.NoError(t, err)
	p.Digest = digest
	req, err := f.svc.File(context.Background(), conn.ID, p, runID, chatID)
	require.NoError(t, err)
	assert.False(t, req.Context.ProjectFirst)

	_, _, err = f.svc.Decide(f.person("ada"), f.access("ada"), connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: digest})
	require.NoError(t, err)
}

// A request made from the web with a project hint is approved in that
// project, not against the workflow's default context.
func TestARequestAccessWithAProjectHintRecomputesInThatProject(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	parent, projectID := f.collision(conn)
	req, err := f.svc.RequestAccess(f.person("mel"), connectiongrants.Access{Caller: "mel", ProjectHint: projectID}, conn.ID, account(parent.ID), "")
	require.NoError(t, err)
	assert.Equal(t, projectID, req.Context.ProjectID)
	_, _, err = f.svc.Decide(f.person("ada"), f.access("ada"), connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: req.Workflow.Digest})
	require.NoError(t, err, "the request's own context, never the administrator's default")
}

// A recompute that yields no digest says nothing of the workflow changing:
// the request stays pending, and is not marked stale.
func TestDecideLeavesTheRequestPendingWhenTheDigestCannotBeRecomputed(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	req, chatID := f.requested(conn, d)
	f.editDraft(d.ID, "not: [valid")

	_, _, err := f.svc.Decide(f.person("ada"), f.access("ada"), connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: req.Workflow.Digest})
	require.Error(t, err)
	stored, gerr := store.GetGrantRequest(context.Background(), f.repo.ORM(), conn.ID, req.ID)
	require.NoError(t, gerr)
	assert.Equal(t, core.GrantRequestPending, stored.Status)
	cards := f.cardsOf(chatID)
	require.Len(t, cards, 1)
	assert.Equal(t, int32(1), cards[0].Status, "the card stays pending")
}

// A request id of another workflow, or of another connection, previews
// nothing.
func TestPreviewOfARequestNamesItsOwnWorkflowAndConnection(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	other := f.connection(orgA, "ada", "Other")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	e := f.draft("mel", orgA, "other", workflowYAML("other", conn.ID), true)
	req, _ := f.requested(conn, d)
	ctx, a := f.person("ada"), f.access("ada")

	_, _, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(e.ID), req.ID)
	requireCode(t, err, connect.CodeNotFound)
	_, _, err = f.svc.PreviewWorkflow(ctx, a, other.ID, account(d.ID), req.ID)
	requireCode(t, err, connect.CodeNotFound)
	_, pv, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(d.ID), req.ID)
	require.NoError(t, err)
	assert.Equal(t, req.Workflow.Digest, pv.Closure.Digest)
}

// A request decided another way leaves no open card behind: the next attempt
// to decide it closes the card.
func TestDecidingADecidedRequestClosesItsCard(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	req, chatID := f.requested(conn, d)
	_, err := store.DecideGrantRequest(context.Background(), f.repo.ORM(), conn.ID, req.ID, core.GrantRequestDenied, "ada")
	require.NoError(t, err)
	require.Equal(t, int32(1), f.cardsOf(chatID)[0].Status)

	_, _, err = f.svc.Decide(f.person("ada"), f.access("ada"), connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: req.Workflow.Digest})
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.NotEqual(t, int32(1), f.cardsOf(chatID)[0].Status, "the card no longer reads pending")
}

// A request that was decided gets no card from a late filing, and a new
// request for the same version is a new request with its own card.
func TestFilingAgainAfterADenialRaisesACardOnlyForTheNewRequest(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	req, chatID := f.requested(conn, d)
	require.NoError(t, f.svc.DecideFromCard(f.person("ada"), "ada", req.ID, false))
	again, err := f.svc.File(context.Background(), conn.ID, req.Workflow, req.RunID, chatID)
	require.NoError(t, err)
	assert.NotEqual(t, req.ID, again.ID)
	assert.Len(t, f.cardsOf(chatID), 2)
}

// Option C counts only the workflow's owner's request: a request of someone
// else for it does not open it to the administrator.
func TestOnlyTheOwnersRequestOpensAPrivateWorkflowToTheAdmin(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	private := f.draft("mel", orgA, "gtm-crm-sync", workflowYAML("gtm-crm-sync", conn.ID), false)
	p := account(private.ID)
	digest, err := f.svc.DigestForTest(f.person("mel"), p)
	require.NoError(t, err)
	wes := p
	wes.Digest = "wfc1:another-version"
	_, _, err = store.UpsertGrantRequest(context.Background(), f.repo.ORM(), &core.ConnectionGrantRequest{ConnectionID: conn.ID, Workflow: wes, RequestedBy: "wes"})
	require.NoError(t, err)
	p.Digest = digest

	_, _, err = f.svc.PreviewWorkflow(f.person("ada"), f.access("ada"), conn.ID, account(private.ID), "")
	assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err), "wes is not the workflow's owner")
	_, _, err = store.UpsertGrantRequest(context.Background(), f.repo.ORM(), &core.ConnectionGrantRequest{ConnectionID: conn.ID, Workflow: p, RequestedBy: "mel"})
	require.NoError(t, err)
	_, _, err = f.svc.PreviewWorkflow(f.person("ada"), f.access("ada"), conn.ID, account(private.ID), "")
	require.NoError(t, err)
}

// A step whose connection is an expression the input defaults cannot resolve
// may name the connection at run time, and the preview says so.
func TestPreviewFlagsAStepThatMayNameTheConnection(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	yaml := `name: dynamic
description: takes its connection from the caller
inputs:
  which:
    type: string
nodes:
  - id: send
    type: action
    uses: http/request@1
    connection: "{{ inputs.which }}"
    with:
      url: https://api.example.com/v1/items
      method: GET
entry: [send]
`
	d := f.draft("mel", orgA, "dynamic", yaml, true)
	_, pv, err := f.svc.PreviewWorkflow(f.person("ada"), f.access("ada"), conn.ID, account(d.ID), "")
	require.NoError(t, err)
	require.Len(t, pv.References, 1)
	assert.True(t, pv.References[0].MayName)
	assert.Equal(t, "send", pv.References[0].NodeID)
}

// The access request card waits on no run, so it must not make its chat read
// AWAITING_INPUT (activity 2) or count as a blocker of the run.
func TestTheCardDoesNotMakeItsChatAwaitInput(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	req, chatID := f.requested(conn, d)
	require.Len(t, f.cardsOf(chatID), 1)
	require.Equal(t, core.GrantRequestPending, req.Status)

	chat, err := store.GetChat(context.Background(), f.repo.ORM(), chatID)
	require.NoError(t, err)
	if chat.Activity != nil {
		assert.NotEqual(t, 2, *chat.Activity, "AWAITING_INPUT")
	}
	n, err := store.CountOtherPendingBlockers(context.Background(), f.repo.ORM(), chatID, "someone-else")
	require.NoError(t, err)
	assert.Zero(t, n, "an informational card blocks no run")
}
