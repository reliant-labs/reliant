// Copyright (c) 2025 Reliant Labs
package connectiongrants_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connectiongrants"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// The GTM-linked copy of a workflow: owned by one member, stamped with the
// org (what LinkCampaignWorkflow's AssignOrg does) and NOT shared. An org
// admin who is not its owner reads it only while an access request for
// exactly that workflow is pending on the connection (or a grant is live).
func TestAnAdminReadsAPrivateOrgWorkflowOnlyWhileItIsRequested(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	private := f.draft("mel", orgA, "gtm-crm-sync", workflowYAML("gtm-crm-sync", conn.ID), false)
	ctx, a := f.person("ada"), f.access("ada")

	// No request: preview, grant and a plain member's lookalike are refused,
	// with the way forward.
	_, _, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(private.ID), "")
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))
	assert.Contains(t, svcMessage(err), "only its owner can put this workflow up for review: they run it once so it files an access request")
	_, err = f.grantNow(ctx, a, conn.ID, account(private.ID))
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))

	// The owner's run files a request: now the admin reads exactly that
	// workflow, previews it, and approves it.
	req, _ := f.requested(conn, private)
	_, pv, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(private.ID), "")
	require.NoError(t, err)
	assert.Equal(t, req.Workflow.Digest, pv.Closure.Digest)
	_, grant, err := f.svc.Decide(ctx, a, connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: pv.Closure.Digest})
	require.NoError(t, err)
	assert.Equal(t, pv.Closure.Digest, grant.Principal.Digest)

	// The request does not widen anything else: another private workflow of
	// the same member, with no request, stays unreadable on this connection.
	other := f.draft("mel", orgA, "other", workflowYAML("other", conn.ID), false)
	_, _, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, account(other.ID), "")
	assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))
	// ... and a request on ANOTHER connection does not open this one's read.
	conn2 := f.connection(orgA, "ada", "Other")
	_, _, err = f.svc.PreviewWorkflow(ctx, f.access("ada"), conn2.ID, account(private.ID), "")
	assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))
}

// A workflow its owner shared with the organization is readable with no
// request: that is an admin's ordinary read.
func TestAnAdminReadsASharedWorkflowWithoutARequest(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	shared := f.draft("mel", orgA, "gtm-crm-sync", workflowYAML("gtm-crm-sync", conn.ID), true)
	_, pv, err := f.svc.PreviewWorkflow(f.person("ada"), f.access("ada"), conn.ID, account(shared.ID), "")
	require.NoError(t, err)
	assert.NotEmpty(t, pv.Closure.Digest)
	assert.Contains(t, pv.Closure.Root().YAML, "crm_connection")
	_, err = f.grantNow(f.person("ada"), f.access("ada"), conn.ID, account(shared.ID))
	require.NoError(t, err)
}

// A workflow of another organization, or of an org-less owner, is not found
// for this connection, however it is shared and whoever asks.
func TestAWorkflowOfAnotherOrganizationIsNotFound(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	foreign := f.draft("bob", orgB, "foreign", workflowYAML("foreign", conn.ID), true)
	orgless := f.draft("mel", "", "orgless", workflowYAML("orgless", conn.ID), false)
	for _, d := range []*core.WorkflowDraft{foreign, orgless} {
		_, _, err := f.svc.PreviewWorkflow(f.person("ada"), f.access("ada"), conn.ID, account(d.ID), "")
		requireCode(t, err, connect.CodeNotFound)
		_, err = f.grantNow(f.person("ada"), f.access("ada"), conn.ID, account(d.ID))
		requireCode(t, err, connect.CodeNotFound)
	}
	// A personal connection takes only its owner's workflows.
	mine := f.connection("", "mel", "Mine")
	theirs := f.draft("wes", "", "wes-own", workflowYAML("wes-own", mine.ID), false)
	_, _, err := f.svc.PreviewWorkflow(f.person("mel"), f.access("mel"), mine.ID, account(theirs.ID), "")
	requireCode(t, err, connect.CodeNotFound)
}

