// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// A node question's answer is owed until a send succeeds, and is then sent
// again under the same message id (handlers/question/node_answer.go). These
// are what the second send finds.

// flakyTemporal is waitTemporalClient whose run starts and thread doorbells
// can be made to fail, and whose current run has the id of the last one
// started.
type flakyTemporal struct {
	*waitTemporalClient

	failMu    sync.Mutex
	failStart bool
	failWake  bool
	// closeOnWake ends the run as the doorbell reaches it.
	closeOnWake bool
	// noAgents: the run says no agent reads its root thread, so an answer
	// goes to the transcript rather than the mailbox.
	noAgents bool
	// runs counts the runs started, here or by another actor (run).
	runs int
}

// newRun makes another run the current one.
func (c *flakyTemporal) newRun() {
	c.failMu.Lock()
	c.runs++
	id := fmt.Sprintf("run-%d", c.runs)
	c.failMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.runID = id
}

// finishARun is a run that started and completed: nothing this delivery did.
func (c *flakyTemporal) finishARun() {
	c.newRun()
	c.setStatus(enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
}

func (c *flakyTemporal) setStatus(status enums.WorkflowExecutionStatus) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status = status
}

func (c *flakyTemporal) set(failStart, failWake bool) {
	c.failMu.Lock()
	defer c.failMu.Unlock()
	c.failStart, c.failWake = failStart, failWake
}

func (c *flakyTemporal) ExecuteWorkflow(ctx context.Context, options client.StartWorkflowOptions, wf interface{}, args ...interface{}) (client.WorkflowRun, error) {
	c.failMu.Lock()
	fail := c.failStart
	c.failMu.Unlock()
	if fail {
		return nil, assert.AnError
	}
	run, err := c.waitTemporalClient.ExecuteWorkflow(ctx, options, wf, args...)
	if err == nil {
		c.newRun()
	}
	return run, err
}

