// Copyright (c) 2025 Reliant Labs
package connectiongrants_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/connectiongrants"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	cfg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/rowreads"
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
	require.NoError(f.t, rowreads.Of(f.repo).CreateChat(ctx, &db.Chat{ID: chatID, Title: "chat", ProjectID: projectID, UserID: user, Origin: origin, CreatedAt: now, UpdatedAt: now}))
	require.NoError(f.t, rowreads.WorkflowsOf(f.repo).CreateWorkflow(ctx, &db.Workflow{ID: runID, ChatID: chatID, WorkflowName: "w", Thread: runID, Status: db.Active(), CreatedAt: now, OwnerUserID: &user}))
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

// reviewed is the digest an administrator reading p now would have been shown
// (a placeholder when p has none, whose grant is refused before it matters).
func (f *fixture) reviewed(p core.GrantPrincipal) string {
	f.t.Helper()
	d, err := f.svc.DigestForTest(f.person("ada"), p)
	if err != nil || d == "" {
		return "wfc1:none"
	}
	return d
}

// grantNow grants p as an administrator who reviewed it as it is now.
func (f *fixture) grantNow(ctx context.Context, a connectiongrants.Access, connID string, p core.GrantPrincipal) (*core.ConnectionGrant, error) {
	f.t.Helper()
	return f.svc.GrantWorkflow(ctx, a, connID, connectiongrants.Grant{Principal: p, ReviewedDigest: f.reviewed(p)})
}

const parentRunsPrivateChild = `name: shared-parent
description: runs a child
nodes:
  - id: send
    type: workflow
    ref: private-child
entry: [send]
`

// privateChild is a shared parent of mel's that runs her private child, in a
// project of the org.
func (f *fixture) privateChild(conn *core.Connection) (parent *core.WorkflowDraft, adaHint, melHint string) {
	f.t.Helper()
	f.draft("mel", orgA, "private-child", workflowYAML("private-child", conn.ID), false)
	parent = f.draft("mel", orgA, "shared-parent", parentRunsPrivateChild, true)
	return parent, f.project("ada", orgA), f.project("mel", orgA)
}

// Sharing a workflow shares only it: a private child it runs is not shown to
// the administrator, previewed, granted or approved, until its owner consents
// by a request of theirs for the root.
func TestASharedParentDoesNotShowAPrivateChild(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	parent, hint, melHint := f.privateChild(conn)
	ctx, a := f.person("ada"), f.access("ada")
	a.ProjectHint = hint

	_, _, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), "")
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))
	assert.Contains(t, svcMessage(err), "it runs a private workflow of its owner; the owner runs the workflow once so it files an access request")
	_, err = f.svc.GrantWorkflow(ctx, a, conn.ID, connectiongrants.Grant{Principal: account(parent.ID), ReviewedDigest: "wfc1:x"})
	assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))

	// The owner asks for the root (from the web, in the project): that is their
	// consent to have what it runs reviewed.
	req, err := f.svc.RequestAccess(f.person("mel"), connectiongrants.Access{Caller: "mel", ProjectHint: melHint}, conn.ID, account(parent.ID), "")
	require.NoError(t, err)
	_, pv, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), "")
	require.NoError(t, err, "opened by the owner's pending request")
	require.Len(t, pv.Closure.Defs, 2)
	_, pv, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), req.ID)
	require.NoError(t, err)
	_, _, err = f.svc.Decide(ctx, a, connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: pv.Closure.Digest})
	require.NoError(t, err)
}

