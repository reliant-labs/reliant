// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/auth"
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
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// absorbTestTemporalClient reports whatever execution status the test needs and
// accepts workflow starts. Embeds client.Client so any other SDK call SendMessage
// makes is a panic rather than a silent no-op.
type absorbTestTemporalClient struct {
	client.Client
	status enums.WorkflowExecutionStatus
	exists bool
}

func (c *absorbTestTemporalClient) DescribeWorkflowExecution(
	_ context.Context, workflowID, _ string,
) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	if !c.exists {
		return nil, connect.NewError(connect.CodeNotFound, assertNotFound{})
	}
	return &workflowservice.DescribeWorkflowExecutionResponse{
		WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{
			Status:    c.status,
			Execution: &commonpb.WorkflowExecution{WorkflowId: workflowID, RunId: "run-1"},
		},
	}, nil
}

func (c *absorbTestTemporalClient) ExecuteWorkflow(
	_ context.Context, options client.StartWorkflowOptions, _ interface{}, _ ...interface{},
) (client.WorkflowRun, error) {
	return &fakeWorkflowRun{id: options.ID, runID: "run-" + options.ID}, nil
}

// Sending to a live thread rings the thread-wake doorbell, so this fake must
// accept a signal. These tests are about what SendMessage persists, not about
// the wake — see chat_send_thread_wake_test.go for that — so it is dropped.
func (c *absorbTestTemporalClient) SignalWorkflow(
	_ context.Context, _, _ string, _ string, _ interface{},
) error {
	return nil
}

// A send to a live run asks it which threads its agents read
// (run_recipient.go). This run cannot say, as a worker from before that
// query cannot, so the message goes where input to a run always went. Every
// other query is the embedded client's, as before.
func (c *absorbTestTemporalClient) QueryWorkflowWithOptions(
	ctx context.Context, req *client.QueryWorkflowWithOptionsRequest,
) (*client.QueryWorkflowWithOptionsResponse, error) {
	if req.QueryType == v2.AgentLoopThreadsQuery {
		return nil, assertNotFound{}
	}
	return c.Client.QueryWorkflowWithOptions(ctx, req)
}

type assertNotFound struct{}

func (assertNotFound) Error() string { return "workflow not found" }

// absorbFixture is a chat whose root thread is the one the user talks to, with
// a workflow row the test moves between statuses.
type absorbFixture struct {
	chatID       string
	rootThreadID string
}

func setupAbsorbFixture(t *testing.T, repo *db.TestDB, userID string, status db.WorkflowStatus) (context.Context, absorbFixture) {
	t.Helper()
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, userID)
	now := time.Now().UTC()

	projectID := "test-project-absorb-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: userID, Name: "Absorb Mailbox Test",
		Path: t.TempDir(), CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))

	chatID := uuid.NewString()
	rootThreadID := chatID
	workflowName := "builtin://agent"
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: chatID, UserID: userID, Title: "Absorb Test", ProjectID: projectID,
		State: db.ChatStateIdle, WorkflowID: &rootThreadID, WorkflowName: &workflowName,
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
	require.NoError(t, rowreads.WorkflowsOf(repo).CreateWorkflow(ctx, &db.Workflow{
		ID: rootThreadID, ChatID: chatID, WorkflowName: workflowName,
		Thread: rootThreadID, Status: status, CreatedAt: now,
	}))

	return ctx, absorbFixture{chatID: chatID, rootThreadID: rootThreadID}
}

// sendMessageRequest builds a SendMessage for the chat's own root thread with a
// mock model, so validateWorkflowInputs does not need real provider keys.
func sendMessageRequest(t *testing.T, chatID, content string) *connect.Request[reliantv1.SendMessageRequest] {
	t.Helper()
	return connect.NewRequest(&reliantv1.SendMessageRequest{
		ChatId: chatID,
		Messages: []*reliantv1.InputMessage{{
			Role:    reliantv1.MessageRole_MESSAGE_ROLE_USER,
			Content: content,
		}},
		WorkflowParams: map[string]*structpb.Value{
			"model": mustStructValue(t, map[string]interface{}{"id": "mock"}),
		},
	})
}

