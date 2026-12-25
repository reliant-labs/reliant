// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/rowreads"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// Every reliant-temporal-worker rollout releases the run steps in flight 5s
// into its drain, and Temporal retries them on another worker. The retry
// reattaches to the command the first attempt started — still running, or
// finished with its result held — and returns ITS output and exit status. It
// never runs the command again: when the machine cannot vouch for the command
// the retry is refused, as before (rc.4, 2026-11-06 18:51:25).

// fakeMachine is a machine's side of run-step commands: each command it was
// sent, under which request id, and what became of it. It implements
// RunReattacher the way RemoteRunExecutor over a current daemon does.
type fakeMachine struct {
	mu       sync.Mutex
	runs     []string // the commands it ran, in order
	ids      []string // the request id each run came under
	commands map[string]*fakeCommand
	// lost makes an attached wait end without the result (the daemon went
	// away for good meanwhile).
	lost error
	// dropOnly makes a send lose only its transport: the attempt that sent
	// it stays live (a round trip that broke), instead of being released.
	dropOnly bool
	// finishOnSend, when set, is the result of a command that finishes
	// while its transport is down: it is held before anyone reattaches.
	finishOnSend *CommandResult
	// forgets makes the machine not know any command (it restarted, or is
	// too old to answer tool.status).
	forgets bool
	// undetermined makes the machine unaskable: a reattach can learn nothing
	// about any command (toolexec.ErrReattachUndetermined).
	undetermined bool
	// answer, when set, is the result of a command sent from then on: it
	// runs and answers over a healthy transport.
	answer *CommandResult
}

// releaseAttemptKey carries, on a test attempt's ctx, the func that releases
// the attempt the way a draining worker does (a plain cancel).
type releaseAttemptKey struct{}

type fakeCommand struct {
	done   chan struct{}
	result CommandResult
}

func newFakeMachine() *fakeMachine {
	return &fakeMachine{commands: map[string]*fakeCommand{}}
}

// ExecuteCommand starts command, and no result comes back: by default the
// attempt that sent it goes away (the worker was released by its drain);
// with dropOnly only the transport does.
func (m *fakeMachine) ExecuteCommand(ctx context.Context, command, _ string, _ int, _ map[string]string) (CommandResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := runRequestIDFrom(ctx)
	m.runs = append(m.runs, command)
	m.ids = append(m.ids, id)
	if m.answer != nil {
		return *m.answer, nil
	}
	if id != "" {
		c := &fakeCommand{done: make(chan struct{})}
		if m.finishOnSend != nil {
			c.result = *m.finishOnSend
			close(c.done)
		}
		m.commands[id] = c
	}
	detail := "daemon connection interrupted (the machine did not reconnect within 1m0s)"
	code := toolexec.ErrorCodeDaemonInterrupted
	if !m.dropOnly {
		if release, ok := ctx.Value(releaseAttemptKey{}).(func()); ok {
			release()
		}
		detail, code = "tool request via NATS failed: context canceled", toolexec.ErrorCodeDaemonUnreached
	}
	return CommandResult{ExitCode: -1}, &toolexec.TransportError{Code: code, Command: command, Detail: detail}
}

func (m *fakeMachine) ReattachCommand(ctx context.Context, requestID string, _ int) (CommandResult, bool, error) {
	m.mu.Lock()
	c, ok := m.commands[requestID]
	lost := m.lost
	forgets := m.forgets
	undetermined := m.undetermined
	m.mu.Unlock()
	if undetermined {
		return CommandResult{ExitCode: -1}, false, fmt.Errorf("tool execution failed: %w: the machine did not answer in time", toolexec.ErrReattachUndetermined)
	}
	if !ok || forgets {
		return CommandResult{}, false, nil
	}
	if lost != nil {
		return CommandResult{ExitCode: -1}, true, lost
	}
	select {
	case <-c.done:
		return c.result, true, nil
	case <-ctx.Done():
		return CommandResult{ExitCode: -1}, true, ctx.Err()
	}
}

// finish ends the command sent as requestID with result.
func (m *fakeMachine) finish(requestID string, result CommandResult) {
	m.mu.Lock()
	c := m.commands[requestID]
	m.mu.Unlock()
	c.result = result
	close(c.done)
}

