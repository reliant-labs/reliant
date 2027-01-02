// Copyright (c) 2025 Reliant Labs
package connection_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/connectiongrants"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/connection"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

type roleMembership map[string]map[string]string

func (m roleMembership) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	_, ok := m[orgID][userID]
	return ok, true, nil
}
func (m roleMembership) RoleFresh(_ context.Context, userID, orgID string) (string, bool, error) {
	return m[orgID][userID], true, nil
}

type grantRPCFixture struct {
	svc  *connection.Service
	repo *db.TestDB
	m    roleMembership
}

func newGrantRPCFixture(t *testing.T) *grantRPCFixture {
	t.Helper()
	repo := db.NewTestRepo(t)
	orm := repo.ORM()
	grants, err := connectiongrants.New(connectiongrants.Deps{
		Connections: store.NewConnectionExtStore(orm), Grants: store.NewConnectionGrantExtStore(orm),
		Requests: store.NewConnectionGrantRequestExtStore(orm), Drafts: store.NewWorkflowDraftExtStore(orm),
		Projects: store.NewProjectExtStore(orm), Runs: store.NewWorkflowExtStore(orm), Chats: store.NewChatsWithActivityExtStore(orm),
		Source: catalogpintest.Repo(t, repo), Pins: catalogpintest.Repo(t, repo), Tx: repo, Cards: rowreads.WithRepo(repo), Approvals: store.NewApprovalExtStore(orm), Logger: testkit.DiscardLogger(),
	})
	require.NoError(t, err)
	svc := connection.NewTestConnection(t, connection.WithConnectionDeps(connection.Deps{
		Logger: testkit.DiscardLogger(), Config: &config.Config{}, Chats: &connection.StubChats{}, Connections: &connection.StubConnections{}, Grants: grants,
	}))
	return &grantRPCFixture{svc: svc, repo: repo, m: roleMembership{"org-1": {"ada": "admin", "mel": "member"}, "org-2": {"bob": "admin"}}}
}

func (f *grantRPCFixture) as(user string, c auth.Credential) context.Context {
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, user)
	return auth.WithCredential(authz.WithMembership(ctx, f.m), c)
}

func (f *grantRPCFixture) conn(t *testing.T, org string) *core.Connection {
	t.Helper()
	c := &core.Connection{ID: uuid.NewString(), OwnerKind: core.ConnectionOwnerOrg, OrgID: &org, UserID: "ada", IntegrationID: "http",
		AuthKind: core.ConnectionAuthAPIKey, Name: "Attio", Status: core.ConnectionStatusActive,
		AllowedHosts: []string{"api.example.com"}, AccessMode: core.ConnectionAccessGrants}
	require.NoError(t, store.InsertUserConnection(context.Background(), f.repo.ORM(), c, nil,
		core.ConnectionEvent{UserID: "ada", Kind: core.ConnectionEventCreated, Actor: "user:ada"}))
	return c
}

func (f *grantRPCFixture) draft(t *testing.T, owner, org, yaml string) string {
	t.Helper()
	d := &core.WorkflowDraft{ID: uuid.NewString(), UserID: owner, OrgID: &org, Name: "crm-sync", Slug: "crm-sync", Definition: yaml,
		Status: core.WorkflowDraftStatusComplete}
	require.NoError(t, workflowdraftstest.New(t, f.repo).CreateWorkflowDraft(context.Background(), d))
	_, err := f.repo.ORM().Bun().ExecContext(context.Background(), `UPDATE workflow_drafts SET visibility = 'org', shared_at = now() WHERE id = ?`, d.ID)
	require.NoError(t, err)
	return d.ID
}

func rpcYAML(conn string) string {
	return fmt.Sprintf("name: crm-sync\ndescription: d\nentry: [send]\nnodes:\n  - id: send\n    type: action\n    uses: http/request@1\n    connection: %q\n    with:\n      url: https://api.example.com/v1/x\n      method: GET\n", conn)
}