// transcriptBodies returns every message body in the chat, in the seq order the
// transcript renders (queries in messages.sql all ORDER BY seq).
func transcriptBodies(t *testing.T, ctx context.Context, repo *db.TestDB, chatID string) []string {
	t.Helper()
	msgs, err := rowreads.Of(repo).ListMessages(ctx, chatID, db.MessageListOptions{})
	require.NoError(t, err)

	bodies := make([]string, 0, len(msgs))
	for _, m := range msgs {
		blocks, err := rowreads.Of(repo).ListContentBlocks(ctx, m.ID)
		require.NoError(t, err)
		for _, b := range blocks {
			if b.Content != nil {
				bodies = append(bodies, *b.Content)
			}
		}
	}
	return bodies
}

// TestSendMessage_NonRunningWorkflowLeavesMailboxForCallLLM pins the single
// delivery boundary: starting a new run must not move queued messages into the
// transcript. The run's first call_llm drains and frames them before reading
// history, exactly like every subsequent turn.
func TestSendMessage_NonRunningWorkflowLeavesMailboxForCallLLM(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Completed())
	temporal := &absorbTestTemporalClient{exists: true, status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED}
	service := &Service{
		deps: Deps{
			Writer: messagewrite.Over(repo), Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo),
			Workflows:   store.NewWorkflowExtStore(repo.ORM()),
			Worktrees:   store.NewWorktreeExtStore(repo.ORM()),
			ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()),
			Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()),
			Mailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}),
			AgentMessages: store.NewAgentMessageExtStore(repo.ORM()),
			Temporal:      temporal,
		},
		runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: nil}),
	}

	base := time.Now().UTC().Add(-time.Hour)
	queueHumanMessage(t, repo, fx.chatID, fx.rootThreadID, fx.rootThreadID, "queued first", base)
	queueHumanMessage(t, repo, fx.chatID, fx.rootThreadID, fx.rootThreadID, "queued second", base.Add(time.Minute))

	resp, err := service.SendMessage(ctx, sendMessageRequest(t, fx.chatID, "typed last"))
	require.NoError(t, err)
	require.NotEmpty(t, resp.Msg.MessageId)
	assert.False(t, resp.Msg.Queued, "a new run's message is saved to history, not queued")

	assert.Equal(t, []string{"typed last"}, transcriptBodies(t, ctx, repo, fx.chatID),
		"SendMessage must not duplicate call_llm's mailbox delivery")

	remaining, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.rootThreadID)
	require.NoError(t, err)
	require.Len(t, remaining, 2, "queued messages must remain for the run's first call_llm drain")
	assert.Equal(t, "queued first", remaining[0].Body)
	assert.Equal(t, "queued second", remaining[1].Body)
}

// TestSendMessage_RunningWorkflowLeavesMailboxAlone is the boundary of the fix.
// A genuinely running agent drains its own mailbox at its next loop step, with
// the envelope framing that tells the model those messages arrived mid-turn.
// Claiming them here would reorder them AND defeat the mailbox's purpose.
func TestSendMessage_RunningWorkflowLeavesMailboxAlone(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Active())
	temporal := &absorbTestTemporalClient{exists: true, status: enums.WORKFLOW_EXECUTION_STATUS_RUNNING}
	service := &Service{
		deps: Deps{
			Writer: messagewrite.Over(repo), Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo),
			Workflows:   store.NewWorkflowExtStore(repo.ORM()),
			Worktrees:   store.NewWorktreeExtStore(repo.ORM()),
			ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()),
			Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()),
			Mailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}),
			AgentMessages: store.NewAgentMessageExtStore(repo.ORM()),
			Temporal:      temporal,
		},
		runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: nil}),
	}

	queueHumanMessage(t, repo, fx.chatID, fx.rootThreadID, fx.rootThreadID,
		"queued for the live agent", time.Now().UTC().Add(-time.Minute))

	// No workflow params: a running send with params would signal the live
	// workflow, which is a different code path than the one under test.
	_, err := service.SendMessage(ctx, connect.NewRequest(&reliantv1.SendMessageRequest{
		ChatId: fx.chatID,
		Messages: []*reliantv1.InputMessage{{
			Role:    reliantv1.MessageRole_MESSAGE_ROLE_USER,
			Content: "sent while running",
		}},
	}))
	require.NoError(t, err)

	remaining, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.rootThreadID)
	require.NoError(t, err)
	require.Len(t, remaining, 2, "a running agent's mailbox must be left for its own drain boundary")
	assert.Equal(t, "queued for the live agent", remaining[0].Body)
	assert.Equal(t, "sent while running", remaining[1].Body,
		"a message to a running thread joins its queue, behind what was already there")

	assert.Empty(t, transcriptBodies(t, ctx, repo, fx.chatID),
		"nothing is written into history mid-turn; both arrive through the drain, in order, with its envelope")
}

