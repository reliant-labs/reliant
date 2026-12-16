// Copyright (c) 2026 Reliant Labs
package workflow

import (
	"context"
	"testing"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflowservice/v1"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
)

// A resume marked with the owner's session hands it to the run on
// signal.resume, the live run's or the one a reset makes; an unmarked one
// sends the nil payload every resume sent before.
func TestResumeWorkflow_CarriesTheResumeSession(t *testing.T) {
	repo := newMockPauseRepo()
	tc := &mockPauseTemporalClient{}
	ps := NewPauseService(PauseServiceDeps{Temporal: tc, Store: repo, Workflows: repo, Updates: repo})

	require.NoError(t, ps.ResumeWorkflow(WithResumeSession(context.Background(), "owner-session"), "wf-1", "chat-1", nil))
	require.NoError(t, ps.ResumeWorkflow(context.Background(), "wf-1", "chat-1", nil))
	require.NoError(t, ps.ResumeWorkflow(WithResumeSession(context.Background(), ""), "wf-1", "chat-1", nil))

	require.Len(t, tc.signalCalls, 3)
	assert.Equal(t, SignalResume, tc.signalCalls[0].signalName)
	assert.Equal(t, map[string]interface{}{auth.SessionSignalKey: "owner-session"}, tc.signalCalls[0].arg)
	assert.Nil(t, tc.signalCalls[1].arg, "no session: the payload is what it always was")
	assert.Nil(t, tc.signalCalls[2].arg, "a blank session marks nothing")
}

func TestResumeInterruptedWorkflow_CarriesTheResumeSession(t *testing.T) {
	tc := &mockPauseTemporalClient{
		describeResp:  closedDescribe(enumspb.WORKFLOW_EXECUTION_STATUS_FAILED, "old-run", 11),
		historyEvents: failedByActivityHistory(),
		resetResp:     &workflowservice.ResetWorkflowExecutionResponse{RunId: "new-run"},
	}
	repo := newMockPauseRepo()
	ps := NewPauseService(PauseServiceDeps{Temporal: tc, Store: repo, Workflows: repo, Updates: repo})

	_, err := ps.ResumeInterruptedWorkflow(WithResumeSession(context.Background(), "owner-session"), "wf-1", "chat-1", nil)
	require.NoError(t, err)
	require.Len(t, tc.signalCalls, 1)
	assert.Equal(t, "new-run", tc.signalCalls[0].runID)
	assert.Equal(t, map[string]interface{}{auth.SessionSignalKey: "owner-session"}, tc.signalCalls[0].arg)
}