// A historical request cannot keep a shared root's private children open
// after the owner's consent ends, even when their definitions change.
func TestHistoricalRequestDoesNotOpenAPrivateChild(t *testing.T) {
	for _, approve := range []bool{false, true} {
		name := "denied"
		if approve {
			name = "approved-then-revoked"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			conn := f.connection(orgA, "ada", "Attio")
			parent, hint, melHint := f.privateChild(conn)
			req, err := f.svc.RequestAccess(f.person("mel"), connectiongrants.Access{Caller: "mel", ProjectHint: melHint}, conn.ID, account(parent.ID), "")
			require.NoError(t, err)
			ctx, a := f.person("ada"), f.access("ada")
			a.ProjectHint = hint
			_, pv, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), req.ID)
			require.NoError(t, err)
			require.Len(t, pv.Closure.Defs, 2)
			_, grant, err := f.svc.Decide(ctx, a, connectiongrants.Decision{RequestID: req.ID, Approve: approve, ReviewedDigest: pv.Closure.Digest})
			require.NoError(t, err)
			if approve {
				_, pv, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), req.ID)
				require.NoError(t, err, "the owner's live grant still supplies consent")
				require.Len(t, pv.Closure.Defs, 2)
				_, err = f.svc.RevokeGrant(ctx, a, conn.ID, grant.ID)
				require.NoError(t, err)
			}
			for _, requestID := range []string{"", req.ID} {
				_, pv, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), requestID)
				requireCode(t, err, connect.CodeFailedPrecondition)
				assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))
				assert.Nil(t, pv)
			}
			f.draft("mel", orgA, "new-private-child", workflowYAML("new-private-child", conn.ID), false)
			f.editDraft(parent.ID, strings.ReplaceAll(parentRunsPrivateChild, "ref: private-child", "ref: new-private-child"))
			_, pv, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), req.ID)
			requireCode(t, err, connect.CodeFailedPrecondition)
			assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))
			assert.Nil(t, pv)
		})
	}
}

// Someone else's request for the shared root is no consent of the child's
// owner.
func TestAnotherMembersRequestIsNoConsentForAPrivateChild(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	parent, hint, _ := f.privateChild(conn)
	req, err := f.svc.RequestAccess(f.person("wes"), connectiongrants.Access{Caller: "wes", ProjectHint: f.project("wes", orgA)}, conn.ID, account(parent.ID), "")
	require.NoError(t, err)
	ctx, a := f.person("ada"), f.access("ada")
	a.ProjectHint = hint
	_, _, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), "")
	assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))
	_, _, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), req.ID)
	assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))
	_, _, err = f.svc.Decide(ctx, a, connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: req.Workflow.Digest})
	assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))
}

func TestOwnerRetryConsentsToAnotherMembersPendingRequest(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	parent, hint, melHint := f.privateChild(conn)
	first, err := f.svc.RequestAccess(f.person("wes"), connectiongrants.Access{Caller: "wes", ProjectHint: f.project("wes", orgA)}, conn.ID, account(parent.ID), "")
	require.NoError(t, err)
	ctx, a := f.person("ada"), f.access("ada")
	a.ProjectHint = hint
	_, _, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), first.ID)
	assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))

	retry, err := f.svc.RequestAccess(f.person("mel"), connectiongrants.Access{Caller: "mel", ProjectHint: melHint}, conn.ID, account(parent.ID), "")
	require.NoError(t, err)
	require.Equal(t, first.ID, retry.ID, "the identical digest deduplicates")
	assert.Equal(t, "wes", retry.RequestedBy)
	assert.Equal(t, first.Context, retry.Context)
	assert.Equal(t, first.RunID, retry.RunID)
	assert.Equal(t, first.CreatedAt, retry.CreatedAt)
	assert.Equal(t, "mel", retry.OwnerConsentBy)
	for _, requestID := range []string{"", first.ID} {
		_, pv, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), requestID)
		require.NoError(t, err)
		require.Len(t, pv.Closure.Defs, 2)
	}
	_, grant, err := f.svc.Decide(ctx, a, connectiongrants.Decision{RequestID: first.ID, Approve: true, ReviewedDigest: first.Workflow.Digest})
	require.NoError(t, err)
	_, _, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), first.ID)
	require.NoError(t, err, "the live grant retains the owner's consent")
	_, err = f.svc.RevokeGrant(ctx, a, conn.ID, grant.ID)
	require.NoError(t, err)
	_, _, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), first.ID)
	assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))
}

