// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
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
	"github.com/reliant-labs/reliant/internal/store"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// A node question's answer is owed until a send succeeds, and is then sent
// again under the same message id (handlers/question/node_answer.go). These
// are what the second send finds.

// flakyTemporal is waitTemporalClient whose run starts and thread doorbells
// can be made to fail.
type flakyTemporal struct {
	*waitTemporalClient

	failMu    sync.Mutex
	failStart bool
	failWake  bool
	// closeOnWake ends the run as the doorbell reaches it.
	closeOnWake bool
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
	return c.waitTemporalClient.ExecuteWorkflow(ctx, options, wf, args...)
}

func (c *flakyTemporal) SignalWorkflow(ctx context.Context, workflowID, runID, name string, arg interface{}) error {
	c.failMu.Lock()
	fail, closes := c.failWake, c.closeOnWake
	c.failMu.Unlock()
	if closes && name == v2.ThreadWakeSignalName {
		c.mu.Lock()
		c.status = enums.WORKFLOW_EXECUTION_STATUS_COMPLETED
		c.mu.Unlock()
		return assert.AnError
	}
	if fail && name == v2.ThreadWakeSignalName {
		return assert.AnError
	}
	return c.waitTemporalClient.SignalWorkflow(ctx, workflowID, runID, name, arg)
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

// sendAnswerAfter is a send of an answer recorded while afterRun was the
// chat's run.
func sendAnswerAfter(ctx context.Context, svc *Service, req *connect.Request[reliantv1.SendMessageRequest], afterRun string) error {
	_, err := sendRunContinuation(threadwake.WithContinuationAfter(ctx, afterRun), svc, req)
	return err
}

// The message is written and the run that reads it fails to start: the send
// fails, and sent again it starts exactly one run and writes nothing twice.
func TestRunContinuation_AStartThatFailedIsMadeByTheNextSend(t *testing.T) {
	t.Parallel()

	f := newEndedRunFixture(t)
	temporal := withFlakyTemporal(f)
	req := continuationSend(f.chatID)

	temporal.set(true, false)
	require.Error(t, sendAnswerAfter(f.ctx, f.svc, req, "run-ended"))
	require.Equal(t, 1, transcriptCount(t, f, continuationAnswer))

	temporal.set(false, false)
	require.NoError(t, sendAnswerAfter(f.ctx, f.svc, req, "run-ended"))
	require.NoError(t, sendAnswerAfter(f.ctx, f.svc, req, "run-ended"))

	assert.Len(t, f.temporal.runsStarted(), 1)
	assert.Equal(t, 1, transcriptCount(t, f, continuationAnswer))
}

// An unrelated run completed between sampling the run and writing the answer.
// Its changed ID is not proof of delivery after the answer's own start fails.
func TestRunContinuation_UnrelatedRunBeforeWriteDoesNotSettleDelivery(t *testing.T) {
	t.Parallel()

	f := newEndedRunFixture(t)
	temporal := withFlakyTemporal(f)
	req := continuationSend(f.chatID)

	temporal.set(true, false)
	require.Error(t, sendAnswerAfter(f.ctx, f.svc, req, "run-before"))
	temporal.set(false, false)

	// The fake's current run is "run-ended", later than "run-before",
	// but it finished before this message was written.
	require.NoError(t, sendAnswerAfter(f.ctx, f.svc, req, "run-before"))
	// Even if the accepted run ends without a turn, its launch receipt is
	// delivery-specific, so a further retry does not start another run.
	f.temporal.mu.Lock()
	f.temporal.status = enums.WORKFLOW_EXECUTION_STATUS_COMPLETED
	f.temporal.mu.Unlock()
	require.NoError(t, sendAnswerAfter(f.ctx, f.svc, req, "run-before"))

	assert.Len(t, f.temporal.runsStarted(), 1)
	assert.Equal(t, 1, transcriptCount(t, f, continuationAnswer))
}

// An open run that cannot be told of the answer would end without acting on
// it: the send fails, so it is made again, which rings the run.
func TestRunContinuation_AnOpenRunThatCannotBeToldFailsTheSend(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	temporal := withFlakyTemporal(f)
	req := continuationSend(f.chatID)

	temporal.set(false, true)
	err := sendAnswerAfter(f.ctx, f.svc, req, "run-ended")
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err), "not a refusal: the answer stays owed")

	temporal.set(false, false)
	require.NoError(t, sendAnswerAfter(f.ctx, f.svc, req, "run-ended"))

	require.Len(t, f.mailbox(t), 1)
	assert.Len(t, f.temporal.threadWakes(), 1)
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

			require.NoError(t, sendAnswerAfter(f.ctx, f.svc, req, "run-ended"))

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

	require.NoError(t, sendAnswerAfter(f.ctx, f.svc, continuationSend(f.chatID), "run-ended"))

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

	require.NoError(t, sendAnswerAfter(f.ctx, f.svc, req, "run-ended"))

	assert.Equal(t, 1, transcriptCount(t, f, continuationAnswer))
	require.Len(t, f.mailbox(t), 1)
	assert.Equal(t, "and rebase it", f.mailbox(t)[0].Body)
}
