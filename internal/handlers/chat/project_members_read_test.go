// Copyright (c) 2027 Reliant Labs
package chat

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// People named on a project (project_members). The rows are written with SQL:
// nothing in the product writes them yet. The fixture's viewer is the person
// named; its admin is another member of the org.

// A person named on a private project reads the chats that follow it, and is
// told which project they are in; nobody else is, and a private chat in the
// project stays private.
func TestPersonNamedOnAProjectReadsItsFollowingChats(t *testing.T) {
	svc, f, exec := followFixture(t)
	exec(`UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID)
	exec(`UPDATE chats SET visibility = 'project', shared_at = NULL, app_name = 'shop' WHERE id = ?`, f.ChatID)
	notFound := func(err error, why string) {
		t.Helper()
		assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "%s: %v", why, err)
	}
	_, err := readChat(svc, f.Viewer, f.ChatID)
	notFound(err, "not named yet")

	name := func(userID string) {
		exec(`INSERT INTO project_members (project_id, user_id, granted_by) VALUES (?, ?, ?)`, f.ProjectID, userID, f.OwnerID)
	}
	name(f.ViewerID)
	name(f.OutsiderID)

	got, err := readChat(svc, f.Viewer, f.ChatID)
	require.NoError(t, err)
	assert.True(t, got.GetViewerAccess())
	assert.True(t, got.GetFollowsProject())
	assert.Equal(t, reliantv1.ResourceVisibility_RESOURCE_VISIBILITY_PRIVATE, got.GetVisibility(), "not shared with the org")
	assert.Equal(t, f.ProjectID, got.GetProjectId())
	assert.Equal(t, "shop", got.GetAppName())
	_, err = svc.ListMessages(f.Viewer, connect.NewRequest(&reliantv1.ListMessagesRequest{ChatId: f.ChatID}))
	require.NoError(t, err)

	_, err = readChat(svc, f.Admin, f.ChatID)
	notFound(err, "a member who was not named")
	_, err = readChat(svc, f.Outsider, f.ChatID)
	notFound(err, "named, but not a member of the org")
	_, err = readChat(svc, f.Viewer, f.PrivateChatID)
	notFound(err, "a private chat in the project")

	// Reading is all it gives.
	say := []*reliantv1.InputMessage{{Role: reliantv1.MessageRole_MESSAGE_ROLE_USER, Content: "hello"}}
	_, err = svc.SendMessage(f.Viewer, connect.NewRequest(&reliantv1.SendMessageRequest{ChatId: f.ChatID, Messages: say}))
	notFound(err, "sending in a following chat")
	_, err = svc.StartChat(f.Viewer, connect.NewRequest(&reliantv1.StartChatRequest{ProjectId: f.ProjectID, Workflow: "builtin://agent", Messages: say}))
	require.Error(t, err)
	assert.Contains(t, []connect.Code{connect.CodeNotFound, connect.CodePermissionDenied}, svcerr.Code(err), "starting a chat in it: %v", err)

	// A removal bites at the next read.
	exec(`DELETE FROM project_members WHERE project_id = ?`, f.ProjectID)
	_, err = readChat(svc, f.Viewer, f.ChatID)
	notFound(err, "removed")
}

// A reader of a chat shared on its own, or invited to it, is told of its
// project when they were named on the project, and not otherwise.
func TestPersonNamedOnAProjectIsToldOfItByItsOtherChats(t *testing.T) {
	svc, f, exec := followFixture(t)
	exec(`UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID)
	exec(`INSERT INTO project_members (project_id, user_id, granted_by) VALUES (?, ?, ?)`, f.ProjectID, f.ViewerID, f.OwnerID)

	got, err := readChat(svc, f.Viewer, f.ChatID)
	require.NoError(t, err)
	assert.Equal(t, f.ProjectID, got.GetProjectId(), "named on the project")
	other, err := readChat(svc, f.Admin, f.ChatID)
	require.NoError(t, err)
	assert.Empty(t, other.GetProjectId(), "not named")
}
