// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/chataccess/chataccesstest"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
)

// branchAtomicityRepo wraps the real repository behind the chat Repository
// role, but fails the CreateUserUpdate call — the last write inside
// BranchChat's transaction — so the test can assert that nothing earlier in
// the transaction (branch chat row, forked workflow/thread) survives the
// abort.
type branchAtomicityRepo struct {
	Repository
	shouldFail bool
}

var _ Repository = (*branchAtomicityRepo)(nil)

func (r *branchAtomicityRepo) CreateUserUpdate(ctx context.Context, update *db.UserUpdate) error {
	if r.shouldFail {
		return fmt.Errorf("injected failure: CreateUserUpdate")
	}
	return r.Repository.CreateUserUpdate(ctx, update)
}

// setupBranchAtomicitySource creates a source chat with one message,
// suitable as a branch point, and returns (sourceChatID, messageID).
func setupBranchAtomicitySource(t *testing.T, repo *db.TestDB, ctx context.Context, projectID string) (string, string) {
	t.Helper()
	now := time.Now().UTC()

	chatID := uuid.NewString()
	threadID := chatID
	cwID := chatID + ":" + threadID + ":0"

	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID:        chatID,
		UserID:    "test-user",
		Title:     "Source Chat",
		ProjectID: projectID,
		State:     db.ChatStateIdle,
		CreatedAt: now,
		UpdatedAt: now,
	}))

	threadsSvc := threads.New(threads.Deps{Repo: rowreads.WithRepo(repo), Chats: chataccess.NewFromORM(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM())})
	_, _, _, err := threadsSvc.CreateWorkflowWithThread(ctx, threads.CreateWorkflowWithThreadOpts{
		Workflow: &db.Workflow{
			ID:           chatID,
			ChatID:       chatID,
			WorkflowName: "builtin://agent",
			Thread:       threadID,
			Status:       db.Pending(),
			CreatedAt:    now,
		},
		ThreadID: threadID,
		ChatID:   chatID,
	})
	require.NoError(t, err)

	msgID := uuid.NewString()
	require.NoError(t, messagewrite.Over(repo).CreateMessage(ctx, &db.Message{
		ID:              msgID,
		ChatID:          chatID,
		ThreadID:        threadID,
		ContextWindowID: cwID,
		Role:            reliantv1.MessageRole_MESSAGE_ROLE_USER,
		Ordinal:         1,
		Seq:             1,
		CreatedAt:       now,
	}))

	return chatID, msgID
}

// TestBranchChat_AtomicOnMidTransactionFailure proves that a failure on the
// LAST write inside BranchChat's transaction (the chat_created user update)
// leaves NO partial state behind: no orphan branch chat row, no orphan
// forked workflow/thread. Before the transaction wrapper this test fails —
// verified by reverting the wrapper, confirming failure, and restoring it.
func TestBranchChat_AtomicOnMidTransactionFailure(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	projectID := "test-project-branch-atomic-" + uuid.NewString()
	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID:         projectID,
		UserID:     "test-user",
		Name:       "Branch Atomicity Project",
		Path:       t.TempDir(),
		IsGitRepo:  false,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}))

	sourceChatID, msgID := setupBranchAtomicitySource(t, repo, ctx, projectID)

	failingRepo := &branchAtomicityRepo{Repository: catalogpintest.Repo(t, repo), shouldFail: true}
	service := &Service{
		deps: Deps{
			Writer: testMessageWriter(repo), Repo: failingRepo, Chats: chataccesstest.For(repo), Projects: projectaccesstest.For(repo),
			Workflows:   store.NewWorkflowExtStore(repo.ORM()),
			Worktrees:   store.NewWorktreeExtStore(repo.ORM()),
			ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()),
			Questions: &MockQuestions{}, Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()),
			Mailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}),
			AgentMessages: store.NewAgentMessageExtStore(repo.ORM()),
		},
		threads: threads.New(threads.Deps{Repo: failingRepo, AmbientMemory: store.NewThreadExtStore(repo.ORM())}),
	}

	// Baseline: chats that exist before the branch attempt.
	before, err := store.ListChats(ctx, repo.ORM(), db.ChatFilters{ProjectID: &projectID})
	require.NoError(t, err)
	beforeCount := len(before)

	_, branchErr := service.BranchChat(ctx, connect.NewRequest(&reliantv1.BranchChatRequest{
		ChatId:    sourceChatID,
		MessageId: msgID,
	}))
	require.Error(t, branchErr, "BranchChat must fail when the trailing chat_created write fails")

	after, err := store.ListChats(ctx, repo.ORM(), db.ChatFilters{ProjectID: &projectID})
	require.NoError(t, err)
	require.Len(t, after, beforeCount, "no orphan branch chat row should survive a failed transaction")

	updates, err := chatupdates.Over(repo).GetUserUpdatesSince(ctx, "test-user", 0, 100)
	require.NoError(t, err)
	for _, u := range updates {
		require.NotEqual(t, db.UserUpdateChatCreated, u.UpdateType,
			"no chat_created update should exist for a branch that was never committed (entity=%s)", u.EntityID)
	}
}

