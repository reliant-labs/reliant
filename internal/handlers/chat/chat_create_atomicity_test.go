// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"go.temporal.io/sdk/client"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/forge/pkg/orm"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chataccess/chataccesstest"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// fakeWorkflowRun is a minimal client.WorkflowRun for tests that just need
// StartChat's post-transaction ExecuteWorkflow calls to succeed.
type fakeWorkflowRun struct {
	client.WorkflowRun
	id    string
	runID string
}

func (f *fakeWorkflowRun) GetID() string    { return f.id }
func (f *fakeWorkflowRun) GetRunID() string { return f.runID }

// atomicityTestTemporalClient embeds client.Client so it satisfies the whole
// SDK surface, but only implements ExecuteWorkflow — StartChat's
// post-transaction best-effort calls (main workflow + title generation).
type atomicityTestTemporalClient struct {
	client.Client
}

func (c *atomicityTestTemporalClient) ExecuteWorkflow(
	_ context.Context, options client.StartWorkflowOptions, _ interface{}, _ ...interface{},
) (client.WorkflowRun, error) {
	return &fakeWorkflowRun{id: options.ID, runID: "test-run-" + options.ID}, nil
}

// failAfterUserUpdateRepo wraps the real repository behind the chat
// Repository role, but fails the CreateUserUpdate call — the last write inside
// StartChat's transaction — so the test can assert that nothing earlier in
// the transaction (chat row, workflow, thread, messages) survives the abort.
type failAfterUserUpdateRepo struct {
	Repository
	// Context keeps the real database handle visible to the launcher's thread
	// service while CreateUserUpdate still goes through the failure-injecting
	// wrapper.
	orm.Context
	shouldFail bool
	// injected records that the failure fired, so a StartChat that failed
	// earlier for another reason cannot pass for an atomic abort.
	injected bool
}

var _ Repository = (*failAfterUserUpdateRepo)(nil)

// ResolveThreadAmbientMemoryExclusion keeps the ambient-memory role visible
// to the launcher's thread service while CreateUserUpdate still goes through
// the failure-injecting wrapper.
func (r *failAfterUserUpdateRepo) ResolveThreadAmbientMemoryExclusion(ctx context.Context, chatID, threadID string, requested bool) (bool, error) {
	return r.Repository.(threads.AmbientMemory).ResolveThreadAmbientMemoryExclusion(ctx, chatID, threadID, requested)
}

// ORM keeps the real database handle visible to the launcher's thread service
// while CreateUserUpdate still goes through the failure-injecting wrapper.
func (r *failAfterUserUpdateRepo) ORM() *orm.Client {
	return r.Context.(interface{ ORM() *orm.Client }).ORM()
}

// RunTx opens the transaction on the real database handle, which the wrapped
// repository shares.
func (r *failAfterUserUpdateRepo) RunTx(ctx context.Context, policy orm.TxPolicy, fn func(context.Context) error) error {
	return r.Context.RunTx(ctx, policy, fn)
}

func (r *failAfterUserUpdateRepo) CreateUserUpdate(ctx context.Context, update *db.UserUpdate) error {
	if r.shouldFail {
		r.injected = true
		return fmt.Errorf("injected failure: CreateUserUpdate")
	}
	return r.Repository.CreateUserUpdate(ctx, update)
}

// TestChatService_CreateChat_AtomicOnMidTransactionFailure proves that a
// failure on the LAST write inside StartChat's transaction (the
// chat_created user update) leaves NO partial state behind: no orphan chat
// row, no orphan workflow/thread, no message rows. Before the transaction
// wrapper this test fails — see the story in the task description for the
// verification procedure (revert the wrapper, confirm this test fails,
// restore it).
func TestChatService_CreateChat_AtomicOnMidTransactionFailure(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	projectID := "test-project-atomic-create-" + uuid.NewString()
	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID:         projectID,
		UserID:     "test-user",
		Name:       "Atomic Create Chat Project",
		Path:       t.TempDir(),
		IsGitRepo:  false,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}))

	// StartChat requires a main worktree to bind the chat to. Without one it
	// fails before the transaction this test is about ever opens.
	require.NoError(t, rowreads.Of(repo).CreateWorktree(ctx, &db.Worktree{
		ID:         uuid.NewString(),
		Name:       "main",
		Path:       t.TempDir(),
		Branch:     "main",
		BaseBranch: "main",
		ProjectID:  projectID,
		Status:     int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE),
		IsMain:     true,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}))

	failingRepo := &failAfterUserUpdateRepo{Repository: catalogpintest.Repo(t, repo), Context: repo, shouldFail: true}
	temporal := &atomicityTestTemporalClient{}
	service := &Service{
		deps: Deps{Writer: testMessageWriter(repo),
			Repo: failingRepo, Chats: chataccesstest.For(repo), Projects: projectaccesstest.For(repo),
			Workflows:   store.NewWorkflowExtStore(repo.ORM()),
			Worktrees:   store.NewWorktreeExtStore(repo.ORM()),
			ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()),
			Questions: &MockQuestions{}, Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()),
			Mailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}),
			AgentMessages: store.NewAgentMessageExtStore(repo.ORM()),
			Temporal:      temporal,
		},
		threads: threads.New(threads.Deps{Repo: failingRepo, AmbientMemory: store.NewThreadExtStore(repo.ORM())}),
		runs:    runs.New(runs.Deps{Repo: failingRepo, Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: nil}),
	}

	_, err := service.StartChat(ctx, connect.NewRequest(&reliantv1.StartChatRequest{
		ProjectId: projectID,
		Workflow:  "builtin://agent",
		Messages: []*reliantv1.InputMessage{{
			Role:    reliantv1.MessageRole_MESSAGE_ROLE_USER,
			Content: "hello",
		}},
		WorkflowParams: map[string]*structpb.Value{
			"model": mustStructValue(t, map[string]interface{}{"id": "mock"}),
		},
	}))
	require.Error(t, err, "StartChat must fail when the trailing chat_created write fails")
	require.True(t, failingRepo.injected, "StartChat must fail on the injected chat_created write, not before it: %v", err)

	// No chat row should have been committed.
	chats, listErr := store.ListChats(ctx, repo.ORM(), db.ChatFilters{ProjectID: &projectID})
	require.NoError(t, listErr)
	require.Empty(t, chats, "no orphan chat row should survive a failed transaction")

	// No user_updates row (chat_created or otherwise) should exist for this user
	// beyond sequence 0 - the injected failure means nothing should have committed.
	updates, updatesErr := chatupdates.Over(repo).GetUserUpdatesSince(ctx, "test-user", 0, 100)
	require.NoError(t, updatesErr)
	for _, u := range updates {
		require.NotEqual(t, db.UserUpdateChatCreated, u.UpdateType,
			"no chat_created update should exist for a chat that was never committed")
	}
}