func (c *flakyTemporal) SignalWorkflow(ctx context.Context, workflowID, runID, name string, arg interface{}) error {
	c.failMu.Lock()
	fail, closes := c.failWake, c.closeOnWake
	c.failMu.Unlock()
	if closes && name == v2.ThreadWakeSignalName {
		c.setStatus(enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
		return assert.AnError
	}
	if fail && name == v2.ThreadWakeSignalName {
		return assert.AnError
	}
	return c.waitTemporalClient.SignalWorkflow(ctx, workflowID, runID, name, arg)
}

func (c *flakyTemporal) QueryWorkflowWithOptions(ctx context.Context, req *client.QueryWorkflowWithOptionsRequest) (*client.QueryWorkflowWithOptionsResponse, error) {
	if c.noAgents && req.QueryType == v2.AgentLoopThreadsQuery {
		return fakeQueryResponse(req, false, jsonEncodedValue{v: []v2.AgentLoopThread{}}, nil)
	}
	return c.waitTemporalClient.QueryWorkflowWithOptions(ctx, req)
}

func withFlakyTemporal(f waitFixture) *flakyTemporal {
	flaky := &flakyTemporal{waitTemporalClient: f.temporal}
	f.svc.deps.Temporal = flaky
	return flaky
}

// newEndedRunFixture is a chat whose run has completed, set to a model the
// run it starts can be validated with.
func newEndedRunFixture(t *testing.T) waitFixture {
	t.Helper()
	f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	seedSelection(t, f.ctx, f.repo, f.chatID, "test-user", "builtin://agent", map[string]any{"model": map[string]any{"id": "mock"}})
	return f
}

// memoryReceipt is the debt's receipt (threadwake.AnswerReceipt), which the
// question service keeps on the question's row.
type memoryReceipt struct {
	after *string
	// lose makes the next Offer record nothing and fail: the process died, or
	// the write was lost.
	lose bool
}

func (r *memoryReceipt) Offered() (string, bool) {
	if r.after == nil {
		return "", false
	}
	return *r.after, true
}

func (r *memoryReceipt) Offer(_ context.Context, runID string) error {
	if r.lose {
		r.lose = false
		return assert.AnError
	}
	r.after = &runID
	return nil
}

func (r *memoryReceipt) Withdraw(context.Context) error {
	r.after = nil
	return nil
}

// sendAnswer is one attempt to send an owed answer.
func sendAnswer(ctx context.Context, svc *Service, req *connect.Request[reliantv1.SendMessageRequest], receipt *memoryReceipt) error {
	_, err := sendRunContinuation(threadwake.WithAnswerReceipt(ctx, receipt), svc, req)
	return err
}

// The message is written and the run that reads it fails to start: the send
// fails, and sent again it starts exactly one run and writes nothing twice.
func TestRunContinuation_AStartThatFailedIsMadeByTheNextSend(t *testing.T) {
	t.Parallel()

	f := newEndedRunFixture(t)
	temporal := withFlakyTemporal(f)
	req := continuationSend(f.chatID)
	receipt := &memoryReceipt{}

	temporal.set(true, false)
	require.Error(t, sendAnswer(f.ctx, f.svc, req, receipt))
	require.Equal(t, 1, transcriptCount(t, f, continuationAnswer))

	temporal.set(false, false)
	require.NoError(t, sendAnswer(f.ctx, f.svc, req, receipt))
	require.NoError(t, sendAnswer(f.ctx, f.svc, req, receipt))

	assert.Len(t, f.temporal.runsStarted(), 1)
	assert.Equal(t, 1, transcriptCount(t, f, continuationAnswer))
}

// A run started and completed before the answer was written is no proof that
// anything read it: when the answer's own start fails, the next send starts it.
func TestRunContinuation_UnrelatedRunBeforeWriteDoesNotSettleDelivery(t *testing.T) {
	t.Parallel()

	f := newEndedRunFixture(t)
	temporal := withFlakyTemporal(f)
	req := continuationSend(f.chatID)
	receipt := &memoryReceipt{}
	temporal.finishARun()

	temporal.set(true, false)
	require.Error(t, sendAnswer(f.ctx, f.svc, req, receipt))
	require.Empty(t, f.temporal.runsStarted())

	temporal.set(false, false)
	require.NoError(t, sendAnswer(f.ctx, f.svc, req, receipt))
	assert.Len(t, f.temporal.runsStarted(), 1)
}

// The process dies once the run has started, before anything more is recorded:
// the next send finds a run that started after the offer, even one that has
// ended without a turn, and starts no other.
func TestRunContinuation_AStartedRunIsNotStartedAgain(t *testing.T) {
	t.Parallel()

	f := newEndedRunFixture(t)
	temporal := withFlakyTemporal(f)
	req := continuationSend(f.chatID)
	receipt := &memoryReceipt{}

	require.NoError(t, sendAnswer(f.ctx, f.svc, req, receipt))
	temporal.setStatus(enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	require.NoError(t, sendAnswer(f.ctx, f.svc, req, receipt))

	assert.Len(t, f.temporal.runsStarted(), 1)
}

// A receipt that cannot be written stops the start: nothing runs that a later
// send could not tell from a run it never made.
func TestRunContinuation_NoRunStartsWithoutAReceipt(t *testing.T) {
	t.Parallel()

	f := newEndedRunFixture(t)
	withFlakyTemporal(f)
	req := continuationSend(f.chatID)
	receipt := &memoryReceipt{lose: true}

	require.Error(t, sendAnswer(f.ctx, f.svc, req, receipt))
	require.Empty(t, f.temporal.runsStarted())

	require.NoError(t, sendAnswer(f.ctx, f.svc, req, receipt))
	assert.Len(t, f.temporal.runsStarted(), 1)
}

// A failed run is resumed for the answer. Sent again, once that run has ended
// too, the answer starts nothing more.
func TestRunContinuation_AResumedRunIsNotFollowedByAnother(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Failed(), enums.WORKFLOW_EXECUTION_STATUS_FAILED)
	seedSelection(t, f.ctx, f.repo, f.chatID, "test-user", "builtin://agent", map[string]any{"model": map[string]any{"id": "mock"}})
	temporal := withFlakyTemporal(f)
	f.pause.replays = true
	f.pause.onReset = func() { temporal.finishARun() }
	req := continuationSend(f.chatID)
	receipt := &memoryReceipt{}

	require.NoError(t, sendAnswer(f.ctx, f.svc, req, receipt))
	require.Equal(t, 1, f.pause.resetCount())
	require.NoError(t, sendAnswer(f.ctx, f.svc, req, receipt))

	assert.Equal(t, 1, f.pause.resetCount())
	assert.Empty(t, f.temporal.runsStarted())
}

// An open run that cannot be told of the answer would end without acting on
// it: the send fails, so it is made again, which rings the run.
func TestRunContinuation_AnOpenRunThatCannotBeToldFailsTheSend(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	temporal := withFlakyTemporal(f)
	req := continuationSend(f.chatID)
	receipt := &memoryReceipt{}

	temporal.set(false, true)
	err := sendAnswer(f.ctx, f.svc, req, receipt)
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err), "not a refusal: the answer stays owed")

	temporal.set(false, false)
	require.NoError(t, sendAnswer(f.ctx, f.svc, req, receipt))

	require.Len(t, f.mailbox(t), 1)
	assert.Len(t, f.temporal.threadWakes(), 1)
	assert.Empty(t, f.temporal.runsStarted())
}