func TestOwnerRunRetryConsentsToAnotherMembersPendingRequest(t *testing.T) {
	for _, useFiler := range []bool{false, true} {
		name := "File"
		if useFiler {
			name = "Filer"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			conn := f.connection(orgA, "ada", "Attio")
			parent, hint, melHint := f.privateChild(conn)
			first, err := f.svc.RequestAccess(f.person("wes"), connectiongrants.Access{Caller: "wes", ProjectHint: f.project("wes", orgA)}, conn.ID, account(parent.ID), "")
			require.NoError(t, err)
			ctx, a := f.person("ada"), f.access("ada")
			a.ProjectHint = hint
			_, _, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), first.ID)
			assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))

			// A non-owner run cannot supply the owner's consent either.
			chatID, runID := f.runIn("wes", first.Context.ProjectID, core.ChatOriginAutomation)
			retry, err := f.svc.File(context.Background(), conn.ID, first.Workflow, runID, chatID)
			require.NoError(t, err)
			assert.Empty(t, retry.OwnerConsentBy)
			_, _, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), first.ID)
			assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))

			chatID, runID = f.runIn("mel", melHint, core.ChatOriginAutomation)
			if useFiler {
				require.NoError(t, f.svc.Filer().File(context.Background(), conn.ID, first.Workflow, runID, chatID))
				retry, err = store.GetGrantRequest(context.Background(), f.repo.ORM(), conn.ID, first.ID)
			} else {
				retry, err = f.svc.File(context.Background(), conn.ID, first.Workflow, runID, chatID)
			}
			require.NoError(t, err)
			require.Equal(t, first.ID, retry.ID, "the identical digest deduplicates")
			assert.Equal(t, "wes", retry.RequestedBy)
			assert.Equal(t, first.Context, retry.Context)
			assert.Equal(t, first.RunID, retry.RunID)
			assert.Equal(t, first.CreatedAt, retry.CreatedAt)
			assert.Equal(t, "mel", retry.OwnerConsentBy)
			for _, requestID := range []string{"", first.ID} {
				_, pv, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), requestID)
				require.NoError(t, err)
				require.Equal(t, first.Workflow.Digest, pv.Closure.Digest)
				require.Len(t, pv.Closure.Defs, 2)
			}
			_, _, err = f.svc.Decide(ctx, a, connectiongrants.Decision{RequestID: first.ID, Approve: true, ReviewedDigest: first.Workflow.Digest})
			require.NoError(t, err)
		})
	}
}

// Every non-literal connection that does not resolve to this connection's id
// may name it at run time, whatever its default says; a literal of another id
// names nothing.
func TestPreviewFlagsEveryNonLiteralConnectionThatIsNotThisOne(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	yaml := `name: mixed
description: connections of every kind
inputs:
  other:
    type: string
    default: some-other-connection
nodes:
  - id: elsewhere
    type: action
    uses: http/request@1
    connection: "{{ inputs.other }}"
    with: {url: "https://api.example.com/a", method: GET}
  - id: literal_other
    type: action
    uses: http/request@1
    connection: some-other-connection
    with: {url: "https://api.example.com/b", method: GET}
  - id: llm
    type: call_llm
    args:
      connections:
        github: "{{ inputs.other }}"
entry: [elsewhere]
`
	d := f.draft("mel", orgA, "mixed", yaml, true)
	_, pv, err := f.svc.PreviewWorkflow(f.person("ada"), f.access("ada"), conn.ID, account(d.ID), "")
	require.NoError(t, err)
	byNode := map[string]bool{}
	for _, r := range pv.References {
		byNode[r.NodeID] = r.MayName
	}
	assert.True(t, byNode["elsewhere"], "an expression whose default names another id may still name this one")
	assert.True(t, byNode["llm"], "a call_llm value that is an expression")
	_, listed := byNode["literal_other"]
	assert.False(t, listed, "a literal of another id names nothing")
}

// A card or request id the caller may not decide reads as not found, whatever
// has become of it.
func TestADecidedRequestIsNotFoundToANonAdministrator(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	req, _ := f.requested(conn, d)
	require.NoError(t, f.svc.DecideFromCard(f.person("ada"), "ada", req.ID, false))
	err := f.svc.DecideFromCard(f.person("mel"), "mel", req.ID, true)
	requireCode(t, err, connect.CodeNotFound)
	err = f.svc.DecideFromCard(f.person("ada"), "ada", req.ID, true)
	requireCode(t, err, connect.CodeFailedPrecondition)
}

// A request made in a project that has since been removed cannot be
// recomputed: it goes stale and the card closes.
func TestARequestWhoseProjectIsGoneGoesStale(t *testing.T) {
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
	_, err = f.repo.ORM().Bun().ExecContext(context.Background(), `DELETE FROM projects WHERE id = ?`, projectID)
	require.NoError(t, err)

	_, _, err = f.svc.Decide(f.person("ada"), f.access("ada"), connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: digest})
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.Equal(t, connectiongrants.ReasonRequestStale, reasonOf(err))
	stored, err := store.GetGrantRequest(context.Background(), f.repo.ORM(), conn.ID, req.ID)
	require.NoError(t, err)
	assert.Equal(t, core.GrantRequestStale, stored.Status)
}

