// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/reliant/internal/db"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// A reply in a chat whose run already closed starts a fresh run at graph
// entry with the launch's trigger and inputs; workflow.continuation is the one
// thing that tells it apart from the chat's first run.
func TestSendMessageAfterTheRunClosedIsAContinuation(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status   db.WorkflowStatus
		temporal enums.WorkflowExecutionStatus
	}{
		"completed": {db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED},
		"cancelled": {db.Cancelled(), enums.WORKFLOW_EXECUTION_STATUS_CANCELED},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, _, temporal, _, ctx, fx := newClosedRunSendFixture(t, tc.status, tc.temporal)

			_, err := svc.SendMessage(ctx, sendMessageRequest(t, fx.chatID, "snooze 2 for a week"))
			require.NoError(t, err)

			in := temporal.lastInput(t)
			require.NotNil(t, in.ExecContext)
			assert.True(t, in.ExecContext.Continuation, "a reply after the run %s is a continuation", name)
		})
	}
}

// failedSendRecorder records the WorkflowInput of each run a failed run's
// recovery starts.
type failedSendRecorder struct {
	*wakeTestTemporalClient
	inputs []v2.WorkflowInput
}

func (c *failedSendRecorder) ExecuteWorkflow(
	ctx context.Context, options client.StartWorkflowOptions, wf interface{}, args ...interface{},
) (client.WorkflowRun, error) {
	for _, a := range args {
		if in, ok := a.(v2.WorkflowInput); ok {
			c.inputs = append(c.inputs, in)
		}
	}
	return c.wakeTestTemporalClient.ExecuteWorkflow(ctx, options, wf, args...)
}

// A failed run is resumed at its checkpoint: the new run re-enters the graph
// where the old one stopped, so it is not a continuation.
func TestSendMessageResumingAFailedRunIsNotAContinuation(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Failed())
	svc, temporal, _ := newFailedSendService(repo, false)
	recorder := &failedSendRecorder{wakeTestTemporalClient: temporal}
	svc.deps.Temporal = recorder

	_, err := svc.SendMessage(ctx, sendMessageRequest(t, fx.chatID, "try again"))
	require.NoError(t, err)

	require.Len(t, recorder.inputs, 1, "the failed run is restarted at its checkpoint")
	in := recorder.inputs[0]
	require.NotNil(t, in.Resume)
	assert.False(t, in.Resume.RecoveryOnly, "a positional resume")
	require.NotNil(t, in.ExecContext)
	assert.False(t, in.ExecContext.Continuation)
}

// The chat's first run is a launch, never a continuation.
func TestStartChatIsNotAContinuation(t *testing.T) {
	e := newStartDaemonEnv(t)
	_, err := e.start(t, nil)
	require.NoError(t, err)
	require.Len(t, e.temporal.inputs, 1)
	require.NotNil(t, e.temporal.inputs[0].ExecContext)
	assert.False(t, e.temporal.inputs[0].ExecContext.Continuation)
}
