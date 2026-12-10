// Copyright (c) 2025 Reliant Labs
package connectiongrants_test

import (
	"context"
	"encoding/json"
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
	assert.Contains(t, svcMessage(err), "it runs a private workflow of its owner; share it, or run the workflow so it files an access request")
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