func (m *fakeMachine) ran() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.runs...)
}

// runStepAttempt runs attempt number attempt of the run step on chatID over
// executor, its command travelling as requestID.
func runStepAttempt(t *testing.T, act *ExecuteRunStepActivity, chatID string, attempt int32, requestID string) (ExecuteRunStepOutput, error) {
	t.Helper()
	env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivityWithOptions(func(ctx context.Context, in ExecuteRunStepInput) (ExecuteRunStepOutput, error) {
		// The ActivityWrapper releases an attempt on worker stop with a
		// plain cancel; the fake machine pulls this trigger.
		ctx, release := context.WithCancel(ctx)
		defer release()
		ctx = context.WithValue(ctx, releaseAttemptKey{}, func() { release() })
		return act.execute(ctx, in, attempt, requestID)
	}, activity.RegisterOptions{Name: "RunStepAttempt"})
	val, err := env.ExecuteActivity("RunStepAttempt", ExecuteRunStepInput{
		WorkflowID: "wf-1", ChatID: chatID, StepID: "gate", Command: "task ci",
	})
	var out ExecuteRunStepOutput
	if err == nil {
		require.NoError(t, val.Get(&out))
	}
	return out, err
}

func newRunStepOn(t *testing.T, executor RunExecutor) (*ExecuteRunStepActivity, string) {
	t.Helper()
	repo := setupTestRepo(t)
	return NewExecuteRunStepActivity(rowreads.WithRepo(repo), workspaceRowsOf(repo), nil, executor), createTestChat(t, repo)
}

const stepRequestID = "runstep-00112233445566778899aabbccddeeff"

// The command is still running when the retry comes up: the retry waits for
// it and the step's verdict is that command's.
func TestRunStep_RetryReattachesToTheRunningCommand(t *testing.T) {
	t.Parallel()
	machine := newFakeMachine()
	act, chatID := newRunStepOn(t, machine)

	_, err := runStepAttempt(t, act, chatID, 1, stepRequestID)
	require.Error(t, err, "the first attempt's worker went away")

	time.AfterFunc(50*time.Millisecond, func() {
		machine.finish(stepRequestID, CommandResult{Stdout: "ok  ./...", ExitCode: 0})
	})
	out, err := runStepAttempt(t, act, chatID, 2, stepRequestID)
	require.NoError(t, err)
	assert.Equal(t, "ok  ./...", out.Stdout)
	assert.Equal(t, 0, out.ExitCode)
	assert.Equal(t, []string{"task ci"}, machine.ran(), "the command ran once: the retry never sent it")
}

// The command finished before the retry came up: its real output and exit
// status are the step's — a failing command fails the step as it would have.
func TestRunStep_RetryReattachesToAFinishedCommand(t *testing.T) {
	t.Parallel()
	machine := newFakeMachine()
	act, chatID := newRunStepOn(t, machine)

	_, _ = runStepAttempt(t, act, chatID, 1, stepRequestID)
	machine.finish(stepRequestID, CommandResult{Stdout: "FAIL internal/x", Stderr: "exit status 1", ExitCode: 1})

	out, err := runStepAttempt(t, act, chatID, 2, stepRequestID)
	require.NoError(t, err, "a command's own failure is a verdict, not an activity error")
	assert.Equal(t, 1, out.ExitCode)
	assert.Equal(t, "FAIL internal/x", out.Stdout)
	assert.Equal(t, "exit status 1", out.Stderr)
	assert.Equal(t, "FAIL internal/x\nexit status 1", out.Output)
	assert.Len(t, machine.ran(), 1)
}

// A retry whose machine does not know the command — it restarted, or never
// got it — is refused exactly as before, and runs nothing.
func TestRunStep_RetryOfAnUnknownCommandIsRefused(t *testing.T) {
	t.Parallel()
	machine := newFakeMachine()
	act, chatID := newRunStepOn(t, machine)

	out, err := runStepAttempt(t, act, chatID, 2, stepRequestID)
	requireNonRetryable(t, err, runStepRetryRefusedErrType)
	assert.Contains(t, err.Error(), "refusing to re-execute it")
	assert.Empty(t, out.Stdout)
	assert.Empty(t, machine.ran(), "a command that may have run is never run again")
}

