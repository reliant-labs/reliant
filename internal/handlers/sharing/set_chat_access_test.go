package sharing

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

const (
	accessPrivate = pb.ChatAccess_CHAT_ACCESS_PRIVATE
	accessFollow  = pb.ChatAccess_CHAT_ACCESS_FOLLOW_PROJECT
)

// accessFixture is the viewer fixture behind a service with chat_follow on,
// and one with it off.
func accessFixture(t *testing.T) (on, off *Service, f *viewertest.Fixture) {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f = viewertest.New(t, repo)
	deps := realDeps(repo, f.Membership)
	off = NewTestSharing(t, WithSharingDeps(deps))
	deps.ChatFollow = &configv1.ChatFollowConfig{Enabled: true}
	return NewTestSharing(t, WithSharingDeps(deps)), off, f
}

func setAccess(svc *Service, ctx context.Context, access pb.ChatAccess, chatIDs ...string) (*pb.SetChatAccessResponse, error) {
	resp, err := svc.SetChatAccess(ctx, connect.NewRequest(&pb.SetChatAccessRequest{ChatIds: chatIDs, Access: access}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func TestSetChatAccess(t *testing.T) {
	svc, _, f := accessFixture(t)
	chat := f.PrivateChatID

	// A colleague does not see a private chat, and cannot share a shared one.
	_, err := setAccess(svc, f.Viewer, accessFollow, chat)
	requireRefusal(t, err, connect.CodeNotFound, "")
	_, err = setAccess(svc, f.Admin, accessPrivate, chat)
	requireRefusal(t, err, connect.CodeNotFound, "")

	// Software never shares.
	software := f.ContextAs(f.OwnerID, auth.CredentialAccessToken)
	_, err = setAccess(svc, software, accessFollow, chat)
	requireRefusal(t, err, connect.CodePermissionDenied, auth.ReasonPersonRequired)
	assert.Equal(t, "private", storedAccess(t, f, chat))

	got, err := setAccess(svc, f.Owner, accessFollow, chat)
	require.NoError(t, err)
	assert.Equal(t, []string{chat}, got.ChangedChatIds)
	require.Len(t, got.Chats, 1)
	assert.True(t, got.Chats[0].GetFollowsProject())
	assert.Equal(t, org, got.Chats[0].GetVisibility())
	assert.Equal(t, "project", storedAccess(t, f, chat))
	ev := events(t, f, core.ShareKindChat, chat)
	require.Len(t, ev, 1)
	assert.Equal(t, core.ShareActionShare, ev[0].Action)

	// Again: nothing changes, nothing is recorded.
	got, err = setAccess(svc, f.Owner, accessFollow, chat, chat)
	require.NoError(t, err)
	assert.Empty(t, got.ChangedChatIds)
	require.Len(t, got.Chats, 1)
	assert.Len(t, events(t, f, core.ShareKindChat, chat), 1)

	// A colleague reads it now, and may neither share nor make it private.
	_, err = setAccess(svc, f.Viewer, accessFollow, chat)
	requireRefusal(t, err, connect.CodePermissionDenied, ReasonOwnerOnly)
	_, err = setAccess(svc, f.Viewer, accessPrivate, chat)
	requireRefusal(t, err, connect.CodePermissionDenied, ReasonOrgAdminRequired)
	_, err = setAccess(svc, f.Admin, accessFollow, chat)
	requireRefusal(t, err, connect.CodePermissionDenied, ReasonOwnerOnly)

	// An admin makes it private, and then reads it no longer.
	got, err = setAccess(svc, f.Admin, accessPrivate, chat)
	require.NoError(t, err)
	assert.Equal(t, []string{chat}, got.ChangedChatIds)
	assert.Empty(t, got.Chats)
	assert.Equal(t, "private", storedAccess(t, f, chat))
	ev = events(t, f, core.ShareKindChat, chat)
	require.Len(t, ev, 2)
	assert.Equal(t, core.ShareActionAdminUnshare, ev[0].Action)

	// The owner makes a chat private with any credential.
	_, err = setAccess(svc, f.Owner, accessFollow, chat)
	require.NoError(t, err)
	_, err = setAccess(svc, software, accessPrivate, chat)
	require.NoError(t, err)
	assert.Equal(t, "private", storedAccess(t, f, chat))
}

// Off, no row becomes 'project'; making private still works.
func TestSetChatAccessWithTheSwitchOff(t *testing.T) {
	_, off, f := accessFixture(t)
	chat := f.PrivateChatID
	_, err := setAccess(off, f.Owner, accessFollow, chat)
	requireRefusal(t, err, connect.CodeFailedPrecondition, ReasonFollowDisabled)
	assert.Equal(t, "private", storedAccess(t, f, chat))

	execFixture(t, f, `UPDATE chats SET visibility = 'project' WHERE id = ?`, chat)
	got, err := setAccess(off, f.Owner, accessPrivate, chat)
	require.NoError(t, err)
	assert.Equal(t, []string{chat}, got.ChangedChatIds)
	assert.Equal(t, "private", storedAccess(t, f, chat))
}

// Following needs every project of every chat shared, and a batch changes all
// of its chats or none.
func TestSetChatAccessNeedsEveryProjectShared(t *testing.T) {
	svc, _, f := accessFixture(t)
	other := f.ProjectID + "-private"
	execFixture(t, f, `INSERT INTO projects (id, user_id, name, path, org_id, created_at, updated_at, last_active)
		VALUES (?, ?, 'other', '/home/owner/other', ?, NOW(), NOW(), NOW())`, other, f.OwnerID, viewertest.OrgID)
	execFixture(t, f, `INSERT INTO chat_projects (chat_id, project_id) VALUES (?, ?)`, f.PrivateChatID, other)

	// The batch's other chat could follow on its own.
	execFixture(t, f, `UPDATE chats SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ChatID)
	_, err := setAccess(svc, f.Owner, accessFollow, f.ChatID, f.PrivateChatID)
	requireRefusal(t, err, connect.CodeFailedPrecondition, ReasonProjectPrivate)
	assert.Equal(t, "private", storedAccess(t, f, f.ChatID), "all or none")
	assert.Equal(t, "private", storedAccess(t, f, f.PrivateChatID))
	assert.Empty(t, events(t, f, core.ShareKindChat, f.ChatID))

	execFixture(t, f, `DELETE FROM chat_projects WHERE chat_id = ?`, f.PrivateChatID)
	execFixture(t, f, `UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID)
	_, err = setAccess(svc, f.Owner, accessFollow, f.PrivateChatID)
	requireRefusal(t, err, connect.CodeFailedPrecondition, ReasonProjectPrivate)
	assert.Equal(t, "private", storedAccess(t, f, f.PrivateChatID))
}

// Project.new_chats_can_follow: the switch is on and the project is shared.
func TestSetProjectVisibilitySaysWhetherChatsCanFollow(t *testing.T) {
	on, off, f := accessFixture(t)
	set := func(svc *Service, v pb.ResourceVisibility) bool {
		t.Helper()
		resp, err := svc.SetProjectVisibility(f.Owner, connect.NewRequest(&pb.SetProjectVisibilityRequest{ProjectId: f.ProjectID, Visibility: v}))
		require.NoError(t, err)
		return resp.Msg.GetProject().GetNewChatsCanFollow()
	}
	assert.True(t, set(on, org))
	assert.False(t, set(off, org))
	assert.False(t, set(on, private))

	set(on, org)
	listed, err := on.ListSharedProjects(f.Viewer, connect.NewRequest(&pb.ListSharedProjectsRequest{}))
	require.NoError(t, err)
	require.NotEmpty(t, listed.Msg.Projects)
	assert.False(t, listed.Msg.Projects[0].GetNewChatsCanFollow(), "never for a viewer")
}
