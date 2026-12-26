// Copyright (c) 2025 Reliant Labs
package daemonruntime

import (
	"context"
	"encoding/json"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// newWaitingClient wires a daemon client with a real local executor and a
// background process for shell_wait to wait on.
func newWaitingClient(t *testing.T) (*daemonClient, string) {
	t.Helper()
	if testing.Short() {
		t.Skip("-short: spawns and kills a real background process; runs in the full lane")
	}
	local := daemon.NewLocalClient()
	localExec := toolexec.NewLocalToolExecutor(tools.NewToolsFactory(&tools.ToolsOptions{
		ShellPlatform: tools.ShellPlatformFromGOOS(runtime.GOOS),
	}))
	localExec.SetDaemonClient(local)

	d := newTestDaemonClient("daemon-preempt", "user-preempt")
	d.localExecutor = localExec
	useTestSession(d, 8)

	processID, err := local.StartBackground(context.Background(), &daemon.RunCommandRequest{
		Command:    "exec sleep 30",
		WorkingDir: t.TempDir(),
		ChatID:     "chat-preempt", // waitRequest's: a call reaches only its own chat's processes
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = local.KillProcess(context.Background(), processID) })
	return d, processID
}

// waitRequest is a shell_wait on processID, of the chat that started it.
func waitRequest(t *testing.T, callID, processID string) *reliantv1.ToolRequest {
	t.Helper()
	input, err := json.Marshal(map[string]any{"process_id": processID, "timeout_seconds": 60})
	require.NoError(t, err)
	ctxJSON, err := json.Marshal(map[string]any{
		"chat_id":  "chat-preempt",
		"worktree": map[string]any{"path": t.TempDir()},
	})
	require.NoError(t, err)
	return &reliantv1.ToolRequest{
		RequestId:   callID,
		ToolCallId:  callID,
		ToolName:    tools.ToolShellWait,
		ToolInput:   string(input),
		ContextJson: string(ctxJSON),
		TimeoutMs:   120_000,
	}
}

func cancelWith(t *testing.T, d *daemonClient, callID, reason string) {
	t.Helper()
	require.NoError(t, d.handleServerMessage(context.Background(), nil, &reliantv1.ServerMessage{
		Message: &reliantv1.ServerMessage_ToolCancel{
			ToolCancel: &reliantv1.ToolExecutionCancel{RequestId: callID, Reason: reason},
		},
	}))
}

// A preempted wait sends back its OWN answer — "stopped waiting, still
// running" — instead of the generic "cancelled" every other stop reports. That
// answer is the whole point of ending the wait early, and it is the same
// whether the cancel finds the call waiting or only just registered.
func TestExecuteTool_PreemptedWaitSendsItsOwnAnswer(t *testing.T) {
	const callID = "toolu_preempted"
	for name, preempt := range map[string]func(t *testing.T, d *daemonClient, call *toolCall, processID string){
		"before the wait begins": func(t *testing.T, d *daemonClient, call *toolCall, _ string) {
			cancelWith(t, d, callID, toolexec.PreemptedCancelReason)
			go d.runCall(call)
		},
		"while it waits": func(t *testing.T, d *daemonClient, call *toolCall, processID string) {
			started := lastActive(t, processID)
			go d.runCall(call)
			// It marks the process used as it begins to wait.
			testkit.Eventually(t, "the wait to begin", func() bool { return lastActive(t, processID).After(started) })
			cancelWith(t, d, callID, toolexec.PreemptedCancelReason)
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, processID := newWaitingClient(t)
			preempt(t, d, d.openCall(nil, waitRequest(t, callID, processID)), processID)
			resp := toolResponse(t, d)

			assert.True(t, resp.Success, "content: %s", resp.Content)
			assert.False(t, resp.IsError, "content: %s", resp.Content)
			assert.Contains(t, resp.Content, "Stopped waiting")
			assert.Contains(t, resp.Content, "has not been killed")
		})
	}
}
