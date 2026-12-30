// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// compactionTemporal is a Temporal that knows its runs by id: those in open are
// running, every other has completed.
type compactionTemporal struct {
	absorbTestTemporalClient

	mu       sync.Mutex
	open     map[string]bool
	down     error // answers every describe
	startErr error
	started  []client.StartWorkflowOptions
	canceled []string
}

func (c *compactionTemporal) DescribeWorkflowExecution(_ context.Context, workflowID, _ string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.down != nil {
		return nil, c.down
	}
	status := enums.WORKFLOW_EXECUTION_STATUS_COMPLETED
	if c.open[workflowID] {
		status = enums.WORKFLOW_EXECUTION_STATUS_RUNNING
	}
	return &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{
		Status: status, Execution: &commonpb.WorkflowExecution{WorkflowId: workflowID, RunId: "run-of-" + workflowID},
	}}, nil
}

func (c *compactionTemporal) ExecuteWorkflow(_ context.Context, options client.StartWorkflowOptions, _ interface{}, _ ...interface{}) (client.WorkflowRun, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.startErr != nil {
		return nil, c.startErr
	}
	c.started = append(c.started, options)
	c.open[options.ID] = true
	return &fakeWorkflowRun{id: options.ID, runID: "run-of-" + options.ID}, nil
}

func (c *compactionTemporal) CancelWorkflow(_ context.Context, workflowID, _ string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.canceled = append(c.canceled, workflowID)
	return nil
}

func (c *compactionTemporal) set(change func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change()
}

func (c *compactionTemporal) starts() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := []string{}
	for _, o := range c.started {
		ids = append(ids, o.ID)
	}
	return ids
}

type compactionFixture struct {
	t        *testing.T
	ctx      context.Context
	repo     *db.TestDB
	chatID   string
	thread   string
	id       string // of the chat's compactions
	temporal *compactionTemporal
	svc      *Service
}

// newCompactionFixture is a chat at rest whose main thread has a message and a
// recorded turn, so it can be compacted.
func newCompactionFixture(t *testing.T) *compactionFixture {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Completed())
	temporal := &compactionTemporal{open: map[string]bool{}}
	f := &compactionFixture{t: t, ctx: ctx, repo: repo, chatID: fx.chatID, thread: fx.rootThreadID,
		id: core.CompactionWorkflowID(fx.chatID), temporal: temporal, svc: scopeService(repo, temporal, &questionSignalPause{})}
	f.canCompact(f.thread)
	return f
}

func (f *compactionFixture) canCompact(thread string) {
	f.t.Helper()
	_, err := messagewrite.Over(f.repo).SaveMessageToThread(f.ctx, f.chatID, thread, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "earlier work", nil, nil, nil)
	require.NoError(f.t, err)
	require.NoError(f.t, store.PutThreadRequestSnapshot(f.ctx, f.repo.ORM(), thread, "{}", time.Now()))
}

