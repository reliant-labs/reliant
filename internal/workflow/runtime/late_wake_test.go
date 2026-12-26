// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// deliverWakeLikeTemporal puts a thread-wake signal on the workflow's signal
// channel exactly the way the SDK delivers one (HandleSignal → SendAsync): a
// receiver blocked on the channel is handed the value directly, and only
// counts it when it next runs.
func deliverWakeLikeTemporal(ctx workflow.Context, thread string) {
	ch := workflow.GetSignalChannel(ctx, ThreadWakeSignalName).(workflow.Channel)
	ch.SendAsync(ThreadWakeSignal{Thread: thread, Reason: threadwake.ReasonUserMessage})
}

type lateWakeDecision struct {
	CountedBeforeCheck int
	ContinuedAsNew     bool
	SuccessorResume    bool
}

// runLateWakeCheck runs the end-of-run check in a real workflow environment,
// with the real wake handler, after setup has arranged the thread's turns and
// wakes.
func runLateWakeCheck(t *testing.T, setup func(ctx workflow.Context, tracker *ChildWorkflowTracker)) lateWakeDecision {
	t.Helper()
	wf := func(ctx workflow.Context) (lateWakeDecision, error) {
		tracker := &ChildWorkflowTracker{}
		setupThreadWakeHandler(ctx, tracker, "wf")
		// Let the handler reach its blocking Receive, as it long has by the
		// time a run finishes.
		yieldToRunnableCoroutines(ctx)
		setup(ctx, tracker)

		var d lateWakeDecision
		d.CountedBeforeCheck = tracker.threadWakeCount("t")
		input := WorkflowInput{ChatID: "c", ExecContext: &ExecutionContext{Thread: "t"}, Inputs: map[string]interface{}{}}
		err := continueAsNewForLateWake(ctx, input, "t", tracker)
		var contErr *workflow.ContinueAsNewError
		if errors.As(err, &contErr) {
			d.ContinuedAsNew = true
			var next WorkflowInput
			require.NoError(t, converter.GetDefaultDataConverter().FromPayloads(contErr.Input, &next))
			d.SuccessorResume = next.Resume != nil
		}
		return d, nil
	}
	var s temporaltest.WorkflowTestSuite
	env := s.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(wf)
	env.ExecuteWorkflow(wf)
	require.True(t, env.IsWorkflowCompleted())
	var d lateWakeDecision
	require.NoError(t, env.GetWorkflowResult(&d))
	return d
}

// The retried final workflow task after UNHANDLED_COMMAND carries the signal
// in the same batch as the activity the run was awaiting. The SDK hands the
// signal to the blocked wake handler and resumes the root coroutine FIRST, so
// at the moment the end-of-run check runs the wake is delivered but not yet
// counted. The check must still see it — or the run completes a second time,
// and this time the server accepts.
func TestLateWakeCheck_SeesAWakeTheHandlerHasNotCountedYet(t *testing.T) {
	t.Parallel()
	d := runLateWakeCheck(t, func(ctx workflow.Context, tracker *ChildWorkflowTracker) {
		ranAgentLoopOnRoot(tracker, "t")
		tracker.recordTurnStart("t")
		deliverWakeLikeTemporal(ctx, "t")
	})
	require.Zero(t, d.CountedBeforeCheck, "precondition: the handler has not run, so nothing is counted yet")
	require.True(t, d.ContinuedAsNew, "the check must let the handler count the wake and continue as a run for it")
	require.False(t, d.SuccessorResume, "the successor starts at graph entry")
}

// ranAgentLoopOnRoot makes thread the run's root and records that an agent
// loop ran on it, as the root loop of an agent chat does.
func ranAgentLoopOnRoot(tracker *ChildWorkflowTracker, thread string) {
	tracker.rootThread = thread
	release := tracker.registerAgentLoop(thread, "agent_loop")
	release()
}

// A pending message never restarts a workflow (reliant #2394). A graph run's
// root thread runs no agent loop (pr-fix works in a `workflow` node on a
// thread of its own), so a wake on it is input nothing in the run can read.
// Continuing at graph entry re-ran the whole workflow and still left the
// message unread; the run must end instead.
func TestLateWakeCheck_AGraphRunWithNoRootAgentIsNotReRun(t *testing.T) {
	t.Parallel()
	d := runLateWakeCheck(t, func(ctx workflow.Context, tracker *ChildWorkflowTracker) {
		tracker.rootThread = "t"
		// An agent ran in the run, but on a node's thread, not the root's.
		tracker.registerAgentLoop("implement-thread", "implement.agent_loop")()
		tracker.recordTurnStart("t")
		deliverWakeLikeTemporal(ctx, "t")
	})
	require.False(t, d.ContinuedAsNew, "a wake on a root no agent reads must not continue the run at graph entry")
}

