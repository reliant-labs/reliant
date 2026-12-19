// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/signaltest"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// sendAgentMessageFixture is a chat with a root thread and a running
// (spawned) child thread -- the shape SendAgentMessage exists to target.
type sendAgentMessageFixture struct {
	chatID        string
	rootThreadID  string
	childThreadID string
}

func setupSendAgentMessageFixture(t *testing.T, repo *db.TestDB, userID string) (context.Context, sendAgentMessageFixture) {
	t.Helper()
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, userID)
	now := time.Now().UTC()

	projectID := "test-project-sam-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: userID, Name: "SendAgentMessage Test",
		Path: t.TempDir(), CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))

	chatID := uuid.NewString()
	rootThreadID := chatID
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: chatID, UserID: userID, Title: "Test Chat", ProjectID: projectID,
		State: db.ChatStateIdle, WorkflowID: &rootThreadID,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{
		ID: rootThreadID, ChatID: chatID, Origin: db.ThreadOriginMain,
		Status: db.ThreadStatusRunning, CreatedAt: now,
	})
	require.NoError(t, err)
	_, err = store.InsertContextWindow(ctx, repo.ORM(), &db.ContextWindow{
		ID: uuid.NewString(), ThreadID: rootThreadID, Sequence: 0, CreatedAt: now,
	})
	require.NoError(t, err)

	childThreadID := uuid.NewString()
	_, err = rowreads.Of(repo).CreateThread(ctx, &db.Thread{
		ID: childThreadID, ChatID: chatID, ParentThreadID: &rootThreadID,
		Origin: db.ThreadOriginSpawn, Status: db.ThreadStatusRunning, CreatedAt: now,
		WorkflowID: &childThreadID,
	})
	require.NoError(t, err)
	_, err = store.InsertContextWindow(ctx, repo.ORM(), &db.ContextWindow{
		ID: uuid.NewString(), ThreadID: childThreadID, Sequence: 0, CreatedAt: now,
	})
	require.NoError(t, err)

	// Each thread's own workflow row. SendAgentMessage reads this to decide
	// whether there is a next agent turn to deliver into, because a thread's
	// own status never records "went idle" -- see the liveness comment in
	// SendAgentMessage. Both start RUNNING, matching a live agent.
	require.NoError(t, rowreads.WorkflowsOf(repo).CreateWorkflow(ctx, &db.Workflow{
		ID: rootThreadID, ChatID: chatID, WorkflowName: "builtin://agent",
		Thread: rootThreadID, Status: db.Active(), CreatedAt: now,
	}))
	require.NoError(t, rowreads.WorkflowsOf(repo).CreateWorkflow(ctx, &db.Workflow{
		ID: childThreadID, ChatID: chatID, WorkflowName: "builtin://agent",
		Thread: childThreadID, ParentID: &rootThreadID,
		Status: db.Active(), CreatedAt: now,
	}))

	return ctx, sendAgentMessageFixture{chatID: chatID, rootThreadID: rootThreadID, childThreadID: childThreadID}
}

// countAgentMessageRows counts every agent_messages row for a thread
// regardless of status, so a test can assert that a refusal inserted NOTHING
// (ListQueuedAgentMessagesForThread only sees status=queued, and would not
// notice a row written with some other status).
func countAgentMessageRows(t *testing.T, rawDB *sql.DB, ctx context.Context, threadID string) int {
	t.Helper()
	var count int
	require.NoError(t, rawDB.QueryRowContext(ctx,
		"SELECT count(*) FROM agent_messages WHERE to_thread_id = $1", threadID).Scan(&count))
	return count
}

func TestSendAgentMessage_QueuesForRunningThread(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupSendAgentMessageFixture(t, repo, "test-user")
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	resp, err := service.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId:   fx.chatID,
		ThreadId: fx.childThreadID,
		Message:  "check the logs before continuing",
	}))
	require.NoError(t, err)
	require.True(t, resp.Msg.Success)
	assert.Contains(t, resp.Msg.Message, "Queued")

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.childThreadID)
	require.NoError(t, err)
	require.Len(t, queued, 1)
	assert.Equal(t, fx.chatID, queued[0].ChatID)
	assert.Equal(t, fx.childThreadID, queued[0].ToThreadID)
	assert.Equal(t, core.AgentMessageKindHumanMessage, queued[0].Kind)
	assert.Equal(t, core.AgentMessageStatusQueued, queued[0].Status)
	assert.Equal(t, "check the logs before continuing", queued[0].Body)
}