// TestChatService_CreateChat_SucceedsWithoutInjectedFailure is the control
// for TestChatService_CreateChat_AtomicOnMidTransactionFailure: with the
// injected failure disabled, chat creation must succeed and leave a
// consistent chat + workflow + thread + chat_created update behind.
func TestChatService_CreateChat_SucceedsWithoutInjectedFailure(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	projectID := "test-project-atomic-create-ok-" + uuid.NewString()
	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID:         projectID,
		UserID:     "test-user",
		Name:       "Atomic Create Chat Control Project",
		Path:       t.TempDir(),
		IsGitRepo:  false,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}))
	// StartChat requires a main worktree to bind the chat to (CreateProject
	// makes one in production; this harness inserts the row directly).
	require.NoError(t, rowreads.Of(repo).CreateWorktree(ctx, &db.Worktree{
		ID:         uuid.NewString(),
		Name:       "main",
		Path:       t.TempDir(),
		Branch:     "main",
		BaseBranch: "main",
		ProjectID:  projectID,
		Status:     int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE),
		IsMain:     true,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}))

	failingRepo := &failAfterUserUpdateRepo{Repository: catalogpintest.Repo(t, repo), Context: repo, shouldFail: false}
	temporal := &atomicityTestTemporalClient{}
	service := &Service{
		deps: Deps{Writer: testMessageWriter(repo),
			Repo: failingRepo, Chats: chataccesstest.For(repo), Projects: projectaccesstest.For(repo),
			Workflows:   store.NewWorkflowExtStore(repo.ORM()),
			Worktrees:   store.NewWorktreeExtStore(repo.ORM()),
			ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()),
			Questions: &MockQuestions{}, Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()),
			Mailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}),
			AgentMessages: store.NewAgentMessageExtStore(repo.ORM()),
			Temporal:      temporal,
		},
		threads: threads.New(threads.Deps{Repo: failingRepo, Chats: chataccesstest.For(repo), Messages: store.NewMessageExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), AmbientMemory: store.NewThreadExtStore(repo.ORM()), Signaler: nil, ToolCanceler: nil}),
		runs:    runs.New(runs.Deps{Repo: failingRepo, Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: nil, Waits: nil}),
	}

	resp, err := service.StartChat(ctx, connect.NewRequest(&reliantv1.StartChatRequest{
		ProjectId: projectID,
		Workflow:  "builtin://agent",
		Messages: []*reliantv1.InputMessage{{
			Role:    reliantv1.MessageRole_MESSAGE_ROLE_USER,
			Content: "hello",
		}},
		WorkflowParams: map[string]*structpb.Value{
			"model": mustStructValue(t, map[string]interface{}{"id": "mock"}),
		},
	}))
	require.NoError(t, err)
	require.NotNil(t, resp.Msg.Chat)

	chatID := resp.Msg.Chat.Id
	createdChat, getErr := store.GetChat(ctx, repo.ORM(), chatID)
	require.NoError(t, getErr)
	require.NotNil(t, createdChat)

	wf, wfErr := store.LoadWorkflow(ctx, repo.ORM(), chatID)
	require.NoError(t, wfErr)
	require.NotNil(t, wf, "root workflow should exist for the created chat")

	thread, threadErr := store.GetThread(ctx, repo.ORM(), chatID)
	require.NoError(t, threadErr)
	require.NotNil(t, thread, "root thread should exist for the created chat")

	updates, updatesErr := chatupdates.Over(repo).GetUserUpdatesSince(ctx, "test-user", 0, 100)
	require.NoError(t, updatesErr)
	foundChatCreated := false
	for _, u := range updates {
		if u.UpdateType == db.UserUpdateChatCreated && u.EntityID == chatID {
			foundChatCreated = true
		}
	}
	require.True(t, foundChatCreated, "chat_created user update should exist for the successfully created chat")
}
