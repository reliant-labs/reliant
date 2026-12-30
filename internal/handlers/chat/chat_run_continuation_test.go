// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/store"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

const continuationAnswer = "Q: Merge it?\nA: Fix"

// sendRunContinuation sends an answer the way ResolveQuestion does for an
// on_answer: continue question, under one client message id per call to
// continuationSend.
func sendRunContinuation(ctx context.Context, svc *Service, req *connect.Request[reliantv1.SendMessageRequest]) (*connect.Response[reliantv1.SendMessageResponse], error) {
	return sendAnswerTo(ctx, svc, threadwake.Asker{AskedAt: time.Now(), Identified: true}, req)
}

// sendAnswerTo is sendRunContinuation for a question another run than one of
// the owner's asked.
func sendAnswerTo(ctx context.Context, svc *Service, asker threadwake.Asker, req *connect.Request[reliantv1.SendMessageRequest]) (*connect.Response[reliantv1.SendMessageResponse], error) {
	return svc.SendMessage(threadwake.WithRunContinuation(threadwake.WithoutQuestionYield(ctx), asker), req)
}

func continuationSend(chatID string) *connect.Request[reliantv1.SendMessageRequest] {
	id := uuid.NewString()
	return connect.NewRequest(&reliantv1.SendMessageRequest{
		ChatId:          chatID,
		ClientMessageId: &id,
		Messages: []*reliantv1.InputMessage{{
			Role: reliantv1.MessageRole_MESSAGE_ROLE_USER, Content: continuationAnswer,
		}},
	})
}

func transcriptCount(t *testing.T, f waitFixture, content string) int {
	t.Helper()
	var n int
	require.NoError(t, f.repo.ORM().Bun().NewRaw(
		`SELECT count(*) FROM message_content_blocks b JOIN messages m ON m.id = b.message_id WHERE m.chat_id = ? AND b.content = ?`,
		f.chatID, content).Scan(f.ctx, &n))
	return n
}

// The run that asked has ended and its chat was archived: the chat comes back
// and a continuation run reads the answer, once however often it is sent.
func TestRunContinuation_EndedArchivedChatIsAdoptedAndContinued(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	require.NoError(t, f.svc.deps.Repo.UpdateChatState(f.ctx, f.chatID, db.ChatStateArchived, "automation finished"))
	// The continuation runs on the chat's stored selection, as the answer
	// carries no params.
	seedSelection(t, f.ctx, f.repo, f.chatID, "test-user", "builtin://agent", map[string]any{"model": map[string]any{"id": "mock"}})
	req := continuationSend(f.chatID)

	_, err := sendRunContinuation(f.ctx, f.svc, req)
	require.NoError(t, err)
	_, err = sendRunContinuation(f.ctx, f.svc, req)
	require.NoError(t, err)

	started := f.temporal.runsStarted()
	require.Len(t, started, 1)
	require.NotNil(t, started[0].input.ExecContext)
	assert.True(t, started[0].input.ExecContext.Continuation, "workflow.continuation tells it apart from the launch")
	assert.Equal(t, f.chatID, started[0].options.ID)
	assert.Equal(t, 1, transcriptCount(t, f, continuationAnswer))

	chat, err := f.svc.getChatForUser(f.ctx, f.chatID, "test-user")
	require.NoError(t, err)
	assert.NotEqual(t, db.ChatStateArchived, chat.State)
	assert.NotNil(t, chat.AdoptedAt, "a launch run finishing later does not archive it again")
}

// A run still going reads the answer from the waiting thread's mailbox: no run
// is started beside it, and a repeat queues nothing more.
func TestRunContinuation_LiveAgentRunGetsItInItsMailbox(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	req := continuationSend(f.chatID)

	resp, err := sendRunContinuation(f.ctx, f.svc, req)
	require.NoError(t, err)
	assert.True(t, resp.Msg.Queued)
	_, err = sendRunContinuation(f.ctx, f.svc, req)
	require.NoError(t, err)

	assert.Empty(t, f.temporal.runsStarted())
	require.Len(t, f.mailbox(t), 1)
	assert.Equal(t, continuationAnswer, f.mailbox(t)[0].Body)
	wakes := f.temporal.threadWakes()
	require.NotEmpty(t, wakes)
	assert.True(t, wakes[0].ContinuesRun)
	assert.False(t, wakes[0].FromUser, "a blocking question elsewhere is not answered by it")
}

