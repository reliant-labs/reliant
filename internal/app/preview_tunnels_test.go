// Copyright (c) 2026 Reliant Labs
package app

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/config"
)

// An advertise address with no port is a boot error, never a lookup reply
// that names the wrong endpoint.
func TestPreviewTunnelsRefuseAnAdvertiseAddressWithoutAPort(t *testing.T) {
	_, err := NewPreviewTunnels(PreviewTunnelsDeps{Gateway: &config.GatewayConfig{
		PreviewTunnelPort:          9192,
		PreviewTunnelAdvertiseAddr: "k3d-control-plane-v2-server-0",
	}})
	require.ErrorContains(t, err, "PREVIEW_TUNNEL_ADVERTISE_ADDR")
}