func (f *compactionFixture) compact(thread string) (*reliantv1.CompactChatResponse, error) {
	resp, err := f.svc.CompactChat(f.ctx, connect.NewRequest(&reliantv1.CompactChatRequest{ChatId: f.chatID, ThreadId: thread}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func (f *compactionFixture) send(text string) error {
	_, err := f.svc.SendMessage(f.ctx, sendMessageRequest(f.t, f.chatID, text))
	return err
}

func (f *compactionFixture) sendToThread(thread, text string) error {
	_, err := f.svc.SendAgentMessage(f.ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{ChatId: f.chatID, ThreadId: thread, Message: text}))
	return err
}

func (f *compactionFixture) row(id string) *db.Workflow {
	f.t.Helper()
	row, err := store.LoadWorkflow(f.ctx, f.repo.ORM(), id)
	require.NoError(f.t, err)
	return row
}

func (f *compactionFixture) namedRun() string {
	f.t.Helper()
	chat, err := store.GetChat(f.ctx, f.repo.ORM(), f.chatID)
	require.NoError(f.t, err)
	return chat.MainThreadID()
}

// written is how many messages the chat holds, saved or queued.
func (f *compactionFixture) written() int {
	f.t.Helper()
	var n int
	require.NoError(f.t, f.repo.ORM().QueryRow(f.ctx,
		`SELECT (SELECT count(*) FROM messages WHERE chat_id = $1) + (SELECT count(*) FROM agent_messages WHERE chat_id = $1)`, f.chatID).Scan(&n))
	return n
}

// oldServerCompaction is a compaction as a server from before the fixed id left
// it: a root run of its own that the chat and the thread name.
func (f *compactionFixture) oldServerCompaction(status db.WorkflowStatus) string {
	f.t.Helper()
	id := "old-compaction-" + f.chatID
	require.NoError(f.t, rowreads.WorkflowsOf(f.repo).CreateWorkflow(f.ctx, &db.Workflow{
		ID: id, ChatID: f.chatID, WorkflowName: core.CompactWorkflowName, Thread: f.thread, Status: status, CreatedAt: time.Now().UTC(),
	}))
	f.svc.runs.RecordRun(f.ctx, f.chatID, id, "old-run")
	_, err := rowreads.Of(f.repo).UpdateThreadWorkflow(f.ctx, f.thread, id)
	require.NoError(f.t, err)
	require.Equal(f.t, id, f.namedRun())
	return id
}

func requireCompacting(t *testing.T, err error) {
	t.Helper()
	require.True(t, svcerr.IsFailedPrecondition(err), "%v", err)
	require.ErrorContains(t, err, "This chat is being compacted")
}

// The main view names no thread: the compaction is the main thread's. It runs
// under the chat's own compaction id and the chat goes on naming its own run.
func TestCompactChat_RunsBesideTheChatsRun(t *testing.T) {
	t.Parallel()
	f := newCompactionFixture(t)

	resp, err := f.compact("")
	require.NoError(t, err)
	assert.Equal(t, f.id, resp.WorkflowId)
	assert.Equal(t, f.thread, f.namedRun(), "the chat still names its own run")
	row := f.row(f.id)
	assert.Equal(t, f.thread, row.Thread)
	assert.Equal(t, db.Active(), row.Status)
	assert.Equal(t, core.CompactWorkflowName, row.WorkflowName)
	require.Len(t, f.temporal.started, 1)
	assert.Equal(t, enums.WORKFLOW_ID_CONFLICT_POLICY_FAIL, f.temporal.started[0].WorkflowIDConflictPolicy)
	assert.True(t, f.temporal.started[0].WorkflowExecutionErrorWhenAlreadyStarted)

	_, err = f.compact(f.thread)
	requireCompacting(t, err)
	assert.Len(t, f.temporal.starts(), 1, "a second compaction starts nothing")

	// The next one, of another thread, takes the record over.
	f.temporal.set(func() { delete(f.temporal.open, f.id) })
	require.NoError(t, rowreads.StatusesOf(f.repo).UpdateWorkflowStatus(f.ctx, f.id, db.Failed()))
	helper := threadWithWindow(t, f.ctx, f.repo, f.chatID, "helper")
	f.canCompact(helper)
	_, err = f.compact(helper)
	require.NoError(t, err)
	row = f.row(f.id)
	assert.Equal(t, helper, row.Thread)
	assert.Equal(t, db.Active(), row.Status)
	assert.Nil(t, row.CompletedAt, "nothing is left of how the last one ended")
}

// While a compaction runs a message is refused on every way in, with nothing
// written and nothing started; once it has ended the chat takes messages.
func TestCompaction_TheChatTakesNoMessageMeanwhile(t *testing.T) {
	t.Parallel()
	f := newCompactionFixture(t)
	helper := threadWithWindow(t, f.ctx, f.repo, f.chatID, "helper")
	_, err := f.compact("")
	require.NoError(t, err)
	before := f.written()

	requireCompacting(t, f.send("to the chat"))
	requireCompacting(t, f.sendToThread(f.thread, "to the main thread"))
	requireCompacting(t, f.sendToThread(helper, "to a sub-agent"))
	_, err = f.svc.ResumeChat(f.ctx, connect.NewRequest(&reliantv1.ResumeChatRequest{ChatId: f.chatID}))
	requireCompacting(t, err)
	_, err = f.svc.ContinueQueued(f.ctx, f.chatID)
	requireCompacting(t, err)
	_, err = f.svc.ResumePausedForMachine(f.ctx, f.chatID)
	requireCompacting(t, err)
	assert.Equal(t, before, f.written(), "a refused message is written nowhere")
	assert.Equal(t, []string{f.id}, f.temporal.starts(), "nothing but the compaction was started")

	f.temporal.set(func() { delete(f.temporal.open, f.id) })
	require.NoError(t, f.send("afterwards"), "Temporal has the last word, whatever the record says")
	assert.Equal(t, []string{f.id, f.thread}, f.temporal.starts())
}

// A refused send leaves the chat as it was: a message already waiting for the
// chat's machine still is.
func TestCompaction_ARefusedSendLeavesTheQueueMark(t *testing.T) {
	t.Parallel()
	f := newCompactionFixture(t)
	_, err := f.compact("")
	require.NoError(t, err)
	_, err = store.SetChatQueuedForMachine(f.ctx, f.repo.ORM(), f.chatID, true)
	require.NoError(t, err)

	requireCompacting(t, f.send("hello"))
	var waiting bool
	require.NoError(t, f.repo.ORM().QueryRow(f.ctx, `SELECT queued_for_machine_at IS NOT NULL FROM chats WHERE id = $1`, f.chatID).Scan(&waiting))
	assert.True(t, waiting)
}

// Each step that queues a message, resumes for one or starts a run asks for
// itself: a compaction can start after the caller's own check.
func TestCompaction_StartedAfterTheFirstCheck(t *testing.T) {
	t.Parallel()
	f := newCompactionFixture(t)
	queued := &db.AgentMessage{ID: "queued-before", ChatID: f.chatID, FromThreadID: f.thread, ToThreadID: f.thread, Kind: core.AgentMessageKindHumanMessage, Status: core.AgentMessageStatusQueued, Body: "queued before"}
	_, _, err := f.svc.enqueueHumanMessage(f.ctx, queued, true)
	require.NoError(t, err)
	_, err = f.compact("")
	require.NoError(t, err)
	chat, err := store.GetChat(f.ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)

	_, _, err = f.svc.queueThreadMessage(f.ctx, chat, "test-user", false,
		&db.AgentMessage{ID: "queued-during", ChatID: f.chatID, FromThreadID: f.thread, ToThreadID: f.thread, Kind: core.AgentMessageKindHumanMessage, Status: core.AgentMessageStatusQueued, Body: "queued during"}, true,
		func() { t.Error("the thread was readied for a message that is not queued") })
	requireCompacting(t, err)

	_, err = f.svc.resumePausedRunForMessage(f.ctx, "test-user", chat, f.thread, queued.ID)
	requireCompacting(t, err)
	row, err := f.svc.deps.AgentMessages.GetAgentMessage(f.ctx, queued.ID)
	require.NoError(t, err)
	assert.Nil(t, row, "its sender is told it was refused, so it must not arrive later")

	_, err = f.svc.startChatRun(f.ctx, client.StartWorkflowOptions{ID: f.thread}, v2.WorkflowInput{
		ChatID: f.chatID, WorkflowName: "builtin://agent", ExecContext: &v2.ExecutionContext{Thread: f.thread},
	})
	requireCompacting(t, err)
	assert.Equal(t, []string{f.id}, f.temporal.starts())
}

// A wait's result stays owed, so the scanner delivers it after the compaction.
func TestCompaction_AWaitsResultStaysOwed(t *testing.T) {
	t.Parallel()
	f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	w := f.resolvedWait(t, botRun)
	require.NoError(t, rowreads.WorkflowsOf(f.repo).StartCompaction(f.ctx, &db.Workflow{
		ID: core.CompactionWorkflowID(f.chatID), ChatID: f.chatID, WorkflowName: core.CompactWorkflowName, Thread: f.threadID, CreatedAt: time.Now().UTC(),
	}))
	_, err := f.svc.DeliverWaitResult(f.ctx, w.ID)
	require.ErrorIs(t, err, errCompacting)
	assert.Equal(t, core.WaitResolved, f.wait(t, w.ID).State)
	assert.Empty(t, f.mailbox(t))
}

// When Temporal cannot say whether a recorded compaction runs, the send fails
// as it does when the state of the chat's own run cannot be read. A chat with
// no compaction under way asks nothing.
func TestCompaction_TemporalCannotBeAsked(t *testing.T) {
	t.Parallel()
	f := newCompactionFixture(t)
	_, err := f.compact("")
	require.NoError(t, err)
	before := f.written()
	f.temporal.set(func() { f.temporal.down = errors.New("connection refused") })

	err = f.send("hello")
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err), "%v", err)
	assert.Equal(t, before, f.written())

	require.NoError(t, rowreads.StatusesOf(f.repo).UpdateWorkflowStatus(f.ctx, f.id, db.Completed()))
	require.NoError(t, f.svc.refuseWhileCompacting(f.ctx, f.chatID))
}

