// Copyright (c) 2025 Reliant Labs
package tools_daemon

import (
	"fmt"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

func TestDaemonStreamStatus(t *testing.T) {
	t.Parallel()

	require.NoError(t, daemonStreamStatus(nil))
	require.Same(t, errDaemonSuperseded, daemonStreamStatus(errDaemonSuperseded),
		"the supersede signal is the one Aborted the daemon must still see")
	require.Equal(t, connect.CodeAborted, svcerr.Code(daemonStreamStatus(fmt.Errorf("stream: %w", errDaemonSuperseded))))
	require.Same(t, errGatewayDraining, daemonStreamStatus(errGatewayDraining))

	for name, err := range map[string]error{
		"forge conflict":  storageConflict(),
		"wrapped for rpc": svcerr.WrapOr(storageConflict(), svcerr.Internal("failed to persist daemon registration")),
		"bare aborted":    svcerr.Aborted("conflict"),
	} {
		got := daemonStreamStatus(err)
		require.Equal(t, connect.CodeUnavailable, svcerr.Code(got), name)
		require.ErrorIs(t, got, svcerr.ErrAborted, "%s: the conflict stays the cause, for the log", name)
	}
}