// A wake that a turn has since seen is not a reason to go round again.
func TestLateWakeCheck_AWakeTheLastTurnSawCompletes(t *testing.T) {
	t.Parallel()
	d := runLateWakeCheck(t, func(ctx workflow.Context, tracker *ChildWorkflowTracker) {
		deliverWakeLikeTemporal(ctx, "t")
		yieldToRunnableCoroutines(ctx)
		tracker.recordTurnStart("t") // a turn began after it, and read it
	})
	require.False(t, d.ContinuedAsNew)
}

// A thread parked on its background spawns hands off to a successor that
// waits on the relaunched spawns before its first turn. If the thread was
// woken since its last turn — the wake and a ready handoff landing together,
// which the handoff wins — that successor must take its turn first, or the
// user's message waits for a sub-agent to finish.
func TestContinueAsNewWhileParked_AWokenThreadTakesItsTurnFirst(t *testing.T) {
	t.Parallel()
	type decision struct{ Woken, Unwoken bool }
	wf := func(ctx workflow.Context) (decision, error) {
		awaitFirst := func(tracker *ChildWorkflowTracker) bool {
			err := newContinueAsNewError(ctx, WorkflowInput{ChatID: "c", ExecContext: &ExecutionContext{Thread: "t"}}, "agent_loop", 3, tracker, true)
			var contErr *workflow.ContinueAsNewError
			require.True(t, errors.As(err, &contErr))
			var next WorkflowInput
			require.NoError(t, converter.GetDefaultDataConverter().FromPayloads(contErr.Input, &next))
			return next.Resume.AwaitSpawnsFirst
		}
		woken := &ChildWorkflowTracker{}
		woken.recordTurnStart("t")
		woken.notifyThreadWake("t")
		unwoken := &ChildWorkflowTracker{}
		unwoken.notifyThreadWake("t")
		unwoken.recordTurnStart("t")
		return decision{Woken: awaitFirst(woken), Unwoken: awaitFirst(unwoken)}, nil
	}
	var s temporaltest.WorkflowTestSuite
	env := s.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(wf)
	env.ExecuteWorkflow(wf)
	var d decision
	require.NoError(t, env.GetWorkflowResult(&d))
	require.False(t, d.Woken, "a woken thread's successor takes its turn before waiting on its spawns")
	require.True(t, d.Unwoken, "with nothing unread, the successor re-parks on its spawns as before")
}

// deliverAnswerWake rings the doorbell of a question's answer the run must act
// on (ask_question on_answer: continue).
func deliverAnswerWake(ctx workflow.Context, thread string) {
	ch := workflow.GetSignalChannel(ctx, ThreadWakeSignalName).(workflow.Channel)
	ch.SendAsync(ThreadWakeSignal{Thread: thread, Reason: threadwake.ReasonMailbox, ContinuesRun: true})
}

type answerWakeDecision struct {
	ContinuedAsNew bool
	Successor      WorkflowInput
	Drained        []string
}

// runAnswerWakeCheck runs the end-of-run check of an unattended launch run
// after setup, recording the threads whose mailbox it drained.
func runAnswerWakeCheck(
	t *testing.T,
	setup func(ctx workflow.Context, tracker *ChildWorkflowTracker),
	configure func(env *testsuite.TestWorkflowEnvironment),
) answerWakeDecision {
	t.Helper()
	wf := func(ctx workflow.Context) (answerWakeDecision, error) {
		tracker := &ChildWorkflowTracker{rootThread: "t"}
		setupThreadWakeHandler(ctx, tracker, "wf")
		yieldToRunnableCoroutines(ctx)
		setup(ctx, tracker)

		var d answerWakeDecision
		input := WorkflowInput{ChatID: "c", WorkflowName: "graph", ExecContext: &ExecutionContext{Thread: "t"},
			Inputs: map[string]interface{}{InputKeyUnattended: true, InputKeyLaunchRun: true, "model": "m"}}
		var contErr *workflow.ContinueAsNewError
		if errors.As(continueAsNewForLateWake(ctx, input, "t", tracker), &contErr) {
			d.ContinuedAsNew = true
			require.NoError(t, converter.GetDefaultDataConverter().FromPayloads(contErr.Input, &d.Successor))
		}
		return d, nil
	}
	var s temporaltest.WorkflowTestSuite
	env := s.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(wf)
	var drained []string
	env.RegisterActivityWithOptions(func(_ context.Context, in types.DrainAgentMessagesInput) error {
		drained = append(drained, in.Thread)
		return nil
	}, activity.RegisterOptions{Name: "DrainAgentMessages"})
	if configure != nil {
		configure(env)
	}
	env.ExecuteWorkflow(wf)
	require.True(t, env.IsWorkflowCompleted())
	var d answerWakeDecision
	require.NoError(t, env.GetWorkflowResult(&d))
	d.Drained = drained
	return d
}

