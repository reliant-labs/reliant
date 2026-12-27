// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
)

// The run that continues for a question's answer is attended only when the
// owner is there: some input it continues for is not marked LeavesUnattended.
func TestLateWakeCheck_WhoAnsweredDecidesWhetherTheNextRunIsAttended(t *testing.T) {
	t.Parallel()
	var (
		answer         = ThreadWakeSignal{Thread: "t", ContinuesRun: true}
		answerNobodys  = ThreadWakeSignal{Thread: "t", ContinuesRun: true, LeavesUnattended: true}
		message        = ThreadWakeSignal{Thread: "t", FromUser: true}
		messageNobodys = ThreadWakeSignal{Thread: "t", FromUser: true, LeavesUnattended: true}
		runsMessage    = ThreadWakeSignal{Thread: "t", KeepsRunIdentity: true}
		elsewhere      = ThreadWakeSignal{Thread: "sub", FromUser: true}
	)
	for _, tc := range []struct {
		name string
		// read are the wakes a turn has read, unread those after it.
		read, unread []ThreadWakeSignal
		// noModel makes that turn one of a loop with no call_llm.
		noModel    bool
		unattended bool
	}{
		{name: "the owner's answer", unread: []ThreadWakeSignal{answer}},
		{name: "someone else's answer", unread: []ThreadWakeSignal{answerNobodys}, unattended: true},
		{name: "both answers", unread: []ThreadWakeSignal{answer, answerNobodys}},
		{name: "both answers, the owner's last", unread: []ThreadWakeSignal{answerNobodys, answer}},
		{name: "someone else's answer and the owner's message", unread: []ThreadWakeSignal{answerNobodys, message}},
		{name: "the owner's message and someone else's answer", unread: []ThreadWakeSignal{message, answerNobodys}},
		{name: "someone else's answer and message", unread: []ThreadWakeSignal{answerNobodys, messageNobodys}, unattended: true},
		{name: "someone else's answer and another run's message", unread: []ThreadWakeSignal{answerNobodys, runsMessage}, unattended: true},
		{name: "someone else's answer and the owner's message to a sub-agent", unread: []ThreadWakeSignal{answerNobodys, elsewhere}, unattended: true},
		{name: "someone else's answer after the owner's message was read", read: []ThreadWakeSignal{message}, unread: []ThreadWakeSignal{answerNobodys}, unattended: true},
		{name: "someone else's answer after a loop that reads nothing", read: []ThreadWakeSignal{message}, noModel: true, unread: []ThreadWakeSignal{answerNobodys}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := runAnswerWakeCheck(t, func(_ workflow.Context, tracker *ChildWorkflowTracker) {
				for _, sig := range tc.read {
					tracker.recordThreadWake(sig)
				}
				release := func() {}
				if !tc.noModel {
					release = tracker.registerAgentLoop("t", "agent_loop")
				}
				tracker.recordTurnStart("t")
				release()
				for _, sig := range tc.unread {
					tracker.recordThreadWake(sig)
				}
			}, nil)
			require.True(t, d.ContinuedAsNew)
			require.Equal(t, tc.unattended, IsUnattended(d.Successor.Inputs), "unattended")
		})
	}
}

// Like the run started for an answer after the end, an unattended one holds no
// session: not the one the run that ends had.
func TestAnswerContinuationInput_AnUnattendedRunHoldsNoSession(t *testing.T) {
	t.Parallel()
	input := WorkflowInput{Inputs: map[string]interface{}{InputKeyUnattended: true}, ExecContext: &ExecutionContext{Thread: "t", UserJWT: "session"}}
	require.Empty(t, answerContinuationInput(input, true).ExecContext.UserJWT)
	require.Equal(t, "session", answerContinuationInput(input, false).ExecContext.UserJWT)
	require.Equal(t, "session", input.ExecContext.UserJWT, "the ending run's own is left alone")
}

// An answer still unread at a continue-as-new keeps who gave it, up to the run
// that continues for it.
func TestContinueAsNew_CarriesWhoAnswered(t *testing.T) {
	t.Parallel()
	answer := func(nobodys bool) ThreadWakeSignal {
		return ThreadWakeSignal{Thread: "t", ContinuesRun: true, LeavesUnattended: nobodys}
	}
	for _, tc := range []struct {
		name       string
		wakes      []ThreadWakeSignal
		unattended bool
	}{
		{name: "the owner's", wakes: []ThreadWakeSignal{answer(false)}},
		{name: "someone else's", wakes: []ThreadWakeSignal{answer(true)}, unattended: true},
		{name: "someone else's, with the owner's message", wakes: []ThreadWakeSignal{answer(true), {Thread: "t", FromUser: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			wf := func(ctx workflow.Context) (WorkflowInput, error) {
				tracker := &ChildWorkflowTracker{}
				for _, sig := range tc.wakes {
					tracker.recordThreadWake(sig)
				}
				err := newContinueAsNewError(ctx, WorkflowInput{ChatID: "c", WorkflowName: "owed-drain",
					Inputs:      map[string]interface{}{InputKeyUnattended: true},
					ExecContext: &ExecutionContext{WorkflowID: "c", ChatID: "c", WorkflowName: "owed-drain", Thread: "t"}}, "work", 0, tracker, false)
				return continuedInput(t, err), nil
			}
			var s temporaltest.WorkflowTestSuite
			env := s.NewTestWorkflowEnvironment()
			env.RegisterWorkflow(wf)
			env.ExecuteWorkflow(wf)
			var next WorkflowInput
			require.NoError(t, env.GetWorkflowResult(&next))
			require.True(t, next.Resume.AnswerOwed)

			got := runSuccessor(t, next, 0)

			last := continuedInput(t, got.err)
			require.True(t, last.ExecContext.Continuation, "the run that acts on the answer")
			require.Equal(t, tc.unattended, IsUnattended(last.Inputs), "unattended")
		})
	}

	t.Run("with nothing owed", func(t *testing.T) {
		t.Parallel()
		wf := func(ctx workflow.Context) (WorkflowInput, error) {
			return continuedInput(t, newContinueAsNewError(ctx, WorkflowInput{ChatID: "c", ExecContext: &ExecutionContext{Thread: "t"}}, "work", 0, &ChildWorkflowTracker{}, false)), nil
		}
		var s temporaltest.WorkflowTestSuite
		env := s.NewTestWorkflowEnvironment()
		env.RegisterWorkflow(wf)
		env.ExecuteWorkflow(wf)
		var next WorkflowInput
		require.NoError(t, env.GetWorkflowResult(&next))
		require.False(t, next.Resume.AnswerLeavesUnattended)
	})
}

// continuedInput is the input err, a continue-as-new, hands its successor.
func continuedInput(t *testing.T, err error) WorkflowInput {
	t.Helper()
	var contErr *workflow.ContinueAsNewError
	require.True(t, errors.As(err, &contErr), "%v", err)
	var next WorkflowInput
	require.NoError(t, converter.GetDefaultDataConverter().FromPayloads(contErr.Input, &next))
	return next
}