func TestSendAgentMessage_UsesClientMessageID(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupSendAgentMessageFixture(t, repo, "test-user")
	clientMessageID := uuid.NewString()
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	resp, err := service.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId:          fx.chatID,
		ThreadId:        fx.childThreadID,
		Message:         "check the logs before continuing",
		ClientMessageId: &clientMessageID,
	}))
	require.NoError(t, err)
	require.True(t, resp.Msg.Success)

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.childThreadID)
	require.NoError(t, err)
	require.Len(t, queued, 1)
	assert.Equal(t, clientMessageID, queued[0].ID)
}

// TestSendAgentMessage_RingsMailboxDoorbell pins the deadlock fix.
//
// Queuing a row is not enough on its own. Delivery happens only in CallLLM,
// which drains the thread's mailbox before reading history, and a
// parent thread that has fanned work out to sub-agents is parked in
// awaitLiveDetachedSpawns and never reaches that point. Before this signal
// existed, such a message waited for an unrelated child to finish: on chat
// 0f80b069-c77e-41a5-a86d-403ab3eb9410 a human "continue" queued at 01:30:45
// was not delivered until 01:59:02, 303ms after a sub-agent completed.
//
// The signal must name the RECIPIENT thread and go to the CHAT's workflow: a
// spawn has no Temporal execution of its own, so one execution drives every
// thread in the chat and the payload is what selects the gate to wake.
func TestSendAgentMessage_RingsMailboxDoorbell(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupSendAgentMessageFixture(t, repo, "test-user")
	tc := &signaltest.Recorder{}
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Temporal: tc, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}, runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: tc, Pause: nil})}

	resp, err := service.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId:   fx.chatID,
		ThreadId: fx.childThreadID,
		Message:  "stop and check the logs",
	}))
	require.NoError(t, err)
	require.True(t, resp.Msg.Success)

	require.Len(t, tc.Signals, 1,
		"queuing a message must wake the workflow; without this it waits for a child to finish")
	assert.Equal(t, v2.ThreadWakeSignalName, tc.Signals[0].Name)
	assert.Equal(t, fx.chatID, tc.Signals[0].WorkflowID,
		"a spawn has no execution of its own — the chat's workflow drives every thread")

	sig, ok := tc.Signals[0].Arg.(v2.ThreadWakeSignal)
	require.True(t, ok, "signal payload must be an ThreadWakeSignal")
	assert.Equal(t, fx.childThreadID, sig.Thread,
		"the payload names which thread's gate should wake")
}

// A doorbell that cannot be rung must not fail the send. The row is durably
// queued and the drain reads it from the database, so a failed signal costs a
// late delivery — the old behavior — not a lost message. Reporting failure
// for a message that IS queued would be strictly worse.
func TestSendAgentMessage_SignalFailureStillQueues(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupSendAgentMessageFixture(t, repo, "test-user")
	tc := &signaltest.Recorder{SignalErr: errors.New("workflow not found")}
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Temporal: tc, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}, runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: tc, Pause: nil})}

	resp, err := service.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId:   fx.chatID,
		ThreadId: fx.childThreadID,
		Message:  "still worth queueing",
	}))
	require.NoError(t, err)
	require.True(t, resp.Msg.Success)

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.childThreadID)
	require.NoError(t, err)
	require.Len(t, queued, 1, "an undeliverable doorbell must not discard the durable row")
	assert.Equal(t, "still worth queueing", queued[0].Body)
}

