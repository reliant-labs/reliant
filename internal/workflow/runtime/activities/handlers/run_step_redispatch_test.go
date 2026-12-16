// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// ovh, 2026-12-15: the daemon's gateway stream dropped mid-command for longer
// than the step's reattach waited (load ~115). The step failed outcome
// unknown, the unattended run resumed itself a minute later, and the new
// dispatch — a new activity, so a new request id — ran every PR check again
// beside the copy still running: 15 duplicate checks. A dispatch that names
// its predecessors (UnsettledRequestIDs) reattaches to the command the
// machine still has, and sends it only once the machine says it has none.

// secondDispatchID is the request id of the step's next dispatch (another
// activity than stepRequestID's).
const secondDispatchID = "runstep-ffeeddccbbaa99887766554433221100"

// runStepDispatch runs attempt number attempt of a dispatch of the run step on
// chatID whose command travels as requestID, naming the earlier dispatches'
// unsettled request ids.
func runStepDispatch(t *testing.T, act *ExecuteRunStepActivity, chatID string, attempt int32, requestID string, unsettled []string) (ExecuteRunStepOutput, error) {
	t.Helper()
	env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivityWithOptions(func(ctx context.Context, in ExecuteRunStepInput) (ExecuteRunStepOutput, error) {
		ctx, release := context.WithCancel(ctx)
		defer release()
		ctx = context.WithValue(ctx, releaseAttemptKey{}, func() { release() })
		return act.execute(ctx, in, attempt, requestID)
	}, activity.RegisterOptions{Name: "RunStepDispatch"})
	val, err := env.ExecuteActivity("RunStepDispatch", ExecuteRunStepInput{
		WorkflowID: "wf-1", ChatID: chatID, StepID: "pcheck", Command: "bash check.sh", UnsettledRequestIDs: unsettled,
	})
	var out ExecuteRunStepOutput
	if err == nil {
		require.NoError(t, val.Get(&out))
	}
	return out, err
}

// The incident end to end at the step: the stream drops mid-command and stays
// down past the reattach, the step fails outcome unknown, the machine comes
// back still running the command, and the step is dispatched again. The new
// dispatch waits for the first command and returns its verdict: one execution.
func TestRunStep_RedispatchAfterADisconnectRunsTheCommandOnce(t *testing.T) {
	t.Parallel()
	machine := newFakeMachine()
	machine.dropOnly = true
	machine.lost = &toolexec.TransportError{Code: toolexec.ErrorCodeDaemonInterrupted,
		Detail: "daemon connection interrupted (the machine did not reconnect within 1m30s)"}
	act, chatID := newRunStepOn(t, machine)

	_, err := runStepDispatch(t, act, chatID, 1, stepRequestID, nil)
	requireNonRetryable(t, err, runStepOutcomeUnknownErrType)
	require.Len(t, machine.ran(), 1, "the first dispatch started the command")

	// The machine reconnects, the command still running; it finishes while
	// the next dispatch waits for it.
	machine.mu.Lock()
	machine.lost = nil
	machine.mu.Unlock()
	time.AfterFunc(50*time.Millisecond, func() {
		machine.finish(stepRequestID, CommandResult{Stdout: "CHECK=pass", ExitCode: 0})
	})
	out, err := runStepDispatch(t, act, chatID, 1, secondDispatchID, []string{stepRequestID})
	require.NoError(t, err)
	assert.Equal(t, "CHECK=pass", out.Stdout, "the first command's own verdict")
	assert.Equal(t, 0, out.ExitCode)
	assert.Equal(t, []string{"bash check.sh"}, machine.ran(), "the command ran once")
}