// A question's answer is acted on by a run of any shape: one with no agent on
// its root thread takes the answer into the transcript and continues as the
// run an answer arriving after it would have started.
func TestLateWakeCheck_AnUnreadAnswerContinuesAGraphRun(t *testing.T) {
	t.Parallel()
	d := runAnswerWakeCheck(t, func(ctx workflow.Context, _ *ChildWorkflowTracker) {
		deliverAnswerWake(ctx, "t")
	}, nil)

	require.True(t, d.ContinuedAsNew)
	require.Equal(t, []string{"t"}, d.Drained)
	require.NotNil(t, d.Successor.ExecContext)
	require.True(t, d.Successor.ExecContext.Continuation, "workflow.continuation is true in the successor")
	require.Equal(t, "t", d.Successor.ExecContext.Thread)
	require.Equal(t, "m", d.Successor.Inputs["model"])
	require.NotContains(t, d.Successor.Inputs, InputKeyUnattended, "a person answered")
	require.NotContains(t, d.Successor.Inputs, InputKeyLaunchRun)
	require.Equal(t, &ResumeInput{RecoveryOnly: true, ResumeAllStopped: true}, d.Successor.Resume)
}

// A turn of an agent loop on the thread is what reads an answer. A loop that
// never calls the model records turns too, and reads nothing.
func TestLateWakeCheck_OnlyAnAgentTurnReadsAnAnswer(t *testing.T) {
	t.Parallel()
	read := runAnswerWakeCheck(t, func(ctx workflow.Context, tracker *ChildWorkflowTracker) {
		deliverAnswerWake(ctx, "t")
		yieldToRunnableCoroutines(ctx)
		release := tracker.registerAgentLoop("t", "agent_loop")
		tracker.recordTurnStart("t")
		release()
	}, nil)
	require.False(t, read.ContinuedAsNew, "the agent's turn answered it")
	require.Empty(t, read.Drained)

	unread := runAnswerWakeCheck(t, func(ctx workflow.Context, tracker *ChildWorkflowTracker) {
		deliverAnswerWake(ctx, "t")
		yieldToRunnableCoroutines(ctx)
		tracker.recordTurnStart("t") // a loop with no call_llm
	}, nil)
	require.True(t, unread.ContinuedAsNew)
}

// A history recorded before the change completes where it did.
func TestLateWakeCheck_HistoryWithoutTheAnswerMarkerCompletes(t *testing.T) {
	t.Parallel()
	d := runAnswerWakeCheck(t, func(ctx workflow.Context, _ *ChildWorkflowTracker) {
		deliverAnswerWake(ctx, "t")
	}, func(env *testsuite.TestWorkflowEnvironment) {
		env.OnGetVersion(answerContinuesRunChangeID, workflow.DefaultVersion, workflow.Version(1)).Return(workflow.DefaultVersion)
	})
	require.False(t, d.ContinuedAsNew)
}

// An answer still unread at a continue-as-new handoff is still owed a turn.
func TestContinueAsNew_CarriesAnUnreadAnswer(t *testing.T) {
	t.Parallel()
	wf := func(ctx workflow.Context) ([]bool, error) {
		owed := func(tracker *ChildWorkflowTracker) bool {
			err := newContinueAsNewError(ctx, WorkflowInput{ChatID: "c", ExecContext: &ExecutionContext{Thread: "t"}}, "agent_loop", 3, tracker, false)
			var contErr *workflow.ContinueAsNewError
			require.True(t, errors.As(err, &contErr))
			var next WorkflowInput
			require.NoError(t, converter.GetDefaultDataConverter().FromPayloads(contErr.Input, &next))
			return next.Resume.AnswerOwed
		}
		unread := &ChildWorkflowTracker{}
		unread.recordThreadWake(ThreadWakeSignal{Thread: "t", ContinuesRun: true})
		return []bool{owed(unread), owed(&ChildWorkflowTracker{})}, nil
	}
	var s temporaltest.WorkflowTestSuite
	env := s.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(wf)
	env.ExecuteWorkflow(wf)
	var got []bool
	require.NoError(t, env.GetWorkflowResult(&got))
	require.Equal(t, []bool{true, false}, got)
}