// TestSendAgentMessage_RefusesIdleThread pins the core bug: a thread that is
// non-terminal but whose run has ended takes no loop steps, so it never
// reaches the drain boundary and the message would sit queued forever behind
// a receipt promising it would be read "at that agent's next turn".
//
// The thread status stays RUNNING here on purpose -- that is exactly the
// live-DB shape (every main thread is status=running with no completed_at,
// even for chats idle for weeks), and it is why the pre-existing terminal
// check does not catch this.
func TestSendAgentMessage_RefusesIdleThread(t *testing.T) {
	t.Parallel()

	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupSendAgentMessageFixture(t, repo, "test-user")
	// The run finished; the thread row is deliberately left at RUNNING.
	require.NoError(t, rowreads.StatusesOf(repo).UpdateWorkflowStatus(ctx, fx.childThreadID, db.Completed()))
	thread, err := store.GetThread(ctx, repo.ORM(), fx.childThreadID)
	require.NoError(t, err)
	require.Equal(t, db.ThreadStatusRunning, thread.Status,
		"fixture must reproduce the live shape: an idle agent still claiming thread status=running")

	before := countAgentMessageRows(t, rawDB, ctx, fx.childThreadID)
	require.Equal(t, 0, before)

	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}
	resp, err := service.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId:   fx.chatID,
		ThreadId: fx.childThreadID,
		Message:  "nobody is listening for this",
	}))
	require.NoError(t, err, "an idle agent is an honest success:false, not a transport error")
	assert.False(t, resp.Msg.Success)
	assert.Contains(t, resp.Msg.Message, "isn't currently running")
	assert.Contains(t, resp.Msg.Message, "Send a normal message",
		"the refusal must tell the user what to do instead")

	// The core assertion: nothing was written. A queued row here is a message
	// that can never be delivered.
	assert.Equal(t, before, countAgentMessageRows(t, rawDB, ctx, fx.childThreadID),
		"an idle agent must never receive a row that can never be drained")
}

// TestSendAgentMessage_AcceptsAboutToRunThread covers the states that look
// idle but are not: a run that has not started yet (PENDING) and one that is
// paused and will resume (PAUSED). Both reach a drain boundary, so refusing
// them would destroy a message that would in fact have been delivered --
// strictly worse than the late delivery this fix exists to prevent.
func TestSendAgentMessage_AcceptsAboutToRunThread(t *testing.T) {
	testkit.Slow(t, "a DB-backed chat handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	for _, tc := range []struct {
		name   string
		status db.WorkflowStatus
	}{
		{"pending run has its first loop step ahead of it", db.Pending()},
		{"paused run resumes and drains", db.Paused()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, cleanup := db.SetupTestDB(t)
			t.Cleanup(cleanup)

			ctx, fx := setupSendAgentMessageFixture(t, repo, "test-user")
			require.NoError(t, rowreads.StatusesOf(repo).UpdateWorkflowStatus(ctx, fx.childThreadID, tc.status))

			service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}
			resp, err := service.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
				ChatId:   fx.chatID,
				ThreadId: fx.childThreadID,
				Message:  "this will be drained when the loop runs",
			}))
			require.NoError(t, err)
			require.True(t, resp.Msg.Success, "a run that has not finished still has a next turn")

			queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.childThreadID)
			require.NoError(t, err)
			require.Len(t, queued, 1)
		})
	}
}