// The other answers a machine can give about an earlier dispatch's command.
func TestRunStep_RedispatchSendsOnlyWhatTheMachineDoesNotHave(t *testing.T) {
	t.Parallel()
	fresh := CommandResult{Stdout: "ran", ExitCode: 0}
	for _, tc := range []struct {
		name  string
		setup func(m *fakeMachine)
		// unsettled is the dispatch's UnsettledRequestIDs (default: the
		// first dispatch's).
		unsettled []string
		want      CommandResult
		// wantRuns is how many times the command ran in all.
		wantRuns    int
		wantErrType string
	}{
		{
			name: "it finished while the step was paused: its held result",
			setup: func(m *fakeMachine) {
				m.finish(stepRequestID, CommandResult{Stdout: "FAIL", ExitCode: 1})
			},
			want: CommandResult{Stdout: "FAIL", ExitCode: 1}, wantRuns: 1,
		},
		{
			name: "the newest dispatch never ran it, an older one still does",
			setup: func(m *fakeMachine) {
				m.finish(stepRequestID, CommandResult{Stdout: "older", ExitCode: 0})
			},
			unsettled: []string{"runstep-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", stepRequestID},
			want:      CommandResult{Stdout: "older", ExitCode: 0}, wantRuns: 1,
		},
		{
			name:  "the machine restarted and does not know it: it runs again",
			setup: func(m *fakeMachine) { m.forgets = true },
			want:  fresh, wantRuns: 2,
		},
		{
			name: "the machine reports a restart interrupted it: it runs again",
			setup: func(m *fakeMachine) {
				m.lost = &toolexec.TransportError{Code: toolexec.ErrorCodeDaemonRestarted, Detail: "interrupted by a daemon restart"}
			},
			want: fresh, wantRuns: 2,
		},
		{
			name:        "the machine cannot be asked: never run beside it",
			setup:       func(m *fakeMachine) { m.undetermined = true },
			wantRuns:    1,
			wantErrType: runStepOutcomeUnknownErrType,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			machine := newFakeMachine()
			machine.dropOnly = true
			machine.lost = &toolexec.TransportError{Code: toolexec.ErrorCodeDaemonInterrupted, Detail: "daemon connection interrupted"}
			act, chatID := newRunStepOn(t, machine)
			clock := newFakeClock()
			wait := defaultMachineWait()
			wait.now, wait.sleep = clock.Now, clock.Sleep
			act.machineWait = wait

			_, err := runStepDispatch(t, act, chatID, 1, stepRequestID, nil)
			requireNonRetryable(t, err, runStepOutcomeUnknownErrType)

			machine.mu.Lock()
			machine.lost = nil
			machine.answer = &fresh
			machine.mu.Unlock()
			tc.setup(machine)
			unsettled := tc.unsettled
			if unsettled == nil {
				unsettled = []string{stepRequestID}
			}
			out, err := runStepDispatch(t, act, chatID, 1, secondDispatchID, unsettled)

			assert.Len(t, machine.ran(), tc.wantRuns)
			if tc.wantErrType != "" {
				requireNonRetryable(t, err, tc.wantErrType)
				assert.Contains(t, err.Error(), "not run again beside a copy that may still be running")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want.Stdout, out.Stdout)
			assert.Equal(t, tc.want.ExitCode, out.ExitCode)
			if tc.wantRuns == 2 {
				machine.mu.Lock()
				assert.Equal(t, secondDispatchID, machine.ids[1], "a command sent again goes under the new dispatch's own id")
				machine.mu.Unlock()
			}
		})
	}
}

// A retry of the dispatch that reattached (its worker released mid-wait) looks
// for its own command, then for the earlier dispatches': the command still
// runs once.
func TestRunStep_RetryOfARedispatchFindsTheEarlierCommand(t *testing.T) {
	t.Parallel()
	machine := newFakeMachine()
	act, chatID := newRunStepOn(t, machine)

	_, err := runStepDispatch(t, act, chatID, 1, stepRequestID, nil)
	require.Error(t, err, "the first dispatch's worker went away")

	machine.finish(stepRequestID, CommandResult{Stdout: "deployed", ExitCode: 0})
	out, err := runStepDispatch(t, act, chatID, 2, secondDispatchID, []string{stepRequestID})
	require.NoError(t, err)
	assert.Equal(t, "deployed", out.Stdout)
	assert.Len(t, machine.ran(), 1)
}

// A machine reached through an executor that cannot reattach (an old router or
// daemon, a test override) runs the re-dispatched step as before.
func TestRunStep_RedispatchWithoutReattachRunsAsBefore(t *testing.T) {
	t.Parallel()
	mock := &mockRunExecutor{responses: []mockRunResponse{{stdout: "ran"}}}
	act, chatID := newRunStepOn(t, mock)

	out, err := runStepDispatch(t, act, chatID, 1, secondDispatchID, []string{stepRequestID})
	require.NoError(t, err)
	assert.Equal(t, "ran", out.Stdout)
	assert.Len(t, mock.calls, 1)
}

