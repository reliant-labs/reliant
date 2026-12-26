// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/cliupdate"
)

// The install's bound (Host.AutoUpdateWithin, upgrade_self.go step 3): a
// machine that is never quiet still installs, and never by cutting work off.

const testWithin = 30 * time.Minute

func boundedDaemon(t *testing.T, su *fakeSelfUpdate) *selfUpdatingDaemon {
	t.Helper()
	s := newSelfUpdatingDaemon(t, su)
	s.d.host.AutoUpdateWithin = testWithin
	return s
}

// A daemon that is never quiet — a long command always running and new tool
// calls every minute, as on a shared build box — still installs once the
// release has been staged for the bound. It takes no new calls, lets the
// running one finish, and interrupts nothing.
func TestAutoUpdateBusyDaemonInstallsWithinTheBound(t *testing.T) {
	s := boundedDaemon(t, &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"})
	s.d.results.start("build-1")
	s.start(t)
	staged := waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	assert.Contains(t, staged.GetDetail(), "if neither comes by "+selfEpoch.Add(testWithin).Format(time.RFC3339)+", it installs while busy")

	for busy := time.Duration(0); busy < testWithin-time.Minute; busy += time.Minute {
		s.clock.advance(time.Minute)
		s.d.upgrade.markActivity()
	}
	s.probe.waitForPolls(t, 5)
	assert.Zero(t, s.su.applies.Load(), "installed before the bound")
	assert.False(t, s.d.upgrade.refusing(), "a staged daemon keeps taking tool calls")

	s.clock.advance(time.Minute)
	s.d.upgrade.markActivity()
	updating := waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_UPDATING)
	assert.Contains(t, updating.GetDetail(), "none is interrupted")
	assert.Equal(t, selfEpoch.Add(testWithin+selfOverdueDrain).UnixMilli(), updating.GetDeadlineUnixMs(),
		"the drain runs to the overdue bound, which the router waits out")
	assert.True(t, s.d.upgrade.refusing(), "new tool calls are refused, to be sent again after the restart")
	assert.False(t, s.d.upgrade.beginCommand("exec.run"), "new daemon commands that start work too")

	// The running command is never cut off: nothing stops while it runs.
	s.probe.waitForPolls(t, 5)
	assert.False(t, s.d.upgrade.exitRequested(), "the swap began with a command running")
	assert.False(t, s.stopped.Load())
	assert.Equal(t, 1, s.d.results.runningCount())

	s.d.results.hold("build-1", s.d.toolResponse("build-1", finished("done")), nil)
	s.waitInstalled(t)
	drained := waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_DRAINED)
	assert.Contains(t, drained.GetDetail(), "drained: installing 1.49.0")
	assert.NotContains(t, drained.GetDetail(), "interrupted")
	assert.EqualValues(t, 1, s.su.applies.Load())
}

// A command still running when the overdue drain's bound passes declines
// the install: nothing is swapped or stopped, the daemon serves again, and it
// drains again only selfOverdueRetry later.
func TestAutoUpdateOverdueDrainNeverCutsWorkOff(t *testing.T) {
	su := &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"}
	s := boundedDaemon(t, su)
	s.d.results.start("suite-1")
	first := true
	su.beforeDrain = func() {
		if first {
			first = false
			s.clock.advance(selfOverdueDrain) // the drain's deadline passes with suite-1 running
		}
	}
	s.start(t)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	s.clock.advance(testWithin)

	require.Eventually(t, func() bool { return su.applies.Load() == 1 }, 5*time.Second, time.Millisecond)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	assert.False(t, s.d.upgrade.refusing(), "a declined install takes tool calls again")
	assert.False(t, s.d.upgrade.exitRequested())
	assert.False(t, s.stopped.Load())
	assert.Equal(t, 1, s.d.results.runningCount(), "the running command was not touched")

	s.clock.advance(selfOverdueRetry - time.Second)
	s.probe.waitForPolls(t, 5)
	assert.EqualValues(t, 1, su.applies.Load(), "drained again before the retry wait")

	s.d.results.hold("suite-1", s.d.toolResponse("suite-1", finished("done")), nil)
	s.d.upgrade.markActivity() // still busy: not a quiet moment
	s.clock.advance(time.Second)
	s.waitInstalled(t)
	assert.EqualValues(t, 2, su.applies.Load())
}

