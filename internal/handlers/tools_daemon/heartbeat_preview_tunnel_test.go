// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// The lease is written only when the tunnel opens or closes, not on every
// heartbeat, and never for a machine that has none.
func TestRecordPreviewTunnel(t *testing.T) {
	var writes []bool
	svc := newTestServiceWithLeases(&MockRepository{}, &MockAttachments{
		SetDaemonAttachmentPreviewTunnelFunc: func(_ context.Context, _ string, open bool) error {
			writes = append(writes, open)
			return nil
		},
	}, nil)
	t.Cleanup(svc.Close)
	conn := &daemonConnection{daemonID: "daemon-1", userID: "user-1"}
	for _, open := range []bool{false, true, true, false, false} {
		svc.recordPreviewTunnel(context.Background(), conn, open)
	}
	require.Equal(t, []bool{true, false}, writes)
}
