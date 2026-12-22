// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
	assert.Contains(t, staged.GetDetail(), "if none comes by "+selfEpoch.Add(testWithin).Format(time.RFC3339)+", it installs while busy")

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

	for i, wait := range []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 40 * time.Minute, 80 * time.Minute, 2 * time.Hour, 2 * time.Hour} {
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
