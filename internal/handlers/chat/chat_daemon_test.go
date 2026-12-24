package chat

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/store"
)

func TestSetChatDaemon_SetAndClear(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	projectID := "test-project-daemon-" + uuid.NewString()
	now := time.Now().UTC()

	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID:         projectID,
		UserID:     "test-user",
		Name:       "Daemon Test Project",
		Path:       t.TempDir(),
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}))

	chatID := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID:        chatID,
		UserID:    "test-user",
		Title:     "Test Chat",
		ProjectID: projectID,
		State:     db.ChatStateIdle,
		CreatedAt: now,
		UpdatedAt: now,
	}))

	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	// Set daemon. It must be one the caller owns: SetChatDaemon validates the
	// choice the way StartChat does (TestSetChatDaemonRejectsADaemonTheCallerDoesNotOwn).
	daemonID := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: daemonID, UserID: "test-user"}))
	resp, err := service.SetChatDaemon(ctx, connect.NewRequest(&reliantv1.SetChatDaemonRequest{
		ChatId:   chatID,
		DaemonId: daemonID,
	}))
	require.NoError(t, err)
	require.NotNil(t, resp.Msg.Chat)
	assert.Equal(t, chatID, resp.Msg.Chat.Id)
	assert.NotNil(t, resp.Msg.Chat.ActiveDaemonId)
	assert.Equal(t, daemonID, *resp.Msg.Chat.ActiveDaemonId)

	// Verify it persisted
	chat, err := store.GetChat(ctx, repo.ORM(), chatID)
	require.NoError(t, err)
	require.NotNil(t, chat.ActiveDaemonID)
	assert.Equal(t, daemonID, *chat.ActiveDaemonID)

	// Clear daemon (empty string)
	resp, err = service.SetChatDaemon(ctx, connect.NewRequest(&reliantv1.SetChatDaemonRequest{
		ChatId:   chatID,
		DaemonId: "",
	}))
	require.NoError(t, err)
	require.NotNil(t, resp.Msg.Chat)
	assert.Nil(t, resp.Msg.Chat.ActiveDaemonId)

	// Verify cleared
	chat, err = store.GetChat(ctx, repo.ORM(), chatID)
	require.NoError(t, err)
	assert.Nil(t, chat.ActiveDaemonID)
}

func TestSetChatDaemon_ChatNotFound(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	_, err := service.SetChatDaemon(ctx, connect.NewRequest(&reliantv1.SetChatDaemonRequest{
		ChatId:   "nonexistent-chat-id",
		DaemonId: "some-daemon",
	}))
	require.Error(t, err)

	require.Error(t, err)
	connectErr := svcerr.ToConnect(err)
	assert.Equal(t, connect.CodeNotFound, connectErr.Code())
}

func TestSetChatDaemon_MissingChatID(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	_, err := service.SetChatDaemon(ctx, connect.NewRequest(&reliantv1.SetChatDaemonRequest{
		ChatId:   "",
		DaemonId: "some-daemon",
	}))
	require.Error(t, err)

	require.Error(t, err)
	connectErr := svcerr.ToConnect(err)
	assert.Equal(t, connect.CodeInvalidArgument, connectErr.Code())
}

func TestSetChatDaemon_WrongOwner(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	now := time.Now().UTC()
	projectID := "test-project-daemon-owner-" + uuid.NewString()

	// Create project and chat owned by "user-a"
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "user-a")
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID:         projectID,
		UserID:     "user-a",
		Name:       "Owner Test",
		Path:       t.TempDir(),
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}))

	chatID := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID:        chatID,
		UserID:    "user-a",
		Title:     "User A Chat",
		ProjectID: projectID,
		State:     db.ChatStateIdle,
		CreatedAt: now,
		UpdatedAt: now,
	}))

	// Try to set daemon as "user-b"
	ctxB := context.WithValue(context.Background(), auth.UserIDContextKey, "user-b")
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	_, err := service.SetChatDaemon(ctxB, connect.NewRequest(&reliantv1.SetChatDaemonRequest{
		ChatId:   chatID,
		DaemonId: "some-daemon",
	}))
	require.Error(t, err)

	require.Error(t, err)
	connectErr := svcerr.ToConnect(err)
	assert.Equal(t, connect.CodeNotFound, connectErr.Code())
}

func TestInjectSessionDaemonID(t *testing.T) {
	t.Parallel()

	daemonID := "test-daemon-123"

	t.Run("injects when set", func(t *testing.T) {
		inputs := make(map[string]interface{})
		chat := &db.Chat{ActiveDaemonID: &daemonID}
		launch.InjectSessionDaemonID(inputs, chat)
		assert.Equal(t, daemonID, inputs["session_daemon_id"])

		// The preview URL is deliberately NOT threaded through workflow inputs.
		// A handoff/terminal node runs inside the session daemon and discovers its
		// own preview URL at runtime (`reliant preview-url <port>` /
		// RELIANT_PREVIEW_URL_TEMPLATE), so nothing preview-related is injected here.
		_, exists := inputs["preview_url_template"]
		assert.False(t, exists, "preview_url_template must not be injected into workflow inputs")
	})

	t.Run("skips when nil", func(t *testing.T) {
		inputs := make(map[string]interface{})
		chat := &db.Chat{ActiveDaemonID: nil}
		launch.InjectSessionDaemonID(inputs, chat)
		_, exists := inputs["session_daemon_id"]
		assert.False(t, exists)
	})

	t.Run("skips when empty", func(t *testing.T) {
		inputs := make(map[string]interface{})
		empty := ""
		chat := &db.Chat{ActiveDaemonID: &empty}
		launch.InjectSessionDaemonID(inputs, chat)
		_, exists := inputs["session_daemon_id"]
		assert.False(t, exists)
	})

	t.Run("skips when chat is nil", func(t *testing.T) {
		inputs := make(map[string]interface{})
		launch.InjectSessionDaemonID(inputs, nil)
		_, exists := inputs["session_daemon_id"]
		assert.False(t, exists)
	})
}
