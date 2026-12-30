// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/llm/tools"
)

const catalogTestProcess = "RELIANT_TEST_CATALOG_PROCESS"

// A daemon does not load the integration catalog to register, nor to run a tool
// that has nothing to do with it, a built-in or an MCP server's. In a process of
// its own, because any other test may have loaded it.
func TestADaemonDoesNotLoadTheIntegrationCatalog(t *testing.T) {
	if os.Getenv(catalogTestProcess) == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
		cmd.Env = append(os.Environ(), catalogTestProcess+"=1")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		require.Contains(t, string(out), "--- PASS: "+t.Name(), "the test ran in its process")
		return
	}

	d, err := newDaemonClient(testBootstrapConfig(t.TempDir()), Host{}, Guards{})
	require.NoError(t, err)
	require.Contains(t, d.capabilities, tools.ShellToolName)
	require.False(t, catalog.Loaded(), "making the list of its tools loaded it")

	s := useTestSession(d, 8)
	call := func(name, input string) *reliantv1.ToolResponse {
		d.executeTool(s, &reliantv1.ToolRequest{RequestId: "req-" + name, ToolCallId: "call-" + name, ToolName: name, ToolInput: input,
			ContextJson: `{"chat_id":"chat-catalog","worktree":{"path":"` + t.TempDir() + `"}}`, TimeoutMs: 60_000})
		return sentToolResponse(t, s)
	}
	r := call(tools.ShellToolName, `{"command":"echo here"}`)
	require.True(t, r.GetSuccess() && strings.Contains(r.GetContent(), "here"), "%v", r)
	require.False(t, catalog.Loaded(), "a shell call loaded it")
	require.False(t, call(tools.ToolFetch, `{"url":"http://127.0.0.1:1/"}`).GetErrorCode() == "TOOL_NOT_FOUND")
	require.False(t, catalog.Loaded(), "a fetch loaded it")
	call(tools.MCPToolPrefix+"none__none", `{}`)
	require.False(t, catalog.Loaded(), "a call of an MCP tool loaded it")
	require.True(t, tools.IsPreemptable(tools.ToolShellWait))
	require.False(t, catalog.Loaded(), "asking whether a wait can be cut short loaded it")
}
