// Copyright (c) 2026 Reliant Labs
package ownports

import (
	"net"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTrackHoldsThePortUntilClose(t *testing.T) {
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := raw.Addr().(*net.TCPAddr).Port
	require.False(t, Held(port))

	ln := Track(raw)
	require.True(t, Held(port))
	require.Equal(t, port, ln.Addr().(*net.TCPAddr).Port, "the wrapped listener still names its TCP address")

	require.NoError(t, ln.Close())
	require.False(t, Held(port))
	_ = ln.Close() // a second Close releases nothing twice
	require.False(t, Held(port))
}
