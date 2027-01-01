// Copyright (c) 2027 Reliant Labs

package sharing

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// The shared lists hold what a person was named on (project_members): the
// project, and the chats that follow it. The rows are written with SQL:
// nothing in the product writes them yet.
func TestSharedListsHoldWhatAPersonWasNamedOn(t *testing.T) {
	svc, f := sharingFixture(t)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := f.Repo.ORM().Bun().NewRaw(q, args...).Exec(context.Background())
		require.NoError(t, err, q)
	}
	exec(`UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID)
	// The fixture's shared chat follows the project; its other chat stays
	// private.
	exec(`UPDATE chats SET visibility = 'project', shared_at = NULL WHERE id = ?`, f.ChatID)
	feed := func() int {
		var n int
		require.NoError(t, f.Repo.ORM().Bun().NewRaw(`SELECT count(*) FROM org_updates WHERE org_id = ?`, viewertest.OrgID).Scan(context.Background(), &n))
		return n
	}
	before := feed()

	projects := func(ctx context.Context) ([]*pb.Project, error) {
		resp, err := svc.ListSharedProjects(ctx, connect.NewRequest(&pb.ListSharedProjectsRequest{}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.Projects, nil
	}
	chats := func(ctx context.Context) ([]*pb.Chat, error) {
		resp, err := svc.ListSharedChats(ctx, connect.NewRequest(&pb.ListSharedChatsRequest{}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.Chats, nil
	}
	empty := func(ctx context.Context, why string) {
		t.Helper()
		p, err := projects(ctx)
		require.NoError(t, err, why)
		assert.Empty(t, p, why)
		c, err := chats(ctx)
		require.NoError(t, err, why)
		assert.Empty(t, c, why)
	}
	empty(f.Viewer, "not named yet")

	exec(`INSERT INTO project_members (project_id, user_id, granted_by) VALUES (?, ?, ?)`, f.ProjectID, f.ViewerID, f.OwnerID)

	p, err := projects(f.Viewer)
	require.NoError(t, err)
	require.Len(t, p, 1)
	assert.Equal(t, f.ProjectID, p[0].GetId())
	assert.True(t, p[0].GetViewerAccess())
	assert.Empty(t, p[0].GetPath(), "never the owner's path")
	assert.Equal(t, private, p[0].GetVisibility(), "not shared with the org")

	c, err := chats(f.Viewer)
	require.NoError(t, err)
	require.Len(t, c, 1, "the following chat, not the private one")
	assert.Equal(t, f.ChatID, c[0].GetId())
	assert.Equal(t, f.ProjectID, c[0].GetProjectId())
	assert.True(t, c[0].GetViewerAccess())

	empty(f.Admin, "a member who was not named")
	empty(authz.WithCredentialOrg(f.Viewer, viewertest.OtherOrgID), "a credential of another org")
	_, err = projects(f.ContextAs(f.ViewerID, auth.CredentialAccessToken))
	requireRefusal(t, err, connect.CodePermissionDenied, auth.ReasonPersonRequired)
	_, err = chats(f.ContextAs(f.ViewerID, auth.CredentialAccessToken))
	requireRefusal(t, err, connect.CodePermissionDenied, auth.ReasonPersonRequired)

	// A named person can't change who reads the project.
	_, err = svc.SetProjectVisibility(f.Viewer, connect.NewRequest(&pb.SetProjectVisibilityRequest{ProjectId: f.ProjectID, Visibility: org}))
	requireRefusal(t, err, connect.CodePermissionDenied, ReasonOwnerOnly)
	assert.Equal(t, before, feed(), "the org's feed says nothing of a name on a project")

	// A member who has left keeps a row that admits nothing.
	exec(`UPDATE project_members SET user_id = ? WHERE project_id = ?`, f.OutsiderID, f.ProjectID)
	_, err = projects(f.Outsider)
	require.NoError(t, err)
	empty(f.Outsider, "named, but not a member of the org")
}
