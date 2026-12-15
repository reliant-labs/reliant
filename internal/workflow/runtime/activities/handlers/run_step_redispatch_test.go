// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"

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
