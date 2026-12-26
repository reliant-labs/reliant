// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/hotswap/hotswaptest"
	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
)

// These tests hand a command over inside one process: the parent of the
// command stays the same, as it does across an exec. e2e/selfupdate does it
// across a real one.

type carriedResult struct {
	res *CommandResult
	err error
}

// carriedCall runs req as a call with carry c.
func carriedCall(ctx context.Context, c *Carry, req *RunCommandRequest) <-chan carriedResult {
	out := make(chan carriedResult, 1)
	go func() {
		res, err := NewLocalClient().RunCommand(WithCarry(ctx, c), req)
		out <- carriedResult{res, err}
	}()
	return out
}

// startCarried starts script, which must create "$STARTED" once it runs, and
// waits until it did.
func startCarried(t *testing.T, ctx context.Context, script string, timeout time.Duration) (*Carry, *RunCommandRequest, <-chan carriedResult) {
	t.Helper()
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	req := &RunCommandRequest{Command: script, WorkingDir: dir, TimeoutMs: int(timeout.Milliseconds()),
		Env: map[string]string{"STARTED": started}}
	c := NewCarry()
	out := carriedCall(ctx, c, req)
	testkit.Eventually(t, "the command runs", func() bool { _, err := os.Stat(started); return err == nil && c.CanCross() })
	return c, req, out
}

// untilGate waits in a script of startCarried's until openGate, or until the
// test's directory is gone.
const untilGate = `until [ -e gate ] || ! [ -e "$STARTED" ]; do sleep 0.02; done`

func openGate(t *testing.T, req *RunCommandRequest) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(req.WorkingDir, "gate"), nil, 0o600))
}

// handOver hands the call over and returns its part in the next image.
func handOver(t *testing.T, c *Carry, out <-chan carriedResult) *Carry {
	t.Helper()
	p, ok := c.HandOff()
	require.True(t, ok)
	require.NotNil(t, p)
	first := testkit.Receive(t, "the first image's RunCommand", out)
	require.ErrorIs(t, first.err, hotswap.ErrFrozen)
	require.False(t, c.Settle(), "the first image must not answer a call it handed over")
	next := ResumeCarry(c.Started(), p)
	t.Cleanup(func() { next.Close() })
	return next
}

// A command crosses with every byte it wrote, before and after, its own exit
// code, and its real duration; and it is started once.
func TestRunCommandGoesOnInTheNextImage(t *testing.T) {
	c, req, out := startCarried(t, context.Background(),
		`echo run >> runs; for i in $(seq 1 20000); do echo "line $i"; [ $i = 100 ] && touch "$STARTED"; [ $i = 10000 ] && `+untilGate+`; done; echo oops >&2; exit 7`, time.Minute)
	next := handOver(t, c, out)
	openGate(t, req)
	require.True(t, ResumesCommand(WithCarry(context.Background(), next)))

	got := testkit.Receive(t, "the next image's RunCommand", carriedCall(context.Background(), next, req))
	require.NoError(t, got.err)
	var want strings.Builder
	for i := 1; i <= 20000; i++ {
		fmt.Fprintf(&want, "line %d\n", i)
	}
	assert.True(t, want.String() == got.res.Stdout, "output lost, repeated or reordered (%d bytes, want %d)", len(got.res.Stdout), want.Len())
	assert.Equal(t, "oops\n", got.res.Stderr)
	assert.Equal(t, 7, got.res.ExitCode)
	assert.True(t, next.Settle())
	assert.False(t, next.Close(), "nothing was lost")
	runs, err := os.ReadFile(filepath.Join(req.WorkingDir, "runs"))
	require.NoError(t, err)
	assert.Equal(t, "run\n", string(runs))
}

