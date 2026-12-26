// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package daemonruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/hotswap/hotswaptest"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
)

func shellOutput(t *testing.T, d *daemonClient, id string) (out tools.ShellOutput) {
	t.Helper()
	resp := heldResponse(t, d, id)
	require.NoError(t, json.Unmarshal([]byte(resp.GetContent()), &out), resp.GetContent())
	return out
}

// reserved is how many files the reserve holds, which it uses up: with no
// descriptor to be had, Stash works as often as there is one. A count of the
// process's descriptors would see those of earlier tests close.
func reserved(t *testing.T) (n int) {
	t.Helper()
	lift := hotswaptest.LimitFiles(t, 0)
	defer lift()
	for {
		f, err := hotswap.Stash(nil)
		if err != nil {
			return n
		}
		_ = f.Close()
		n++
	}
}

// A daemon with too few descriptors left to hand the running commands' output
// over declines the update while it still can. Nothing of the commands
// was touched: one ends here with all its output, one at its timeout. New work
// is taken. The next drain, with descriptors, installs, and what still runs
// crosses with all its output even if none is free by then.
func TestAnUpdateThatCannotKeepOutputIsDeclined(t *testing.T) {
	t.Cleanup(hotswap.ReleaseStashes)
	su := &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"}
	dir, data := t.TempDir(), t.TempDir()
	s := shellingDaemon(t, su, data)
	d := s.d
	drains := make(chan func(), 1)
	su.beforeDrain = func() {
		if su.applies.Load() == 1 {
			drains <- hotswaptest.LimitFiles(t, 20) // a part of the reserve, not all of it
		}
	}
	s.start(t)
	waitForUpgradeState(t, d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	crossing, crossingStarted, crossingGate := gatedCommand(dir, "crossing")
	startCall(t, d, shellCall(t, "crossing", dir, crossing, true), crossingStarted)
	ending, endingStarted, endingGate := gatedCommand(dir, "ending")
	startCall(t, d, shellCall(t, "ending", dir, ending, false), endingStarted)
	timed, timedStarted, _ := gatedCommand(dir, "timed")
	req := shellCall(t, "timed", dir, timed, false)
	input, err := json.Marshal(map[string]any{"command": timed, "timeout": 1500})
	require.NoError(t, err)
	req.ToolInput = string(input)
	startCall(t, d, req, timedStarted)

	s.clock.advance(testWithin) // overdue
	lift := testkit.Receive(t, "the drain", drains)
	testkit.Eventually(t, "the decline", func() bool { return !d.upgrade.refusing() })
	lift()
	assert.Zero(t, reserved(t), "the declined drain kept descriptors")
	assert.False(t, d.upgrade.exitRequested())
	require.True(t, d.upgrade.beginCommand("exec.run"), "a declined drain is no longer sealed")
	d.upgrade.endCommand("exec.run")
	run := d.prepareToolRequest(nil, shellCall(t, "new", dir, "echo new", false))
	require.NotNil(t, run, "a new call is taken again")
	run()
	assert.Equal(t, "new\n", shellOutput(t, d, "new").Stdout)

	require.NoError(t, os.WriteFile(endingGate, nil, 0o600))
	ended := shellOutput(t, d, "ending")
	assert.Equal(t, "before\nafter\n", ended.Stdout)
	assert.Equal(t, 7, ended.ExitCode)
	assert.Equal(t, daemon.TimeoutExitCode, shellOutput(t, d, "timed").ExitCode, "its timeout still holds")

	s.clock.advance(selfOverdueRetry)
	s.waitInstalled(t)
	assert.EqualValues(t, 2, su.applies.Load())
	lift = hotswaptest.LimitFiles(t, 0)
	procs, _ := d.HandOff(true) // the exec follows
	lift()
	require.Len(t, procs, 1)
	testkit.Eventually(t, "the old image lets go", func() bool { return len(d.calls.all()) == 0 })
	hotswap.Return(procs)
	next := carryingDaemon(t, data)
	require.NoError(t, os.WriteFile(crossingGate, nil, 0o600))
	crossed := shellOutput(t, next, "crossing")
	assert.Equal(t, "before\nafter\n", crossed.Stdout)
	assert.Equal(t, 7, crossed.ExitCode)
}

// A quiet moment is still quiet after such a decline: the daemon does not drain
// again at once, but after the backoff.
func TestAQuietDaemonWithoutDescriptorsBacksOff(t *testing.T) {
	t.Cleanup(hotswap.ReleaseStashes)
	su := &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"}
	s := newSelfUpdatingDaemon(t, su)
	drains := make(chan func(), 1)
	su.beforeDrain = func() {
		if su.applies.Load() == 1 {
			drains <- hotswaptest.LimitFiles(t, 0)
		}
	}
	s.start(t)
	s.clock.advance(selfQuietIdle)
	lift := testkit.Receive(t, "the drain", drains)
	testkit.Eventually(t, "the decline", func() bool { return !s.d.upgrade.refusing() })
	lift()
	s.probe.waitForPolls(t, 5)
	require.EqualValues(t, 1, su.applies.Load(), "drained again at once")
	require.False(t, s.stopped.Load())

	s.clock.advance(selfOverdueRetry)
	s.waitInstalled(t)
	require.EqualValues(t, 2, su.applies.Load())
}

// The decline comes before DRAINED is reported, never after it. A forced
// install, and one past the end of the runtime, do not decline for it; only
// what goes on to the swap keeps a reserve.
func TestTheDrainsReserve(t *testing.T) {
	const drained = reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_DRAINED
	for name, tc := range map[string]struct {
		short, forced, stopped bool
		want                   error
		kept                   int
	}{
		"kept for the swap":            {kept: 1}, // the handoff's own
		"declined":                     {short: true, want: errNoStashes},
		"forced":                       {short: true, forced: true},
		"the runtime stops":            {stopped: true, want: context.Canceled},
		"the runtime stops, in need":   {short: true, forced: true, stopped: true, want: context.Canceled},
		"forced with descriptors free": {forced: true, kept: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(hotswap.ReleaseStashes)
			s := newSelfUpdatingDaemon(t, &fakeSelfUpdate{})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.stopped {
				cancel()
			}
			lift := func() {}
			if tc.short {
				lift = hotswaptest.LimitFiles(t, 0)
			}
			_, err := s.d.selfDrain(ctx, s.clock.read(), tc.forced, "v2")
			lift()
			require.ErrorIs(t, err, tc.want)
			require.Equal(t, tc.want == nil, upgradeState(s.d) == drained)
			require.Equal(t, tc.kept, reserved(t))
		})
	}
	require.ErrorIs(t, errNoStashes, errSelfDrainDeclined, "it is logged and retried as every decline is")
}