// The reason a message to a running thread is queued rather than written into
// history: the thread may be mid-turn, and its reply is saved only when its
// stream ends. A message written in between takes the earlier seq and sits
// BEFORE the reply that never saw it, so history ends with the assistant and
// the turn the wake buys yields instead of answering. Observed on a real
// stack (Temporal dev server + production worker): the follow-up landed at
// seq 1, the in-flight reply at seq 2, and the run ended with it unanswered.
// Queued, it is drained at the next turn boundary — after the reply.
func TestSendMessage_RunningWorkflowNeverWritesIntoHistoryMidTurn(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Active())
	temporal := &wakeTestTemporalClient{absorbTestTemporalClient: absorbTestTemporalClient{
		exists: true, status: enums.WORKFLOW_EXECUTION_STATUS_RUNNING,
	}}
	service := &Service{deps: Deps{Writer: messagewrite.Over(repo), Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Temporal: temporal, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}, runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: nil})}

	req := sendMessageRequest(t, fx.chatID, "one more thing")
	clientID := uuid.NewString()
	req.Msg.ClientMessageId = &clientID
	resp, err := service.SendMessage(ctx, req)
	require.NoError(t, err)

	assert.NotContains(t, transcriptBodies(t, ctx, repo, fx.chatID), "one more thing",
		"a message written into history now would be ordered before the in-flight reply")
	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.rootThreadID)
	require.NoError(t, err)
	require.Len(t, queued, 1)
	assert.Equal(t, "one more thing", queued[0].Body)
	assert.True(t, resp.Msg.Queued, "the receipt says the message was queued, not saved")
	assert.Equal(t, clientID, queued[0].ID,
		"the queued row carries the id the client chose, so its optimistic copy and the row are one item")
	assert.Equal(t, clientID, resp.Msg.MessageId, "the receipt names the queued message")
}

// A client id that is not a UUID cannot name a row. The id is the message's
// row id and the key a retry is recognized by, so one the server quietly
// replaced would defeat both: the send is refused, and nothing is queued.
func TestSendMessage_RunningWorkflowRefusesAMalformedClientID(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Active())
	temporal := &wakeTestTemporalClient{absorbTestTemporalClient: absorbTestTemporalClient{
		exists: true, status: enums.WORKFLOW_EXECUTION_STATUS_RUNNING,
	}}
	service := &Service{deps: Deps{Writer: messagewrite.Over(repo), Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Temporal: temporal, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}, runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: nil})}

	req := sendMessageRequest(t, fx.chatID, "steer")
	bad := "not-a-uuid"
	req.Msg.ClientMessageId = &bad
	_, err := service.SendMessage(ctx, req)
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))

	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.rootThreadID)
	require.NoError(t, err)
	assert.Empty(t, queued, "a refused send must not queue anything")
}