// The run could not be told, and then reads failed in the database while it is
// still closing: it is the run the answer was offered to, so the next send does
// not count it as one started for the answer.
func TestRunContinuation_AFailedRunStillClosingIsNotTakenToHaveReadIt(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	seedSelection(t, f.ctx, f.repo, f.chatID, "test-user", "builtin://agent", map[string]any{"model": map[string]any{"id": "mock"}})
	temporal := withFlakyTemporal(f)
	req := continuationSend(f.chatID)
	receipt := &memoryReceipt{}

	temporal.set(false, true)
	require.Error(t, sendAnswer(f.ctx, f.svc, req, receipt))
	temporal.set(false, false)
	require.NoError(t, rowreads.StatusesOf(f.repo).UpdateWorkflowStatus(f.ctx, f.chatID, db.Failed()))

	require.Error(t, sendAnswer(f.ctx, f.svc, req, receipt), "nobody was told")
	temporal.setStatus(enums.WORKFLOW_EXECUTION_STATUS_FAILED)
	require.NoError(t, sendAnswer(f.ctx, f.svc, req, receipt))
	assert.Len(t, f.temporal.runsStarted(), 1)
	assert.Equal(t, 1, transcriptCount(t, f, continuationAnswer))
}

// A run that was rung continued as another to act on the answer, and ended,
// before anything recorded the send: nothing more is started.
func TestRunContinuation_ARungRunThatContinuedIsNotFollowedByAnother(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	seedSelection(t, f.ctx, f.repo, f.chatID, "test-user", "builtin://agent", map[string]any{"model": map[string]any{"id": "mock"}})
	temporal := withFlakyTemporal(f)
	temporal.noAgents = true
	req := continuationSend(f.chatID)
	receipt := &memoryReceipt{}

	require.NoError(t, sendAnswer(f.ctx, f.svc, req, receipt))
	require.Len(t, f.temporal.threadWakes(), 1)
	temporal.finishARun()
	require.NoError(t, rowreads.StatusesOf(f.repo).UpdateWorkflowStatus(f.ctx, f.chatID, db.Completed()))
	require.NoError(t, sendAnswer(f.ctx, f.svc, req, receipt))

	assert.Empty(t, f.temporal.runsStarted())
}

// The row says completed while the run is still finishing: it is rung, so it
// continues for the answer, rather than taken to have read it.
func TestRunContinuation_AFinishingRunIsRung(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	req := continuationSend(f.chatID)

	require.NoError(t, sendAnswer(f.ctx, f.svc, req, &memoryReceipt{}))

	wakes := f.temporal.threadWakes()
	require.Len(t, wakes, 1)
	assert.True(t, wakes[0].ContinuesRun)
	assert.Empty(t, f.temporal.runsStarted())
}

// An earlier send queued the answer for an open run and failed, and the run
// then ended without draining it: the run started for the answer reads it from
// the transcript, whether or not any agent of it drains a mailbox.
func TestRunContinuation_AQueuedAnswerWhoseRunEndedGoesToTheTranscript(t *testing.T) {
	t.Parallel()

	for name, status := range map[string]core.AgentMessageStatus{
		"still queued":       core.AgentMessageStatusQueued,
		"marked undelivered": core.AgentMessageStatusUndelivered,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newEndedRunFixture(t)
			req := continuationSend(f.chatID)
			workflowID := f.chatID
			inserted, err := store.NewAgentMessageExtStore(f.repo.ORM()).EnqueueAgentMessageOnce(f.ctx, &db.AgentMessage{
				ID: req.Msg.GetClientMessageId(), ChatID: f.chatID, FromThreadID: f.threadID, ToThreadID: f.threadID,
				AcceptingWorkflowID: &workflowID, Kind: core.AgentMessageKindHumanMessage,
				Body: continuationAnswer, Status: core.AgentMessageStatusQueued, CreatedAt: time.Now(),
			})
			require.NoError(t, err)
			require.True(t, inserted)
			if status == core.AgentMessageStatusUndelivered {
				_, err = store.NewAgentMessageExtStore(f.repo.ORM()).MarkQueuedAgentMessagesUndeliveredForThread(f.ctx, f.threadID)
				require.NoError(t, err)
			}

			require.NoError(t, sendAnswer(f.ctx, f.svc, req, &memoryReceipt{}))

			assert.Len(t, f.temporal.runsStarted(), 1)
			assert.Equal(t, 1, transcriptCount(t, f, continuationAnswer))
			assert.Empty(t, f.mailbox(t))
		})
	}
}