// An overdue install still waits for what the swap would stop: a background
// process that cannot survive it, and a terminal in use.
func TestAutoUpdateOverdueWaitsForWhatTheSwapWouldStop(t *testing.T) {
	s := boundedDaemon(t, &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"})
	s.d.upgrade.terminalsEnd = func() bool { return true }
	s.bg.Store(1)
	s.start(t)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	s.clock.advance(2 * testWithin)
	s.probe.waitForPolls(t, 5)
	assert.Zero(t, s.su.applies.Load(), "a background process the swap would stop holds even an overdue install")

	s.d.upgrade.markTerminalActivity()
	s.d.upgrade.markActivity()
	s.bg.Store(0)
	s.probe.waitForPolls(t, 5)
	assert.Zero(t, s.su.applies.Load(), "a terminal in use holds it")

	s.clock.advance(selfQuietIdle - time.Second)
	s.d.upgrade.markActivity() // tool calls go on; the terminal is idle
	s.probe.waitForPolls(t, 5)
	assert.Zero(t, s.su.applies.Load())

	s.clock.advance(time.Second)
	s.d.upgrade.markActivity()
	s.waitInstalled(t)
}

// Without a bound (auto_update_within 0) a busy daemon waits for a quiet
// moment however long that takes, as before the bound.
func TestAutoUpdateWithoutABoundWaitsForAQuietMoment(t *testing.T) {
	s := newSelfUpdatingDaemon(t, &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"})
	s.d.results.start("build-1")
	s.start(t)
	staged := waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	assert.NotContains(t, staged.GetDetail(), "while busy")
	s.clock.advance(24 * time.Hour)
	s.probe.waitForPolls(t, 5)
	assert.Zero(t, s.su.applies.Load())
}

// The release staged hours ago is not what is installed when the channel has
// a newer one: the daemon asks again just before it drains.
func TestAutoUpdateInstallsTheNewestRelease(t *testing.T) {
	su := &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.47.0"}
	s := newSelfUpdatingDaemon(t, su)
	s.start(t)
	staged := waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	assert.Equal(t, "1.47.0", staged.GetTargetVersion())

	su.publish("1.49.0")
	s.clock.advance(selfQuietIdle)
	s.waitInstalled(t)
	drained := waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_DRAINED)
	assert.Contains(t, drained.GetDetail(), "installing 1.49.0")
	assert.Equal(t, "1.49.0", drained.GetTargetVersion())
	assert.EqualValues(t, 1, su.applies.Load())
}

// A release the channel no longer offers by the time the daemon would
// install it is not installed.
func TestAutoUpdateDoesNotInstallAWithdrawnRelease(t *testing.T) {
	su := &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.47.0"}
	s := newSelfUpdatingDaemon(t, su)
	s.start(t)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)

	su.fail(fmt.Errorf("%w on latest", cliupdate.ErrNoUpdate))
	s.clock.advance(selfQuietIdle)
	require.Eventually(t, func() bool { return su.stages.Load() >= 3 }, 5*time.Second, time.Millisecond,
		"the daemon asks before it drains, then stages again")
	assert.Zero(t, su.applies.Load())
	assert.False(t, s.d.upgrade.refusing())
	_, due := s.d.installDue()
	assert.False(t, due, "nothing is pending")
}

// A terminal used while an overdue install drains declines it: the session is
// still served during the drain, and the swap would end it once the last
// running call finished. The daemon serves again and installs later.
func TestAutoUpdateOverdueDrainYieldsToTerminalUse(t *testing.T) {
	s := boundedDaemon(t, &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"})
	s.d.upgrade.terminalsEnd = func() bool { return true }
	s.d.results.start("build-1")
	s.start(t)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	s.clock.advance(testWithin)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_UPDATING)

	// Someone types into a terminal, then the last running call finishes.
	s.d.upgrade.markTerminalActivity()
	s.d.upgrade.markActivity()
	s.d.results.hold("build-1", s.d.toolResponse("build-1", finished("done")), nil)

	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	assert.False(t, s.d.upgrade.refusing(), "a declined install takes tool calls again")
	assert.False(t, s.d.upgrade.exitRequested(), "the swap began with a terminal in use")
	assert.False(t, s.stopped.Load())
	assert.EqualValues(t, 1, s.su.applies.Load())

	s.clock.advance(selfQuietIdle)
	s.waitInstalled(t)
	assert.EqualValues(t, 2, s.su.applies.Load())
}

