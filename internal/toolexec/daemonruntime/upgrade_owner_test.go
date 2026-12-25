// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// personsTestDaemon is a daemon on a person's machine (a self-hosted one
// under systemd, say) whose drain polls every millisecond, with its upgrade
// exit armed against a runtime record in a temporary data directory.
func personsTestDaemon(t *testing.T, maxDrain time.Duration) (d *daemonClient, dataDir string, stopped *atomic.Bool) {
	t.Helper()
	d = newTestDaemonClient("d-owner", "u-owner")
	d.upgrade.maxDrain = maxDrain
	d.upgrade.poll = time.Millisecond
	dataDir = t.TempDir()
	require.NoError(t, daemonstate.Init(dataDir, daemonstate.Startup{RestartRequests: true, Supervisor: "systemd:reliant-daemon.service"}))
	stopped = &atomic.Bool{}
	d.armUpgrade(func() { stopped.Store(true) }, dataDir, nil)
	return d, dataDir, stopped
}

// The owner's drained restart refuses new work, lets the running work
// finish, then makes an upgrade exit; the record carries the request id and
// the running count the CLI prints.
func TestOwnerRestartDrainsThenExits(t *testing.T) {
	d, dataDir, stopped := personsTestDaemon(t, time.Hour)
	s := useTestSession(d, 16)
	d.results.start("running-1")
	probe := probeDrain(d)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d.ownerRestartRequested(ctx, daemonstate.RestartRequest{ID: "req-1", Drain: true})
	st := d.upgrade.heartbeatStatus(d.results.runningCount())
	require.Equal(t, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_UPDATING, st.GetState(), "the gateway stops routing here")
	assert.Contains(t, st.GetDetail(), "reliant daemon restart")
	rec, err := daemonstate.Read(dataDir)
	require.NoError(t, err)
	require.NotNil(t, rec.Upgrade)
	assert.Equal(t, "req-1", rec.Upgrade.RequestID, "the CLI's acknowledgement")
	assert.Equal(t, "updating", rec.Upgrade.State)
	assert.Equal(t, 1, rec.Upgrade.Running)

	// A new tool request is refused unrun, with the code a sender re-sends on.
	require.NoError(t, d.handleServerMessage(ctx, s, toolRequestMessage("new-1")))
	assert.Equal(t, toolexec.ErrorCodeDaemonUpdating, sentToolResponse(t, s).GetErrorCode())
	assert.False(t, d.upgrade.beginCommand("exec.run"), "a daemon command that starts work is refused too")
	require.True(t, d.upgrade.beginCommand("terminal.create"), "a terminal still opens during a drain")
	d.upgrade.endCommand("terminal.create")

	probe.waitForPolls(t, 5)
	assert.False(t, d.upgrade.exitRequested(), "a running call holds the restart until the deadline")

	d.results.hold("running-1", d.toolResponse("running-1", finished("done")), nil)
	probe.waitForReturn(t)
	assert.True(t, d.upgrade.exitRequested(), "drained: the daemon exits to be restarted")
	assert.True(t, stopped.Load(), "the upgrade exit stops the runtime")
	assert.Equal(t, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_DRAINED, upgradeState(d))
	rec, err = daemonstate.Read(dataDir)
	require.NoError(t, err)
	assert.Equal(t, "drained", rec.Upgrade.State)
	assert.Equal(t, "req-1", rec.Upgrade.RequestID)
	assert.Zero(t, rec.Upgrade.Running)
}

