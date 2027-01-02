// Copyright (c) 2027 Reliant Labs

package project

import (
	"context"
	"log/slog"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// An owner besides the project's user_id (project_members, role 'owner'). The
// rows are written with SQL: nothing in the product writes them yet. Here the
// delete fixture's member is the added owner, and "viv" is a named viewer.

const namedViewer = "viv"

// withOwnerAndViewer adds the fixture's member as an owner and viv as a viewer.
func (f *deleteAuthFixture) withOwnerAndViewer() {
	f.t.Helper()
	f.members.roles[namedViewer] = orgs.RoleMember
	f.sql(`INSERT INTO project_members (project_id, user_id, granted_by, role) VALUES (?, ?, ?, 'owner')`, f.project, f.member, f.owner)
	f.sql(`INSERT INTO project_members (project_id, user_id, granted_by) VALUES (?, ?, ?)`, f.project, namedViewer, f.owner)
}

func (f *deleteAuthFixture) sql(query string, args ...any) {
	f.t.Helper()
	_, err := f.repo.ORM().Bun().NewRaw(query, args...).Exec(context.Background())
	require.NoError(f.t, err, query)
}

func TestAddedOwnerTagsAndDeletesTheProjectAndAViewerDoesNeither(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.withOwnerAndViewer()
	svc, m := f.service()
	session := as(m, f.member, auth.CredentialSession, "")
	token := as(m, f.member, auth.CredentialAccessToken, deleteOrg)
	viewer := as(m, namedViewer, auth.CredentialSession, "")

	tag := func(ctx context.Context, tag string) error {
		_, err := svc.SetProjectTags(ctx, connect.NewRequest(&reliantv1.SetProjectTagsRequest{ProjectId: f.project, Tags: []string{tag}}))
		return err
	}
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(tag(viewer, "team:viewer")), "a viewer sets no tags")
	require.NoError(t, tag(session, "team:web"), "an added owner, as a person")
	require.NoError(t, tag(token, "team:cli"), "an added owner, through their command line")
	p, err := store.GetProject(context.Background(), f.repo.ORM(), f.project)
	require.NoError(t, err)
	assert.Equal(t, []string{"team:cli"}, p.Tags)

	_, err = f.delete(svc, viewer, false)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "a viewer deletes nothing: %v", err)
	require.False(t, f.scheduled())

	// An access token bound to another org reaches nothing here.
	_, err = f.delete(svc, as(m, f.member, auth.CredentialAccessToken, "globex"), false)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "%v", err)
	require.False(t, f.scheduled())

	_, err = f.delete(svc, token, false)
	require.NoError(t, err)
	require.True(t, f.scheduled())
	_, err = svc.RestoreProject(viewer, connect.NewRequest(&reliantv1.RestoreProjectRequest{ProjectId: f.project}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "nor restores: %v", err)
	_, err = svc.RestoreProject(session, connect.NewRequest(&reliantv1.RestoreProjectRequest{ProjectId: f.project}))
	require.NoError(t, err)
	assert.False(t, f.scheduled())
}

// An org admin may delete a departed member's project only once no owner of it
// is a member.
func TestOrgAdminCannotDeleteWhileASecondOwnerIsAMember(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.withOwnerAndViewer()
	f.members.left[f.owner] = true
	svc, m := f.service()
	admin := as(m, f.admin, auth.CredentialSession, "")

	_, err := f.delete(svc, admin, false)
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	assert.Equal(t, ReasonProjectOwnerIsMember, svcerr.ToConnect(err).Meta().Get(svcerr.ReasonHeader))
	require.False(t, f.scheduled())

	// A viewer who is still a member keeps nothing from the admin.
	f.members.left[f.member] = true
	svc, m = f.service()
	_, err = f.delete(svc, as(m, f.admin, auth.CredentialSession, ""), false)
	require.NoError(t, err)
	assert.True(t, f.scheduled())
}

// An added owner of a project shared with the org reads it as an owner, not as
// one of the org's viewers.
func TestAddedOwnerReadsASharedProjectAsAnOwner(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.withOwnerAndViewer()
	f.sql(`UPDATE projects SET visibility = 'org', shared_at = NOW() WHERE id = ?`, f.project)
	o := f.repo.ORM()
	m := orgs.New(f.members)
	svc := NewTestProject(t, WithProjectDeps(withStores(Deps{
		Logger: slog.Default(), Config: &config.Config{}, Merges: &MockProjectMerges{},
		Repo: rowreads.WithRepo(f.repo), Projects: projectaccesstest.For(f.repo), Purges: f.purges,
		Orgs: m, Shared: store.NewShareEventExtStore(o), ProjectConfigs: store.NewProjectConfigExtStore(o),
	})))
	viewerAccess := func(userID string) bool {
		t.Helper()
		resp, err := svc.ListProjectsWithApps(as(m, userID, auth.CredentialSession, ""), connect.NewRequest(&reliantv1.ListProjectsWithAppsRequest{}))
		require.NoError(t, err)
		require.Len(t, resp.Msg.Projects, 1)
		return resp.Msg.Projects[0].Project.GetViewerAccess()
	}
	assert.True(t, viewerAccess(namedViewer), "a named viewer")
	assert.True(t, viewerAccess(f.admin), "a member of the org")
	assert.False(t, viewerAccess(f.member), "the added owner")
}

// everyOrg is a control plane where everyone is a member of both orgs and an
// admin of deleteOrg.
type everyOrg struct{}

func (everyOrg) ResolveOrgMembership(_ context.Context, _, orgID string) (accesstokenclient.OrgMembership, error) {
	if orgID == "" {
		orgID = deleteOrg
	}
	role := orgs.RoleMember
	if orgID == deleteOrg {
		role = orgs.RoleAdmin
	}
	return accesstokenclient.OrgMembership{OrgID: orgID, Member: true, Role: role}, nil
}

// A project with a second owner does not move, and the preview says so.
func TestPreviewMoveRefusesWhileThereIsASecondOwner(t *testing.T) {
	f := newDeleteAuthFixture(t)
	o := f.repo.ORM()
	m := orgs.New(everyOrg{})
	svc := NewTestProject(t, WithProjectDeps(withStores(Deps{
		Logger: slog.Default(), Config: &config.Config{}, Merges: &MockProjectMerges{},
		Repo: rowreads.WithRepo(f.repo), Projects: projectaccesstest.For(f.repo), Purges: f.purges,
		Orgs: m, Ledger: store.NewProjectOrgMoveExtStore(o),
	})))
	preview := func(userID string) error {
		_, err := svc.PreviewProjectOrgMove(as(m, userID, auth.CredentialSession, ""),
			connect.NewRequest(&reliantv1.PreviewProjectOrgMoveRequest{ProjectId: f.project, ToOrgId: "globex"}))
		return err
	}
	require.NoError(t, preview(f.owner), "with one owner, and a viewer, it may move")
	f.sql(`INSERT INTO project_members (project_id, user_id, granted_by) VALUES (?, ?, ?)`, f.project, namedViewer, f.owner)
	require.NoError(t, preview(f.owner))

	f.sql(`INSERT INTO project_members (project_id, user_id, granted_by, role) VALUES (?, ?, ?, 'owner')`, f.project, f.member, f.owner)
	for name, userID := range map[string]string{"the first owner": f.owner, "the added owner": f.member} {
		err := preview(userID)
		require.Error(t, err, name)
		assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%s: %v", name, err)
		assert.Equal(t, "other_owners", svcerr.ToConnect(err).Meta().Get(svcerr.ReasonHeader), name)
	}
}