// An open tab connects its terminals by itself — on a page load, a wake, a
// reconnect: a create, an attach, a resize, and xterm's answers to the
// shell's queries. None of it is anyone using the machine, so it neither
// declines a drain nor holds an overdue install back. (On a shared build box
// 25 of 26 "a terminal was used" declines were such a connect, 2026-12-24.)
func TestAutoUpdateOverdueDrainIgnoresATabReconnecting(t *testing.T) {
	s := boundedDaemon(t, &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"})
	s.d.upgrade.terminalsEnd = func() bool { return true }
	s.d.results.start("build-1")
	s.start(t)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	s.reconnectTab(t)
	s.clock.advance(testWithin)
	s.reconnectTab(t) // moments before the bound: it does not hold the install back
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_UPDATING)

	s.reconnectTab(t)
	s.probe.waitForPolls(t, 5)
	assert.True(t, s.d.upgrade.refusing(), "a tab reconnecting declined the drain")

	s.d.results.hold("build-1", s.d.toolResponse("build-1", finished("done")), nil)
	s.waitInstalled(t)
	assert.EqualValues(t, 1, s.su.applies.Load(), "installed by the first drain")
}

// Typing does decline the drain, through the same dispatch.
func TestAutoUpdateOverdueDrainDeclinedByTyping(t *testing.T) {
	s := boundedDaemon(t, &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"})
	s.d.upgrade.terminalsEnd = func() bool { return true }
	s.d.results.start("build-1")
	s.start(t)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	s.clock.advance(testWithin)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_UPDATING)

	s.receive(t, terminalInputMessage("ls\r"))
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	assert.False(t, s.stopped.Load())
}

// Nor does a tab's reconnect, or any other command that is not work, restart
// the wait for a quiet moment when it ends.
func TestAutoUpdateQuietMomentIgnoresATabReconnecting(t *testing.T) {
	s := newSelfUpdatingDaemon(t, &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"})
	s.start(t)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	s.clock.advance(selfQuietIdle - time.Second)
	s.reconnectTab(t)
	s.probe.waitForPolls(t, 5)
	assert.Zero(t, s.su.applies.Load())
	s.clock.advance(time.Second)
	s.waitInstalled(t)
}

// A terminal that crosses the swap holds nothing back, however busy: typing in
// it neither keeps an overdue install waiting nor declines its drain.
func TestAutoUpdateOverdueIgnoresTerminalsThatSurvive(t *testing.T) {
	s := boundedDaemon(t, &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"})
	s.d.upgrade.terminalsEnd = func() bool { return false }
	s.d.results.start("build-1")
	s.start(t)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	s.clock.advance(testWithin)
	s.receive(t, terminalInputMessage("ls\r"))
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_UPDATING)
	s.receive(t, terminalInputMessage("ls\r"))
	s.probe.waitForPolls(t, 5)
	assert.True(t, s.d.upgrade.refusing(), "typing in a terminal that survives declined the drain")

	s.d.results.hold("build-1", s.d.toolResponse("build-1", finished("done")), nil)
	s.waitInstalled(t)
	assert.EqualValues(t, 1, s.su.applies.Load())
}

// receive hands msg to the daemon as its stream does.
func (s *selfUpdatingDaemon) receive(t *testing.T, msg *reliantv1.ServerMessage) {
	t.Helper()
	require.NoError(t, s.d.handleServerMessage(context.Background(), &gatewaySession{}, msg))
}

// reconnectTab is what an open terminal tab sends when it connects, with
// nobody at the keyboard.
func (s *selfUpdatingDaemon) reconnectTab(t *testing.T) {
	t.Helper()
	s.receive(t, &reliantv1.ServerMessage{Message: &reliantv1.ServerMessage_TerminalOutputSubscribe{
		TerminalOutputSubscribe: &reliantv1.TerminalOutputSubscribeMessage{SessionId: "s"},
	}})
	s.receive(t, &reliantv1.ServerMessage{Message: &reliantv1.ServerMessage_TerminalResize{
		TerminalResize: &reliantv1.TerminalResizeMessage{SessionId: "s", Cols: 80, Rows: 24},
	}})
	s.receive(t, terminalInputMessage("\x1b[?1;2c"))
	// The create itself, run to its end as the dispatcher does.
	if s.d.upgrade.beginCommand("terminal.create") {
		s.d.upgrade.endCommand("terminal.create")
	}
}

// A machine whose commands outlast every drain is not drained over and over:
// each declined drain doubles the time it serves before the next, up to
// selfOverdueRetryMax. The command is never cut off, so while it runs the
// release is not installed either.
func TestAutoUpdateDeclinedOverdueDrainsBackOff(t *testing.T) {
	su := &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"}
	s := boundedDaemon(t, su)
	s.d.results.start("suite-1") // never finishes
	su.beforeDrain = func() { s.clock.advance(selfOverdueDrain) }
	s.start(t)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	s.clock.advance(testWithin)

	for i, wait := range []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 30 * time.Minute, 30 * time.Minute} {
		drains := int64(i + 1)
		require.Eventually(t, func() bool { return su.applies.Load() == drains && !s.d.upgrade.refusing() }, 5*time.Second, time.Millisecond)
		s.probe.waitForPolls(t, 5)
		s.clock.advance(wait - time.Second)
		s.probe.waitForPolls(t, 5)
		require.EqualValues(t, drains, su.applies.Load(), "drained again within %s of decline %d", wait, drains)
		s.clock.advance(time.Second)
	}
	assert.False(t, s.stopped.Load())
	assert.False(t, s.d.upgrade.exitRequested(), "installed over a running command")
	assert.Equal(t, 1, s.d.results.runningCount(), "the running command was not touched")
}

