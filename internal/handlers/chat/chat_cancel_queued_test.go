// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/converter"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// setRunning is the chat's run executing again, as a delivery leaves it.
func (c *endedRunTemporalClient) setRunning() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status = enums.WORKFLOW_EXECUTION_STATUS_RUNNING
}

// QueryWorkflow answers no query; a run that was asked to cancel has closed by
// the time it is asked how far it got.
func (c *endedRunTemporalClient) QueryWorkflow(context.Context, string, string, string, ...interface{}) (converter.EncodedValue, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.canceled) > 0 {
		c.status = enums.WORKFLOW_EXECUTION_STATUS_CANCELED
	}
	return nil, serviceerror.NewQueryFailed("the run has closed")
}

func (f continueFixture) cancel() error {
	_, err := f.svc.TerminateChat(f.ctx, connect.NewRequest(&reliantv1.TerminateChatRequest{ChatId: f.chatID}))
	return err
}

func (f continueFixture) rootStatus(t *testing.T) db.WorkflowStatus {
	t.Helper()
	wf, err := store.LoadWorkflow(f.ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	return wf.Status
}

func (f continueFixture) saveCheckpoint(t *testing.T) {
	t.Helper()
	require.NoError(t, store.SaveWorkflowCheckpoint(f.ctx, f.repo.ORM(),
		&core.WorkflowCheckpoint{WorkflowID: f.chatID, ChatID: f.chatID, NodeID: "agent"}))
}

// A run that failed waiting for its machine is queued: it starts when the
// machine connects. Cancelling it means it never does.
func TestTerminateChat_QueuedRunNeverStarts(t *testing.T) {
	t.Parallel()

	f := newContinueFixture(t, true)
	f.saveCheckpoint(t)
	const why = "Your machine didn't come online. Your message is queued and will be sent as soon as your machine connects"
	require.NoError(t, store.SetWorkflowFailureDetail(f.ctx, f.repo.ORM(), f.chatID, why))
	f.queueForMachine(t)
	now := time.Now().UTC()
	_, err := rowreads.StatusesOf(f.repo).UpdateThreadStatus(f.ctx, f.threadID, db.ThreadStatusFailed, &now)
	require.NoError(t, err)
	require.NoError(t, store.EnqueueAgentMessage(f.ctx, f.repo.ORM(), &db.AgentMessage{
		ID: "waiting", FromThreadID: f.threadID, ChatID: f.chatID, ToThreadID: f.threadID,
		Kind: core.AgentMessageKindHumanMessage, Body: "and this", Status: core.AgentMessageStatusQueued, CreatedAt: now,
	}))

	require.NoError(t, f.cancel())

	msg, err := store.GetAgentMessage(f.ctx, f.repo.ORM(), "waiting")
	require.NoError(t, err)
	assert.Equal(t, core.AgentMessageStatusUndelivered, msg.Status, "no run will read it")
	orphaned, err := store.ListThreadsWithOrphanedAgentMessages(f.ctx, f.repo.ORM())
	require.NoError(t, err)
	assert.Empty(t, orphaned, "the reconciler finds no lost message to report")
	assert.Equal(t, db.Cancelled(), f.rootStatus(t))
	assert.Equal(t, reliantv1.ChatActivity_CHAT_ACTIVITY_IDLE, f.activity(t), "nothing is queued any more")
	wf, err := store.LoadWorkflow(f.ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	assert.Nil(t, wf.FailureDetail, "a cancelled run does not promise to send the message")
	cp, err := store.LoadWorkflowCheckpoint(f.ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	assert.Nil(t, cp, "there is nothing to resume")

	started, err := f.svc.ContinueQueued(f.ctx, f.chatID)
	require.NoError(t, err)
	assert.False(t, started, "the machine connecting starts nothing")
	assert.Zero(t, f.pause.resetCount())
	assert.Empty(t, f.temporal.runsStarted())
}

// A failed run that is not queued has ended: cancelling it leaves it failed,
// with its reason.
func TestTerminateChat_FailedRunThatIsNotQueuedStaysFailed(t *testing.T) {
	t.Parallel()

	f := newContinueFixture(t, true)
	require.NoError(t, store.SetWorkflowFailureDetail(f.ctx, f.repo.ORM(), f.chatID, "exit status 2"))

	require.NoError(t, f.cancel())

	wf, err := store.LoadWorkflow(f.ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	assert.Equal(t, db.Failed(), wf.Status)
	require.NotNil(t, wf.FailureDetail)
	assert.Equal(t, "exit status 2", *wf.FailureDetail)
	assert.Empty(t, f.temporal.cancels())
}

// A delivery holds the run-control lock from claiming the message to recording
// the run it starts. A cancel that arrives meanwhile waits for it, and then
// stops the run it started.
func TestTerminateChat_WaitsForADeliveryInProgressAndStopsItsRun(t *testing.T) {
	t.Parallel()

	f := newContinueFixture(t, true)
	f.queueForMachine(t)

	release, err := store.LockChatRunControl(f.ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- f.cancel() }()
	select {
	case err := <-done:
		t.Fatalf("the cancel finished while a delivery held the run-control lock: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	assert.Equal(t, db.Failed(), f.rootStatus(t), "not cancelled until the delivery lets go")

	// The delivery starts its run, records it, and lets go.
	_, err = f.pause.ResumeInterruptedWorkflow(f.ctx, f.chatID, f.chatID, nil)
	require.NoError(t, err)
	f.temporal.setRunning()
	release()

	require.NoError(t, <-done)
	assert.Equal(t, []string{f.chatID + "/"}, f.temporal.cancels(), "the run the delivery started is asked to stop")
	assert.Equal(t, db.Cancelled(), f.rootStatus(t))
}

// However a cancel and a delivery interleave, one of two things happened: the
// cancel came first and nothing started, or the delivery came first and the
// cancel stopped its run. The chat never keeps a run the person cancelled.
func TestTerminateChat_RacingADeliveryLeavesNothingRunning(t *testing.T) {
	t.Parallel()

	for range 10 {
		f := newContinueFixture(t, true)
		f.queueForMachine(t)
		f.pause.onReset = f.temporal.setRunning

		var wg sync.WaitGroup
		wg.Add(2)
		start := make(chan struct{})
		var started bool
		go func() {
			defer wg.Done()
			<-start
			var err error
			started, err = f.svc.ContinueQueued(f.ctx, f.chatID)
			assert.NoError(t, err)
		}()
		go func() {
			defer wg.Done()
			<-start
			assert.NoError(t, f.cancel())
		}()
		close(start)
		wg.Wait()

		assert.Equal(t, db.Cancelled(), f.rootStatus(t))
		if started {
			assert.Len(t, f.temporal.cancels(), 1, "the delivery's run was stopped")
		} else {
			assert.Zero(t, f.pause.resetCount())
			assert.Empty(t, f.temporal.cancels())
		}
		again, err := f.svc.ContinueQueued(f.ctx, f.chatID)
		require.NoError(t, err)
		assert.False(t, again)
	}
}