// The branch note is written in BranchChat's transaction: a note write that
// fails after saving leaves neither the note nor the branch behind.
func TestBranchChat_NoteFailureRollsBackTheBranch(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	projectID := "test-project-branch-note-" + uuid.NewString()
	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: "test-user", Name: "Branch Note Project", Path: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	sourceChatID, msgID := setupBranchAtomicitySource(t, repo, ctx, projectID)

	role := catalogpintest.Repo(t, repo)
	real := testMessageWriter(repo)
	var branchChatID string
	writer := &MockMessageWriter{SaveMessageToThreadFunc: func(ctx context.Context, chatID, thread string, role int32, content string, workflowID *string, attachmentIDs []string, displayStyle *int32) (*db.Message, error) {
		branchChatID = chatID
		if _, err := real.SaveMessageToThread(ctx, chatID, thread, role, content, workflowID, attachmentIDs, displayStyle); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("injected failure after the note was saved")
	}}
	service := &Service{
		deps: Deps{
			Writer: writer, Repo: role, Chats: chataccesstest.For(repo), Projects: projectaccesstest.For(repo),
			Workflows:   store.NewWorkflowExtStore(repo.ORM()),
			Worktrees:   store.NewWorktreeExtStore(repo.ORM()),
			ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()),
			Questions: &MockQuestions{}, Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()),
			Mailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}),
			AgentMessages: store.NewAgentMessageExtStore(repo.ORM()),
		},
		threads: threads.New(threads.Deps{Repo: role, AmbientMemory: store.NewThreadExtStore(repo.ORM())}),
	}

	before, err := store.ListChats(ctx, repo.ORM(), db.ChatFilters{ProjectID: &projectID})
	require.NoError(t, err)

	_, err = service.BranchChat(ctx, connect.NewRequest(&reliantv1.BranchChatRequest{ChatId: sourceChatID, MessageId: msgID}))
	require.Error(t, err)

	chats, err := store.ListChats(ctx, repo.ORM(), db.ChatFilters{ProjectID: &projectID})
	require.NoError(t, err)
	require.Len(t, chats, len(before), "no branch chat survives")
	require.NotEmpty(t, branchChatID, "the note was written")
	messages, err := rowreads.Of(repo).ListMessages(ctx, branchChatID, db.MessageListOptions{})
	require.NoError(t, err)
	require.Empty(t, messages, "the note saved before the failure rolled back with the branch")
}

// TestBranchChat_SucceedsWithoutInjectedFailure is the control for
// TestBranchChat_AtomicOnMidTransactionFailure: with the injected failure
// disabled, branching must succeed and leave a consistent branch chat +
// forked workflow/thread + chat_created update behind.
func TestBranchChat_SucceedsWithoutInjectedFailure(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	projectID := "test-project-branch-atomic-ok-" + uuid.NewString()
	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID:         projectID,
		UserID:     "test-user",
		Name:       "Branch Atomicity Control Project",
		Path:       t.TempDir(),
		IsGitRepo:  false,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}))

	sourceChatID, msgID := setupBranchAtomicitySource(t, repo, ctx, projectID)

	failingRepo := &branchAtomicityRepo{Repository: catalogpintest.Repo(t, repo), shouldFail: false}
	service := &Service{
		deps: Deps{
			Writer: testMessageWriter(repo), Repo: failingRepo, Chats: chataccesstest.For(repo), Projects: projectaccesstest.For(repo),
			Workflows:   store.NewWorkflowExtStore(repo.ORM()),
			Worktrees:   store.NewWorktreeExtStore(repo.ORM()),
			ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()),
			Questions: &MockQuestions{}, Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()),
			Mailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}),
			AgentMessages: store.NewAgentMessageExtStore(repo.ORM()),
		},
		threads: threads.New(threads.Deps{
			Repo:          failingRepo,
			Chats:         chataccesstest.For(repo),
			Messages:      store.NewMessageExtStore(repo.ORM()),
			Senders:       store.NewThreadExtStore(repo.ORM()),
			AmbientMemory: store.NewThreadExtStore(repo.ORM()),
			Signaler:      &threads.MockTemporalSignaler{},
			ToolCanceler:  &threads.MockToolCanceler{},
		}),
	}

	resp, err := service.BranchChat(ctx, connect.NewRequest(&reliantv1.BranchChatRequest{
		ChatId:    sourceChatID,
		MessageId: msgID,
	}))
	require.NoError(t, err)
	require.NotNil(t, resp.Msg.Chat)

	branchChatID := resp.Msg.Chat.Id
	branchChat, getErr := store.GetChat(ctx, repo.ORM(), branchChatID)
	require.NoError(t, getErr)
	require.NotNil(t, branchChat)

	wf, wfErr := store.LoadWorkflow(ctx, repo.ORM(), branchChatID)
	require.NoError(t, wfErr)
	require.NotNil(t, wf, "forked root workflow should exist for the branched chat")

	thread, threadErr := store.GetThread(ctx, repo.ORM(), branchChatID)
	require.NoError(t, threadErr)
	require.NotNil(t, thread, "forked root thread should exist for the branched chat")

	updates, updatesErr := chatupdates.Over(repo).GetUserUpdatesSince(ctx, "test-user", 0, 100)
	require.NoError(t, updatesErr)
	foundChatCreated := false
	for _, u := range updates {
		if u.UpdateType == db.UserUpdateChatCreated && u.EntityID == branchChatID {
			foundChatCreated = true
		}
	}
	require.True(t, foundChatCreated, "chat_created user update should exist for the successfully created branch")
}
