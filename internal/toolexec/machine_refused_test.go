// Copyright (c) 2026 Reliant Labs

package toolexec

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/rctx"
)

const notTheirProject = "this chat can't use a machine for this project"

// A call refused a machine reaches none, wherever its tool runs, and a tool
// that needed one answers with the reason.
func TestMachineRefused_NothingReachesAMachine(t *testing.T) {
	for name, tc := range map[string]struct{ tool, input, answer string }{
		"on the daemon":              {tools.ShellToolName, `{"command":"pwd"}`, notTheirProject},
		"an MCP tool":                {"mcp__chrome-devtools__new_page", `{}`, notTheirProject},
		"through the daemon client":  {tools.ToolView, `{"file_path":"/etc/hosts"}`, notTheirProject},
		"preferring the daemon":      {tools.ToolFetch, fetchOnServerInput, serverFetchRefusal},
		"a write through the client": {tools.ToolWrite, `{"file_path":"/tmp/never","content":"x"}`, notTheirProject},
		"an edit through the client": {tools.ToolEdit, `{"file_path":"/tmp/never","old_string":"a","new_string":"b"}`, notTheirProject},
	} {
		t.Run(name, func(t *testing.T) {
			router := &preferDaemonRouter{resp: daemonAnswer("from the daemon")}
			executor, probe := newPreferDaemonExecutor(router)
			req := placementTestRequest(tc.tool)
			dir := t.TempDir()
			req.ProjectPath, req.WorktreePath = dir, dir
			req.ToolInput, req.MachineRefused = tc.input, notTheirProject

			res, err := executor.ExecuteTool(context.Background(), req)
			require.NoError(t, err)

			assert.Empty(t, router.toolsSent)
			assert.Zero(t, probe.handed)
			assert.True(t, res.IsError)
			assert.Contains(t, res.Content, tc.answer)
		})
	}
}

// Its MCP servers are on the machine too.
func TestMachineRefused_BindsNoMCPRuntime(t *testing.T) {
	binder := NewDaemonMCPContextBinder(&recordingDaemonRouter{})
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "u")
	call := rctx.NewToolContext(ctx, "c", "c", nil, nil)

	assert.NotNil(t, binder.Bind(call).MCP)
	assert.Nil(t, binder.Bind(call.WithDaemon(daemon.Refused(assert.AnError))).MCP)
}