// [B1] The first dispatch started the command; every dispatch after it only
// reattached to it and never sent its own, and there have been more of them
// than any bound. The command is still found and still runs once.
func TestRunStep_RedispatchFindsTheFirstCommandBehindManyThatNeverRan(t *testing.T) {
	t.Parallel()
	machine := newFakeMachine()
	machine.dropOnly = true
	machine.lost = &toolexec.TransportError{Code: toolexec.ErrorCodeDaemonInterrupted, Detail: "daemon connection interrupted"}
	act, chatID := newRunStepOn(t, machine)
	_, err := runStepDispatch(t, act, chatID, 1, stepRequestID, nil)
	requireNonRetryable(t, err, runStepOutcomeUnknownErrType)

	unsettled := make([]string, 0, 11)
	for i := 0; i < 10; i++ {
		unsettled = append(unsettled, fmt.Sprintf("runstep-%032x", i+1)) // reattached only: never sent
	}
	unsettled = append(unsettled, stepRequestID)
	machine.mu.Lock()
	machine.lost = nil
	machine.mu.Unlock()
	machine.finish(stepRequestID, CommandResult{Stdout: "CHECK=pass", ExitCode: 0})

	out, err := runStepDispatch(t, act, chatID, 1, secondDispatchID, unsettled)
	require.NoError(t, err)
	assert.Equal(t, "CHECK=pass", out.Stdout)
	assert.Len(t, machine.ran(), 1, "the command ran once")
}

// stopRecorder records the stops a run step pushes; onStop, when set, is what
// the machine does with one.
type stopRecorder struct {
	mu     sync.Mutex
	ids    []string
	onStop func(requestID string)
}

func (r *stopRecorder) SendToolExecutionCancel(_ context.Context, _, requestID, _ string) error {
	r.mu.Lock()
	r.ids = append(r.ids, requestID)
	onStop := r.onStop
	r.mu.Unlock()
	if onStop != nil {
		onStop(requestID)
	}
	return nil
}

func (r *stopRecorder) stopped() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.ids...)
}

// [B2] The run is cancelled (or paused) while a dispatch is still asking a
// machine that cannot answer whether the first dispatch's command runs. The
// stop goes to that command — not only to the dispatch's own, never-sent one —
// on the first attempt and on a retry, and the attempt ends as the stop, not
// as a refusal or a verdict.
func TestRunStep_CancelWhileUndeterminedStopsTheEarlierCommand(t *testing.T) {
	t.Parallel()
	for _, attempt := range []int32{1, 2} {
		t.Run(fmt.Sprintf("attempt %d", attempt), func(t *testing.T) {
			t.Parallel()
			machine := newFakeMachine()
			machine.dropOnly = true
			machine.lost = &toolexec.TransportError{Code: toolexec.ErrorCodeDaemonInterrupted, Detail: "daemon connection interrupted"}
			act, chatID := newRunStepOn(t, machine)
			_, err := runStepDispatch(t, act, chatID, 1, stepRequestID, nil)
			requireNonRetryable(t, err, runStepOutcomeUnknownErrType)

			machine.mu.Lock()
			machine.lost, machine.undetermined = nil, true
			machine.mu.Unlock()
			stops := &stopRecorder{}
			act.stopper = stops
			var cancelRun func()
			wait := shortMachineWait()
			wait.sleep = func(ctx context.Context, _ time.Duration) error {
				cancelRun() // the run is cancelled while the machine does not answer
				<-ctx.Done()
				return ctx.Err()
			}
			act.machineWait = wait

			env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
			var got error
			env.RegisterActivityWithOptions(func(ctx context.Context, in ExecuteRunStepInput) (ExecuteRunStepOutput, error) {
				ctx, stop := context.WithCancelCause(ctx)
				defer stop(nil)
				cancelRun = func() { stop(temporal.NewCanceledError()) }
				out, err := act.execute(ctx, in, attempt, secondDispatchID)
				got = err
				return out, err
			}, activity.RegisterOptions{Name: "RunStepCancelled"})
			_, err = env.ExecuteActivity("RunStepCancelled", ExecuteRunStepInput{WorkflowID: "wf-1", ChatID: chatID, StepID: "pcheck",
				Command: "bash check.sh", UnsettledRequestIDs: []string{stepRequestID}})
			require.Error(t, err)

			assert.True(t, temporal.IsCanceledError(got), "the attempt ends as the cancel: %v", got)
			assert.Contains(t, stops.stopped(), stepRequestID, "the earlier dispatch's command is told to stop")
			assert.Len(t, machine.ran(), 1, "and nothing else ran")
		})
	}
}

