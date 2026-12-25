// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package daemonruntime

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// requireUpgradeLockFree checks that the upgrade's lock, which a drain and a
// handoff need, is not held.
func requireUpgradeLockFree(t *testing.T, d *daemonClient) {
	t.Helper()
	got := make(chan bool, 1)
	go func() { got <- d.upgrade.refusing() }()
	require.False(t, testkit.Receive(t, "the upgrade's lock", got))
}

// A daemon-state record that hangs does not hold the upgrade's lock.
func TestAHungStatusRecordDoesNotHoldTheUpgradesLock(t *testing.T) {
	d := newSelfUpdatingDaemon(t, &fakeSelfUpdate{}).d
	writing, release := make(chan struct{}, 1), make(chan struct{})
	d.upgrade.record = func(*daemonstate.Upgrade) { writing <- struct{}{}; <-release }
	published := make(chan struct{})
	go func() {
		defer close(published)
		d.publishSelf(reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED, "1.49.0", "", 0)
	}()
	t.Cleanup(func() { close(release); <-published })
	testkit.Receive(t, "the write", writing)
	requireUpgradeLockFree(t, d)
}

// Nor does the file that says when a release was first seen.
func TestAHungSoakFileDoesNotHoldTheUpgradesLock(t *testing.T) {
	d := newSelfUpdatingDaemon(t, &fakeSelfUpdate{}).d
	d.bootCfg.DataDir, d.host.AutoUpdateSoak = t.TempDir(), time.Hour
	path := d.firstSeenPath("1.49.0")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, syscall.Mkfifo(path, 0o600)) // a read hangs until somebody writes
	read := make(chan struct{})
	go func() {
		defer close(read)
		d.soakUntil("1.49.0")
	}()
	// Opened once the reader has it open, and not closed yet: it is reading.
	opened := make(chan *os.File, 1)
	go func() {
		w, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			t.Errorf("opening the soak file: %v", err)
		}
		opened <- w
	}()
	w := testkit.Receive(t, "the soak file to be read", opened)
	t.Cleanup(func() { _ = w.Close(); <-read })
	requireUpgradeLockFree(t, d)
}