// The timeout is the call's, not each image's, and still reads as one.
func TestResumedCommandKeepsItsDeadline(t *testing.T) {
	c, req, out := startCarried(t, context.Background(), `touch "$STARTED"; exec sleep 300`, time.Hour)
	p, ok := c.HandOff()
	require.True(t, ok)
	testkit.Receive(t, "the first image's RunCommand", out)
	// As if the command had started an hour less a second ago.
	var meta carriedCommand
	require.NoError(t, json.Unmarshal(p.Meta, &meta))
	meta.Start = meta.Start.Add(time.Second - time.Hour)
	var err error
	p.Meta, err = json.Marshal(meta)
	require.NoError(t, err)
	next := ResumeCarry(meta.Start, p)
	t.Cleanup(func() { next.Close() })
	got := testkit.Receive(t, "the timeout", carriedCall(context.Background(), next, req))
	require.NoError(t, got.err)
	assert.True(t, got.res.TimedOut)
	assert.Equal(t, TimeoutExitCode, got.res.ExitCode)
}

// Cancelling the resumed call stops the command, gracefully first.
func TestResumedCommandCanBeCancelled(t *testing.T) {
	c, req, out := startCarried(t, context.Background(),
		`trap 'echo cleaned; exit 3' TERM; touch "$STARTED"; while :; do sleep 0.05; done`, time.Hour)
	next := handOver(t, c, out)
	ctx, cancel := context.WithCancel(context.Background())
	resumed := carriedCall(ctx, next, req)
	testkit.Eventually(t, "the next image has the command", func() bool { return !ResumesCommand(WithCarry(ctx, next)) && next.CanCross() })
	cancel()
	got := testkit.Receive(t, "the cancelled command", resumed)
	require.NoError(t, got.err)
	assert.Equal(t, "cleaned\n", got.res.Stdout)
	assert.Equal(t, 3, got.res.ExitCode)
}

// A cancel that came before the handoff is this image's to carry out: the call
// does not go on in the next one.
func TestACancelledCallIsNotHandedOver(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c, _, out := startCarried(t, ctx, `touch "$STARTED"; exec sleep 300`, time.Hour)
	cancel()
	_, ok := c.HandOff()
	require.False(t, ok)
	require.True(t, c.Ending())
	got := testkit.Receive(t, "the cancelled command", out)
	require.NoError(t, got.err)
	require.True(t, c.Settle())
}

// The same for a call that only waits.
func TestACancelledWaitIsNotHandedOver(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c := NewCarry()
	MarkWaiting(WithCarry(ctx, c))
	require.True(t, c.CanCross())
	cancel()
	require.False(t, c.CanCross())
	_, ok := c.HandOff()
	require.False(t, ok)
}

// One image answers: a call that settled is not handed over.
func TestASettledCallIsNotHandedOver(t *testing.T) {
	c, req, out := startCarried(t, context.Background(), `touch "$STARTED"; `+untilGate+`; echo hi`, time.Minute)
	openGate(t, req)
	got := testkit.Receive(t, "the command", out)
	require.NoError(t, got.err)
	require.Equal(t, "hi\n", got.res.Stdout)
	require.False(t, c.CanCross())
	require.True(t, c.Settle())
	_, ok := c.HandOff()
	require.False(t, ok)
}

// A call that crosses twice, the second time before the image it reached took
// its command over (a revert right after the start), is passed on whole.
func TestACommandNotTakenOverYetIsPassedOn(t *testing.T) {
	c, req, out := startCarried(t, context.Background(), `echo hi; touch "$STARTED"; until [ -e gate ]; do sleep 0.02; done; exit 4`, time.Minute)
	next := handOver(t, c, out)
	require.True(t, next.CanCross())
	p, ok := next.HandOff()
	require.True(t, ok)
	third := ResumeCarry(next.Started(), p)
	t.Cleanup(func() { third.Close() })
	resumed := carriedCall(context.Background(), third, req)
	require.NoError(t, os.WriteFile(filepath.Join(req.WorkingDir, "gate"), nil, 0o600))
	got := testkit.Receive(t, "the command", resumed)
	require.NoError(t, got.err)
	assert.Equal(t, "hi\n", got.res.Stdout)
	assert.Equal(t, 4, got.res.ExitCode)
}

