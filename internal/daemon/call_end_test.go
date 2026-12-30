// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package daemon

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/testcmd"
)

// endOfCall is the CallEnd of a new call, and the call's context.
func endOfCall(t *testing.T) (context.Context, *CallEnd) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e := NewCallEnd(ctx, cancel)
	return WithCallEnd(ctx, e), e
}

// openWith registers a command with ctx's call and reports it started as cmd.
func openWith(t *testing.T, ctx context.Context, cmd *exec.Cmd) (*openCommand, *ExecDeadline) {
	t.Helper()
	deadline := StartExecDeadline(ctx, time.Hour)
	t.Cleanup(deadline.Release)
	c, err := BeginCommand(ctx, deadline)
	require.NoError(t, err)
	if cmd != nil {
		require.NoError(t, cmd.Start())
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		c.Started(cmd.Process)
	}
	return c, deadline
}

func TestAStopEndsACallWhoseCommandRuns(t *testing.T) {
	for name, cmd := range map[string]*exec.Cmd{"running": exec.Command("bash", "-c", testcmd.Idle()), "starting": nil} {
		t.Run(name, func(t *testing.T) {
			ctx, e := endOfCall(t)
			openWith(t, ctx, cmd)
			require.True(t, e.Running())
			ended, wait := e.Stop(false)
			require.True(t, ended)
			require.True(t, wait)
			require.Error(t, ctx.Err(), "its cancel is what ends the command")
			require.False(t, e.Settle(), "what it returns now is no result")
			ended, _ = e.Stop(false)
			require.True(t, ended, "a second stop says the same")
		})
	}
}

// Whoever ended the command first has the say: the stop leaves the call alone.
func TestAStopLeavesACallThatHasAnEnd(t *testing.T) {
	for name, tc := range map[string]struct {
		before  func(t *testing.T, ctx context.Context, e *CallEnd)
		wait    bool
		settles bool
	}{
		"it exited, and is not reaped": {func(t *testing.T, ctx context.Context, _ *CallEnd) {
			cmd := exec.Command("true")
			openWith(t, ctx, cmd)
			testkit.Eventually(t, "it exits", func() bool {
				id, ok := osutil.IdentifyProcess(cmd.Process.Pid)
				return ok && id.Exited
			})
		}, true, true},
		"it exited, and is reaped": {func(t *testing.T, ctx context.Context, _ *CallEnd) {
			cmd := exec.Command("true")
			openWith(t, ctx, cmd)
			require.NoError(t, cmd.Wait())
		}, true, true},
		"it is over, and its result read": {func(t *testing.T, ctx context.Context, _ *CallEnd) {
			c, _ := openWith(t, ctx, nil)
			c.End()
		}, true, true},
		"its timeout is ending it": {func(t *testing.T, ctx context.Context, _ *CallEnd) {
			deadline := StartExecDeadline(ctx, time.Millisecond)
			t.Cleanup(deadline.Release)
			_, err := BeginCommand(ctx, deadline)
			require.NoError(t, err)
			testkit.Eventually(t, "the timeout", func() bool { return deadline.Err() != nil })
		}, true, true},
		"somebody cancelled it": {func(t *testing.T, ctx context.Context, e *CallEnd) {
			openWith(t, ctx, nil)
			e.cancel()
		}, true, true},
		"it has its result": {func(t *testing.T, ctx context.Context, e *CallEnd) {
			openWith(t, ctx, nil)
			require.True(t, e.Settle())
		}, true, true},
		"it runs no command": {func(*testing.T, context.Context, *CallEnd) {}, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, e := endOfCall(t)
			tc.before(t, ctx, e)
			ended, wait := e.Stop(false)
			require.False(t, ended)
			require.Equal(t, tc.wait, wait)
			require.Equal(t, tc.settles, e.Settle())
		})
	}
}

// A command that is over counts as over all the while it is being reaped: a stop
// that looks just then would throw its result away.
func TestAnExitedCommandIsNeverSeenRunning(t *testing.T) {
	for range 200 {
		cmd := exec.Command("true")
		require.NoError(t, cmd.Start())
		testkit.Eventually(t, "it exits", func() bool {
			id, ok := osutil.IdentifyProcess(cmd.Process.Pid)
			return ok && id.Exited
		})
		reaped := make(chan error, 1)
		go func() { reaped <- cmd.Wait() }()
		for over := false; !over; {
			select {
			case err := <-reaped:
				require.NoError(t, err)
				over = true
			default:
			}
			require.True(t, exited(cmd.Process))
		}
	}
}

// A call that was admitted before the stop and gets to its command after it
// starts none, and has no result: the caller cannot tell the two apart.
func TestNoCommandStartsAfterAStop(t *testing.T) {
	ctx, e := endOfCall(t)
	ended, _ := e.Stop(false)
	require.False(t, ended)
	require.NoError(t, ctx.Err(), "a call without a command goes on")

	deadline := StartExecDeadline(ctx, time.Hour)
	defer deadline.Release()
	_, err := BeginCommand(ctx, deadline)
	require.ErrorIs(t, err, ErrStopping)
	require.False(t, e.Running())
	require.False(t, e.Settle())
}

// A command of a previous image that nobody has taken over yet is the call's.
func TestAStopEndsACallThatIsAboutToTakeItsCommandOver(t *testing.T) {
	ctx, e := endOfCall(t)
	ended, wait := e.Stop(true)
	require.True(t, ended)
	require.True(t, wait)
	require.Error(t, ctx.Err())
}

func TestACallWithoutAStopIsAsBefore(t *testing.T) {
	var e *CallEnd
	ended, wait := e.Stop(true)
	require.False(t, ended || wait || e.Running())
	require.True(t, e.Settle())
	c, err := BeginCommand(context.Background(), nil)
	require.NoError(t, err)
	c.Started(nil)
	c.End()
}
