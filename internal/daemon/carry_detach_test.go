// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package daemon

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
)

// journalWith makes onCreate the journal's part in a process's start, until the
// test ends.
func journalWith(t *testing.T, onCreate func(*shell.BackgroundProcess) error) {
	t.Helper()
	mgr := shell.GetBackgroundManager()
	mgr.SetPersistenceCallback(&shell.PersistenceCallback{OnCreate: onCreate})
	t.Cleanup(func() { mgr.SetPersistenceCallback(nil) })
}

// requireBackgrounded checks that the call was answered with a background
// process that runs, and ends it.
func requireBackgrounded(t *testing.T, got carriedResult) {
	t.Helper()
	require.NoError(t, got.err)
	require.True(t, got.res.Backgrounded)
	mgr := shell.GetBackgroundManager()
	process, err := mgr.GetProcess(got.res.ProcessID)
	require.NoError(t, err)
	require.Equal(t, "running", process.StatusSafe())
	require.NoError(t, mgr.KillProcess(process.ID))
}

// While the journal hangs on a command that is being moved to the background,
// the call can still be asked whether it crosses, and handed off or not.
func TestAHungJournalDoesNotHoldTheCallsLock(t *testing.T) {
	writing, release := make(chan struct{}, 1), make(chan struct{})
	journalWith(t, func(*shell.BackgroundProcess) error {
		writing <- struct{}{}
		<-release
		return nil
	})
	letGo := sync.OnceFunc(func() { close(release) })
	t.Cleanup(letGo)
	ask := make(chan struct{})
	ctx := WithBackgroundProbe(context.Background(), func() (string, bool) {
		select {
		case <-ask:
			return "toolu_1", true
		default:
			return "", false
		}
	})
	c, _, out := startCarried(t, ctx, `touch "$STARTED"; `+untilGate, time.Hour)
	close(ask)
	testkit.Receive(t, "the journal's write", writing)

	asked := make(chan bool, 1)
	go func() { asked <- c.CanCross() }()
	require.False(t, testkit.Receive(t, "whether the call can cross", asked))
	go func() { asked <- c.Ending() }()
	require.True(t, testkit.Receive(t, "whether the call is ending", asked), "a handoff waits for its answer")
	go func() { _, ok := c.HandOff(); asked <- ok }()
	require.False(t, testkit.Receive(t, "the handoff", asked), "the command is the background manager's")

	letGo()
	requireBackgrounded(t, testkit.Receive(t, "the call", out))
}

// A command the journal does not take is a background process all the same.
func TestACommandTheJournalRefusesStillMovesToTheBackground(t *testing.T) {
	journalWith(t, func(*shell.BackgroundProcess) error { return shell.ErrPersistenceSkipped })
	ctx := WithBackgroundProbe(context.Background(), func() (string, bool) { return "toolu_1", true })
	req := &RunCommandRequest{Command: "exec sleep 300", WorkingDir: t.TempDir(), TimeoutMs: int(time.Hour.Milliseconds())}
	requireBackgrounded(t, testkit.Receive(t, "the call", carriedCall(ctx, NewCarry(), req)))
}

// A handoff that comes just as the command is moved to the background: one of
// the two has it, never both and never neither.
func TestAHandOffAndAMoveToTheBackgroundNeverShareACommand(t *testing.T) {
	for range 5 {
		moving, once := make(chan struct{}), sync.Once{}
		ready := make(chan struct{})
		ctx := WithBackgroundProbe(context.Background(), func() (string, bool) {
			select {
			case <-ready:
				once.Do(func() { close(moving) })
				return "toolu_1", true
			default:
				return "", false
			}
		})
		c, _, out := startCarried(t, ctx, `touch "$STARTED"; `+untilGate, time.Hour)
		close(ready)
		testkit.Receive(t, "the move to begin", moving)
		p, ok := c.HandOff()
		got := testkit.Receive(t, "the call", out)
		if !ok {
			requireBackgrounded(t, got)
			continue
		}
		require.ErrorIs(t, got.err, hotswap.ErrFrozen)
		require.Nil(t, got.res)
		require.NotNil(t, p)
		require.True(t, ResumeCarry(c.Started(), p).Close(), "the handoff has the command")
	}
}

// A call cancelled just as its command is to move to the background keeps it,
// and stops it: Stashes counts no file for a cancelled call.
func TestACancelledCallDoesNotMoveToTheBackground(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ask := make(chan struct{})
	ctx = WithBackgroundProbe(ctx, func() (string, bool) {
		select {
		case <-ask:
			cancel() // after wait looked, before the move
			return "toolu_1", true
		default:
			return "", false
		}
	})
	c, _, out := startCarried(t, ctx, `touch "$STARTED"; `+untilGate, time.Hour)
	require.Equal(t, 2, c.Stashes())
	close(ask)
	got := testkit.Receive(t, "the call", out)
	require.NoError(t, got.err)
	require.False(t, got.res.Backgrounded)
	require.Zero(t, c.Stashes())
}
