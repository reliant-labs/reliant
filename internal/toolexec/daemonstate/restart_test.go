// Copyright (c) 2026 Reliant Labs
package daemonstate

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTakeRestartRequestReadsAndRemovesIt(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	want := RestartRequest{ID: "r1", Drain: true, TimeoutMs: 120_000, RequestedAt: now}
	require.NoError(t, WriteRestartRequest(dir, want))

	got, ok, err := TakeRestartRequest(dir, now.Add(time.Second))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, want.ID, got.ID)
	assert.True(t, got.Drain)
	assert.Equal(t, want.TimeoutMs, got.TimeoutMs)
	_, statErr := os.Stat(RestartRequestPath(dir))
	assert.True(t, os.IsNotExist(statErr), "taken once")

	_, ok, err = TakeRestartRequest(dir, now)
	require.NoError(t, err)
	assert.False(t, ok, "no request: a bare signal")
}

// A request a CLI wrote and never signalled is not the one a later signal
// carries: it is removed and ignored.
func TestTakeRestartRequestIgnoresAStaleOne(t *testing.T) {
	dir := t.TempDir()
	written := time.Now().UTC()
	require.NoError(t, WriteRestartRequest(dir, RestartRequest{ID: "old", RequestedAt: written}))

	_, ok, err := TakeRestartRequest(dir, written.Add(restartRequestMaxAge+time.Second))
	require.NoError(t, err)
	assert.False(t, ok)
	_, statErr := os.Stat(RestartRequestPath(dir))
	assert.True(t, os.IsNotExist(statErr))
}

func TestRemoveRestartRequestIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, RemoveRestartRequest(dir))
	require.NoError(t, WriteRestartRequest(dir, RestartRequest{ID: "x", RequestedAt: time.Now()}))
	require.NoError(t, RemoveRestartRequest(dir))
	_, statErr := os.Stat(RestartRequestPath(dir))
	assert.True(t, os.IsNotExist(statErr))
}

// The record says what restarts the daemon and that it takes requests; the
// CLI refuses a daemon whose record does not.
func TestInitRecordsRestartability(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, Init(dir, Startup{Supervisor: "systemd:reliant-daemon.service", RestartRequests: true}))
	state, err := Read(dir)
	require.NoError(t, err)
	assert.Equal(t, "systemd:reliant-daemon.service", state.Supervisor)
	assert.True(t, state.RestartRequests)

	require.NoError(t, SetUpgrade(dir, &Upgrade{State: "updating", RequestID: "r1", Running: 3}))
	require.NoError(t, MarkUpgradeExit(dir, "exited"))
	state, err = Read(dir)
	require.NoError(t, err)
	assert.Equal(t, UpgradeExited, state.Upgrade.State)
	assert.Equal(t, "r1", state.Upgrade.RequestID, "the exit keeps the request it answered")
}
