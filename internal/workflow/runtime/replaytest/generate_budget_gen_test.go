// Copyright (c) 2026 Reliant Labs

//go:build replayfixtures

package replaytest

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/models/message"
	wfruntime "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// TestGenerateFixture_LateMessageOnUsedUpBudget pins a sub-agent that one of the
// run's own agents writes to during its last turn, on a budget its parent has
// used up by starting it: it completes without another turn
// (budget-holds-for-restarts).
func TestGenerateFixture_LateMessageOnUsedUpBudget(t *testing.T) {
	spawnCall := ToolCall("call-spawn-1", "spawn", `{"preset":"general","prompt":"Implement the change."}`)
	var h *Harness
	chatIDs := make(chan string, 1)
	rings := make(chan error, 1)
	script := NewScriptedLLM(
		Turn{Text: "I'll delegate this to a sub-agent.", ToolCalls: []message.ToolCall{spawnCall}},
		Turn{Text: "The change is made.", During: func() {
			id := <-chatIDs
			agent := wfruntime.DeterministicWorkflowID(id, spawnCall.ID)
			if err := h.queueAgentMessage(id, agent, "One more thing."); err != nil {
				rings <- err
				return
			}
			rings <- h.Stack.Temporal.SignalWorkflow(h.Ctx, id, "", wfruntime.ThreadWakeSignalName,
				wfruntime.ThreadWakeSignal{Thread: agent, Reason: threadwake.ReasonMailbox, KeepsRunIdentity: true, FromOwnAgent: true})
		}},
	)
	h = newHarness(t, script)
	workflowID := h.StartChat("builtin://agent", "Please delegate a task to a sub-agent", map[string]any{
		"mode": "auto", "max_tool_calls": 1,
	}).WorkflowId
	chatIDs <- workflowID
	require.NoError(t, <-rings, "the message must reach the run")
	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	h.ExportHistory(workflowID, "late_message_on_used_up_budget")
}