// A member asks for access to a workflow they can read; a workflow they
// cannot read is not found, and a request made twice is one request.
func TestRequestAccessIsForMembersOfTheConnectionsOrg(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	shared := f.draft("mel", orgA, "shared", workflowYAML("shared", conn.ID), true)
	private := f.draft("wes", orgA, "private", workflowYAML("private", conn.ID), false)

	r1, err := f.svc.RequestAccess(f.person("mel"), f.access("mel"), conn.ID, account(shared.ID), "")
	require.NoError(t, err)
	r2, err := f.svc.RequestAccess(f.person("wes"), f.access("wes"), conn.ID, account(shared.ID), "")
	require.NoError(t, err)
	assert.Equal(t, r1.ID, r2.ID, "the same version is one pending request, whoever asks")
	assert.NotEmpty(t, r1.Workflow.Digest, "the server computed the digest")

	// Not a member of the connection's org: not allowed. bob is B's admin.
	_, err = f.svc.RequestAccess(f.person("bob"), f.access("bob"), conn.ID, account(shared.ID), "")
	requireCode(t, err, connect.CodePermissionDenied)
	// A workflow the caller cannot read looks absent.
	_, err = f.svc.RequestAccess(f.person("mel"), f.access("mel"), conn.ID, account(private.ID), "")
	requireCode(t, err, connect.CodeNotFound)
	// A connection that takes no grants takes no requests.
	legacy := f.connection(orgA, "ada", "Legacy")
	_, err = f.repoExec(`UPDATE connections SET access_mode = 'owner' WHERE id = ?`, legacy.ID)
	require.NoError(t, err)
	_, err = f.svc.RequestAccess(f.person("mel"), f.access("mel"), legacy.ID, account(shared.ID), "")
	requireCode(t, err, connect.CodeFailedPrecondition)
	// Members see no requests: only an administrator lists them.
	_, _, err = f.svc.ListRequests(f.person("mel"), connectiongrants.Access{Caller: "mel", OrgHint: orgA}, connectiongrants.RequestFilter{})
	requireCode(t, err, connect.CodePermissionDenied)
}

func (f *fixture) repoExec(q string, args ...any) (any, error) {
	return f.repo.ORM().Bun().ExecContext(context.Background(), q, args...)
}

// The request list is built from the connections the caller administers:
// another org's admin sees none of this org's, an org-wide listing names the
// caller's own org, and an empty set lists nothing.
func TestListRequestsIsScopedToAdministeredConnections(t *testing.T) {
	f := newFixture(t)
	connA := f.connection(orgA, "ada", "A's")
	connB := f.connection(orgB, "bob", "B's")
	d := f.draft("mel", orgA, "crm", workflowYAML("crm", connA.ID), true)
	req, _ := f.requested(connA, d)

	reqs, _, err := f.svc.ListRequests(f.person("ada"), connectiongrants.Access{Caller: "ada", OrgHint: orgA}, connectiongrants.RequestFilter{})
	require.NoError(t, err)
	require.Len(t, reqs, 1)
	assert.Equal(t, req.ID, reqs[0].ID)
	// bob names org A: he does not administer it.
	_, _, err = f.svc.ListRequests(f.person("bob"), connectiongrants.Access{Caller: "bob", OrgHint: orgA}, connectiongrants.RequestFilter{})
	requireCode(t, err, connect.CodePermissionDenied)
	// bob lists his own org: nothing of A's, even naming A's connection.
	reqs, _, err = f.svc.ListRequests(f.person("bob"), connectiongrants.Access{Caller: "bob", OrgHint: orgB}, connectiongrants.RequestFilter{})
	require.NoError(t, err)
	assert.Empty(t, reqs)
	_, _, err = f.svc.ListRequests(f.person("bob"), connectiongrants.Access{Caller: "bob", OrgHint: orgB}, connectiongrants.RequestFilter{ConnectionID: connA.ID})
	requireCode(t, err, connect.CodeNotFound)
	_ = connB
	// A person's own personal connections, with no org named.
	mine := f.connection("", "mel", "Mine")
	own := f.draft("mel", "", "own", workflowYAML("own", mine.ID), false)
	ownReq, _ := f.requested(mine, own)
	reqs, _, err = f.svc.ListRequests(f.person("mel"), connectiongrants.Access{Caller: "mel"}, connectiongrants.RequestFilter{})
	require.NoError(t, err)
	require.Len(t, reqs, 1)
	assert.Equal(t, ownReq.ID, reqs[0].ID)
	// An agent's credential lists an org's requests as human_only.
	_, _, err = f.svc.ListRequests(f.as("ada", 0), connectiongrants.Access{Caller: "ada", OrgHint: orgA}, connectiongrants.RequestFilter{})
	assert.Equal(t, "human_only", reasonOf(err))
}

