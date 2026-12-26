// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package hotswap

import (
	"os"
	"syscall"
	"testing"
	"time"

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

// stoppedMidway is an owner whose process is told to stop while it hands over.
type stoppedMidway struct {
	t     *testing.T
	free  chan struct{} // closed once AwaitNoSwap returned
	early bool          // it returned before the commands were back
}

func (o *stoppedMidway) HandOff(bool) ([]Process, func()) {
	require.NoError(o.t, syscall.Kill(os.Getpid(), syscall.SIGTERM))
	testkit.Eventually(o.t, "the stop is seen", StopAsked)
	go func() { defer close(o.free); AwaitNoSwap() }()
	return nil, func() {
		select {
		case <-o.free:
			o.early = true
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// A stop in the middle of a handoff: the exec is not made, the commands come
// back, and only then does AwaitNoSwap let anybody end them.
func TestAwaitNoSwapWaitsForTheCommandsToComeBack(t *testing.T) {
	require.False(t, StopAsked())
	listener := StopSignals()
	t.Cleanup(func() { <-stops.asked; <-listener })
	o := &stoppedMidway{t: t, free: make(chan struct{})}
	SetOwner(KindBackground, o)
	t.Cleanup(func() { owners.byKind = nil })

	require.ErrorIs(t, SwapExec("/nonexistent/reliant", []string{"reliant"}, nil), ErrStopping)
	testkit.Receive(t, "the end of the swap", o.free)
	require.False(t, o.early, "AwaitNoSwap returned while the commands were handed over")
}