// A call that was handed on before it took its command over does not start the
// command again, even when it runs before its cancel reaches it.
func TestACallHandedOnDoesNotStartItsCommandAgain(t *testing.T) {
	c, req, out := startCarried(t, context.Background(), `echo run >> runs; touch "$STARTED"; `+untilGate, time.Minute)
	next := handOver(t, c, out)
	p, ok := next.HandOff()
	require.True(t, ok)
	t.Cleanup(func() { ResumeCarry(next.Started(), p).Close() })
	got := testkit.Receive(t, "RunCommand", carriedCall(context.Background(), next, req))
	require.ErrorIs(t, got.err, hotswap.ErrFrozen)
	runs, err := os.ReadFile(filepath.Join(req.WorkingDir, "runs"))
	require.NoError(t, err)
	assert.Equal(t, "run\n", string(runs))
}

// A resumed call that ends without taking its command over stops the command
// and says that its outcome is lost.
func TestClosingAResumedCallEndsItsCommand(t *testing.T) {
	c, _, out := startCarried(t, context.Background(), `touch "$STARTED"; exec sleep 300`, time.Hour)
	p, ok := c.HandOff()
	require.True(t, ok)
	testkit.Receive(t, "the first image's RunCommand", out)
	pid := p.PID
	require.True(t, ResumeCarry(c.Started(), p).Close())
	testkit.Eventually(t, "the command is gone", func() bool {
		proc, err := os.FindProcess(pid)
		return err != nil || proc.Signal(syscall.Signal(0)) != nil
	})
}

// A command whose output so far was not kept is stopped and its outcome is
// lost: it never ends with a result that has a gap in it.
func TestACommandWithoutItsOutputSoFarIsLost(t *testing.T) {
	for _, name := range []string{fileReadStdout, fileReadStderr} {
		t.Run(name, func(t *testing.T) {
			c, req, out := startCarried(t, context.Background(), `echo before; echo before >&2; touch "$STARTED"; exec sleep 300`, time.Hour)
			p, ok := c.HandOff()
			require.True(t, ok)
			testkit.Receive(t, "the first image's RunCommand", out)
			require.NotNil(t, p.Files[name])
			require.NoError(t, p.Files[name].Close())
			delete(p.Files, name)

			pid := p.PID
			next := ResumeCarry(c.Started(), p)
			got := testkit.Receive(t, "the next image's RunCommand", carriedCall(context.Background(), next, req))
			require.Error(t, got.err)
			require.Nil(t, got.res)
			require.True(t, next.Close(), "its outcome is unknown")
			testkit.Eventually(t, "the command is gone", func() bool { return syscall.Kill(pid, 0) != nil })
		})
	}
}