// An executor that cannot reattach — a daemon or router from before reattach,
// or a test override — refuses the retry as before, and runs nothing.
func TestRunStep_RetryWithoutReattachIsRefused(t *testing.T) {
	t.Parallel()

	t.Run("run executor without reattach", func(t *testing.T) {
		t.Parallel()
		mock := &mockRunExecutor{responses: []mockRunResponse{{stdout: "ran again"}}}
		act, chatID := newRunStepOn(t, mock)
		_, err := runStepAttempt(t, act, chatID, 2, stepRequestID)
		requireNonRetryable(t, err, runStepRetryRefusedErrType)
		assert.Empty(t, mock.calls)
	})

	t.Run("tool executor without reattach", func(t *testing.T) {
		t.Parallel()
		tools := &recordingToolExecutor{}
		repo := setupTestRepo(t)
		act := NewExecuteRunStepActivity(rowreads.WithRepo(repo), workspaceRowsOf(repo), tools, nil)
		_, err := runStepAttempt(t, act, createTestChat(t, repo), 2, stepRequestID)
		requireNonRetryable(t, err, runStepRetryRefusedErrType)
		assert.Empty(t, tools.requests(), "nothing is sent to the machine")
	})
}

// Attached, and the wait then ends without the result: the outcome is
// unknown, the step fails without a retry, and the command is not sent.
func TestRunStep_ReattachedWaitThatEndsWithoutAResultIsNotRetried(t *testing.T) {
	t.Parallel()
	machine := newFakeMachine()
	act, chatID := newRunStepOn(t, machine)
	_, _ = runStepAttempt(t, act, chatID, 1, stepRequestID)
	machine.lost = &toolexec.TransportError{Code: toolexec.ErrorCodeDaemonInterrupted, Detail: "the machine no longer knows the request"}

	_, err := runStepAttempt(t, act, chatID, 2, stepRequestID)
	requireNonRetryable(t, err, runStepOutcomeUnknownErrType)
	assert.Len(t, machine.ran(), 1)
}

// The machine restarted while the command ran, and answers the reattach with
// its own "interrupted by a daemon restart" result: the command's effects are
// unknown, so the step pauses (outcome unknown) rather than record a verdict,
// and nothing is sent again.
func TestRunStep_ReattachToADaemonRestartResultIsOutcomeUnknown(t *testing.T) {
	t.Parallel()
	tools := &reattachingToolExecutor{attached: true, result: &toolexec.ToolResult{IsError: true,
		ErrorCode: toolexec.ErrorCodeDaemonRestarted, Content: "interrupted by a daemon restart"}}
	repo := setupTestRepo(t)
	act := NewExecuteRunStepActivity(rowreads.WithRepo(repo), workspaceRowsOf(repo), tools, nil)

	out, err := runStepAttempt(t, act, createTestChat(t, repo), 2, stepRequestID)
	requireNonRetryable(t, err, runStepOutcomeUnknownErrType)
	assert.Zero(t, out.ExitCode)
	require.NotNil(t, tools.req, "the retry reattached")
	assert.Equal(t, stepRequestID, tools.req.RequestID)
	assert.Empty(t, tools.requests(), "nothing is sent to the machine")
}

