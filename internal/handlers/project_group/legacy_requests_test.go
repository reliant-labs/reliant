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
	"github.com/reliant-labs/reliant/internal/store"
)

func members(ids ...string) *pb.ProjectGroupMembers {
	return &pb.ProjectGroupMembers{ProjectIds: ids}
}

// The requests the group editor built before folder_rules (createGroupRequest
// and updateGroupRequest, frontends/web/src/lib/projectGroups.ts) get what
// they always did: any project the editor can read, in as many groups as list
// it, tag rules, and share_added_projects.
func TestRequestsWithoutFolderRulesAreAnsweredAsBefore(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	own := e.project(t, f.AdminID, "own", "team:mobile")
	later := e.project(t, f.AdminID, "later")
	const explicitly = pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_EXPLICIT
	const byRule = pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_TAG_RULE
	stored := func(id string) []string {
		t.Helper()
		g, err := store.GetProjectGroup(context.Background(), f.Repo.ORM(), id)
		require.NoError(t, err)
		return g.MemberIDs
	}
	create := func(req *pb.CreateProjectGroupRequest) *pb.ProjectGroup {
		t.Helper()
		g, err := e.create(f.Admin, req)
		require.NoError(t, err)
		return g
	}
	update := func(req *pb.UpdateProjectGroupRequest) *pb.UpdateProjectGroupResponse {
		t.Helper()
		resp, err := e.update(f.Admin, req)
		require.NoError(t, err)
		return resp
	}

	// Another person's shared project, and then the same ones again in a
	// second group.
	first := create(&pb.CreateProjectGroupRequest{
		Name: "First", Visibility: orgWide, Membership: explicitly,
		MemberProjectIds: []string{own, f.ProjectID}, ShareProjectIds: []string{own}, ShareAddedProjects: true,
	})
	assert.Equal(t, []string{own, f.ProjectID}, first.GetMemberProjectIds())
	second := create(&pb.CreateProjectGroupRequest{
		Name: "Second", Visibility: private, Membership: explicitly, MemberProjectIds: []string{f.ProjectID, own},
	})
	assert.Equal(t, []string{f.ProjectID, own}, second.GetMemberProjectIds())
	assert.Equal(t, []string{own, f.ProjectID}, stored(first.GetId()), "listing them again took nothing out of the first")

	// An edit of the list: the added project of the editor's is shared, as the
	// group's flag says.
	added := update(&pb.UpdateProjectGroupRequest{
		GroupId: first.GetId(), Members: members(own, f.ProjectID, later),
	})
	assert.Equal(t, []string{later}, added.GetSharedProjectIds())
	assert.Equal(t, []string{f.ProjectID, own}, stored(second.GetId()))

	// Tag rules: made, switched to and away from.
	rule := create(&pb.CreateProjectGroupRequest{
		Name: "Mobile", Visibility: private, Membership: byRule, TagRule: []string{"team:mobile"},
	})
	assert.Equal(t, []string{own}, rule.GetMemberProjectIds())
	switched := update(&pb.UpdateProjectGroupRequest{
		GroupId: second.GetId(), Membership: ptr.Of(byRule),
		TagRule: &pb.ProjectGroupTagRule{Tags: []string{"team:mobile"}},
	})
	assert.Equal(t, byRule, switched.GetGroup().GetMembership())
	back := update(&pb.UpdateProjectGroupRequest{
		GroupId: second.GetId(), Membership: ptr.Of(explicitly), Members: members(f.ProjectID),
	})
	assert.Equal(t, []string{f.ProjectID}, back.GetGroup().GetMemberProjectIds())

	// Someone who cannot rename the group changes nothing in it.
	viewers := e.project(t, f.ViewerID, "viewers")
	_, err := e.update(f.Viewer, &pb.UpdateProjectGroupRequest{
		GroupId: first.GetId(), Members: members(own, f.ProjectID, later, viewers),
	})
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))
}
