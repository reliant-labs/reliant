package sharing

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// "Shared with you": the chats a person was invited to, end to end over the
// database. The fixture's project is shared with the org, ChatID in it is
// shared too and PrivateChatID is not.

func grantedChats(t *testing.T, svc *Service, ctx context.Context, org *string) []*pb.Chat {
	t.Helper()
	resp, err := svc.ListChatsGrantedToMe(ctx, connect.NewRequest(&pb.ListChatsGrantedToMeRequest{OrgId: org}))
	require.NoError(t, err)
	return resp.Msg.Chats
}

func chatIDs(chats []*pb.Chat) []string {
	ids := []string{}
	for _, c := range chats {
		ids = append(ids, c.GetId())
	}
	return ids
}

// An invited person sees the chat, at their level, until the grant is taken
// away; the owner's own chats are never in their list.
func TestListChatsGrantedToMe(t *testing.T) {
	svc, _, f := membersFixture(t)
	assert.Empty(t, grantedChats(t, svc, f.Viewer, nil), "a chat shared with the whole org is no invitation")

	_, err := setMember(svc, f.Owner, f.PrivateChatID, f.ViewerID, view)
	require.NoError(t, err)
	chats := grantedChats(t, svc, f.Viewer, nil)
	require.Equal(t, []string{f.PrivateChatID}, chatIDs(chats))
	got := chats[0]
	assert.Equal(t, f.OwnerID, got.GetUserId())
	assert.Equal(t, "Private chat", got.GetTitle())
	assert.True(t, got.GetViewerAccess())
	assert.Equal(t, pb.ChatAccessLevel_CHAT_ACCESS_LEVEL_VIEW, got.GetAccessLevel())
	assert.Equal(t, private, got.GetVisibility())
	assert.Equal(t, f.ProjectID, got.GetProjectId(), "the project is shared, so it is named")
	assert.Nil(t, got.Selection)
	assert.Empty(t, grantedChats(t, svc, f.Owner, nil), "the owner's chats are in their own list")
	assert.Empty(t, grantedChats(t, svc, f.Admin, nil), "an org admin was not invited")

	// A chat both granted and shared with the org appears once, at the
	// grant's level, which is the higher one.
	_, err = setMember(svc, f.Owner, f.ChatID, f.ViewerID, reply)
	require.NoError(t, err)
	levels := map[string]pb.ChatAccessLevel{}
	both := grantedChats(t, svc, f.Viewer, nil)
	require.Len(t, both, 2)
	for _, c := range both {
		levels[c.GetId()] = c.GetAccessLevel()
	}
	assert.Equal(t, map[string]pb.ChatAccessLevel{
		f.PrivateChatID: pb.ChatAccessLevel_CHAT_ACCESS_LEVEL_VIEW,
		f.ChatID:        pb.ChatAccessLevel_CHAT_ACCESS_LEVEL_REPLY,
	}, levels)

	page, err := svc.ListChatsGrantedToMe(f.Viewer, connect.NewRequest(&pb.ListChatsGrantedToMeRequest{Limit: 1, Offset: 1}))
	require.NoError(t, err)
	assert.Equal(t, chatIDs(both)[1:], chatIDs(page.Msg.Chats))

	// A removed grant leaves the list, shared with the org or not.
	_, err = removeMember(svc, f.Owner, f.PrivateChatID, f.ViewerID)
	require.NoError(t, err)
	_, err = removeMember(svc, f.Owner, f.ChatID, f.ViewerID)
	require.NoError(t, err)
	assert.Empty(t, grantedChats(t, svc, f.Viewer, nil))
}