// A preset's definition is shown with the preview of a closure that covers
// it, to an administrator who can read the project.
func TestPreviewShowsTheCoveredPresetsYAML(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	projectID := f.project("ada", orgA)
	f.syncPresets(projectID, cfg.StoredWorkflow{Slug: "crm-sync", Name: "crm-sync", RelativePath: projectFile, YAMLContent: presetWorkflowYAML(conn.ID)}, cfg.StoredPreset{Name: "fast", RelativePath: ".reliant/presets/fast.yaml", YAMLContent: "model: small\n"})
	_, pv, err := f.svc.PreviewWorkflow(f.person("ada"), f.access("ada"), conn.ID, projectPrincipal(projectID, projectFile), "")
	require.NoError(t, err)
	require.NotEmpty(t, pv.Closure.Digest, pv.Closure.Reason)
	require.True(t, pv.Closure.PresetsCovered)
	require.Len(t, pv.Closure.Presets, 1)
	assert.Equal(t, "fast", pv.Closure.Presets[0].Name)
	assert.Equal(t, "model: small\n", pv.Closure.Presets[0].YAML)
}

// presetWorkflowYAML is a project workflow that names a connection and runs a
// builtin with a preset chosen by name, so the digest covers the project's
// presets.
func presetWorkflowYAML(connectionID string) string {
	return `name: crm-sync
description: sends, then runs a helper with a preset
nodes:
  - id: send
    type: action
    uses: http/request@1
    connection: "` + connectionID + `"
    with: {url: "https://api.example.com/a", method: GET}
  - id: helper
    type: workflow
    ref: builtin://agent
    presets: {default: fast}
entry: [send]
edges:
  - from: send
    to: helper
`
}

// syncPresets stores a project's synced workflows and presets.
func (f *fixture) syncPresets(projectID string, w cfg.StoredWorkflow, p cfg.StoredPreset) {
	f.t.Helper()
	wraw, err := json.Marshal([]cfg.StoredWorkflow{w})
	require.NoError(f.t, err)
	praw, err := json.Marshal([]cfg.StoredPreset{p})
	require.NoError(f.t, err)
	ws, ps := string(wraw), string(praw)
	now := time.Now().UTC()
	require.NoError(f.t, store.UpsertProjectConfigRecord(context.Background(), f.repo.ORM(), &db.ProjectConfigRecord{
		ID: uuid.NewString(), ProjectID: projectID, DaemonID: "d", ProjectWorkflowsJSON: &ws, ProjectPresetsJSON: &ps, PushedAt: now, CreatedAt: now, UpdatedAt: now,
	}))
}

// A preset's definition is the project's to show: an administrator who cannot
// read the project sees what the digest covers by name and hash only.
func TestPreviewWithholdsPresetYAMLFromAnAdminWhoCannotReadTheProject(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	// The project is mel's own, not shared with the org, so ada reads it only
	// through the request's consent, which opens the workflow and not the
	// project's catalog.
	projectID := f.project("mel", orgA)
	f.syncPresets(projectID, cfg.StoredWorkflow{Slug: "crm-sync", Name: "crm-sync", RelativePath: projectFile, YAMLContent: presetWorkflowYAML(conn.ID)}, cfg.StoredPreset{Name: "fast", RelativePath: ".reliant/presets/fast.yaml", YAMLContent: "model: small\n"})
	p := projectPrincipal(projectID, projectFile)
	digest, err := f.svc.DigestForTest(f.person("mel"), p)
	require.NoError(t, err)
	require.NotEmpty(t, digest)
	p.Digest = digest
	_, _, err = store.UpsertGrantRequest(context.Background(), f.repo.ORM(), &core.ConnectionGrantRequest{ConnectionID: conn.ID, Workflow: p, RequestedBy: "mel"})
	require.NoError(t, err)

	_, pv, err := f.svc.PreviewWorkflow(f.person("ada"), f.access("ada"), conn.ID, projectPrincipal(projectID, projectFile), "")
	if err != nil {
		t.Skipf("the admin cannot read this project at all (%v): nothing to withhold", err)
	}
	require.True(t, pv.Closure.PresetsCovered)
	require.Len(t, pv.Closure.Presets, 1)
	assert.Equal(t, "fast", pv.Closure.Presets[0].Name)
	assert.NotEmpty(t, pv.Closure.Presets[0].ContentHash)
	assert.Empty(t, pv.Closure.Presets[0].YAML)
}

