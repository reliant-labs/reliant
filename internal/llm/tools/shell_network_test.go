// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/daemon"
)

func TestShellTool_NetworkNone(t *testing.T) {
	for _, bg := range []bool{false, true} {
		d, resp := runShellParams(t, ShellParams{Command: "ls", Credentials: "none", Network: "none", RunInBackground: bg})
		require.False(t, resp.IsError, resp.Content)
		require.Len(t, d.reqs, 1)
		assert.True(t, d.reqs[0].NoNetwork, "background=%v", bg)
	}
	for _, p := range []ShellParams{{Command: "ls", Network: "none"}, {Command: "ls", Credentials: "none", Network: "off"}} {
		d, resp := runShellParams(t, p)
		assert.True(t, resp.IsError, "%+v", p)
		assert.Empty(t, d.reqs, "%+v", p)
	}
}

// The daemon wire does not carry NoNetwork, so a remote client refuses it
// rather than send the command without it.
func TestRemoteClient_RefusesNoNetwork(t *testing.T) {
	c := daemon.NewRemoteClient(nil, "u")
	req := &daemon.RunCommandRequest{Command: "ls", Credentials: "none", NoNetwork: true}

	_, err := c.RunCommand(context.Background(), req)
	assert.ErrorContains(t, err, "network: none")
	_, err = c.StartBackground(context.Background(), daemon.WithCredentialsNone(req))
	assert.ErrorContains(t, err, "network: none")
}
