package handlers

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// The drain delivers the mail of the thread's chat. A row of another chat is
// resolved undelivered, holds up nothing beside it, and is in no count.
func TestDrain_DeliversTheThreadsOwnChatsMail(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	repo, ctx := h.Repo(), context.Background()
	otherChat, _, _ := setupChatWithWorkflowAndThread(t, repo)
	chatID, thread, svc := setupChatWithWorkflowAndThread(t, repo)
	stray := queueHumanMessage(t, repo, otherChat, thread, "for another chat")
	mail := store.NewAgentMessageExtStore(repo.ORM())
	act := NewCallLLMActivity(CallLLMDeps{Store: catalogpintest.Repo(t, repo), Mailbox: mail, Threads: svc, Spawns: store.NewToolCallExtStore(repo.ORM()), ConfigProvider: &staticConfigProvider{}})

	waiting, err := mail.CountQueuedAgentMessagesForThread(ctx, thread)
	require.NoError(t, err)
	assert.Zero(t, waiting)
	assert.False(t, act.hasQueuedAgentMessages(ctx, thread), "it asks for no turn")

	own := queueHumanMessage(t, repo, chatID, thread, "own mail")
	for range 2 {
		runInActivity(t, h, func(actCtx context.Context) error {
			act.drainAgentMailbox(actCtx, chatID, thread)
			return nil
		})
	}
	bodies := threadBodies(t, repo, chatID, thread)
	assert.Contains(t, bodies, "own mail")
	assert.NotContains(t, bodies, "for another chat")
	for id, want := range map[string]core.AgentMessageStatus{own: core.AgentMessageStatusDelivered, stray: core.AgentMessageStatusUndelivered} {
		row, err := mail.GetAgentMessage(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, want, row.Status)
	}
}

// A run's status is written for a thread of its chat. Any other is refused
// once, with nothing written; a "started" that carries the run's workflow
// source is refused as the type that ends the run.
func TestWorkflowStatus_ThreadIsTheChatsOwn(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	repo, ctx := h.Repo(), context.Background()
	chatID, own, _ := setupChatWithWorkflowAndThread(t, repo)
	_, other, _ := setupChatWithWorkflowAndThread(t, repo)
	status := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, repo)))
	report := func(thread, run, verb string, source *db.RunWorkflowSource) error {
		var out WorkflowStatusOutput
		return h.ExecuteActivity(status.Execute, WorkflowStatusInput{ChatID: chatID, WorkflowID: run, WorkflowName: "builtin://agent", Status: verb, Thread: thread, WorkflowSource: source}, &out)
	}
	before, err := store.GetThread(ctx, repo.ORM(), other)
	require.NoError(t, err)

	run := uuid.NewString()
	for _, verb := range []string{"started", "paused", "completed", "failed", "cancelled"} {
		err := status.requireThreadInChat(ctx, WorkflowStatusInput{ChatID: chatID, WorkflowID: run, Status: verb, Thread: other})
		var refused *statusThreadError
		require.ErrorAs(t, err, &refused, verb)
		_, retry := refused.RetryAfter()
		assert.False(t, retry, verb)
		assert.NotEqual(t, types.WorkflowSourceStaleErrType, refused.TemporalErrorType(), verb)
		require.Error(t, report(other, run, verb, nil), verb)
	}
	err = status.requireThreadInChat(ctx, WorkflowStatusInput{ChatID: chatID, WorkflowID: run, Status: "started", Thread: other, WorkflowSource: &db.RunWorkflowSource{}})
	var refused *statusThreadError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, types.WorkflowSourceStaleErrType, refused.TemporalErrorType())

	after, err := store.GetThread(ctx, repo.ORM(), other)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	var written int
	require.NoError(t, repo.ORM().QueryRow(ctx, `SELECT (SELECT count(*) FROM workflows WHERE id = $1) + (SELECT count(*) FROM chat_updates WHERE entity_id = $1)`, run).Scan(&written))
	assert.Zero(t, written)

	// The chat's own thread, by name or by default, and a thread not there yet.
	require.NoError(t, report(own, own, "started", nil))
	require.NoError(t, report("", own, "completed", nil))
	require.NoError(t, report(uuid.NewString(), uuid.NewString(), "started", nil))
}