// A running graph between agent steps has no agent reading the root thread. A
// typed message is refused there; the answer is not: it is saved, and the run
// is told it owes it a turn.
func TestRunContinuation_GraphRunWithNoAgentIsNotRefused(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	temporal := &agentLoopTemporal{}
	f.svc.deps.Temporal = temporal

	resp, err := sendRunContinuation(f.ctx, f.svc, continuationSend(f.chatID))
	require.NoError(t, err)

	assert.False(t, resp.Msg.Queued)
	assert.Equal(t, 1, transcriptCount(t, f, continuationAnswer))
	assert.Empty(t, f.mailbox(t))
	assert.Empty(t, temporal.runsStarted())
	assert.Equal(t, 1, temporal.wakes)
}

// The thread waits on a blocking question: the answer queues behind it, and
// nothing is resumed, restarted or answered.
func TestRunContinuation_QueuesBehindABlockingQuestion(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Paused(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	metadata := `{"type":"ask_user","questions":[{"question":"Deploy?"}]}`
	require.NoError(t, questions.NewFromRepo(f.repo).CreateQuestion(context.Background(), &db.Question{
		ID: "q-blocking-" + uuid.NewString(), ChatID: f.chatID, WorkflowID: f.threadID, TemporalWorkflowID: f.chatID,
		ThreadID: f.threadID, StepID: "agent_loop", Status: db.QuestionStatusPending, Metadata: &metadata, CreatedAt: time.Now().UTC(),
	}))

	resp, err := sendRunContinuation(f.ctx, f.svc, continuationSend(f.chatID))
	require.NoError(t, err)

	assert.True(t, resp.Msg.Queued)
	require.Len(t, f.mailbox(t), 1)
	assert.Empty(t, f.temporal.runsStarted())
	wf, err := store.LoadWorkflow(f.ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	assert.Equal(t, db.Paused(), wf.Status, "not resumed past the question it waits on")
}

// A paused run is resumed to read the answer.
func TestRunContinuation_PausedRunIsResumed(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Paused(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	f.svc.deps.Temporal = &agentLoopTemporal{listeners: []v2.AgentLoopThread{{Thread: f.threadID, Node: "agent_loop"}}}

	resp, err := sendRunContinuation(f.ctx, f.svc, continuationSend(f.chatID))
	require.NoError(t, err)

	assert.True(t, resp.Msg.Queued)
	require.Len(t, f.mailbox(t), 1)
	wf, err := store.LoadWorkflow(f.ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	assert.Equal(t, db.Active(), wf.Status)
}

// A chat's reply member answers: the run that continues is the owner's, the
// message is the member's, and the owner's archived chat comes back as it
// does for the owner's own answer.
func TestRunContinuation_AMembersAnswerContinuesTheOwnersRun(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindSchedule, db.Completed())
	ctx := context.Background()
	launchByTrigger(t, ctx, f.repo, f.chatID)
	require.NoError(t, f.deps.Repo.UpdateChatState(ctx, f.chatID, db.ChatStateArchived, "automation finished"))
	f.deps.Questions = &MockQuestions{PendingQuestionsByThreadFunc: func(context.Context, string) (map[string]*db.Question, error) {
		return nil, nil
	}}

	_, err := sendRunContinuation(f.as(collabReply), f.service(), continuationSend(f.chatID))
	require.NoError(t, err)

	require.Len(t, f.temporal.inputs, 1)
	assert.True(t, f.temporal.inputs[0].ExecContext.Continuation)
	msgs := f.userMessages(t)
	require.Len(t, msgs, 1)
	assert.Equal(t, collabReply, ptrValue(msgs[0].AuthorUserID))
	chat, err := f.deps.ChatViews.GetChat(ctx, f.chatID)
	require.NoError(t, err)
	assert.NotEqual(t, db.ChatStateArchived, chat.State)
	assert.NotNil(t, chat.AdoptedAt)
}
