// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package cmd

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/hotswap/hotswaptest"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonruntime"
)

// A swap that fails before its exec took nothing from the drain's reserve: it
// is not left open under the runtime that starts again.
func TestAFailedSwapReleasesTheReservedFiles(t *testing.T) {
	t.Cleanup(hotswap.ReleaseStashes)
	require.NoError(t, hotswap.ReserveStashes(1))
	starts := 0
	require.NoError(t, runSelfUpdating(t.TempDir(), func() error {
		if starts++; starts == 1 {
			return daemonruntime.ErrUpgradeExit
		}
		lift := hotswaptest.LimitFiles(t, 0)
		defer lift()
		_, err := hotswap.Stash(nil)
		require.Error(t, err, "a reserved file was still there")
		return nil
	}, &fakeSwap{armed: true, execErr: errors.New("no space left on device")}))
	require.Equal(t, 2, starts)
}
