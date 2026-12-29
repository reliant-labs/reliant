// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// A daemon that stops for a self-update ends its half of the stream and takes
// the gateway's end for "everything was read" (gatewaySession.finish): it comes
// after the last output was passed on, and it is not an error.
func TestADaemonThatEndsItsHalfHasBeenRead(t *testing.T) {
	const chunks = 100
	svc := newTestService(newOwnershipRepo(map[string]string{}))
	t.Cleanup(svc.Close)
	daemonID := uuid.NewString()
	stream, err := connectAs(t, svc, "user-A", daemonID, daemonID)
	require.NoError(t, err)

	svc.mu.RLock()
	conn := svc.connections[daemonID]
	svc.mu.RUnlock()
	require.NotNil(t, conn)
	sub := toolexec.NewTerminalOutputQueue("term-1", chunks, 0)
	conn.terminalSubsMu.Lock()
	conn.terminalSubs["term-1"] = []*toolexec.TerminalOutputQueue{sub}
	conn.terminalSubsMu.Unlock()

	want := ""
	for i := range chunks {
		chunk := fmt.Sprintf("%d\n", i)
		want += chunk
		require.NoError(t, stream.Send(&reliantv1.DaemonMessage{Message: &reliantv1.DaemonMessage_TerminalOutput{
			TerminalOutput: &reliantv1.TerminalOutputMessage{SessionId: "term-1", Data: []byte(chunk)},
		}}))
	}
	require.NoError(t, stream.CloseRequest())
	for err == nil {
		_, err = stream.Receive()
	}
	require.True(t, errors.Is(err, io.EOF), "the stream ended with %v", err)

	got := ""
	for range chunks {
		got += string((<-sub.C()).Data)
	}
	require.Equal(t, want, got)
}