// A transport that drops under a live attempt does not end the step: the
// attempt asks the machine about the command it sent, by its request id, and
// the step's verdict is that command's. A machine that cannot vouch for it —
// it restarted, or it is too old to be asked — leaves today's verdict: outcome
// unknown, not retried. Nothing is ever sent twice.
func TestRunStep_TransportDropReattachesWithinTheAttempt(t *testing.T) {
	t.Parallel()
	finished := CommandResult{Stdout: "rolled out prod", Stderr: "warn: slow", ExitCode: 3}
	cases := []struct {
		name string
		// setup configures the machine before the attempt sends.
		setup func(m *fakeMachine)
		// finishLater, when set, ends the command after the drop, while the
		// attempt waits.
		finishLater *CommandResult
		// want is the step's verdict; wantErrType, when set, its failure.
		want        CommandResult
		wantErrType string
	}{
		{
			name:        "command still running when the transport drops",
			setup:       func(m *fakeMachine) { m.dropOnly = true },
			finishLater: &finished,
			want:        finished,
		},
		{
			name: "command finished while the transport was down",
			setup: func(m *fakeMachine) {
				m.dropOnly = true
				m.finishOnSend = &finished
			},
			want: finished,
		},
		{
			name: "machine restarted or too old to answer tool.status",
			setup: func(m *fakeMachine) {
				m.dropOnly = true
				m.forgets = true
			},
			wantErrType: runStepOutcomeUnknownErrType,
		},
		{
			name: "reattached, then the machine went away for good",
			setup: func(m *fakeMachine) {
				m.dropOnly = true
				m.lost = &toolexec.TransportError{Code: toolexec.ErrorCodeDaemonInterrupted, Detail: "the machine no longer knows the request"}
			},
			wantErrType: runStepOutcomeUnknownErrType,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			machine := newFakeMachine()
			tc.setup(machine)
			act, chatID := newRunStepOn(t, machine)
			if tc.finishLater != nil {
				result := *tc.finishLater
				go func() {
					for {
						machine.mu.Lock()
						_, sent := machine.commands[stepRequestID]
						machine.mu.Unlock()
						if sent {
							machine.finish(stepRequestID, result)
							return
						}
						time.Sleep(5 * time.Millisecond)
					}
				}()
			}

			out, err := runStepAttempt(t, act, chatID, 1, stepRequestID)

			assert.Len(t, machine.ran(), 1, "the command is never sent again")
			if tc.wantErrType != "" {
				requireNonRetryable(t, err, tc.wantErrType)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want.Stdout, out.Stdout)
			assert.Equal(t, tc.want.Stderr, out.Stderr)
			assert.Equal(t, tc.want.ExitCode, out.ExitCode, "the command's real exit code, not a synthetic one")
		})
	}
}

// An executor that cannot reattach — a daemon or router from before
// tool.status — keeps today's verdict for a dropped transport.
func TestRunStep_TransportDropWithoutReattachIsOutcomeUnknown(t *testing.T) {
	t.Parallel()
	mock := &mockRunExecutor{responses: []mockRunResponse{{exitCode: -1, err: &toolexec.TransportError{
		Code: toolexec.ErrorCodeDaemonInterrupted, Command: "task ci", Detail: "daemon connection interrupted"}}}}
	act, chatID := newRunStepOn(t, mock)

	_, err := runStepAttempt(t, act, chatID, 1, stepRequestID)
	requireNonRetryable(t, err, runStepOutcomeUnknownErrType)
	assert.Len(t, mock.calls, 1)
}

// The worker running a step stops (a rollout drains it — on 2026-11-19 the
// rollout rc-train's own `deploy` step started): the attempt fails
// RETRYABLY, saying the command keeps running, and the retry reattaches to
// it. A step the server told to stop is not released: its failure stays
// final.
func TestRunStep_ReleasedAttemptIsRetriedNotFinal(t *testing.T) {
	t.Parallel()
	machine := newFakeMachine()
	act, chatID := newRunStepOn(t, machine)

	_, err := runStepAttempt(t, act, chatID, 1, stepRequestID)
	require.Error(t, err)
	var appErr *temporal.ApplicationError
	require.ErrorAs(t, err, &appErr)
	assert.Equal(t, runStepReleasedErrType, appErr.Type())
	assert.False(t, appErr.NonRetryable(), "the retry reattaches; it must be allowed to run")
	assert.Contains(t, err.Error(), "the retry reattaches")

	machine.finish(stepRequestID, CommandResult{Stdout: "deployed", ExitCode: 0})
	out, err := runStepAttempt(t, act, chatID, 2, stepRequestID)
	require.NoError(t, err)
	assert.Equal(t, "deployed", out.Stdout)
	assert.Len(t, machine.ran(), 1)
}

