// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// A worker released while it holds a command for a machine that is restarting
// has sent nothing. Its retry used to be refused all the same ("may have
// started"), which paused or failed the run for good.

// awayMachine is a fakeMachine that takes no command while away; a send then
// releases the attempt making it, as a worker drain during the wait does.
type awayMachine struct {
	*fakeMachine
	away bool
}

func (m *awayMachine) ExecuteCommand(ctx context.Context, command, dir string, timeoutMs int, env map[string]string) (CommandResult, error) {
	if !m.away {
		return m.fakeMachine.ExecuteCommand(ctx, command, dir, timeoutMs, env)
	}
	ctx.Value(releaseAttemptKey{}).(func())()
	return CommandResult{ExitCode: -1}, &toolexec.TransportError{Code: toolexec.ErrorCodeDaemonUnreached,
		Command: command, Detail: "your machine is restarting for an update", NotDispatched: true}
}

// attemptLadder runs a step's attempts one after another, handing each the
// last heartbeat recorded before it, as the Temporal server does.
type attemptLadder struct {
	act       *ExecuteRunStepActivity
	chatID    string
	heartbeat *neverSentProof
}

func (l *attemptLadder) run(t *testing.T, attempt int32) (ExecuteRunStepOutput, error) {
	t.Helper()
	env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
	if l.heartbeat != nil {
		env.SetHeartbeatDetails(*l.heartbeat)
	}
	var mu sync.Mutex
	env.SetOnActivityHeartbeatListener(func(_ *activity.Info, details converter.EncodedValues) {
		var proof neverSentProof
		if assert.NoError(t, details.Get(&proof)) {
			mu.Lock()
			defer mu.Unlock()
			l.heartbeat = &proof
		}
	})
	env.RegisterActivityWithOptions(func(ctx context.Context, in ExecuteRunStepInput) (ExecuteRunStepOutput, error) {
		ctx, release := context.WithCancel(ctx)
		defer release()
		ctx = context.WithValue(ctx, releaseAttemptKey{}, func() { release() })
		return l.act.execute(ctx, in, attempt, stepRequestID)
	}, activity.RegisterOptions{Name: "RunStepAttempt"})
	val, err := env.ExecuteActivity("RunStepAttempt", ExecuteRunStepInput{
		WorkflowID: "wf-1", ChatID: l.chatID, StepID: "gate", Command: "task ci",
	})
	mu.Lock()
	defer mu.Unlock()
	var out ExecuteRunStepOutput
	if err == nil {
		require.NoError(t, val.Get(&out))
	}
	return out, err
}

func newAttemptLadder(t *testing.T) (*attemptLadder, *awayMachine) {
	t.Helper()
	machine := &awayMachine{fakeMachine: newFakeMachine(), away: true}
	act, chatID := newRunStepOn(t, machine)
	return &attemptLadder{act: act, chatID: chatID}, machine
}

func requireReleased(t *testing.T, err error) {
	t.Helper()
	var app *temporal.ApplicationError
	require.ErrorAs(t, err, &app)
	require.Equal(t, runStepReleasedErrType, app.Type())
	require.False(t, app.NonRetryable())
}

// The command never left: however many attempts were released while the
// machine was away, the next one sends it, once.
func TestRunStep_RetrySendsACommandThatWasNeverSent(t *testing.T) {
	t.Parallel()
	ladder, machine := newAttemptLadder(t)
	for attempt := int32(1); attempt <= 2; attempt++ {
		_, err := ladder.run(t, attempt)
		requireReleased(t, err)
		assert.NotContains(t, err.Error(), "keeps running")
	}

	machine.away, machine.answer = false, &CommandResult{Stdout: "gate passed"}
	out, err := ladder.run(t, 3)
	require.NoError(t, err)
	assert.Equal(t, "gate passed", out.Stdout)
	assert.Equal(t, []string{"task ci"}, machine.ran())
}

// The command was sent and the attempt released: whatever the attempts before
// it proved, the machine has to vouch for the command or the retry is refused.
func TestRunStep_RetryAfterASendIsStillRefused(t *testing.T) {
	t.Parallel()
	for name, awayFirst := range map[string]bool{"first attempt sent it": false, "second attempt sent it": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ladder, machine := newAttemptLadder(t)
			attempt := int32(1)
			if awayFirst {
				_, err := ladder.run(t, attempt)
				requireReleased(t, err)
				attempt++
			}
			machine.away = false
			_, err := ladder.run(t, attempt)
			requireReleased(t, err)

			machine.forgets = true // it restarted
			_, err = ladder.run(t, attempt+1)
			requireNonRetryable(t, err, runStepRetryRefusedErrType)
			assert.Len(t, machine.ran(), 1, "a command that may have run is never sent again")
		})
	}
}

// An attempt that died without a heartbeat of its own leaves its
// predecessor's proof in place. It does not speak for that attempt.
func TestRunStep_NeverSentProofSpeaksOnlyForTheAttemptBefore(t *testing.T) {
	t.Parallel()
	ladder, machine := newAttemptLadder(t)
	machine.away = false
	ladder.heartbeat = &neverSentProof{NeverSent: true, Attempt: 1}

	_, err := ladder.run(t, 3)
	requireNonRetryable(t, err, runStepRetryRefusedErrType)
	assert.Empty(t, machine.ran())
}

// An operator's activity reset starts the attempt numbers again, so an
// inherited proof is withdrawn before the command is sent.
func TestRunStep_SendingWithdrawsAnInheritedProof(t *testing.T) {
	t.Parallel()
	ladder, machine := newAttemptLadder(t)
	machine.away, machine.forgets = false, true
	ladder.heartbeat = &neverSentProof{NeverSent: true, Attempt: 1}

	_, err := ladder.run(t, 1) // after the reset: sends, and is released
	requireReleased(t, err)
	_, err = ladder.run(t, 2)
	requireNonRetryable(t, err, runStepRetryRefusedErrType)
	assert.Len(t, machine.ran(), 1)
}