// An eligible security update must not take over an accepted owner drain.
func TestOwnerRestartExcludesEligibleSelfUpdate(t *testing.T) {
	d, dataDir, _ := personsTestDaemon(t, time.Hour)
	su := &fakeSelfUpdate{auto: true, selfOwned: true, version: "v1.99.0"}
	d.selfUpdate = su
	d.upgrade.now = func() time.Time { return selfEpoch }
	d.results.start("running-1")
	probe := probeDrain(d)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.ownerRestartRequested(ctx, daemonstate.RestartRequest{ID: "owner", Drain: true})
	probe.waitForPolls(t, 2)
	before, err := daemonstate.Read(dataDir)
	require.NoError(t, err)
	deadline := d.upgrade.heartbeatStatus(1).GetDeadlineUnixMs()

	// The platform deadline has elapsed while the owner's work is running.
	d.selfRestartRequested(ctx, &reliantv1.RestartRequested{
		Urgency:        reliantv1.RestartUrgency_RESTART_URGENCY_SECURITY,
		DeadlineUnixMs: selfEpoch.Add(-time.Minute).UnixMilli(),
	})
	// Consume the wake: installWhenQuiet now sees the forced eligibility.
	<-d.upgrade.wakeCh()
	require.True(t, d.installWhenQuiet(ctx, su.version))
	require.Zero(t, su.applies.Load(), "no competing exec-in-place swap is armed")
	require.Equal(t, deadline, d.upgrade.heartbeatStatus(1).GetDeadlineUnixMs())
	after, err := daemonstate.Read(dataDir)
	require.NoError(t, err)
	require.Equal(t, before.Upgrade, after.Upgrade, "self-update cannot replace the CLI's owner progress")
	require.False(t, d.upgrade.exitRequested())

	d.results.hold("running-1", d.toolResponse("running-1", finished("done")), nil)
	probe.waitForReturn(t)
	require.True(t, d.upgrade.exitRequested())
}

// Without a drain the daemon exits at once, running work or not.
func TestOwnerRestartWithoutDrainExitsAtOnce(t *testing.T) {
	d, _, stopped := personsTestDaemon(t, time.Hour)
	d.results.start("running-1")
	probe := probeDrain(d)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d.ownerRestartRequested(ctx, daemonstate.RestartRequest{ID: "req-now"})
	probe.waitForReturn(t)
	assert.True(t, d.upgrade.exitRequested())
	assert.True(t, stopped.Load())
	assert.Contains(t, d.upgrade.heartbeatStatus(1).GetDetail(), "1 tool call(s) or command(s) still running")
}

// The request's timeout bounds the drain, and never past the daemon's own
// limit (D5): an hour asked for is the limit.
func TestOwnerRestartTimeoutIsCappedAtTheDaemonsLimit(t *testing.T) {
	cases := map[string]struct {
		maxDrain time.Duration
		timeout  time.Duration
		want     time.Duration
	}{
		"limit caps a longer timeout":  {maxDrain: 20 * time.Millisecond, timeout: time.Hour, want: 20 * time.Millisecond},
		"shorter timeout wins":         {maxDrain: time.Hour, timeout: 20 * time.Millisecond, want: 20 * time.Millisecond},
		"no timeout is the full limit": {maxDrain: 20 * time.Millisecond, want: 20 * time.Millisecond},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			d, _, _ := personsTestDaemon(t, tc.maxDrain)
			d.results.start("forever-1")
			probe := probeDrain(d)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			start := time.Now()
			d.ownerRestartRequested(ctx, daemonstate.RestartRequest{ID: "req", Drain: true, TimeoutMs: tc.timeout.Milliseconds()})
			deadline := time.UnixMilli(d.upgrade.heartbeatStatus(1).GetDeadlineUnixMs())
			assert.WithinDuration(t, start.Add(tc.want), deadline, 10*time.Millisecond)
			if tc.want < time.Hour {
				probe.waitForReturn(t)
				assert.True(t, d.upgrade.exitRequested(), "the deadline passed with a call still running: it exits anyway")
			}
		})
	}
}

// A stop during the owner's drain is a stop: no upgrade exit follows.
func TestOwnerRestartStoppedMidDrainDoesNotExitForRestart(t *testing.T) {
	d, _, _ := personsTestDaemon(t, time.Hour)
	d.results.start("running-1")
	probe := probeDrain(d)
	ctx, cancel := context.WithCancel(context.Background())

	d.ownerRestartRequested(ctx, daemonstate.RestartRequest{ID: "req", Drain: true})
	probe.waitForPolls(t, 2)
	cancel()
	probe.waitForReturn(t)
	assert.False(t, d.upgrade.exitRequested())
}

