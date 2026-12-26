// Copyright (c) 2026 Reliant Labs
package cmd

import (
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonruntime"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

type fakeSwap struct {
	armed    bool
	execErr  error
	execs    int
	disabled error
	settled  int
}

func (f *fakeSwap) Armed() bool { return f.armed }
func (f *fakeSwap) ExecPending() error {
	f.execs++
	f.armed = false
	return f.execErr
}
func (f *fakeSwap) Disable(err error) { f.disabled = err }
func (f *fakeSwap) Settle()           { f.settled++ }

// A runtime that stopped for a self-update hands the swap to `daemon start`,
// after its teardown. A swap that fails leaves the
// old binary in place, so the runtime runs again on it, with auto-update off,
// instead of leaving the machine with no daemon.
func TestRunSelfUpdatingSwapsAndRecoversFromAFailedSwap(t *testing.T) {
	upgradeExit := fmt.Errorf("tools-daemon: %w", daemonruntime.ErrUpgradeExit)

	swap := &fakeSwap{armed: true, execErr: errors.New("no space left on device")}
	starts := 0
	err := runSelfUpdating(t.TempDir(), func() error {
		starts++
		if starts == 1 {
			return upgradeExit
		}
		return nil
	}, swap)
	require.NoError(t, err)
	require.Equal(t, 2, starts, "the runtime runs again on the old binary")
	require.Equal(t, 1, swap.execs)
	require.ErrorContains(t, swap.disabled, "no space left")

	// An upgrade exit with no swap armed (a managed drain's) is returned as is.
	swap = &fakeSwap{}
	require.ErrorIs(t, runSelfUpdating(t.TempDir(), func() error { return upgradeExit }, swap), daemonruntime.ErrUpgradeExit)
	require.Zero(t, swap.execs)
	require.Equal(t, 1, swap.settled, "it exits only once no binary is half installed")

	// No updater at all: the runtime's error is the answer.
	require.ErrorIs(t, runSelfUpdating(t.TempDir(), func() error { return upgradeExit }, nil), daemonruntime.ErrUpgradeExit)
}

// A daemon told to stop while the update is installed stops: it does not run
// again on either binary, and leaves no record that says it comes back.
func TestRunSelfUpdatingKeepsAStop(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, daemonstate.Init(dir, daemonstate.Startup{}))
	swap := &fakeSwap{armed: true, execErr: hotswap.ErrStopping}
	starts := 0
	require.NoError(t, runSelfUpdating(dir, func() error { starts++; return daemonruntime.ErrUpgradeExit }, swap))
	require.Equal(t, 1, starts)
	require.NoError(t, swap.disabled)
	_, err := daemonstate.Read(dir)
	require.ErrorIs(t, err, os.ErrNotExist)
}