// TestSendAgentMessage_AcceptsThreadRevivedByNewTurn is the end-to-end shape
// of the "already finished" bug, exercised through the same repo call the
// workflow runtime makes when a new run starts.
//
// A chat's main thread is REUSED for every turn: SendMessage starts a fresh
// Temporal run under the same workflow ID and the same thread ID. The end of
// turn N stamps threads.status terminal, and before the fix the start of turn
// N+1 moved only the WORKFLOW row back to running -- nothing moved the
// thread. Every turn from the second onward therefore ran behind a thread row
// still reading completed, and SendAgentMessage refused to queue into a
// visibly-working agent with "This agent has already finished".
//
// ReviveThread (called by WorkflowStatusActivity's "started" arm) is what
// closes that gap, so queueing must succeed after it runs.
func TestSendAgentMessage_AcceptsThreadRevivedByNewTurn(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupSendAgentMessageFixture(t, repo, "test-user")

	// Turn N ended: both halves of the lifecycle went terminal.
	completedAt := time.Now().UTC()
	_, err := rowreads.StatusesOf(repo).UpdateThreadStatus(ctx, fx.rootThreadID, db.ThreadStatusCompleted, &completedAt)
	require.NoError(t, err)
	require.NoError(t, rowreads.StatusesOf(repo).UpdateWorkflowStatus(ctx, fx.rootThreadID, db.Completed()))

	// Pre-fix, queueing here is refused -- correctly, since nothing is running.
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}
	idleResp, err := service.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId: fx.chatID, ThreadId: fx.rootThreadID, Message: "between turns",
	}))
	require.NoError(t, err)
	require.False(t, idleResp.Msg.Success)

	// Turn N+1 starts. This is what WorkflowStatusActivity's "started" arm
	// does: revive the thread, then move the workflow back to running.
	revived, err := rowreads.StatusesOf(repo).ReviveThread(ctx, fx.rootThreadID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), revived, "the terminal main thread must be the row revived")
	require.NoError(t, rowreads.StatusesOf(repo).UpdateWorkflowStatus(ctx, fx.rootThreadID, db.Active()))

	thread, err := store.GetThread(ctx, repo.ORM(), fx.rootThreadID)
	require.NoError(t, err)
	require.Equal(t, db.ThreadStatusRunning, thread.Status,
		"a thread executing a new turn must not still read as finished")
	require.Nil(t, thread.CompletedAt,
		"a revived thread must not keep the completed_at of the turn that ended")

	resp, err := service.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId:   fx.chatID,
		ThreadId: fx.rootThreadID,
		Message:  "steer the turn that is running right now",
	}))
	require.NoError(t, err)
	require.True(t, resp.Msg.Success,
		"queueing into the running turn must be accepted, got: %s", resp.Msg.Message)

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.rootThreadID)
	require.NoError(t, err)
	require.Len(t, queued, 1)
	assert.Equal(t, "steer the turn that is running right now", queued[0].Body)
}

func TestSendAgentMessage_RejectsCrossChatThread(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupSendAgentMessageFixture(t, repo, "test-user")
	// A second, unrelated chat with its own thread.
	_, otherFx := setupSendAgentMessageFixture(t, repo, "test-user")
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	_, err := service.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId:   fx.chatID,
		ThreadId: otherFx.childThreadID, // belongs to a different chat
		Message:  "should not be deliverable",
	}))
	require.Error(t, err)
	require.Error(t, err)
	connectErr := svcerr.ToConnect(err)
	assert.Equal(t, connect.CodeNotFound, connectErr.Code())

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), otherFx.childThreadID)
	require.NoError(t, err)
	assert.Empty(t, queued, "a cross-chat thread must never receive a queued message")
}

func TestSendAgentMessage_RejectsTerminalThread(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupSendAgentMessageFixture(t, repo, "test-user")
	_, err := rowreads.StatusesOf(repo).UpdateThreadStatus(ctx, fx.childThreadID, db.ThreadStatusCompleted, nil)
	require.NoError(t, err)

	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}
	resp, err := service.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId:   fx.chatID,
		ThreadId: fx.childThreadID,
		Message:  "too late",
	}))
	require.NoError(t, err, "a finished agent is a normal (non-error) response, matching spawn_send's honesty contract")
	assert.False(t, resp.Msg.Success)
	assert.Contains(t, resp.Msg.Message, "already finished")

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.childThreadID)
	require.NoError(t, err)
	assert.Empty(t, queued, "a finished thread must never silently receive a queued message")
}

func TestSendAgentMessage_WrongOwner(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	_, fx := setupSendAgentMessageFixture(t, repo, "user-a")
	ctxB := context.WithValue(context.Background(), auth.UserIDContextKey, "user-b")
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	_, err := service.SendAgentMessage(ctxB, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId:   fx.chatID,
		ThreadId: fx.childThreadID,
		Message:  "not yours to send",
	}))
	require.Error(t, err)
	require.Error(t, err)
	connectErr := svcerr.ToConnect(err)
	assert.Equal(t, connect.CodeNotFound, connectErr.Code())
}