// A workflow that runs a child: the closure shows both definitions, every
// step that names the connection with a line of ITS OWN definition, and
// editing the child changes the digest.
func TestPreviewShowsChildDefinitionsAndLines(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	child := f.draft("ada", orgA, "sender", workflowYAML("sender", conn.ID), true)
	_ = child
	parentYAML := `name: parent
description: runs a sender
nodes:
  - id: prepare
    type: compute
    outputs:
      x: "1"
  - id: send
    type: workflow
    ref: sender
entry: [prepare]
edges:
  - from: prepare
    to: send
`
	parent := f.draft("ada", orgA, "parent", parentYAML, true)
	// An account workflow that runs others has a digest inside a project.
	ctx, a := f.person("ada"), f.access("ada")
	a.ProjectHint = f.project("ada", orgA)
	_, pv, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), "")
	require.NoError(t, err)
	require.NotEmpty(t, pv.Closure.Digest, pv.Closure.Reason)
	require.Len(t, pv.Closure.Defs, 2)
	assert.Equal(t, parentYAML, pv.Closure.Defs[0].YAML)
	assert.Equal(t, "project://sender", pv.Closure.Defs[1].Ref)

	// The parent names no connection; the child's two steps do, each with
	// its own line of the child's yaml and the host its url names.
	require.Len(t, pv.References, 2)
	for _, r := range pv.References {
		assert.Equal(t, "project://sender", r.WorkflowRef)
		assert.Equal(t, []string{"api.example.com"}, r.URLHosts)
	}
	childYAML := pv.Closure.Defs[1].YAML
	lineOf := func(node string) int {
		for i, l := range splitLines(childYAML) {
			if l == "  - id: "+node {
				return i + 1
			}
		}
		return 0
	}
	byNode := map[string]int{}
	for _, r := range pv.References {
		byNode[r.NodeID] = r.Line
	}
	assert.Equal(t, lineOf("first"), byNode["first"], "an expression over the input default resolves to the id")
	assert.Equal(t, lineOf("second"), byNode["second"], "a literal id")
	assert.NotZero(t, byNode["first"])

	// The digest moves with the child.
	f.editDraft(child.ID, workflowYAML("sender", conn.ID)+"# changed\n")
	_, pv2, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), "")
	require.NoError(t, err)
	assert.NotEqual(t, pv.Closure.Digest, pv2.Closure.Digest)
}

func splitLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// A child that does not belong with the connection (another org's workflow
// the root runs) is never shown, and the root cannot be granted: the
// administrator would be approving what a grant cannot cover or read.
func TestAChildOfAnotherOrganizationIsRefused(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	f.draft("ada", orgB, "elsewhere", workflowYAML("elsewhere", conn.ID), true)
	parent := f.draft("ada", orgA, "parent2", `name: parent2
nodes:
  - id: send
    type: workflow
    ref: elsewhere
entry: [send]
`, true)
	a := f.access("ada")
	a.ProjectHint = f.project("ada", orgA)
	_, _, err := f.svc.PreviewWorkflow(f.person("ada"), a, conn.ID, account(parent.ID), "")
	requireCode(t, err, connect.CodeFailedPrecondition)
	_, err = f.svc.GrantWorkflow(f.person("ada"), a, conn.ID, connectiongrants.Grant{Principal: account(parent.ID), ReviewedDigest: "wfc1:reviewed"})
	requireCode(t, err, connect.CodeFailedPrecondition)
	// A project hint of another organization looks absent.
	a.ProjectHint = f.project("bob", orgB)
	_, _, err = f.svc.PreviewWorkflow(f.person("ada"), a, conn.ID, account(parent.ID), "")
	requireCode(t, err, connect.CodeNotFound)
}