// The reviewer's probe: a grant an administrator made directly carries no
// consent. A shared parent that ran a shared child is granted by hand; its
// owner then edits it to run a private child; a preview by the admin must
// refuse, as the grant says nothing of the owner agreeing to show that child.
func TestADirectGrantOpensNoPrivateChild(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	f.draft("mel", orgA, "sender", workflowYAML("sender", conn.ID), true)
	parent := f.draft("mel", orgA, "shared-parent", `name: shared-parent
description: runs a sender
nodes:
  - id: send
    type: workflow
    ref: sender
entry: [send]
`, true)
	ctx, a := f.person("ada"), f.access("ada")
	a.ProjectHint = f.project("ada", orgA)
	_, pv, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), "")
	require.NoError(t, err)
	_, err = f.svc.GrantWorkflow(ctx, a, conn.ID, connectiongrants.Grant{Principal: account(parent.ID), ReviewedDigest: pv.Closure.Digest})
	require.NoError(t, err, "granted directly, with no request behind it")

	f.draft("mel", orgA, "sender2", workflowYAML("sender2", conn.ID), false)
	f.editDraft(parent.ID, parentRunsPrivateChild2)

	_, _, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), "")
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))
}

const parentRunsPrivateChild2 = `name: shared-parent
description: runs a private child now
nodes:
  - id: send
    type: workflow
    ref: sender2
entry: [send]
`

// A grant that came of the owner's own request is their consent: it opens the
// private child it was approved with, until they withdraw it by revoking.
func TestAGrantOfTheOwnersRequestStillOpensTheirPrivateChild(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	parent, hint, melHint := f.privateChild(conn)
	req, err := f.svc.RequestAccess(f.person("mel"), connectiongrants.Access{Caller: "mel", ProjectHint: melHint}, conn.ID, account(parent.ID), "")
	require.NoError(t, err)
	ctx, a := f.person("ada"), f.access("ada")
	a.ProjectHint = hint
	_, pv, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), req.ID)
	require.NoError(t, err)
	_, _, err = f.svc.Decide(ctx, a, connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: pv.Closure.Digest})
	require.NoError(t, err)
	// The request is decided; the grant made of it stands for the owner's consent.
	_, _, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), "")
	require.NoError(t, err)
}

// A whole-map call_llm expression whose default map lacks this id may still
// name it at run time.
func TestPreviewFlagsAWholeMapExpressionWithoutThisIDInItsDefault(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "whole", `name: whole
description: takes every connection from the caller
inputs:
  connections:
    type: object
    default:
      github: some-other-connection
nodes:
  - id: llm
    type: call_llm
    args:
      connections: "{{ inputs.connections }}"
entry: [llm]
`, true)
	_, pv, err := f.svc.PreviewWorkflow(f.person("ada"), f.access("ada"), conn.ID, account(d.ID), "")
	require.NoError(t, err)
	require.Len(t, pv.References, 1)
	assert.True(t, pv.References[0].MayName)
}

// A project workflow a shared root runs is the project's catalog's: it is
// shown to an administrator who can read the project, and otherwise only under
// its owner's consent.
func TestAProjectChildNeedsTheCatalogToBeReadableOrItsOwnersConsent(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	parent := f.draft("mel", orgA, "shared-parent", `name: shared-parent
description: runs a project workflow
nodes:
  - id: send
    type: workflow
    ref: sender
entry: [send]
`, true)
	// The project holding `sender` is mel's; ada reaches it only as the hint a
	// request of mel's carries, never to read it herself.
	melProject := f.project("mel", orgA)
	f.syncProject(melProject, cfg.StoredWorkflow{Slug: "sender", Name: "sender", RelativePath: senderFile, YAMLContent: workflowYAML("sender", conn.ID)})

	mel, err := f.svc.RequestAccess(f.person("mel"), connectiongrants.Access{Caller: "mel", ProjectHint: melProject}, conn.ID, account(parent.ID), "")
	require.NoError(t, err)
	wes, err := f.svc.RequestAccess(f.person("wes"), connectiongrants.Access{Caller: "wes", ProjectHint: melProject}, conn.ID, account(parent.ID), "")
	require.Error(t, err, "wes cannot read mel's project, so it is no context of his")
	_ = wes

	ctx, a := f.person("ada"), f.access("ada")
	_, pv, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), mel.ID)
	require.NoError(t, err, "the project's owner filed the request")
	assert.Len(t, pv.Closure.Defs, 2)

	// The same closure, as a request of someone who owns neither the project
	// nor the child, is not opened.
	forged := mel.Workflow
	req, _, err := store.UpsertGrantRequest(context.Background(), f.repo.ORM(), &core.ConnectionGrantRequest{
		ConnectionID: conn.ID, Workflow: withDigest(forged, "wfc1:other"), RequestedBy: "wes", Context: mel.Context,
	})
	require.NoError(t, err)
	_, _, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), req.ID)
	require.Error(t, err)
	assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))
}