func TestAttemptReleased(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		cause    error // nil: the context is live
		released bool
	}{
		{name: "live"},
		{name: "worker stopping (plain cancel)", cause: context.Canceled, released: true},
		{name: "heartbeat RPC failed", cause: errors.New("rpc deadline"), released: true},
		{name: "attempt the server timed out", cause: serviceerror.NewNotFound("activity not found"), released: true},
		{name: "server cancel", cause: temporal.NewCanceledError()},
		{name: "paused", cause: activity.ErrActivityPaused},
		{name: "reset", cause: activity.ErrActivityReset},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			if tc.cause != nil {
				cancel(tc.cause)
			}
			child, stop := context.WithCancel(ctx)
			defer stop()
			assert.Equal(t, tc.released, attemptReleased(child))
		})
	}
	deadline, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	assert.False(t, attemptReleased(deadline), "the step's own timeout is not a release")
}

// The step's command travels under its request id; the log-file write after
// it is another command and carries none.
func TestRunStep_CommandCarriesTheStepsRequestID(t *testing.T) {
	t.Parallel()
	ids := &requestIDRecorder{}
	repo := setupTestRepo(t)
	act := NewExecuteRunStepActivity(rowreads.WithRepo(repo), workspaceRowsOf(repo), nil, ids)
	env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivityWithOptions(func(ctx context.Context, in ExecuteRunStepInput) (ExecuteRunStepOutput, error) {
		return act.execute(ctx, in, 1, stepRequestID)
	}, activity.RegisterOptions{Name: "RunStepAttempt"})
	_, err := env.ExecuteActivity("RunStepAttempt", ExecuteRunStepInput{
		WorkflowID: "wf-1", ChatID: createTestChat(t, repo), StepID: "gate", Command: "task ci", LogFile: "/tmp/gate.log",
	})
	require.NoError(t, err)
	assert.Equal(t, []string{stepRequestID, ""}, ids.ids)
}

type requestIDRecorder struct{ ids []string }

func (r *requestIDRecorder) ExecuteCommand(ctx context.Context, _, _ string, _ int, _ map[string]string) (CommandResult, error) {
	r.ids = append(r.ids, runRequestIDFrom(ctx))
	return CommandResult{Stdout: "ok"}, nil
}

// One scheduled activity has one request id on every attempt, and no other
// activity shares it.
func TestRunStepRequestID_IsStablePerActivityAndUniqueAcrossThem(t *testing.T) {
	t.Parallel()
	info := func(workflowID, runID, activityID string) activity.Info {
		return activity.Info{WorkflowExecution: workflow.Execution{ID: workflowID, RunID: runID}, ActivityID: activityID}
	}
	base := runStepRequestID(info("wf", "run-1", "7"))
	assert.Regexp(t, `^runstep-[0-9a-f]{32}$`, base)

	retry := info("wf", "run-1", "7")
	retry.Attempt = 3
	assert.Equal(t, base, runStepRequestID(retry), "an attempt does not change it")
	for _, other := range []activity.Info{info("wf", "run-1", "8"), info("wf", "run-2", "7"), info("wf2", "run-1", "7")} {
		assert.NotEqual(t, base, runStepRequestID(other))
	}
}

// RemoteRunExecutor.ReattachCommand asks for the step's request id on the
// step's machine and maps the reattached result as ExecuteCommand maps one.
func TestRemoteRunExecutor_ReattachCommand(t *testing.T) {
	t.Parallel()
	tools := &reattachingToolExecutor{result: &toolexec.ToolResult{Success: true,
		Content: `{"stdout":"built","stderr":"warn","exit_code":2}`}, attached: true}
	exec := NewRemoteRunExecutor(tools)
	exec.SetContext(RunExecutorContext{UserID: "u-1", ChatID: "c-1", DaemonSelector: &toolexec.DaemonSelector{ID: "d-1"}})

	result, attached, err := exec.ReattachCommand(context.Background(), stepRequestID, 60_000)
	require.NoError(t, err)
	require.True(t, attached)
	assert.Equal(t, CommandResult{Stdout: "built", Stderr: "warn", ExitCode: 2}, result)
	require.NotNil(t, tools.req)
	assert.Equal(t, stepRequestID, tools.req.RequestID)
	assert.Equal(t, "d-1", tools.req.DaemonSelector.ID)
	assert.Equal(t, "u-1", tools.req.UserID)
	assert.True(t, tools.req.RunStep)

	tools.result = &toolexec.ToolResult{IsError: true, ErrorCode: toolexec.ErrorCodeDaemonInterrupted, Content: "lost"}
	_, attached, err = exec.ReattachCommand(context.Background(), stepRequestID, 60_000)
	assert.True(t, attached)
	var transportErr *toolexec.TransportError
	require.ErrorAs(t, err, &transportErr, "a lost reattached call is a transport failure, never a verdict")

	tools.attached, tools.result = false, nil
	_, attached, err = exec.ReattachCommand(context.Background(), stepRequestID, 60_000)
	require.NoError(t, err)
	assert.False(t, attached)
}

