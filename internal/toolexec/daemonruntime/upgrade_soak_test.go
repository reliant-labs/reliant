// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

const testSoakWindow = 4 * time.Hour

// soakingDaemon is a self-updating daemon with a soak window, whose delay
// for version is long enough that the idle time alone cannot reach it.
func soakingDaemon(t *testing.T, version string) (*selfUpdatingDaemon, time.Duration) {
	t.Helper()
	s := newSelfUpdatingDaemon(t, &fakeSelfUpdate{auto: true, selfOwned: true, version: version})
	s.d.host.AutoUpdateSoak = testSoakWindow
	delay := soakDelay("d-self", version, testSoakWindow)
	require.Greater(t, delay, selfQuietIdle+time.Minute, "pick a version whose delay outlasts the idle time")
	return s, delay
}

// Two machines get different delays for one release, each stable and inside
// the window; a different release moves a machine's delay; window 0 is none.
func TestSoakDelayIsPerMachineAndStable(t *testing.T) {
	distinct := map[time.Duration]bool{}
	for i := 0; i < 20; i++ {
		id := fmt.Sprintf("machine-%d", i)
		delay := soakDelay(id, "1.36.0", testSoakWindow)
		assert.GreaterOrEqual(t, delay, time.Duration(0))
		assert.Less(t, delay, testSoakWindow)
		assert.Equal(t, delay, soakDelay(id, "1.36.0", testSoakWindow), "the delay is deterministic")
		distinct[delay] = true
	}
	assert.Greater(t, len(distinct), 15, "machines spread across the window")
	assert.NotEqual(t, soakDelay("ovh-build-1", "1.36.0", testSoakWindow), soakDelay("cicd", "1.36.0", testSoakWindow))
	assert.NotEqual(t, soakDelay("cicd", "1.36.0", testSoakWindow), soakDelay("cicd", "1.37.0", testSoakWindow))
	assert.Zero(t, soakDelay("cicd", "1.36.0", 0))
}

// Nothing installs before first-seen + delay, however long the machine has
// been quiet; the first quiet moment after it installs.
func TestAutoUpdateWaitsOutItsSoak(t *testing.T) {
	s, delay := soakingDaemon(t, "1.27.0")
	s.start(t)
	staged := waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	assert.Contains(t, staged.GetDetail(), "soak")

	s.clock.advance(delay - time.Second)
	s.probe.waitForPolls(t, 5)
	assert.Zero(t, s.su.applies.Load(), "installed inside the soak, though the machine was quiet")

	s.clock.advance(time.Second)
	s.waitInstalled(t)
	assert.EqualValues(t, 1, s.su.applies.Load())
}

// A newer release staged in place of one whose soak has ended does not start
// a soak of its own: a channel that ships faster than the window would
// otherwise hold the machine back for good.
func TestAutoUpdateNewerReleaseKeepsTheMachinesTurn(t *testing.T) {
	s, delay := soakingDaemon(t, "1.27.0")
	require.Greater(t, soakDelay("d-self", "1.28.0", testSoakWindow), time.Minute, "pick a newer release with a soak of its own")
	s.start(t)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)

	s.su.publish("1.28.0")
	s.clock.advance(delay)
	s.waitInstalled(t)
	drained := waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_DRAINED)
	assert.Contains(t, drained.GetDetail(), "installing 1.28.0")
}

// The rollback override disables the soak, not the quiet-moment safeguard.
func TestAutoUpdateZeroSoakInstallsAtFirstQuietMoment(t *testing.T) {
	s, _ := soakingDaemon(t, "1.27.0")
	s.d.host.AutoUpdateSoak = 0
	s.start(t)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)

	s.clock.advance(selfQuietIdle - time.Second)
	s.probe.waitForPolls(t, 5)
	assert.Zero(t, s.su.applies.Load(), "zero soak must still wait for an idle machine")
	s.clock.advance(time.Second)
	s.waitInstalled(t)
	assert.EqualValues(t, 1, s.su.applies.Load())
}