// The run closes between the answer being queued for it and its doorbell: the
// run started instead reads it from the transcript.
func TestRunContinuation_ARunThatClosesUnderTheSendLeavesItInTheTranscript(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	seedSelection(t, f.ctx, f.repo, f.chatID, "test-user", "builtin://agent", map[string]any{"model": map[string]any{"id": "mock"}})
	temporal := withFlakyTemporal(f)
	temporal.closeOnWake = true

	require.NoError(t, sendAnswer(f.ctx, f.svc, continuationSend(f.chatID), &memoryReceipt{}))

	assert.Len(t, f.temporal.runsStarted(), 1)
	assert.Equal(t, 1, transcriptCount(t, f, continuationAnswer))
	assert.Empty(t, f.mailbox(t))
}

// The same after a failed run, with another message still queued behind it:
// recovering the run does not queue the answer a second time.
func TestRunContinuation_AMovedAnswerIsNotQueuedAgainBehindOtherMail(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Failed(), enums.WORKFLOW_EXECUTION_STATUS_FAILED)
	seedSelection(t, f.ctx, f.repo, f.chatID, "test-user", "builtin://agent", map[string]any{"model": map[string]any{"id": "mock"}})
	req := continuationSend(f.chatID)
	workflowID := f.chatID
	mailbox := store.NewAgentMessageExtStore(f.repo.ORM())
	for id, body := range map[string]string{req.Msg.GetClientMessageId(): continuationAnswer, uuid.NewString(): "and rebase it"} {
		inserted, err := mailbox.EnqueueAgentMessageOnce(f.ctx, &db.AgentMessage{
			ID: id, ChatID: f.chatID, FromThreadID: f.threadID, ToThreadID: f.threadID,
			AcceptingWorkflowID: &workflowID, Kind: core.AgentMessageKindHumanMessage,
			Body: body, Status: core.AgentMessageStatusQueued, CreatedAt: time.Now(),
		})
		require.NoError(t, err)
		require.True(t, inserted)
	}

	require.NoError(t, sendAnswer(f.ctx, f.svc, req, &memoryReceipt{}))

	assert.Equal(t, 1, transcriptCount(t, f, continuationAnswer))
	require.Len(t, f.mailbox(t), 1)
	assert.Equal(t, "and rebase it", f.mailbox(t)[0].Body)
}

// The run could not be told and has continued as another by the next send:
// that one was not told either, so it is rung.
func TestRunContinuation_ASuccessorOfAnUntoldRunIsRung(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	temporal := withFlakyTemporal(f)
	temporal.noAgents = true
	req := continuationSend(f.chatID)
	receipt := &memoryReceipt{}
	temporal.set(false, true)
	require.Error(t, sendAnswer(f.ctx, f.svc, req, receipt))

	temporal.newRun()
	temporal.set(false, false)
	require.NoError(t, sendAnswer(f.ctx, f.svc, req, receipt))

	assert.Len(t, f.temporal.threadWakes(), 1)
}

// A queued answer was offered to a run that never drained it. Moving it to the
// transcript forgets that offer: should the send stop before the next one, a
// later run is not taken to have read it.
func TestRunContinuation_AMovedAnswerForgetsItsOffer(t *testing.T) {
	t.Parallel()

	f := newEndedRunFixture(t)
	req := continuationSend(f.chatID)
	workflowID := f.chatID
	inserted, err := store.NewAgentMessageExtStore(f.repo.ORM()).EnqueueAgentMessageOnce(f.ctx, &db.AgentMessage{
		ID: req.Msg.GetClientMessageId(), ChatID: f.chatID, FromThreadID: f.threadID, ToThreadID: f.threadID,
		AcceptingWorkflowID: &workflowID, Kind: core.AgentMessageKindHumanMessage,
		Body: continuationAnswer, Status: core.AgentMessageStatusQueued, CreatedAt: time.Now(),
	})
	require.NoError(t, err)
	require.True(t, inserted)
	// Offered while "run-old" was current; the next offer is lost.
	offered := "run-old"
	receipt := &memoryReceipt{after: &offered, lose: true}

	require.Error(t, sendAnswer(f.ctx, f.svc, req, receipt))
	require.Equal(t, 1, transcriptCount(t, f, continuationAnswer))
	require.NoError(t, sendAnswer(f.ctx, f.svc, req, receipt))

	assert.Len(t, f.temporal.runsStarted(), 1)
}
