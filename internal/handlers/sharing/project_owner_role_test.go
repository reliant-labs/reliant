// Copyright (c) 2027 Reliant Labs

package sharing

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// An owner besides the project's user_id (project_members, role 'owner'). The
// rows are written with SQL: nothing in the product writes them yet.

func ownerExec(t *testing.T, f *viewertest.Fixture, query string, args ...any) {
	t.Helper()
	_, err := f.Repo.ORM().Bun().NewRaw(query, args...).Exec(context.Background())
	require.NoError(t, err, query)
}

// An added owner shares the project and makes it private as a person; a viewer
// does neither.
func TestAddedOwnerSharesTheProjectAndAViewerDoesNot(t *testing.T) {
	svc, f := sharingFixture(t)
	ownerExec(t, f, `UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID)
	ownerExec(t, f, `INSERT INTO project_members (project_id, user_id, granted_by, role) VALUES (?, ?, ?, 'owner')`, f.ProjectID, f.ViewerID, f.OwnerID)
	ownerExec(t, f, `INSERT INTO project_members (project_id, user_id, granted_by) VALUES (?, ?, ?)`, f.ProjectID, f.AdminID, f.OwnerID)
	set := func(ctx context.Context, v pb.ResourceVisibility) (*pb.SetProjectVisibilityResponse, error) {
		resp, err := svc.SetProjectVisibility(ctx, connect.NewRequest(&pb.SetProjectVisibilityRequest{ProjectId: f.ProjectID, Visibility: v}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}

	_, err := set(f.Admin, org)
	require.Error(t, err, "a named viewer shares nothing")
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "%v", err)

	_, err = set(f.ContextAs(f.ViewerID, auth.CredentialAccessToken), org)
	require.Error(t, err, "sharing is a person's act, an owner's included")
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "%v", err)

	resp, err := set(f.Viewer, org)
	require.NoError(t, err, "the added owner, as a person")
	assert.True(t, resp.GetChanged())
	assert.False(t, resp.GetProject().GetViewerAccess(), "answered as an owner, not as a viewer of it")

	// Unsharing takes any credential of the owner's, as the first owner's does.
	resp, err = set(f.ContextAs(f.ViewerID, auth.CredentialAccessToken), private)
	require.NoError(t, err)
	assert.True(t, resp.GetChanged())
}

// The first owner reads a second owner's chat that follows the project, as a
// viewer, and no private chat of theirs.
func TestFirstOwnerReadsAnotherPersonsChatThatFollowsTheProject(t *testing.T) {
	svc, f := sharingFixture(t)
	ownerExec(t, f, `UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID)
	orgID, now := viewertest.OrgID, time.Now().UTC().Truncate(time.Second)
	for _, id := range []string{"theirs-following", "theirs-private"} {
		require.NoError(t, rowreads.Of(f.Repo).CreateChat(context.Background(), &db.Chat{
			ID: id, UserID: f.ViewerID, OrgID: &orgID, ProjectID: f.ProjectID, Title: id,
			CreatedAt: now, UpdatedAt: now, LastActive: now,
		}))
	}
	ownerExec(t, f, `UPDATE chats SET visibility = 'project' WHERE id = 'theirs-following'`)

	resp, err := svc.ListSharedChats(f.Owner, connect.NewRequest(&pb.ListSharedChatsRequest{}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.Chats, 1, "the following chat, not the private one")
	assert.Equal(t, "theirs-following", resp.Msg.Chats[0].GetId())
	assert.True(t, resp.Msg.Chats[0].GetViewerAccess())
	assert.Equal(t, f.ProjectID, resp.Msg.Chats[0].GetProjectId())

	chat, err := svc.deps.Chats.GetChat(context.Background(), "theirs-following")
	require.NoError(t, err)
	viewing := authz.WithViewerReads(f.Owner)
	assert.True(t, authz.CanReadChat(viewing, f.OwnerID, chat))
	assert.False(t, authz.CanOwnChat(viewing, f.OwnerID, chat), "owning the project is not owning its chats")
	assert.False(t, authz.CanReplyChat(viewing, f.OwnerID, chat))
	assert.False(t, authz.CanManageChat(viewing, f.OwnerID, chat))
}