// TestSendMessage_LeavesEveryMailboxKindQueued verifies SendMessage does not
// become a second deliverer for either human or peer-agent mailbox rows.
func TestSendMessage_LeavesEveryMailboxKindQueued(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Completed())
	temporal := &absorbTestTemporalClient{exists: true, status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED}
	service := &Service{
		deps: Deps{
			Writer: messagewrite.Over(repo), Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo),
			Workflows:   store.NewWorkflowExtStore(repo.ORM()),
			Worktrees:   store.NewWorktreeExtStore(repo.ORM()),
			ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()),
			Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()),
			Mailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}),
			AgentMessages: store.NewAgentMessageExtStore(repo.ORM()),
			Temporal:      temporal,
		},
		runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: nil}),
	}

	require.NoError(t, store.EnqueueAgentMessage(ctx, repo.ORM(), &db.AgentMessage{
		ID:           uuid.NewString(),
		ChatID:       fx.chatID,
		FromThreadID: fx.rootThreadID,
		ToThreadID:   fx.rootThreadID,
		Kind:         core.AgentMessageKindMessage, // agent-to-agent
		Body:         "peer agent instruction",
		Status:       core.AgentMessageStatusQueued,
		CreatedAt:    time.Now().UTC().Add(-time.Minute),
	}))
	queueHumanMessage(t, repo, fx.chatID, fx.rootThreadID, fx.rootThreadID,
		"human instruction", time.Now().UTC().Add(-time.Minute))

	_, err := service.SendMessage(ctx, sendMessageRequest(t, fx.chatID, "typed last"))
	require.NoError(t, err)

	assert.Equal(t, []string{"typed last"}, transcriptBodies(t, ctx, repo, fx.chatID))

	remaining, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.rootThreadID)
	require.NoError(t, err)
	require.Len(t, remaining, 2, "both mailbox kinds must stay queued for call_llm")
	assert.Equal(t, core.AgentMessageKindMessage, remaining[0].Kind)
	assert.Equal(t, core.AgentMessageKindHumanMessage, remaining[1].Kind)
}

// TestSendMessage_PausedResumeLeavesMailboxForCallLLM covers the other
// non-running entry point. Resume mechanics remain separate from queue
// delivery: SendMessage neither drains the mailbox nor writes the new message
// ahead of it. With messages already queued, the new one joins the queue
// behind them, and the resumed run's next call_llm delivers all of it in the
// order it was typed (chat_send_paused_mailbox_order_test.go drains it).
func TestSendMessage_PausedResumeLeavesMailboxForCallLLM(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Paused())
	temporal := &wakeTestTemporalClient{absorbTestTemporalClient: absorbTestTemporalClient{
		exists: true, status: enums.WORKFLOW_EXECUTION_STATUS_RUNNING,
	}}
	service := &Service{
		deps: Deps{
			Writer: messagewrite.Over(repo), Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo),
			Workflows:   store.NewWorkflowExtStore(repo.ORM()),
			Worktrees:   store.NewWorktreeExtStore(repo.ORM()),
			ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()),
			Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()),
			Mailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}),
			AgentMessages: store.NewAgentMessageExtStore(repo.ORM()),
			Temporal:      temporal,
		},
		runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: succeedingPauseController{}}),
	}

	queueHumanMessage(t, repo, fx.chatID, fx.rootThreadID, fx.rootThreadID,
		"queued while paused", time.Now().UTC().Add(-time.Minute))

	resp, err := service.SendMessage(ctx, sendMessageRequest(t, fx.chatID, "resume now"))
	require.NoError(t, err)
	assert.True(t, resp.Msg.Queued, "the receipt says the message joined the queue")

	assert.Empty(t, only(transcriptBodies(t, ctx, repo, fx.chatID), "queued while paused", "resume now"),
		"neither the queued message nor the new one is written into history by SendMessage")

	remaining, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.rootThreadID)
	require.NoError(t, err)
	require.Len(t, remaining, 2)
	assert.Equal(t, "queued while paused", remaining[0].Body)
	assert.Equal(t, "resume now", remaining[1].Body,
		"the new message waits behind what was queued before it")
	assert.Equal(t, resp.Msg.MessageId, remaining[1].ID, "the receipt names the queued row")
}