// A busy machine whose running work all crosses the swap installs at once: it
// waits neither for a quiet moment nor for the bound.
func TestAutoUpdateInstallsWhenEverythingRunningCrosses(t *testing.T) {
	s := boundedDaemon(t, &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"})
	s.d.results.start("view-1") // a call that does not cross
	s.start(t)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	s.probe.waitForPolls(t, 5)
	s.d.results.hold("view-1", s.d.toolResponse("view-1", finished("done")), nil)
	s.d.upgrade.markActivity() // busy: tool calls all the time

	s.probe.waitForPolls(t, 5)
	assert.Zero(t, s.su.applies.Load(), "installed before the gateway accepted this daemon")
	s.d.registered.fire()
	s.waitInstalled(t)
	assert.EqualValues(t, 1, s.su.applies.Load())
}

// What holds such an install back: work the swap would stop or wait for, a
// terminal in use, the soak, and an owner who asked for a quiet moment.
func TestAutoUpdateReady(t *testing.T) {
	for name, tt := range map[string]struct {
		set   func(s *selfUpdatingDaemon)
		ready bool
	}{
		"nothing":                {func(*selfUpdatingDaemon) {}, true},
		"a call that must end":   {func(s *selfUpdatingDaemon) { s.d.results.start("view-1") }, false},
		"a daemon command":       {func(s *selfUpdatingDaemon) { s.d.upgrade.beginCommand("exec.run") }, false},
		"a process it would end": {func(s *selfUpdatingDaemon) { s.bg.Store(1) }, false},
		"a terminal in use it would end": {func(s *selfUpdatingDaemon) {
			s.d.upgrade.terminalsEnd = func() bool { return true }
			s.d.upgrade.markTerminalActivity()
		}, false},
		"a terminal in use that crosses": {func(s *selfUpdatingDaemon) {
			s.d.upgrade.terminalsEnd = func() bool { return false }
			s.d.upgrade.markTerminalActivity()
		}, true},
		"the soak":              {func(s *selfUpdatingDaemon) { s.d.upgrade.soakEnd = selfEpoch.Add(time.Hour) }, false},
		"quiet moments only":    {func(s *selfUpdatingDaemon) { s.d.host.AutoUpdateWithin = 0 }, false},
		"a drain just declined": {func(s *selfUpdatingDaemon) { s.d.upgrade.overdueRetryAt = selfEpoch.Add(time.Minute) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := boundedDaemon(t, &fakeSelfUpdate{auto: true, selfOwned: true})
			s.d.registered.fire()
			s.d.upgrade.markActivity()
			tt.set(s)
			assert.Equal(t, tt.ready, s.d.ready(selfQuietIdle))
		})
	}
}

// The exit for the swap comes only once the new binary is in place. Until then
// the daemon serves what a drain admits, and it lets such a command finish.
func TestAutoUpdateServesUntilTheBinaryIsInPlace(t *testing.T) {
	s := newSelfUpdatingDaemon(t, &fakeSelfUpdate{auto: true})
	u := &s.d.upgrade
	u.draining = true
	_, err := s.d.selfDrain(context.Background(), selfEpoch.Add(time.Minute), false, "1.49.0")
	require.NoError(t, err)
	require.True(t, u.beginCommand("fs.read_file"), "a drained daemon still reads files while the binary is copied")
	require.False(t, u.beginCommand("exec.run"))

	exit := func(s *selfUpdatingDaemon, ctx context.Context) chan struct{} {
		exited := make(chan struct{})
		go func() { s.d.exitForSwap(ctx); close(exited) }()
		return exited
	}
	exited := exit(s, context.Background())
	s.probe.waitForPolls(t, 2)
	require.False(t, u.exitRequested(), "the running command was cut off")
	u.endCommand("fs.read_file")
	testkit.Receive(t, "the exit", exited)
	require.True(t, u.exitRequested())
	require.False(t, u.beginCommand("fs.read_file"), "nothing is admitted after it")

	// It does not wait for ever.
	stuck := newSelfUpdatingDaemon(t, &fakeSelfUpdate{auto: true})
	require.True(t, stuck.d.upgrade.beginCommand("fs.read_file"))
	exited = exit(stuck, context.Background())
	stuck.probe.waitForPolls(t, 2)
	stuck.clock.advance(swapCommandWait)
	testkit.Receive(t, "the exit past its limit", exited)
	require.True(t, stuck.d.upgrade.exitRequested())

	// A stop meanwhile is a stop, not an update.
	stopped := newSelfUpdatingDaemon(t, &fakeSelfUpdate{auto: true})
	ctx, cancel := context.WithCancel(context.Background())
	require.True(t, stopped.d.upgrade.beginCommand("fs.read_file"))
	exited = exit(stopped, ctx)
	stopped.probe.waitForPolls(t, 2)
	cancel()
	testkit.Receive(t, "the end of the wait", exited)
	require.False(t, stopped.d.upgrade.exitRequested())
	stopped.d.upgrade.endCommand("fs.read_file")
	stopped.d.exitForSwap(ctx)
	require.False(t, stopped.d.upgrade.exitRequested())
}

// A busy machine whose drain was declined, because work that does not cross
// arrived with it, serves for a while before it drains again.
func TestAutoUpdateDeclinedReadyDrainBacksOff(t *testing.T) {
	su := &fakeSelfUpdate{auto: true, selfOwned: true, version: "1.49.0"}
	s := boundedDaemon(t, su)
	s.d.registered.fire()
	first := true
	su.beforeDrain = func() {
		if first {
			first = false
			s.d.results.start("mcp-1")
			s.clock.advance(selfQuietDrain)
		}
	}
	s.start(t)
	require.Eventually(t, func() bool { return su.applies.Load() == 1 && !s.d.upgrade.refusing() }, 5*time.Second, time.Millisecond)
	s.d.results.hold("mcp-1", s.d.toolResponse("mcp-1", finished("done")), nil)
	s.d.upgrade.markActivity()
	s.probe.waitForPolls(t, 5)
	assert.EqualValues(t, 1, su.applies.Load(), "drained again at once")
	s.clock.advance(selfOverdueRetry)
	s.d.upgrade.markActivity()
	s.waitInstalled(t)
	assert.EqualValues(t, 2, su.applies.Load())
}