type reattachingToolExecutor struct {
	recordingToolExecutor
	req      *toolexec.ToolRequest
	result   *toolexec.ToolResult
	attached bool
}

func (e *reattachingToolExecutor) ReattachTool(_ context.Context, req *toolexec.ToolRequest) (*toolexec.ToolResult, bool, error) {
	e.req = req
	return e.result, e.attached, nil
}

// recordingToolExecutor is a ToolExecutor that cannot reattach and records
// what it is asked to run.
type recordingToolExecutor struct {
	mu   sync.Mutex
	reqs []*toolexec.ToolRequest
}

func (e *recordingToolExecutor) ExecuteTool(_ context.Context, req *toolexec.ToolRequest) (*toolexec.ToolResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.reqs = append(e.reqs, req)
	return &toolexec.ToolResult{Success: true, Content: `{"stdout":"ran again","exit_code":0}`}, nil
}

func (e *recordingToolExecutor) Close() error { return nil }

func (e *recordingToolExecutor) requests() []*toolexec.ToolRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]*toolexec.ToolRequest(nil), e.reqs...)
}

type stopAttemptKey struct{}

// stopDuringReattach is a machine whose reattach wait is cut short by the step
// being told to stop, and which then reports the canceled wait as a transport
// error, as the real router does.
type stopDuringReattach struct{}

func (stopDuringReattach) ExecuteCommand(context.Context, string, string, int, map[string]string) (CommandResult, error) {
	return CommandResult{}, errors.New("a retry never runs the command again")
}

func (stopDuringReattach) ReattachCommand(ctx context.Context, _ string, _ int) (CommandResult, bool, error) {
	ctx.Value(stopAttemptKey{}).(func())()
	<-ctx.Done()
	return CommandResult{ExitCode: -1}, true, &toolexec.TransportError{Code: toolexec.ErrorCodeDaemonUnreached, Detail: "tool status wait: context canceled"}
}

// A step stopped while a retry waits on its reattached command ends as that
// stop, not as a final outcome-unknown transport failure.
func TestRunStep_StopDuringReattachIsAStopNotOutcomeUnknown(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		cause error
	}{
		{name: "server cancel", cause: temporal.NewCanceledError()},
		{name: "paused", cause: activity.ErrActivityPaused},
		{name: "reset", cause: activity.ErrActivityReset},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			act, chatID := newRunStepOn(t, stopDuringReattach{})
			env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
			var got error
			env.RegisterActivityWithOptions(func(ctx context.Context, in ExecuteRunStepInput) (ExecuteRunStepOutput, error) {
				ctx, stop := context.WithCancelCause(ctx)
				defer stop(nil)
				ctx = context.WithValue(ctx, stopAttemptKey{}, func() { stop(tc.cause) })
				out, err := act.execute(ctx, in, 2, stepRequestID)
				got = err
				return out, err
			}, activity.RegisterOptions{Name: "RunStepStopped"})
			_, err := env.ExecuteActivity("RunStepStopped", ExecuteRunStepInput{WorkflowID: "wf-1", ChatID: chatID, StepID: "gate", Command: "task ci"})
			require.Error(t, err)
			require.ErrorIs(t, got, tc.cause, "the activity returns the stop itself")
			var appErr *temporal.ApplicationError
			if errors.As(got, &appErr) {
				assert.NotEqual(t, runStepOutcomeUnknownErrType, appErr.Type())
			}
		})
	}
}