// A workflow with a ref built at run time has no digest and cannot be
// granted: the preview says why instead of showing a digest.
func TestADynamicRefHasNoDigest(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("ada", orgA, "dyn", `name: dyn
inputs:
  which:
    type: string
    default: sender
nodes:
  - id: send
    type: workflow
    ref: "{{ inputs.which }}"
entry: [send]
`, true)
	a := f.access("ada")
	a.ProjectHint = f.project("ada", orgA)
	_, pv, err := f.svc.PreviewWorkflow(f.person("ada"), a, conn.ID, account(d.ID), "")
	require.NoError(t, err)
	assert.Empty(t, pv.Closure.Digest)
	assert.Equal(t, "dynamic_ref", pv.Closure.Reason)
	_, err = f.svc.GrantWorkflow(f.person("ada"), a, conn.ID, connectiongrants.Grant{Principal: account(d.ID), ReviewedDigest: "wfc1:reviewed"})
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.Equal(t, connectiongrants.ReasonDigestUnavailable, reasonOf(err))
}

// The Filer is what the resolver calls.
func TestFilerFilesTheRequest(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	d := f.draft("mel", orgA, "crm", workflowYAML("crm", conn.ID), true)
	chatID, runID := f.run("mel")
	p := account(d.ID)
	digest, err := f.svc.DigestForTest(f.person("ada"), p)
	require.NoError(t, err)
	p.Digest = digest
	require.NoError(t, f.svc.Filer().File(context.Background(), conn.ID, p, runID, chatID))
	reqs, _, err := f.svc.ListRequests(f.person("ada"), connectiongrants.Access{Caller: "ada", OrgHint: orgA}, connectiongrants.RequestFilter{})
	require.NoError(t, err)
	require.Len(t, reqs, 1)
}

// A connection is approved for a workflow with nothing shared (the apps no
// longer offer to share one): the owner's request opens it, and the private child
// it runs, to the administrator, who approves it; the grant keeps it readable.
func TestAConnectionApprovalNeedsNoSharedWorkflow(t *testing.T) {
	f := newFixture(t)
	conn := f.connection(orgA, "ada", "Attio")
	f.draft("mel", orgA, "private-child", workflowYAML("private-child", conn.ID), false)
	parent := f.draft("mel", orgA, "parent", `name: parent
nodes:
  - id: send
    type: workflow
    ref: private-child
entry: [send]
`, false)
	ctx, a := f.person("ada"), f.access("ada")
	a.ProjectHint = f.project("ada", orgA)

	_, _, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), "")
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.Equal(t, connectiongrants.ReasonWorkflowNotReadable, reasonOf(err))

	req, err := f.svc.RequestAccess(f.person("mel"), connectiongrants.Access{Caller: "mel", ProjectHint: f.project("mel", orgA)}, conn.ID, account(parent.ID), "")
	require.NoError(t, err)
	_, pv, err := f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), req.ID)
	require.NoError(t, err)
	require.Len(t, pv.Closure.Defs, 2, "the owner's request shows what it runs")
	_, grant, err := f.svc.Decide(ctx, a, connectiongrants.Decision{RequestID: req.ID, Approve: true, ReviewedDigest: pv.Closure.Digest})
	require.NoError(t, err)
	assert.Equal(t, pv.Closure.Digest, grant.Principal.Digest)

	_, _, err = f.svc.PreviewWorkflow(ctx, a, conn.ID, account(parent.ID), "")
	require.NoError(t, err, "the live grant of the owner's request keeps it readable")

	var shared int
	require.NoError(t, f.repo.ORM().Bun().QueryRowContext(context.Background(), `SELECT count(*) FROM workflow_drafts WHERE visibility = 'org'`).Scan(&shared))
	assert.Zero(t, shared, "approving shares nothing")
}