// A security release is not held: it installs at the first quiet moment.
func TestAutoUpdateSecurityReleaseSkipsTheSoak(t *testing.T) {
	s, _ := soakingDaemon(t, "1.27.0")
	s.start(t)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)

	req := restartRequest(selfEpoch.Add(24 * time.Hour)).GetRestartRequested()
	req.Urgency = reliantv1.RestartUrgency_RESTART_URGENCY_SECURITY
	s.d.handleRestartRequested(context.Background(), req)

	s.clock.advance(selfQuietIdle)
	s.waitInstalled(t)
}

// A restart does not restart the clock: the first-seen time is on disk.
func TestSoakFirstSeenSurvivesARestart(t *testing.T) {
	dataDir := t.TempDir()
	first, delay := soakingDaemon(t, "1.27.0")
	first.d.bootCfg.DataDir = dataDir
	want := selfEpoch.Add(delay)
	assert.Equal(t, want, first.d.soakUntil("1.27.0"))

	second, _ := soakingDaemon(t, "1.27.0")
	second.d.bootCfg.DataDir = dataDir
	second.clock.advance(delay / 2)
	assert.Equal(t, want, second.d.soakUntil("1.27.0"), "a restarted daemon keeps the first-seen time")
	second.start(t)
	waitForUpgradeState(t, second.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	second.clock.advance(delay - delay/2 - time.Second)
	second.probe.waitForPolls(t, 5)
	assert.Zero(t, second.su.applies.Load(), "restart must not bypass the persisted soak")
	second.clock.advance(time.Second)
	second.waitInstalled(t)
	assert.EqualValues(t, 1, second.su.applies.Load(), "restart must not reset the soak clock")

	other, _ := soakingDaemon(t, "1.27.0")
	other.d.bootCfg.DataDir = t.TempDir()
	other.clock.advance(3 * time.Hour)
	assert.Equal(t, want.Add(3*time.Hour), other.d.soakUntil("1.27.0"), "without the file the clock starts over")
}

// A replacement release keeps the earlier release's soak after a declined
// drain too: planning it again does not fall back to its own later soak, so
// neither the install time nor its bound moves.
func TestAutoUpdateReplacementKeepsItsSoakAfterADeclinedDrain(t *testing.T) {
	s, delay := soakingDaemon(t, "1.27.0")
	s.d.host.AutoUpdateWithin = 30 * time.Minute
	require.Greater(t, soakDelay("d-self", "1.28.0", testSoakWindow), selfQuietIdle+time.Minute,
		"pick a newer release whose own soak outlasts the idle time")
	first := true
	s.su.beforeDrain = func() {
		if first { // work arrives as the quiet moment was seen, and outlasts the drain
			first = false
			s.d.results.start("late-1")
			s.clock.advance(selfQuietDrain)
		}
	}
	s.start(t)
	waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED)
	soakEnd := selfEpoch.Add(delay)

	s.su.publish("1.28.0")
	s.clock.advance(delay)
	require.Eventually(t, func() bool { return s.su.applies.Load() == 1 }, 5*time.Second, time.Millisecond)
	require.Eventually(t, func() bool { return !s.d.upgrade.refusing() }, 5*time.Second, time.Millisecond)
	s.probe.waitForPolls(t, 5)
	s.d.upgrade.mu.Lock()
	gotSoak, gotVersion := s.d.upgrade.soakEnd, s.d.upgrade.soakLogged
	s.d.upgrade.mu.Unlock()
	assert.Equal(t, "1.28.0", gotVersion)
	assert.Equal(t, soakEnd, gotSoak, "the declined drain moved the soak")
	due, ok := s.d.installDue()
	require.True(t, ok)
	assert.Equal(t, soakEnd.Add(30*time.Minute), due, "the declined drain moved the install's bound")

	s.d.results.hold("late-1", s.d.toolResponse("late-1", finished("done")), nil)
	s.clock.advance(selfQuietIdle)
	s.waitInstalled(t)
	drained := waitForUpgradeState(t, s.d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_DRAINED)
	assert.Contains(t, drained.GetDetail(), "installing 1.28.0")
	assert.EqualValues(t, 2, s.su.applies.Load())
}