func wfProto(id string) *reliantv1.WorkflowPrincipal {
	return &reliantv1.WorkflowPrincipal{Source: reliantv1.WorkflowSource_WORKFLOW_SOURCE_ACCOUNT, WorkflowId: id}
}

func reasonHeader(t *testing.T, err error) string {
	t.Helper()
	var ce *connect.Error
	require.ErrorAs(t, svcerr.ToConnect(err), &ce)
	return ce.Meta().Get(svcerr.ReasonHeader)
}

// The wire contract P8b builds on: the preview's digest, yaml, definitions
// and references, a grant bound to the digest the server computed, and the
// three error reasons sent as x-forge-error-reason.
func TestGrantRPCsEndToEnd(t *testing.T) {
	f := newGrantRPCFixture(t)
	c := f.conn(t, "org-1")
	wf := f.draft(t, "mel", "org-1", rpcYAML(c.ID))
	admin := f.as("ada", auth.CredentialSession)
	org := "org-1"

	pv, err := f.svc.PreviewWorkflowDigest(admin, connect.NewRequest(&reliantv1.PreviewWorkflowDigestRequest{ConnectionId: c.ID, Workflow: wfProto(wf), OwnerOrgId: &org}))
	require.NoError(t, err)
	assert.NotEmpty(t, pv.Msg.DefinitionDigest)
	assert.Empty(t, pv.Msg.DigestUnavailableReason)
	assert.Equal(t, rpcYAML(c.ID), pv.Msg.Yaml)
	require.Len(t, pv.Msg.Definitions, 1)
	assert.Equal(t, pv.Msg.References[0].WorkflowRef, pv.Msg.Definitions[0].WorkflowRef, "a reference names the definition its line is in")
	require.Len(t, pv.Msg.References, 1)
	assert.Equal(t, "send", pv.Msg.References[0].NodeId)
	assert.Equal(t, int32(5), pv.Msg.References[0].Line, "1-based, in the definition's own yaml")
	assert.Equal(t, []string{"api.example.com"}, pv.Msg.References[0].UrlHosts)

	// No reviewed_digest: connection_grant_review_required.
	_, err = f.svc.GrantConnection(admin, connect.NewRequest(&reliantv1.GrantConnectionRequest{ConnectionId: c.ID, Workflow: wfProto(wf), OwnerOrgId: &org}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.Equal(t, "connection_grant_review_required", reasonHeader(t, err))

	// reviewed_digest of something else: connection_grant_digest_changed.
	stale := "wfc1:00"
	_, err = f.svc.GrantConnection(admin, connect.NewRequest(&reliantv1.GrantConnectionRequest{ConnectionId: c.ID, Workflow: wfProto(wf), ReviewedDigest: &stale, OwnerOrgId: &org}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.Equal(t, "connection_grant_digest_changed", reasonHeader(t, err))

	g, err := f.svc.GrantConnection(admin, connect.NewRequest(&reliantv1.GrantConnectionRequest{ConnectionId: c.ID, Workflow: wfProto(wf), ReviewedDigest: &pv.Msg.DefinitionDigest, OwnerOrgId: &org}))
	require.NoError(t, err)
	assert.Equal(t, pv.Msg.DefinitionDigest, g.Msg.Grant.GetWorkflow().DefinitionDigest, "bound to the server's digest")
	assert.Equal(t, "ada", g.Msg.Grant.GrantedBy)

	list, err := f.svc.ListConnectionGrants(admin, connect.NewRequest(&reliantv1.ListConnectionGrantsRequest{ConnectionId: c.ID, OwnerOrgId: &org}))
	require.NoError(t, err)
	require.Len(t, list.Msg.Grants, 1)

	// An agent credential, the member and the other org's admin.
	_, err = f.svc.RevokeConnectionGrant(f.as("ada", auth.CredentialAccessToken), connect.NewRequest(&reliantv1.RevokeConnectionGrantRequest{ConnectionId: c.ID, GrantId: g.Msg.Grant.Id, OwnerOrgId: &org}))
	assert.Equal(t, "human_only", reasonHeader(t, err))
	_, err = f.svc.RevokeConnectionGrant(f.as("mel", auth.CredentialSession), connect.NewRequest(&reliantv1.RevokeConnectionGrantRequest{ConnectionId: c.ID, GrantId: g.Msg.Grant.Id, OwnerOrgId: &org}))
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))
	other := "org-2"
	_, err = f.svc.RevokeConnectionGrant(f.as("bob", auth.CredentialSession), connect.NewRequest(&reliantv1.RevokeConnectionGrantRequest{ConnectionId: c.ID, GrantId: g.Msg.Grant.Id, OwnerOrgId: &other}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "naming his own org does not make the connection his")
	revoked, err := f.svc.RevokeConnectionGrant(admin, connect.NewRequest(&reliantv1.RevokeConnectionGrantRequest{ConnectionId: c.ID, GrantId: g.Msg.Grant.Id, OwnerOrgId: &org}))
	require.NoError(t, err)
	assert.NotNil(t, revoked.Msg.Grant.RevokedAt)

	// The attended agent.
	on, err := f.svc.SetAttendedAgentAccess(admin, connect.NewRequest(&reliantv1.SetAttendedAgentAccessRequest{ConnectionId: c.ID, Enabled: true, OwnerOrgId: &org}))
	require.NoError(t, err)
	assert.NotNil(t, on.Msg.Grant.GetAttendedAgent())
	off, err := f.svc.SetAttendedAgentAccess(admin, connect.NewRequest(&reliantv1.SetAttendedAgentAccessRequest{ConnectionId: c.ID, Enabled: false, OwnerOrgId: &org}))
	require.NoError(t, err)
	assert.Nil(t, off.Msg.Grant)
}

// A member requests, an admin lists and decides; the stale and
// reviewed-digest reasons travel as x-forge-error-reason.
func TestRequestAndDecideRPCsEndToEnd(t *testing.T) {
	f := newGrantRPCFixture(t)
	c := f.conn(t, "org-1")
	wf := f.draft(t, "mel", "org-1", rpcYAML(c.ID))
	org := "org-1"
	member, admin := f.as("mel", auth.CredentialSession), f.as("ada", auth.CredentialSession)

	made, err := f.svc.RequestConnectionGrant(member, connect.NewRequest(&reliantv1.RequestConnectionGrantRequest{ConnectionId: c.ID, Workflow: wfProto(wf), OwnerOrgId: &org}))
	require.NoError(t, err)
	assert.Equal(t, reliantv1.ConnectionGrantRequestStatus_CONNECTION_GRANT_REQUEST_STATUS_PENDING, made.Msg.Request.Status)
	again, err := f.svc.RequestConnectionGrant(member, connect.NewRequest(&reliantv1.RequestConnectionGrantRequest{ConnectionId: c.ID, Workflow: wfProto(wf), OwnerOrgId: &org}))
	require.NoError(t, err)
	assert.Equal(t, made.Msg.Request.Id, again.Msg.Request.Id, "idempotent")

	// A member lists nothing of an org's requests; the admin lists them.
	_, err = f.svc.ListConnectionGrantRequests(member, connect.NewRequest(&reliantv1.ListConnectionGrantRequestsRequest{OwnerOrgId: &org}))
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))
	list, err := f.svc.ListConnectionGrantRequests(admin, connect.NewRequest(&reliantv1.ListConnectionGrantRequestsRequest{OwnerOrgId: &org}))
	require.NoError(t, err)
	require.Len(t, list.Msg.Requests, 1)

	// A reviewed digest that is not the request's.
	wrong := "wfc1:ff"
	_, err = f.svc.DecideConnectionGrantRequest(admin, connect.NewRequest(&reliantv1.DecideConnectionGrantRequestRequest{Id: made.Msg.Request.Id, Approve: true, ReviewedDigest: &wrong, OwnerOrgId: &org}))
	require.Error(t, err)
	assert.Equal(t, "connection_grant_reviewed_digest_mismatch", reasonHeader(t, err))

	// An approval with no reviewed digest is refused: review comes first.
	_, err = f.svc.DecideConnectionGrantRequest(admin, connect.NewRequest(&reliantv1.DecideConnectionGrantRequestRequest{Id: made.Msg.Request.Id, Approve: true, OwnerOrgId: &org}))
	require.Error(t, err)
	assert.Equal(t, "connection_grant_review_required", reasonHeader(t, err))

	// The workflow changes: stale.
	_, err = f.repo.ORM().Bun().ExecContext(context.Background(), `UPDATE workflow_drafts SET definition = definition || '# edit' WHERE id = ?`, wf)
	require.NoError(t, err)
	_, err = f.svc.DecideConnectionGrantRequest(admin, connect.NewRequest(&reliantv1.DecideConnectionGrantRequestRequest{Id: made.Msg.Request.Id, Approve: true, ReviewedDigest: &made.Msg.Request.Workflow.DefinitionDigest, OwnerOrgId: &org}))
	require.Error(t, err)
	assert.Equal(t, "connection_grant_request_stale", reasonHeader(t, err))
	got, err := f.svc.ListConnectionGrantRequests(admin, connect.NewRequest(&reliantv1.ListConnectionGrantRequestsRequest{OwnerOrgId: &org,
		Status: reliantv1.ConnectionGrantRequestStatus_CONNECTION_GRANT_REQUEST_STATUS_STALE.Enum()}))
	require.NoError(t, err)
	require.Len(t, got.Msg.Requests, 1)
	assert.Equal(t, reliantv1.ConnectionGrantRequestStatus_CONNECTION_GRANT_REQUEST_STATUS_STALE, got.Msg.Requests[0].Status)

	// A request by id of another org's admin.
	f2 := f.as("bob", auth.CredentialSession)
	_, err = f.svc.DecideConnectionGrantRequest(f2, connect.NewRequest(&reliantv1.DecideConnectionGrantRequestRequest{Id: made.Msg.Request.Id, Approve: false}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
}

// A page of requests carries a token to the next.
func TestListConnectionGrantRequestsPages(t *testing.T) {
	f := newGrantRPCFixture(t)
	c := f.conn(t, "org-1")
	org := "org-1"
	for i := 0; i < 3; i++ {
		wf := f.draft(t, "mel", "org-1", rpcYAML(c.ID)+fmt.Sprintf("# %d\n", i))
		_, err := f.repo.ORM().Bun().ExecContext(context.Background(), `UPDATE workflow_drafts SET slug = ? WHERE id = ?`, fmt.Sprintf("wf-%d", i), wf)
		require.NoError(t, err)
		_, err = f.svc.RequestConnectionGrant(f.as("mel", auth.CredentialSession), connect.NewRequest(&reliantv1.RequestConnectionGrantRequest{ConnectionId: c.ID, Workflow: wfProto(wf), OwnerOrgId: &org}))
		require.NoError(t, err)
		time.Sleep(5 * time.Millisecond)
	}
	admin := f.as("ada", auth.CredentialSession)
	first, err := f.svc.ListConnectionGrantRequests(admin, connect.NewRequest(&reliantv1.ListConnectionGrantRequestsRequest{OwnerOrgId: &org, Limit: 2}))
	require.NoError(t, err)
	require.Len(t, first.Msg.Requests, 2)
	require.NotEmpty(t, first.Msg.NextPageToken)
	tok := first.Msg.NextPageToken
	second, err := f.svc.ListConnectionGrantRequests(admin, connect.NewRequest(&reliantv1.ListConnectionGrantRequestsRequest{OwnerOrgId: &org, Limit: 2, PageToken: &tok}))
	require.NoError(t, err)
	require.Len(t, second.Msg.Requests, 1)
	assert.Empty(t, second.Msg.NextPageToken)
	bad := "garbage"
	_, err = f.svc.ListConnectionGrantRequests(admin, connect.NewRequest(&reliantv1.ListConnectionGrantRequestsRequest{OwnerOrgId: &org, PageToken: &bad}))
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
}
