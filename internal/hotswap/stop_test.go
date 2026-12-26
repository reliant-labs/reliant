// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package hotswap

import (
	"os"
	"syscall"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

// Once the process was told to stop, no swap starts, no exec is made, and the
// commands stay with this image, which ends them.
func TestNoSwapOnceToldToStop(t *testing.T) {
	require.False(t, StopAsked())
	listener := StopSignals()
	require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGTERM))
	// The stop is known before anybody has read the signal.
	testkit.Eventually(t, "the stop is seen", StopAsked)
	t.Cleanup(func() { <-stops.asked })
	require.Equal(t, syscall.SIGTERM, testkit.Receive(t, "the signal", listener))

	o := &fakeOwner{}
	SetOwner(KindBackground, o)
	t.Cleanup(func() { owners.byKind = nil })
	for _, exec := range []func(string, []string, []string) error{SwapExec, RevertExec, execPlain} {
		require.ErrorIs(t, exec("/nonexistent/reliant", []string{"reliant"}, nil), ErrStopping)
	}
	require.ErrorIs(t, Exec("/nonexistent/reliant", []string{"reliant"}, nil, &Handoff{}), ErrStopping)
	require.Empty(t, o.canTake)
}