// A thread's status is written by a run of its chat. A run recorded before the
// status carried a chat id names none, and still writes it.
func TestThreadStatus_ThreadIsTheChatsOwn(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	repo, ctx := h.Repo(), context.Background()
	chatID, own, _ := setupChatWithWorkflowAndThread(t, repo)
	otherChat, other, _ := setupChatWithWorkflowAndThread(t, repo)
	mail := queueHumanMessage(t, repo, otherChat, other, "still waiting")
	act := NewThreadStatusActivityWithDeps(ThreadStatusDeps{Store: catalogpintest.Repo(t, repo), Mailbox: store.NewAgentMessageExtStore(repo.ORM())})
	report := func(chat, thread, verb string) error {
		return h.ExecuteActivity(act.Execute, ThreadStatusInput{ChatID: chat, ThreadID: thread, Status: verb}, &ThreadStatusOutput{})
	}
	statusOf := func(thread string) db.ThreadStatus {
		row, err := store.GetThread(ctx, repo.ORM(), thread)
		require.NoError(t, err)
		return row.Status
	}

	before := statusOf(other)
	for _, verb := range []string{"started", "completed", "failed", "cancelled"} {
		_, err := act.Execute(ctx, ThreadStatusInput{ChatID: chatID, ThreadID: other, Status: verb})
		var refused *statusThreadError
		require.ErrorAs(t, err, &refused, verb)
		_, retry := refused.RetryAfter()
		assert.False(t, retry, verb)
	}
	assert.Equal(t, before, statusOf(other))
	row, err := store.GetAgentMessage(ctx, repo.ORM(), mail)
	require.NoError(t, err)
	assert.Equal(t, core.AgentMessageStatusQueued, row.Status)

	require.NoError(t, report(chatID, own, "completed"))
	assert.Equal(t, db.ThreadStatusCompleted, statusOf(own))
	_ = report("", other, "failed")
	assert.Equal(t, db.ThreadStatusFailed, statusOf(other))
}

// A run forks a thread of its owner's chats only, and a refusal is not retried.
func TestCreateWorkflowWithThread_ForksWithinOneOwner(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	repo, ctx := h.Repo(), context.Background()
	source, thread, _ := setupChatWithWorkflowAndThread(t, repo)
	chatID, _, svc := setupChatWithWorkflowAndThread(t, repo)
	act := NewCreateWorkflowWithThreadActivity(svc, rowreads.WithRepo(repo), workflowRunsOf(repo))
	fork := func() error {
		id := uuid.NewString()
		return h.ExecuteActivity(act.Execute, CreateWorkflowWithThreadInput{WorkflowID: id, WorkflowName: "builtin://agent", ChatID: chatID, ThreadID: id, ForkFromThread: &thread}, &CreateWorkflowWithThreadOutput{})
	}
	require.NoError(t, fork())

	_, err := repo.ORM().Exec(ctx, `UPDATE chats SET user_id = 'someone-else' WHERE id = $1`, source)
	require.NoError(t, err)
	var app *temporal.ApplicationError
	require.ErrorAs(t, fork(), &app)
	assert.True(t, app.NonRetryable())
}

// An agent's history is read within one owner, and a refusal is not retried.
func TestLoadMessagesForLLM_InheritedHistoryIsWithinOneOwner(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	repo, ctx := h.Repo(), context.Background()
	source, thread, _ := setupChatWithWorkflowAndThread(t, repo)
	said, err := messagewrite.Over(repo).SaveMessageToThread(ctx, source, thread, roleUser, "inherited", nil, nil, nil)
	require.NoError(t, err)
	branch, branchThread, _ := setupChatWithWorkflowAndThread(t, repo)
	_, err = repo.ORM().Exec(ctx, `UPDATE context_windows SET fork_at_message_id = $1, parent_context_window_id = $2 WHERE thread_id = $3`, said.ID, said.ContextWindowID, branchThread)
	require.NoError(t, err)
	msgs, err := LoadMessagesForLLM(ctx, rowreads.WithRepo(repo), toolCallsOf(repo), branch, branchThread, nil)
	require.NoError(t, err)
	require.Len(t, msgs, 1)

	_, err = repo.ORM().Exec(ctx, `UPDATE chats SET user_id = 'someone-else' WHERE id = $1`, source)
	require.NoError(t, err)
	_, err = LoadMessagesForLLM(ctx, rowreads.WithRepo(repo), toolCallsOf(repo), branch, branchThread, nil)
	var app *temporal.ApplicationError
	require.ErrorAs(t, err, &app)
	assert.True(t, app.NonRetryable())
}