func TestListQueuedAgentMessages_ReturnsQueuedInSendOrderExcludingDelivered(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupSendAgentMessageFixture(t, repo, "test-user")
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	_, err := service.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId: fx.chatID, ThreadId: fx.childThreadID, Message: "first",
	}))
	require.NoError(t, err)
	_, err = service.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId: fx.chatID, ThreadId: fx.childThreadID, Message: "second",
	}))
	require.NoError(t, err)
	_, err = service.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId: fx.chatID, ThreadId: fx.childThreadID, Message: "delivered before list",
	}))
	require.NoError(t, err)

	// Deliver the third message before listing -- it must be excluded, and
	// must never resurface once drained.
	all, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.childThreadID)
	require.NoError(t, err)
	require.Len(t, all, 3)
	savedMsg, err := messagewrite.Over(repo).SaveMessageToThread(ctx, fx.chatID, fx.childThreadID, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "delivered before list", nil, nil, nil)
	require.NoError(t, err)
	_, markErr := store.MarkAgentMessagesDelivered(ctx, repo.ORM(), []string{all[2].ID}, time.Now(), savedMsg.ID)
	require.NoError(t, markErr)

	resp, err := service.ListQueuedAgentMessages(ctx, connect.NewRequest(&reliantv1.ListQueuedAgentMessagesRequest{
		ChatId: fx.chatID, ThreadId: fx.childThreadID,
	}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.Messages, 2)
	assert.Equal(t, "first", resp.Msg.Messages[0].Body)
	assert.Equal(t, "second", resp.Msg.Messages[1].Body)
	assert.Equal(t, core.AgentMessageKindHumanMessage, resp.Msg.Messages[0].SenderKind)
	assert.NotEmpty(t, resp.Msg.Messages[0].CreatedAt)
}

func TestListQueuedAgentMessages_RejectsCrossChatThread(t *testing.T) {
	testkit.Slow(t, "a DB-backed chat handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupSendAgentMessageFixture(t, repo, "test-user")
	_, otherFx := setupSendAgentMessageFixture(t, repo, "test-user")
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	_, err := service.ListQueuedAgentMessages(ctx, connect.NewRequest(&reliantv1.ListQueuedAgentMessagesRequest{
		ChatId: fx.chatID, ThreadId: otherFx.childThreadID,
	}))
	require.Error(t, err)
	require.Error(t, err)
	connectErr := svcerr.ToConnect(err)
	assert.Equal(t, connect.CodeNotFound, connectErr.Code())
}

func TestListQueuedAgentMessages_WrongOwner(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	_, fx := setupSendAgentMessageFixture(t, repo, "user-a")
	ctxB := context.WithValue(context.Background(), auth.UserIDContextKey, "user-b")
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	_, err := service.ListQueuedAgentMessages(ctxB, connect.NewRequest(&reliantv1.ListQueuedAgentMessagesRequest{
		ChatId: fx.chatID, ThreadId: fx.childThreadID,
	}))
	require.Error(t, err)
	require.Error(t, err)
	connectErr := svcerr.ToConnect(err)
	assert.Equal(t, connect.CodeNotFound, connectErr.Code())
}

func TestCancelQueuedAgentMessage_RemovesQueuedMessage(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupSendAgentMessageFixture(t, repo, "test-user")
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	_, err := service.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId: fx.chatID, ThreadId: fx.childThreadID, Message: "cancel me",
	}))
	require.NoError(t, err)

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.childThreadID)
	require.NoError(t, err)
	require.Len(t, queued, 1)

	resp, err := service.CancelQueuedAgentMessage(ctx, connect.NewRequest(&reliantv1.CancelQueuedAgentMessageRequest{
		ChatId: fx.chatID, MessageId: queued[0].ID,
	}))
	require.NoError(t, err)
	assert.True(t, resp.Msg.Success)

	after, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.childThreadID)
	require.NoError(t, err)
	assert.Empty(t, after, "a subsequent list must no longer return the cancelled message")
}

