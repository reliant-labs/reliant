// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// Chat access "the same as its project" (chats.visibility 'project'), and what
// a reader who may not read a chat's project is told of it. The rows are
// written with SQL: nothing in the product writes 'project' yet.

func followFixture(t *testing.T) (*Service, *viewertest.Fixture, func(string, ...any)) {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	svc := NewTestChat(t, WithChatDeps(Deps{Attendance: &MockChatAttendance{}, Locks: &MockLocks{}, Plans: &MockPlans{}, Writer: messagewrite.Over(repo), ChatLists: store.NewChatsWithActivityExtStore(repo.ORM()), StepExecutions: store.NewStepExecutionExtStore(repo.ORM()), LastRequests: store.NewThreadRequestSnapshotExtStore(repo.ORM()), TriggerReads: &MockTriggerReads{}, Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), ChatProjects: store.NewChatProjectExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), MessageReads: store.NewMessageExtStore(repo.ORM()), ContentBlockReads: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Orgs: f.Membership, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}))
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := repo.ORM().Bun().NewRaw(q, args...).Exec(context.Background())
		require.NoError(t, err, q)
	}
	return svc, f, exec
}

func readChat(svc *Service, ctx context.Context, chatID string) (*reliantv1.Chat, error) {
	resp, err := svc.GetChat(ctx, connect.NewRequest(&reliantv1.GetChatRequest{ChatId: chatID}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Chat, nil
}

// A chat that follows its project is read by a colleague while the project is
// shared with the org, and by no one but its owner once it is private.
func TestColleagueReadsAFollowingChatOnlyWhileItsProjectIsShared(t *testing.T) {
	svc, f, exec := followFixture(t)
	exec(`UPDATE chats SET visibility = 'project', shared_at = NULL WHERE id = ?`, f.ChatID)

	got, err := readChat(svc, f.Viewer, f.ChatID)
	require.NoError(t, err, "the project is shared, so the chat is")
	assert.True(t, got.GetViewerAccess())
	assert.True(t, got.GetFollowsProject())
	assert.Equal(t, reliantv1.ResourceVisibility_RESOURCE_VISIBILITY_ORG, got.GetVisibility(), "an old client shows the truth")
	assert.Equal(t, f.ProjectID, got.GetProjectId())
	_, err = svc.ListMessages(f.Viewer, connect.NewRequest(&reliantv1.ListMessagesRequest{ChatId: f.ChatID}))
	require.NoError(t, err)
	_, err = readChat(svc, f.Outsider, f.ChatID)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "another org: %v", err)

	exec(`UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID)
	_, err = readChat(svc, f.Viewer, f.ChatID)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "the project is private: %v", err)
	_, err = svc.ListMessages(f.Viewer, connect.NewRequest(&reliantv1.ListMessagesRequest{ChatId: f.ChatID}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "the project is private: %v", err)
	own, err := readChat(svc, f.Owner, f.ChatID)
	require.NoError(t, err)
	assert.Equal(t, reliantv1.ResourceVisibility_RESOURCE_VISIBILITY_PRIVATE, own.GetVisibility())

	// A project of another org than the chat's shares nothing with it.
	exec(`UPDATE projects SET org_id = ?, visibility = 'org', shared_at = NOW() WHERE id = ?`, viewertest.OtherOrgID, f.ProjectID)
	_, err = readChat(svc, f.Viewer, f.ChatID)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "the project is another org's: %v", err)
	_, err = readChat(svc, f.Outsider, f.ChatID)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "the chat is not that org's: %v", err)

	// A project scheduled for deletion hides its chats.
	exec(`UPDATE projects SET org_id = ?, delete_after = NOW() + INTERVAL '7 days', deleted_by = user_id WHERE id = ?`, viewertest.OrgID, f.ProjectID)
	_, err = readChat(svc, f.Viewer, f.ChatID)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "the project is deleted: %v", err)
}

// A reader of a chat who may not read its project, because they were invited to
// the chat or it was shared on its own, is told nothing of the project: not its
// id, nor the app or project group the chat was started on. The owner is.
func TestReaderOfAChatInAPrivateProjectIsToldNothingOfTheProject(t *testing.T) {
	svc, f, exec := followFixture(t)
	exec(`UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID)
	exec(`UPDATE chats SET app_name = 'secret-app', project_group_id = 'group-1' WHERE id IN (?, ?)`, f.ChatID, f.PrivateChatID)
	exec(`INSERT INTO chat_members (chat_id, user_id, role, granted_by) VALUES (?, ?, 'view', ?)`, f.PrivateChatID, f.ViewerID, f.OwnerID)

	for name, chatID := range map[string]string{"invited to a private chat": f.PrivateChatID, "a chat shared on its own": f.ChatID} {
		got, err := readChat(svc, f.Viewer, chatID)
		require.NoError(t, err, name)
		assert.True(t, got.GetViewerAccess(), name)
		assert.Empty(t, got.GetProjectId(), name)
		assert.Nil(t, got.AppName, name)
		assert.Nil(t, got.ProjectGroupId, name)

		own, err := readChat(svc, f.Owner, chatID)
		require.NoError(t, err, name)
		assert.Equal(t, f.ProjectID, own.GetProjectId(), name)
		assert.Equal(t, "secret-app", own.GetAppName(), name)
		assert.Equal(t, "group-1", own.GetProjectGroupId(), name)
	}

	// Once the project is shared the same reader is told which it is.
	exec(`UPDATE projects SET visibility = 'org', shared_at = NOW() WHERE id = ?`, f.ProjectID)
	got, err := readChat(svc, f.Viewer, f.PrivateChatID)
	require.NoError(t, err)
	assert.Equal(t, f.ProjectID, got.GetProjectId())
	assert.Equal(t, "secret-app", got.GetAppName())
}