// A project the invited person cannot read is not named: not its id, nor the
// app or project group the chat was started on. A member at reply reads a wait
// by its reason code, never by the owner's provider or its limits.
func TestListChatsGrantedToMeNamesNoPrivateProject(t *testing.T) {
	svc, _, f := membersFixture(t)
	_, err := setMember(svc, f.Owner, f.PrivateChatID, f.ViewerID, reply)
	require.NoError(t, err)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := f.Repo.ORM().Bun().NewRaw(q, args...).Exec(context.Background())
		require.NoError(t, err, q)
	}
	exec(`UPDATE chats SET app_name = 'storefront', project_group_id = 'group-1', workflow_id = 'run-1' WHERE id = ?`, f.PrivateChatID)
	// The chat's run waits on a provider's usage limit.
	now := time.Now()
	require.NoError(t, store.RecordUsageLimitWait(context.Background(), f.Repo.ORM(), f.PrivateChatID, "run-1",
		"Anthropic", "usage_limit", now.Add(5*time.Minute), now))
	owner, err := store.GetChat(context.Background(), f.Repo.ORM(), f.PrivateChatID)
	require.NoError(t, err)
	require.NotNil(t, owner.UsageLimitResumesAt, "the chat has a wait to leave out")

	chats := grantedChats(t, svc, f.Viewer, nil)
	require.Len(t, chats, 1)
	assert.Equal(t, "storefront", chats[0].GetAppName())
	assert.Equal(t, "group-1", chats[0].GetProjectGroupId())

	exec(`UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID)
	chats = grantedChats(t, svc, f.Viewer, nil)
	require.Equal(t, []string{f.PrivateChatID}, chatIDs(chats), "still invited")
	assert.Empty(t, chats[0].GetProjectId())
	assert.Nil(t, chats[0].AppName)
	assert.Nil(t, chats[0].ProjectGroupId)
	assert.Nil(t, chats[0].WorktreeId)
	assert.Nil(t, chats[0].ActiveDaemonId)
	assert.Nil(t, chats[0].UsageLimitProvider)
	assert.Nil(t, chats[0].UsageLimitResumesAt)
	assert.Equal(t, pb.ChatAccessLevel_CHAT_ACCESS_LEVEL_REPLY, chats[0].GetAccessLevel())

	// Someone also named on the project reads it, shared with the org or
	// not, so it is named. Nothing in the product writes the row yet.
	exec(`INSERT INTO project_members (project_id, user_id, granted_by) VALUES (?, ?, ?)`, f.ProjectID, f.ViewerID, f.OwnerID)
	chats = grantedChats(t, svc, f.Viewer, nil)
	require.Len(t, chats, 1)
	assert.Equal(t, f.ProjectID, chats[0].GetProjectId())
	assert.Equal(t, "storefront", chats[0].GetAppName())
	assert.Equal(t, "group-1", chats[0].GetProjectGroupId())
}

// Archived chats and those of a project being deleted are not listed.
func TestListChatsGrantedToMeLeavesOutDeadChats(t *testing.T) {
	svc, _, f := membersFixture(t)
	_, err := setMember(svc, f.Owner, f.PrivateChatID, f.ViewerID, view)
	require.NoError(t, err)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := f.Repo.ORM().Bun().NewRaw(q, args...).Exec(context.Background())
		require.NoError(t, err, q)
	}
	exec(`UPDATE chats SET state = ? WHERE id = ?`, core.ChatStateArchived, f.PrivateChatID)
	assert.Empty(t, grantedChats(t, svc, f.Viewer, nil), "archived")
	exec(`UPDATE chats SET state = ? WHERE id = ?`, core.ChatStateIdle, f.PrivateChatID)
	require.Len(t, grantedChats(t, svc, f.Viewer, nil), 1)
	exec(`UPDATE projects SET delete_after = now() + interval '7 days' WHERE id = ?`, f.ProjectID)
	assert.Empty(t, grantedChats(t, svc, f.Viewer, nil), "the project is being deleted")
}

// departed answers control-plane's membership question once userID has left
// the fixture's org: they are a member of the other one only.
type departed struct{ userID string }

func (d departed) ResolveOrgMembership(_ context.Context, userID, orgID string) (accesstokenclient.OrgMembership, error) {
	home := viewertest.OrgID
	if userID == d.userID {
		home = viewertest.OtherOrgID
	}
	if orgID == "" {
		orgID = home
	}
	return accesstokenclient.OrgMembership{OrgID: orgID, Member: orgID == home, Role: orgs.RoleMember}, nil
}

// Someone who left the org no longer sees the chat, though their grant is
// still there, and each row is decided, not taken from the grant alone. It
// takes a person's credential.
func TestListChatsGrantedToMeIsDecidedPerRow(t *testing.T) {
	svc, _, f := membersFixture(t)
	_, err := setMember(svc, f.Owner, f.PrivateChatID, f.ViewerID, manage)
	require.NoError(t, err)
	_, err = setMember(svc, f.Owner, f.ChatID, f.ViewerID, view)
	require.NoError(t, err)
	require.Len(t, grantedChats(t, svc, f.Viewer, nil), 2)
	acme := viewertest.OrgID

	left := orgs.New(departed{userID: f.ViewerID})
	deps := realDeps(f.Repo, left)
	deps.Collaboration = &configv1.ChatCollaborationConfig{Enabled: true}
	after := NewTestSharing(t, WithSharingDeps(deps))
	gone := authz.WithMembership(f.Viewer, left)
	assert.Empty(t, grantedChats(t, after, gone, nil), "their default org is another one now")
	_, err = after.ListChatsGrantedToMe(gone, connect.NewRequest(&pb.ListChatsGrantedToMeRequest{OrgId: &acme}))
	requireRefusal(t, err, connect.CodePermissionDenied, "not_org_member")

	// The org named is still one the resolver admits, so the rows come back
	// from the store; the per-row decision is what drops them.
	assert.Empty(t, grantedChats(t, svc, gone, &acme))

	_, err = svc.ListChatsGrantedToMe(f.ContextAs(f.ViewerID, auth.CredentialAccessToken), connect.NewRequest(&pb.ListChatsGrantedToMeRequest{}))
	requireRefusal(t, err, connect.CodePermissionDenied, auth.ReasonPersonRequired)
	assert.Empty(t, grantedChats(t, svc, f.Outsider, nil))
	_, err = svc.ListChatsGrantedToMe(f.Outsider, connect.NewRequest(&pb.ListChatsGrantedToMeRequest{OrgId: &acme}))
	requireRefusal(t, err, connect.CodePermissionDenied, "not_org_member")
}

// With chat collaboration off the list is empty, a grant made while it was on
// included; with no orgs at all it is empty too.
func TestListChatsGrantedToMeWhileInvitationsAreOff(t *testing.T) {
	on, off, f := membersFixture(t)
	_, err := setMember(on, f.Owner, f.PrivateChatID, f.ViewerID, reply)
	require.NoError(t, err)
	require.Len(t, grantedChats(t, on, f.Viewer, nil), 1)
	assert.Empty(t, grantedChats(t, off, f.Viewer, nil))

	deps := realDeps(f.Repo, nil)
	deps.Collaboration = &configv1.ChatCollaborationConfig{Enabled: true}
	assert.Empty(t, grantedChats(t, NewTestSharing(t, WithSharingDeps(deps)), f.Viewer, nil))
}