// When the output so far cannot be written down, no exec follows
// (hotswap.ErrNotHandedOver) and this image goes on with the command: with all
// it printed, its exit code, its time limit and the caller's cancel. No file is
// left open.
func TestACommandWhoseOutputCannotBeStoredGoesOn(t *testing.T) {
	// More than a pipe holds and the limit together: that much has been read.
	const printed, limit = 100_000, 20_000
	for name, redirect := range map[string]string{fileReadStdout: "", fileReadStderr: " >&2"} {
		script := fmt.Sprintf(`{ head -c %d /dev/zero | tr '\0' x; }%s; touch "$STARTED"; `, printed, redirect)
		handBack := func(t *testing.T, timeout, spent time.Duration) (*Carry, *RunCommandRequest) {
			t.Helper()
			before := hotswaptest.OpenStashes()
			c, req, out := startCarried(t, context.Background(), script+untilGate+`; echo end; echo end >&2; exit 7`, timeout)
			lift := hotswaptest.LimitFileSize(t, limit)
			p, ok := c.HandOff()
			lift()
			require.True(t, ok)
			require.Nil(t, p.Files[name], "written after all")
			testkit.Receive(t, "the first RunCommand", out)
			// As if the command had started that much earlier.
			var meta carriedCommand
			require.NoError(t, json.Unmarshal(p.Meta, &meta))
			meta.Start = meta.Start.Add(-spent)
			var err error
			p.Meta, err = json.Marshal(meta)
			require.NoError(t, err)
			back := ResumeCarry(meta.Start, p)
			t.Cleanup(func() {
				require.False(t, back.Close(), "it was lost")
				require.LessOrEqual(t, hotswaptest.OpenStashes(), before)
			})
			return back, req
		}
		requireOutput := func(t *testing.T, res *CommandResult, end string) {
			t.Helper()
			want := map[string]string{fileReadStdout: end, fileReadStderr: end}
			want[name] = strings.Repeat("x", printed) + end
			require.True(t, want[fileReadStdout] == res.Stdout, "stdout: %d bytes", len(res.Stdout))
			require.True(t, want[fileReadStderr] == res.Stderr, "stderr: %d bytes", len(res.Stderr))
		}
		t.Run(name, func(t *testing.T) {
			back, req := handBack(t, time.Hour, 0)
			openGate(t, req)
			got := testkit.Receive(t, "the command", carriedCall(context.Background(), back, req))
			require.NoError(t, got.err)
			requireOutput(t, got.res, "end\n")
			require.Equal(t, 7, got.res.ExitCode)
		})
		t.Run(name+", its time limit", func(t *testing.T) {
			back, req := handBack(t, time.Hour, time.Hour-time.Second)
			got := testkit.Receive(t, "the timeout", carriedCall(context.Background(), back, req))
			require.NoError(t, got.err)
			require.True(t, got.res.TimedOut)
			require.Equal(t, TimeoutExitCode, got.res.ExitCode)
			requireOutput(t, got.res, "")
		})
		t.Run(name+", its cancel", func(t *testing.T) {
			back, req := handBack(t, time.Hour, 0)
			ctx, cancel := context.WithCancel(context.Background())
			resumed := carriedCall(ctx, back, req)
			testkit.Eventually(t, "it has the command again", func() bool { return !ResumesCommand(WithCarry(ctx, back)) && back.CanCross() })
			cancel()
			got := testkit.Receive(t, "the cancelled command", resumed)
			require.NoError(t, got.err)
			require.NotEqual(t, 7, got.res.ExitCode)
			requireOutput(t, got.res, "")
		})
	}
}

// A command the user moves to the background, before or after the swap, has its
// output so far and crosses as any background process.
func TestDetachedCommandCrossesASelfUpdate(t *testing.T) {
	ask := make(chan struct{}, 1)
	ctx := WithBackgroundProbe(context.Background(), func() (string, bool) {
		select {
		case <-ask:
			return "toolu_1", true
		default:
			return "", false
		}
	})
	c, req, out := startCarried(t, ctx, `echo before; touch "$STARTED"; until [ -e go ]; do sleep 0.02; done; echo after; exit 5`, time.Hour)
	next := handOver(t, c, out)
	resumed := carriedCall(ctx, next, req)
	ask <- struct{}{}
	got := testkit.Receive(t, "the detached call", resumed)
	require.NoError(t, got.err)
	require.True(t, got.res.Backgrounded)
	require.True(t, next.Settle())

	mgr := shell.GetBackgroundManager()
	process, err := mgr.GetProcess(got.res.ProcessID)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.KillProcess(process.ID) })
	assert.True(t, process.SurvivesSelfUpdate())
	require.NoError(t, os.WriteFile(filepath.Join(req.WorkingDir, "go"), nil, 0o600))
	testkit.Eventually(t, "the process ends", func() bool { return process.StatusSafe() != "running" })
	stdout, _, err := mgr.GetOutput(process.ID)
	require.NoError(t, err)
	assert.Equal(t, "before\nafter\n", stdout)
	live := process.Live()
	require.NotNil(t, live.ExitCode)
	assert.Equal(t, 5, *live.ExitCode)
}