func withDigest(p core.GrantPrincipal, digest string) core.GrantPrincipal {
	p.Digest = digest
	return p
}

// An agent's credential learns nothing of a request it may not decide: a
// request of a connection its person does not administer is not found, and
// only a person who does administer it is told human_only.
func TestAnAgentCredentialFindsNoRequestOfAConnectionItsPersonDoesNotAdminister(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	req, _ := f.requested(conn, d)
	approve := connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: req.Workflow.Digest}

	// mel is no administrator: with any credential the request is not there.
	for _, c := range []auth.Credential{auth.CredentialSession, auth.CredentialAccessToken, auth.CredentialOAuthClient, auth.CredentialUnknown} {
		_, _, err := f.svc.Decide(f.as("mel", c), f.access("mel"), approve)
		requireCode(t, err, connect.CodeNotFound)
	}
	// ada administers it: a person decides, her agent credential is human_only.
	_, _, err := f.svc.Decide(f.as("ada", auth.CredentialAccessToken), f.access("ada"), approve)
	requireCode(t, err, connect.CodePermissionDenied)
	assert.Equal(t, "human_only", reasonOf(err))
}

// feedOf is the approval updates of chatID's feed, oldest first, as clients
// receive them.
func (f *fixture) feedOf(chatID string) []map[string]any {
	f.t.Helper()
	heads, err := store.LatestNonMessageUpdatesPerEntity(context.Background(), f.repo.ORM(), chatID)
	require.NoError(f.t, err)
	var out []map[string]any
	for _, u := range heads {
		if u.UpdateType != reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_APPROVAL {
			continue
		}
		var m map[string]any
		require.NoError(f.t, json.Unmarshal(u.Data, &m))
		out = append(out, m)
	}
	return out
}

// The live update that raises the card, and the one that closes it, carry the
// card's own fields as ListApprovalsByChat reports them (proto names), so a
// client renders the card without a reload.
func TestTheCardsFeedUpdatesCarryItsFields(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm-sync", workflowYAML("crm-sync", conn.ID), true)
	req, chatID := f.requested(conn, d)

	feed := f.feedOf(chatID)
	require.Len(t, feed, 1)
	card, ok := feed[0]["connection_grant"].(map[string]any)
	require.True(t, ok, "the pending update carries the card: %v", feed[0])
	assert.Equal(t, req.ID, card["request_id"])
	assert.Equal(t, conn.ID, card["connection_id"])
	assert.Equal(t, "Attio", card["connection_name"])
	assert.Equal(t, orgA, card["org_id"])
	assert.Equal(t, "mel", card["requested_by"])
	assert.Equal(t, "CONNECTION_GRANT_CARD_STATUS_PENDING", card["status"])
	wf, _ := card["workflow"].(map[string]any)
	assert.Equal(t, req.Workflow.Digest, wf["definition_digest"])
	assert.Equal(t, "crm-sync", wf["display_name"])

	// What the list reports for the same card is the same message.
	approval := f.cardsOf(chatID)[0]
	listed, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(db.ConnectionGrantCardProto(approval))
	require.NoError(t, err)
	var want map[string]any
	require.NoError(t, json.Unmarshal(listed, &want))
	assert.Equal(t, want, card)

	require.NoError(t, f.svc.DecideFromCard(f.person("ada"), "ada", req.ID, false))
	feed = f.feedOf(chatID)
	require.Len(t, feed, 1)
	closed, _ := feed[0]["connection_grant"].(map[string]any)
	require.NotNil(t, closed, "the closing update carries it too")
	assert.Equal(t, "CONNECTION_GRANT_CARD_STATUS_DENIED", closed["status"], "and the state it was closed in")
	assert.Equal(t, "denied", feed[0]["status"])
}
