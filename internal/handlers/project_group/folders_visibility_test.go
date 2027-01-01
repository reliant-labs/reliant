package project_group

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/ptr"
)

// A folder shows nobody anything: one whose projects are all private is its
// creator's alone, even though it is ORG, and appears to the others only once
// they can read a project in it.
func TestFolderOfPrivateProjectsIsItsCreatorsAlone(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	a := e.project(t, f.AdminID, "a")
	g, err := e.create(f.Admin, explicit("Acquisition of Initech", orgWide, a))
	require.NoError(t, err)
	assert.Equal(t, orgWide, g.GetVisibility())

	for _, ctx := range []context.Context{f.Owner, f.Viewer} {
		assert.NotContains(t, e.list(t, ctx), g.GetId())
		_, err := e.get(ctx, g.GetId())
		assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
		_, err = e.update(ctx, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), Name: ptr.Of("Renamed")})
		assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "one who cannot see it learns nothing more")
	}
	assert.Contains(t, e.list(t, f.Admin), g.GetId(), "its creator sees it")

	_, err = e.update(f.Admin, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), ShareProjectIds: []string{a}})
	require.NoError(t, err)
	seen := e.list(t, f.Viewer)[g.GetId()]
	require.NotNil(t, seen, "a member who can read a project in it sees it")
	assert.Equal(t, []string{a}, seen.GetMemberProjectIds())
	assert.False(t, seen.GetCanEdit())
}

// Any member may make a folder the org can see, not only an admin.
func TestFolderIsAnyMembersToMake(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	g, err := e.create(f.Owner, explicit("Team", orgWide, f.ProjectID))
	require.NoError(t, err)
	assert.Equal(t, orgWide, g.GetVisibility())
	assert.True(t, g.GetCanEdit(), "its creator may rename and delete it")
	assert.Contains(t, e.list(t, f.Viewer), g.GetId(), "the viewer reads the shared project in it")
}

// Under folder rules only a project's owner picks its folder: reading a
// project shared with the org is not enough to put it in one.
func TestFolderTakesOnlyItsOwnersProjects(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	mine := explicit("Mine", private, f.ProjectID)
	mine.FolderRules = true
	_, err := e.create(f.Viewer, mine)
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "another's project, at create")

	own := e.project(t, f.AdminID, "own")
	g, err := e.create(f.Admin, explicit("Team", orgWide, own))
	require.NoError(t, err)
	_, err = e.update(f.Admin, &pb.UpdateProjectGroupRequest{
		GroupId: g.GetId(), FolderRules: true, Members: &pb.ProjectGroupMembers{ProjectIds: []string{own, f.ProjectID}},
	})
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "another's project, added by an admin who made the folder")
}