// The number is what the handoff takes: two files for a command and one for the
// handoff itself. The background processes' are counted in their package.
func TestTheReserveCountsWhatIsStashed(t *testing.T) {
	t.Cleanup(hotswap.ReleaseStashes)
	dir := t.TempDir()
	d := carryingDaemon(t, t.TempDir())
	command, started, gate := gatedCommand(dir, "call")
	startCall(t, d, shellCall(t, "req-1", dir, command, false), started)
	require.NoError(t, d.reserveStashes())
	require.Equal(t, 3, reserved(t), "stdout, stderr and the handoff")
	require.NoError(t, d.reserveStashes())
	procs, takeBack := d.HandOff(true)
	require.Len(t, procs, 1)
	require.Equal(t, 1, reserved(t), "the command's output took two, and left the handoff its own")
	takeBack()
	require.NoError(t, os.WriteFile(gate, nil, 0o600))
	require.Equal(t, "before\nafter\n", shellOutput(t, d, "req-1").Stdout)
}

// A command that the user moves to the background while the files are counted
// is not missed: neither count alone sees it for certain.
func TestTheReserveCountsACommandThatMovesMeanwhile(t *testing.T) {
	t.Cleanup(hotswap.ReleaseStashes)
	dir := t.TempDir()
	d := carryingDaemon(t, t.TempDir())
	command, started, _ := gatedCommand(dir, "call")
	startCall(t, d, shellCall(t, "req-1", dir, command, false), started)
	d.upgrade.onCallsCounted = func() {
		d.markToolExecutionBackgrounded("req-1", "toolu_req-1")
		testkit.Eventually(t, "the call is over", func() bool { return len(d.calls.all()) == 0 })
	}
	require.NoError(t, d.reserveStashes())

	var moved tools.BashBackgroundOutput
	resp := heldResponse(t, d, "req-1")
	require.NoError(t, json.Unmarshal([]byte(resp.GetContent()), &moved), resp.GetContent())
	require.True(t, moved.Backgrounded)
	mgr := shell.GetBackgroundManager()
	t.Cleanup(func() { _ = mgr.KillProcess(moved.ProcessID) })
	require.Equal(t, 1, mgr.HandOffStashes(), "it runs on, and its output has to cross")
	require.GreaterOrEqual(t, reserved(t), 2, "its output and the handoff")
}

// An update that installs while a command runs has the files for its output
// too. When the new binary cannot be put in place after the drain, they are
// closed again; without them it is declined, and does not drain again at once.
func TestAReadyUpdateReservesForWhatRuns(t *testing.T) {
	t.Cleanup(hotswap.ReleaseStashes)
	su := &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"}
	dir, data := t.TempDir(), t.TempDir()
	s := shellingDaemon(t, su, data)
	d := s.d
	command, started, gate := gatedCommand(dir, "call")
	startCall(t, d, shellCall(t, "req-1", dir, command, false), started)
	d.registered.fire()
	drains := make(chan func(), 1)
	su.beforeDrain = func() {
		if su.applies.Load() == 1 {
			drains <- hotswaptest.LimitFiles(t, 10)
		}
	}
	su.place = func() error {
		if su.applies.Load() == 2 {
			return errors.New("disk full")
		}
		return nil
	}

	s.start(t)
	lift := testkit.Receive(t, "the drain", drains)
	testkit.Eventually(t, "the decline", func() bool { return !d.upgrade.refusing() })
	lift()
	assert.Zero(t, reserved(t), "the declined drain kept descriptors")
	d.upgrade.markActivity()
	s.probe.waitForPolls(t, 5)
	require.EqualValues(t, 1, su.applies.Load(), "drained again at once")

	s.clock.advance(selfOverdueRetry)
	waitForUpgradeState(t, d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_FAILED)
	require.EqualValues(t, 2, su.applies.Load())
	assert.Zero(t, reserved(t), "the files of an update whose binary could not be put in place")
	require.False(t, d.upgrade.exitRequested())

	// The next one installs, and the command crosses with its output.
	_, err := d.selfDrain(context.Background(), s.clock.read().Add(selfQuietDrain), false, su.version)
	require.NoError(t, err)
	require.True(t, d.upgrade.beginCommand("fs.read_file"), "it still serves while the binary is copied")
	d.upgrade.endCommand("fs.read_file")
	lift = hotswaptest.LimitFiles(t, 0)
	procs, _ := d.HandOff(true) // the exec follows
	lift()
	require.Len(t, procs, 1)
	testkit.Eventually(t, "the old image lets go", func() bool { return len(d.calls.all()) == 0 })
	hotswap.Return(procs)
	next := carryingDaemon(t, data)
	require.NoError(t, os.WriteFile(gate, nil, 0o600))
	assert.Equal(t, "before\nafter\n", shellOutput(t, next, "req-1").Stdout)
}
