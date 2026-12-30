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

// The run that continues for a message stays unattended unless a signal says
// that the owner is there. One that says nothing, as an older sender's, leaves
// it as it was.
func TestLateWakeCheck_TheOwnersMessageMakesTheNextRunAttended(t *testing.T) {
	t.Parallel()
	var (
		owners      = ThreadWakeSignal{Thread: "t", FromUser: true, OwnerPresent: true}
		nobodys     = ThreadWakeSignal{Thread: "t", FromUser: true, LeavesUnattended: true}
		older       = ThreadWakeSignal{Thread: "t", FromUser: true}
		runsMessage = ThreadWakeSignal{Thread: "t", KeepsRunIdentity: true}
		elsewhere   = ThreadWakeSignal{Thread: "sub", FromUser: true, OwnerPresent: true}
	)
	for _, tc := range []struct {
		name         string
		read, unread []ThreadWakeSignal
		unattended   bool
	}{
		{name: "the owner's", unread: []ThreadWakeSignal{owners}},
		{name: "someone else's", unread: []ThreadWakeSignal{nobodys}, unattended: true},
		{name: "one from an older sender", unread: []ThreadWakeSignal{older}, unattended: true},
		{name: "another run's", unread: []ThreadWakeSignal{runsMessage}, unattended: true},
		{name: "someone else's and the owner's", unread: []ThreadWakeSignal{nobodys, owners}},
		{name: "the owner's and another run's", unread: []ThreadWakeSignal{owners, runsMessage}},
		{name: "someone else's, after the owner's was read", read: []ThreadWakeSignal{owners}, unread: []ThreadWakeSignal{nobodys}, unattended: true},
		{name: "someone else's, and the owner's to a sub-agent", unread: []ThreadWakeSignal{nobodys, elsewhere}, unattended: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := runAnswerWakeCheck(t, func(_ workflow.Context, tracker *ChildWorkflowTracker) {
				ranAgentLoopOnRoot(tracker, "t")
				for _, sig := range tc.read {
					tracker.recordThreadWake(sig)
				}
				tracker.recordTurnStart("t")
				for _, sig := range tc.unread {
					tracker.recordThreadWake(sig)
				}
			}, nil)
			require.True(t, d.ContinuedAsNew)
			require.Nil(t, d.Successor.Resume, "a message's run starts at graph entry")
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

// The run that continues for an answer acts as the one that asked, for as long
// as nobody attends it: the owner who answers in person acts as themselves.
func TestLateWakeCheck_TheNextRunKeepsTheIdentityWhileUnattended(t *testing.T) {
	t.Parallel()
	for _, asBot := range []bool{true, false} {
		for _, unattended := range []bool{true, false} {
			input := WorkflowInput{ExecContext: &ExecutionContext{Thread: "t"}, Inputs: map[string]interface{}{InputKeyUnattended: true}}
			if asBot {
				input.Inputs[InputKeyActingIdentity], input.Inputs[InputKeyAutomation] = "app", "nightly"
			}

			next := answerContinuationInput(input, unattended).Inputs

			identity, automation := "", ""
			if asBot && unattended {
				identity, automation = "app", "nightly"
			}
			require.Equal(t, identity, ActingIdentity(next), "bot %v, unattended %v", asBot, unattended)
			require.Equal(t, automation, automationName(next), "bot %v, unattended %v", asBot, unattended)
		}
	}
}