// A second request only brings the deadline forward, and the record names
// the latest request; one drain runs.
func TestOwnerRestartRepeatBringsTheDeadlineForward(t *testing.T) {
	d, dataDir, _ := personsTestDaemon(t, time.Hour)
	d.results.start("running-1")
	var returns atomic.Int64
	d.upgrade.onReturn = func() { returns.Add(1) }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d.ownerRestartRequested(ctx, daemonstate.RestartRequest{ID: "first", Drain: true})
	first := d.upgrade.heartbeatStatus(1).GetDeadlineUnixMs()
	d.ownerRestartRequested(ctx, daemonstate.RestartRequest{ID: "later-longer", Drain: true, TimeoutMs: 2 * time.Hour.Milliseconds()})
	assert.Equal(t, first, d.upgrade.heartbeatStatus(1).GetDeadlineUnixMs(), "a later deadline never extends a drain")
	rec, err := daemonstate.Read(dataDir)
	require.NoError(t, err)
	assert.Equal(t, "later-longer", rec.Upgrade.RequestID)

	d.ownerRestartRequested(ctx, daemonstate.RestartRequest{ID: "now"})
	require.Eventually(t, d.upgrade.exitRequested, 5*time.Second, time.Millisecond, "a restart without a drain ends the drain now")
	require.Eventually(t, func() bool { return returns.Load() == 1 }, 5*time.Second, time.Millisecond)
	assert.EqualValues(t, 1, returns.Load(), "one drain ran")
}

// watchRestartRequests runs the daemon's restart-request watcher until the
// test ends. Its cleanup stops the watcher and waits for the drain a signal
// started: both write the runtime record into dataDir, and a write still in
// flight when t.TempDir removes the directory fails the test ("directory not
// empty"). Cleanups run last-in first-out, so this one runs before that removal.
func watchRestartRequests(t *testing.T, d *daemonClient, dataDir string) chan<- os.Signal {
	t.Helper()
	probe := probeDrain(d)
	ctx, cancel := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.watchRestartRequests(ctx, signals, dataDir)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		d.upgrade.mu.Lock()
		started := d.upgrade.ownerDraining
		d.upgrade.mu.Unlock()
		if started {
			probe.waitForReturn(t)
		}
	})
	return signals
}

// The signal takes the request the CLI wrote; a signal with no request (sent
// by hand) is a drained restart with the daemon's own limit.
func TestWatchRestartRequestsTakesTheRequest(t *testing.T) {
	d, dataDir, _ := personsTestDaemon(t, time.Hour)
	d.results.start("running-1")
	signals := watchRestartRequests(t, d, dataDir)

	require.NoError(t, daemonstate.WriteRestartRequest(dataDir, daemonstate.RestartRequest{
		ID: "from-cli", Drain: true, TimeoutMs: time.Minute.Milliseconds(), RequestedAt: time.Now(),
	}))
	signals <- os.Interrupt
	require.Eventually(t, func() bool {
		rec, err := daemonstate.Read(dataDir)
		return err == nil && rec.Upgrade != nil && rec.Upgrade.RequestID == "from-cli"
	}, 5*time.Second, time.Millisecond)
	_, err := os.Stat(daemonstate.RestartRequestPath(dataDir))
	assert.True(t, os.IsNotExist(err), "the request is taken, not left for the next signal")
	assert.True(t, d.upgrade.refusing())
	assert.False(t, d.upgrade.exitRequested(), "a running call holds the drained restart")
}

// The deadline is the daemon's own limit from when the signal was handled,
// which is after the send and before the drain is seen: bracketed by those two
// instants, never compared within a wall-clock tolerance (reliant#4500).
func TestWatchRestartRequestsBareSignalDrainsWithItsOwnLimit(t *testing.T) {
	d, dataDir, _ := personsTestDaemon(t, time.Hour)
	d.results.start("running-1")
	signals := watchRestartRequests(t, d, dataDir)

	before := time.Now().Truncate(time.Millisecond)
	signals <- os.Interrupt
	// The status, not refusing: the drain is marked before its status is published.
	waitForUpgradeState(t, d, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_UPDATING)
	after := time.Now()
	deadline := time.UnixMilli(d.upgrade.heartbeatStatus(1).GetDeadlineUnixMs())
	assert.False(t, deadline.Before(before.Add(time.Hour)), "deadline %s is before the daemon's own limit from the send (%s)", deadline, before.Add(time.Hour))
	assert.False(t, deadline.After(after.Add(time.Hour)), "deadline %s is after the daemon's own limit from the drain (%s)", deadline, after.Add(time.Hour))
	assert.False(t, d.upgrade.exitRequested())
}
