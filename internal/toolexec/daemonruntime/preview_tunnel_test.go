// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"io"
	"net"
	"net/http"
	"strconv"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth/oauthcallback"
	"github.com/reliant-labs/reliant/internal/auth/oauthhelper"
	"github.com/reliant-labs/reliant/internal/ownports"
	"github.com/reliant-labs/reliant/internal/toolexec/bootstrap"
)

// Only a self-hosted machine opens a tunnel: a cloud machine has its pod
// forwarder, and a server-mode daemon is dialed by the gateway.
func TestPreviewTunnelOpensOnSelfHostedMachinesOnly(t *testing.T) {
	require.True(t, previewTunnelHost(StartOptions{}), "a laptop (the platform declared nothing)")
	require.True(t, previewTunnelHost(StartOptions{Host: Host{DaemonType: "self_hosted"}}))
	require.False(t, previewTunnelHost(StartOptions{Host: Host{DaemonType: daemonTypeManaged}}))
	require.False(t, previewTunnelHost(StartOptions{Host: Host{FrontendPort: 9191}}))
	require.False(t, previewTunnelHost(StartOptions{BootstrapConfig: bootstrap.DaemonBootstrapConfig{ServerMode: true}}))
}

// A self-hosted machine's forwarder refuses every port the daemon and its
// helpers listen on, and words its answers for a machine, not a workspace.
func TestMachineForwarderRefusesTheDaemonsOwnPorts(t *testing.T) {
	own, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	tracked := ownports.Track(own)
	defer tracked.Close()
	ownPort := tracked.Addr().(*net.TCPAddr).Port

	f := NewMachinePreviewForwarder(machineReservedPort)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- f.Serve(ctx, ln) }()
	defer func() {
		cancel()
		require.NoError(t, testkit.Receive(t, "Serve to return", (<-chan error)(served)))
	}()
	base := "http://" + ln.Addr().String()

	for _, port := range []int{ownPort, oauthhelper.DefaultPort, oauthcallback.CodexCallbackPort} {
		resp, err := http.Get(base + "/" + strconv.Itoa(port) + "/")
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusForbidden, resp.StatusCode, "port %d", port)
		require.Contains(t, string(body), "the Reliant daemon on this machine")
	}

	require.NoError(t, tracked.Close())
	resp, err := http.Get(base + "/" + strconv.Itoa(ownPort) + "/")
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusBadGateway, resp.StatusCode, "a port the daemon let go of is the user's again")
	require.Contains(t, string(body), "nothing is listening on port "+strconv.Itoa(ownPort)+" on this machine")
}

func TestRegisteredSignalFiresOnce(t *testing.T) {
	var r registeredSignal
	ch := r.wait()
	select {
	case <-ch:
		t.Fatal("fired before registration")
	default:
	}
	r.fire()
	r.fire()
	testkit.Receive(t, "the signal", ch)
	testkit.Receive(t, "a later wait", r.wait())
}
