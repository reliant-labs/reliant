// Copyright (c) 2026 Reliant Labs
//go:build linux

package daemon

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/credsandbox"
)

// NoNetwork reaches the sandbox from both of the in-process client's paths.
func TestLocalClient_NoNetwork(t *testing.T) {
	self, err := os.Executable()
	require.NoError(t, err)
	if err := credsandbox.Available(self); err != nil {
		t.Skipf("this host does not allow the sandbox: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	req := &RunCommandRequest{
		Command: "(exec 3<>/dev/tcp/127.0.0.1/" + strconv.Itoa(ln.Addr().(*net.TCPAddr).Port) +
			") 2>/dev/null && echo REACHED || echo ALONE",
		WorkingDir:  t.TempDir(),
		Credentials: "none",
		NoNetwork:   true,
	}
	c := NewLocalClient()

	res, err := c.RunCommand(context.Background(), req)
	require.NoError(t, err)
	assert.Contains(t, res.Stdout, "ALONE", res.Combined)

	id, err := c.StartBackground(context.Background(), req)
	require.NoError(t, err)
	var out *ProcessOutput
	testkit.Eventually(t, "the background command's output", func() bool {
		out, err = c.GetProcessOutput(context.Background(), id, &OutputOpts{})
		return err == nil && strings.Contains(out.Output, "ALONE")
	})
	assert.NotContains(t, out.Output, "REACHED")
}