// After a pause the workflow hands the next dispatch the commands it was told
// to stop (StoppedRequestIDs). The dispatch stops each again and waits for it
// to end before it runs the step afresh: never two at once. A machine that
// cannot say one has ended runs nothing.
func TestRunStep_DispatchAfterAPauseWaitsForTheStoppedCommandToEnd(t *testing.T) {
	t.Parallel()
	fresh := CommandResult{Stdout: "ran", ExitCode: 0}

	t.Run("the stop takes: it ends, then the step runs afresh", func(t *testing.T) {
		t.Parallel()
		machine := newFakeMachine()
		machine.dropOnly = true
		act, chatID := newRunStepOn(t, machine)
		machine.lost = &toolexec.TransportError{Code: toolexec.ErrorCodeDaemonInterrupted, Detail: "daemon connection interrupted"}
		_, _ = runStepDispatch(t, act, chatID, 1, stepRequestID, nil) // paused; its stop push was lost: still running
		machine.mu.Lock()
		machine.lost, machine.answer = nil, &fresh
		machine.mu.Unlock()
		stops := &stopRecorder{onStop: func(id string) {
			if id == stepRequestID {
				machine.finish(id, CommandResult{Stderr: "terminated", ExitCode: 143})
			}
		}}
		act.stopper = stops

		out, err := runStepDispatchStopped(t, act, chatID, secondDispatchID, []string{stepRequestID})
		require.NoError(t, err)
		assert.Equal(t, "ran", out.Stdout, "the step's verdict is its fresh run, not the stopped command's")
		assert.Equal(t, []string{stepRequestID}, stops.stopped())
		assert.Len(t, machine.ran(), 2)
	})

	t.Run("the machine cannot say: nothing runs", func(t *testing.T) {
		t.Parallel()
		machine := newFakeMachine()
		machine.dropOnly = true
		act, chatID := newRunStepOn(t, machine)
		machine.lost = &toolexec.TransportError{Code: toolexec.ErrorCodeDaemonInterrupted, Detail: "daemon connection interrupted"}
		_, _ = runStepDispatch(t, act, chatID, 1, stepRequestID, nil)
		machine.mu.Lock()
		machine.lost, machine.undetermined, machine.answer = nil, true, &fresh
		machine.mu.Unlock()
		clock := newFakeClock()
		wait := defaultMachineWait()
		wait.now, wait.sleep = clock.Now, clock.Sleep
		act.machineWait = wait

		_, err := runStepDispatchStopped(t, act, chatID, secondDispatchID, []string{stepRequestID})
		requireNonRetryable(t, err, runStepOutcomeUnknownErrType)
		assert.Len(t, machine.ran(), 1)
	})
}

// runStepDispatchStopped is a first attempt of a dispatch handed stopped.
func runStepDispatchStopped(t *testing.T, act *ExecuteRunStepActivity, chatID, requestID string, stopped []string) (ExecuteRunStepOutput, error) {
	t.Helper()
	env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivityWithOptions(func(ctx context.Context, in ExecuteRunStepInput) (ExecuteRunStepOutput, error) {
		return act.execute(ctx, in, 1, requestID)
	}, activity.RegisterOptions{Name: "RunStepDispatchStopped"})
	val, err := env.ExecuteActivity("RunStepDispatchStopped", ExecuteRunStepInput{
		WorkflowID: "wf-1", ChatID: chatID, StepID: "pcheck", Command: "bash check.sh", StoppedRequestIDs: stopped,
	})
	var out ExecuteRunStepOutput
	if err == nil {
		require.NoError(t, val.Get(&out))
	}
	return out, err
}