// A start that fails leaves no compaction behind to hold the chat up.
func TestCompactChat_AFailedStartHoldsNothingUp(t *testing.T) {
	t.Parallel()
	f := newCompactionFixture(t)
	f.temporal.startErr = errors.New("temporal is away")
	_, err := f.compact("")
	require.Error(t, err)
	assert.Equal(t, db.Failed(), f.row(f.id).Status)
	f.temporal.set(func() { f.temporal.startErr = nil })
	require.NoError(t, f.send("hello"))
}

// Of a send and a compaction at once, exactly one goes ahead, whichever takes
// the lock first: never a message the summary does not know of.
func TestCompaction_RacingASend(t *testing.T) {
	t.Parallel()
	for range 5 {
		f := newCompactionFixture(t)
		var wg sync.WaitGroup
		var sendErr, compactErr error
		wg.Go(func() { sendErr = f.send("racing") })
		wg.Go(func() { _, compactErr = f.compact("") })
		wg.Wait()
		require.NotEqual(t, sendErr == nil, compactErr == nil, "send: %v, compact: %v", sendErr, compactErr)
		require.Len(t, f.temporal.starts(), 1)
	}
}

// Pausing, stopping, archiving and deleting a chat stop its compaction, which the chat
// does not name; with none under way there is nothing to ask Temporal.
func TestCompaction_StopsWithTheChat(t *testing.T) {
	t.Parallel()
	f := newCompactionFixture(t)
	f.svc.cancelCompactionLocked(f.ctx, f.chatID)
	assert.Empty(t, f.temporal.canceled)
	_, err := f.compact("")
	require.NoError(t, err)

	_, err = f.svc.PauseChat(f.ctx, connect.NewRequest(&reliantv1.PauseChatRequest{ChatId: f.chatID}))
	require.NoError(t, err)
	assert.Equal(t, []string{f.id}, f.temporal.canceled, "pause")

	f.temporal.set(func() { f.temporal.canceled = nil })
	_, err = f.svc.TerminateChat(f.ctx, connect.NewRequest(&reliantv1.TerminateChatRequest{ChatId: f.chatID}))
	require.NoError(t, err)
	assert.Contains(t, f.temporal.canceled, f.id, "terminate")

	f.temporal.set(func() { f.temporal.canceled = nil })
	chat, err := store.GetChat(f.ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	require.NoError(t, f.svc.archiveChat(f.ctx, chat, "test"))
	assert.Equal(t, []string{f.thread, f.id}, f.temporal.canceled, "archive")

	f.temporal.set(func() { f.temporal.canceled = nil })
	_, err = f.svc.DeleteChat(f.ctx, connect.NewRequest(&reliantv1.DeleteChatRequest{ChatId: f.chatID}))
	require.NoError(t, err)
	assert.Equal(t, []string{f.thread, f.id}, f.temporal.canceled, "delete")
}

// A chat an older server left naming its compaction: refused while that runs,
// given its own run back once it has ended.
func TestCompaction_NamedByAnOlderServer(t *testing.T) {
	t.Parallel()
	t.Run("open", func(t *testing.T) {
		t.Parallel()
		f := newCompactionFixture(t)
		old := f.oldServerCompaction(db.Active())
		f.temporal.open[old] = true
		requireCompacting(t, f.send("hello"))
		requireCompacting(t, f.sendToThread(f.thread, "hello"))
		_, err := f.compact("")
		requireCompacting(t, err)
		assert.Equal(t, old, f.namedRun(), "nothing is repaired under a running compaction")
	})
	t.Run("ended", func(t *testing.T) {
		t.Parallel()
		f := newCompactionFixture(t)
		f.oldServerCompaction(db.Completed())
		require.NoError(t, f.send("hello"))
		assert.Equal(t, f.thread, f.namedRun())
		assert.Equal(t, []string{f.thread}, f.temporal.starts(), "the message starts the chat's own run")
		thread, err := store.GetThread(f.ctx, f.repo.ORM(), f.thread)
		require.NoError(t, err)
		require.NotNil(t, thread.WorkflowID)
		assert.Equal(t, f.thread, *thread.WorkflowID, "the thread is its own run's again")
	})
	t.Run("own run not told", func(t *testing.T) {
		t.Parallel()
		f := newCompactionFixture(t)
		second := threadWithWindow(t, f.ctx, f.repo, f.chatID, "second")
		require.NoError(t, rowreads.WorkflowsOf(f.repo).CreateWorkflow(f.ctx, &db.Workflow{
			ID: second, ChatID: f.chatID, WorkflowName: "builtin://agent", Thread: second, Status: db.Completed(), CreatedAt: time.Now().UTC(),
		}))
		old := f.oldServerCompaction(db.Completed())
		chat, err := store.GetChat(f.ctx, f.repo.ORM(), f.chatID)
		require.NoError(t, err)
		require.NoError(t, f.svc.settleCompaction(f.ctx, chat))
		assert.Equal(t, old, f.namedRun(), "two candidates: nothing is changed")
	})
}