func TestCancelQueuedAgentMessage_AlreadyDeliveredReturnsFailureAndKeepsRow(t *testing.T) {
	t.Parallel()

	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupSendAgentMessageFixture(t, repo, "test-user")
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	_, err := service.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId: fx.chatID, ThreadId: fx.childThreadID, Message: "already delivered",
	}))
	require.NoError(t, err)

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.childThreadID)
	require.NoError(t, err)
	require.Len(t, queued, 1)
	msgID := queued[0].ID

	// Simulate the agent's drain winning the race before cancel arrives.
	savedMsg, err := messagewrite.Over(repo).SaveMessageToThread(ctx, fx.chatID, fx.childThreadID, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "already delivered", nil, nil, nil)
	require.NoError(t, err)
	_, markErr := store.MarkAgentMessagesDelivered(ctx, repo.ORM(), []string{msgID}, time.Now(), savedMsg.ID)
	require.NoError(t, markErr)

	resp, err := service.CancelQueuedAgentMessage(ctx, connect.NewRequest(&reliantv1.CancelQueuedAgentMessageRequest{
		ChatId: fx.chatID, MessageId: msgID,
	}))
	require.NoError(t, err)
	assert.False(t, resp.Msg.Success, "an already-delivered message must never be reported as cancelled")
	assert.Contains(t, resp.Msg.Message, "Already delivered")

	// The row must still exist and stay delivered -- cancel must not delete
	// a delivered row, since delivered_message_id links it into the transcript.
	var status int32
	err = rawDB.QueryRowContext(ctx, "SELECT status FROM agent_messages WHERE id = $1", msgID).Scan(&status)
	require.NoError(t, err)
	assert.Equal(t, int32(core.AgentMessageStatusDelivered), status)
}

func TestCancelQueuedAgentMessage_RejectsWrongOwnerAndCrossChat(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupSendAgentMessageFixture(t, repo, "user-a")
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	_, err := service.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId: fx.chatID, ThreadId: fx.childThreadID, Message: "protect me",
	}))
	require.NoError(t, err)
	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.childThreadID)
	require.NoError(t, err)
	require.Len(t, queued, 1)

	// Wrong owner: user-b doesn't own fx.chatID, so the chat-ownership check
	// itself must reject before even looking at the message.
	ctxB := context.WithValue(context.Background(), auth.UserIDContextKey, "user-b")
	_, err = service.CancelQueuedAgentMessage(ctxB, connect.NewRequest(&reliantv1.CancelQueuedAgentMessageRequest{
		ChatId: fx.chatID, MessageId: queued[0].ID,
	}))
	require.Error(t, err)
	require.Error(t, err)
	connectErr := svcerr.ToConnect(err)
	assert.Equal(t, connect.CodeNotFound, connectErr.Code())

	// Cross-chat: caller owns a different chat, but tries to cancel a
	// message that belongs to fx.chatID. The DELETE's chat_id scoping means
	// this comes back as an honest success:false, not an error -- same
	// "already delivered" style receipt, since the row is simply untouched.
	_, otherFx := setupSendAgentMessageFixture(t, repo, "user-a")
	crossResp, err := service.CancelQueuedAgentMessage(ctx, connect.NewRequest(&reliantv1.CancelQueuedAgentMessageRequest{
		ChatId: otherFx.chatID, MessageId: queued[0].ID,
	}))
	require.NoError(t, err)
	assert.False(t, crossResp.Msg.Success, "a message_id from a different chat must never be cancellable")

	// The message must still be queued after both rejected attempts.
	after, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.childThreadID)
	require.NoError(t, err)
	require.Len(t, after, 1)
}

func TestSendAgentMessage_MissingFields(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupSendAgentMessageFixture(t, repo, "test-user")
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	cases := []*reliantv1.SendAgentMessageRequest{
		{ChatId: "", ThreadId: fx.childThreadID, Message: "x"},
		{ChatId: fx.chatID, ThreadId: "", Message: "x"},
		{ChatId: fx.chatID, ThreadId: fx.childThreadID, Message: ""},
		{ChatId: fx.chatID, ThreadId: fx.childThreadID, Message: "   "},
	}
	for _, req := range cases {
		_, err := service.SendAgentMessage(ctx, connect.NewRequest(req))
		require.Error(t, err)
		require.Error(t, err)
		connectErr := svcerr.ToConnect(err)
		assert.Equal(t, connect.CodeInvalidArgument, connectErr.Code())
	}
}
