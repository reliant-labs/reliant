package chat

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/providerbackoff/providerbackofftest"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// seedChatRun creates a chat of userID whose root run has status, and returns
// the chat's (and root workflow's) id.
func seedChatRun(t *testing.T, repo *db.TestDB, ctx context.Context, userID string, status db.WorkflowStatus) string {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	projectID := "test-project-wake-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: userID, Name: "Capacity Wake", Path: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	chatID := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: chatID, UserID: userID, Title: "blocked", ProjectID: projectID,
		State: db.ChatStateIdle, WorkflowID: &chatID, CreatedAt: now, UpdatedAt: now,
	}))
	require.NoError(t, rowreads.WorkflowsOf(repo).CreateWorkflow(ctx, &db.Workflow{
		ID: chatID, ChatID: chatID, WorkflowName: "builtin://agent", Thread: chatID,
		Status: status, CreatedAt: now,
	}))
	return chatID
}

// Adding (or re-authing, or un-pausing) an account wakes every chat of the
// user that a provider may have blocked — a sub-agent parked on a usage limit
// (which the chat's activity does not show), a paused root, a sub-agent run
// that stopped on a failure — and no other: not a chat with nothing blocked,
// not a run that has ended, not another user's chat.
func TestWakeUserChats_FansOutToTheUsersBlockedChats(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	const user = "test-user-wake"
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, user)
	now := time.Now().UTC()

	agentWaiting := seedChatRun(t, repo, ctx, user, db.Active())
	require.NoError(t, providerbackofftest.New(t, repo).RecordUsageLimitWait(ctx, agentWaiting, agentWaiting+"-agent", "Anthropic", false, now.Add(time.Hour), now))

	rootPaused := seedChatRun(t, repo, ctx, user, db.Paused())

	agentStopped := seedChatRun(t, repo, ctx, user, db.Active())
	require.NoError(t, rowreads.WorkflowsOf(repo).CreateWorkflow(ctx, &db.Workflow{
		ID: agentStopped + "-agent", ParentID: &agentStopped, ChatID: agentStopped, WorkflowName: "builtin://agent",
		Thread: agentStopped + "-agent", Status: db.Failed(), CreatedAt: now,
	}))

	_ = seedChatRun(t, repo, ctx, user, db.Active()) // nothing blocked

	ended := seedChatRun(t, repo, ctx, user, db.Completed())
	require.NoError(t, providerbackofftest.New(t, repo).RecordUsageLimitWait(ctx, ended, ended, "Anthropic", false, now.Add(time.Hour), now))

	other := "test-user-someone-else"
	otherCtx := context.WithValue(context.Background(), auth.UserIDContextKey, other)
	othersChat := seedChatRun(t, repo, otherCtx, other, db.Active())
	require.NoError(t, providerbackofftest.New(t, repo).RecordUsageLimitWait(otherCtx, othersChat, othersChat, "Anthropic", false, now.Add(time.Hour), now))

	temporal := &usageLimitTemporalClient{}
	svc := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Backoff: providerbackofftest.New(t, repo), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Temporal: temporal, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	woken := svc.WakeUserChats(ctx, user, "an account was added")
	assert.Equal(t, 3, woken)
	assert.ElementsMatch(t, []string{
		agentWaiting + ":" + v2.CapacityWakeSignalName,
		rootPaused + ":" + v2.CapacityWakeSignalName,
		agentStopped + ":" + v2.CapacityWakeSignalName,
	}, temporal.signals)
}

// Resume on a run that is executing — its threads parked on a usage limit or
// stopped on a provider failure, the root itself not paused — is the capacity
// wake alone. signal.resume would find no pause to release, be held, and
// release the next pause the run takes on its own.
func TestResumeChat_LiveRunIsWokenNotResumed(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	chatID := seedWaitingRun(t, repo, ctx)

	temporal := &usageLimitTemporalClient{}
	svc := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Backoff: providerbackofftest.New(t, repo), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Temporal: temporal, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}, runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: nil, Waits: providerbackofftest.New(t, repo)})}

	resp, err := svc.ResumeChat(ctx, connect.NewRequest(&reliantv1.ResumeChatRequest{ChatId: chatID}))
	require.NoError(t, err)
	assert.True(t, resp.Msg.Success)
	assert.Equal(t, []string{chatID + ":" + v2.CapacityWakeSignalName}, temporal.signals,
		"only the capacity wake: every blocked thread goes on, and no resume is left held")
	assert.Equal(t, v2.CapacityWakeSignal{AllStopped: true, OwnerPresent: true}, temporal.payloads[0],
		"Resume brings back every stopped sub-agent, not only those a provider stopped")
}

// Resume on a paused run resumes it, and then wakes it: the root's pause is
// released by the resume, and every sub-agent a provider stopped goes on with
// it — no message to each.
func TestResumeChat_PausedRunResumesThenWakesEveryThread(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	chatID := seedChatRun(t, repo, ctx, "test-user", db.Paused())

	temporal := &usageLimitTemporalClient{}
	svc := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Backoff: providerbackofftest.New(t, repo), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Temporal: temporal, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}, runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: succeedingPauseController{}, Waits: providerbackofftest.New(t, repo)})}

	resp, err := svc.ResumeChat(ctx, connect.NewRequest(&reliantv1.ResumeChatRequest{ChatId: chatID}))
	require.NoError(t, err)
	assert.True(t, resp.Msg.Success)
	assert.Equal(t, []string{chatID + ":" + v2.CapacityWakeSignalName}, temporal.signals,
		"after the resume (the pause controller's), the whole chat is woken")
	assert.Equal(t, v2.CapacityWakeSignal{AllStopped: true, OwnerPresent: true}, temporal.payloads[0])
}
