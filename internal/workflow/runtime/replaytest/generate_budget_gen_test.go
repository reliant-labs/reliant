// Copyright (c) 2026 Reliant Labs

//go:build replayfixtures

package replaytest

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/store"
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

// TestGenerateFixture_StoppedAgentOwnBudget pins a run that resumes a sub-agent
// its predecessor left stopped, with what that agent had left of its own budget
// (stopped-agent-keeps-own-budget): one tool call of two. The history kept is
// that second execution's.
func TestGenerateFixture_StoppedAgentOwnBudget(t *testing.T) {
	spawnCall := ToolCall("call-spawn-1", "spawn", `{"preset":"general","prompt":"`+subAgentFailureMarker+` Implement the change."}`)
	work := func(label string) Turn {
		return Turn{Text: "Working.", ToolCalls: []message.ToolCall{ToolCall(label, tools.ShellToolName, `{"command":"echo working"}`)}}
	}
	var h *Harness
	chatIDs := make(chan string, 1)
	parentWaiting := make(chan struct{})
	rings := make(chan rung, 1)
	var agent atomic.Value // the sub-agent's thread, set once the run has continued
	script := NewScriptedLLM(
		Turn{Text: "I'll delegate this to a sub-agent.", ToolCalls: []message.ToolCall{spawnCall}},
		Turn{Text: "Waiting on the sub-agent.", During: func() { close(parentWaiting) }},
		work("call-bash-1"),
		Turn{Text: "The sub-agent stopped."},
		Turn{Text: "Closing.", During: func() {
			id := <-chatIDs
			thread := wfruntime.DeterministicWorkflowID(id, spawnCall.ID)
			if err := h.queueAgentMessage(id, thread, "Carry on from where you stopped."); err != nil {
				rings <- rung{err: err}
				return
			}
			agent.Store(thread)
			rings <- ringAsNoPerson(h, id, thread)
		}},
		// The successor: the agent's last call, then the root.
		work("call-bash-2"),
		Turn{Text: "Waiting on the sub-agent again."},
		Turn{Text: "The sub-agent finished."},
		Turn{Text: "Closing again."},
	)
	// The agent's second request is refused, and only that one. In the successor
	// the root asks once the agent is done, so the script's order holds.
	var requests atomic.Int32
	script.FailWhen(func(msgs []message.Message) error {
		if conversationMentions(msgs, subAgentFailureMarker) {
			<-parentWaiting
			if requests.Add(1) == 2 {
				return stoppedAgentFailure()
			}
			return nil
		}
		if thread, ok := agent.Load().(string); ok {
			h.WaitWorkflowStatus(thread, db.Completed())
		}
		return nil
	})
	h = newHarness(t, script)
	presets, err := projectconfig.EncodeCatalogJSON([]projectconfig.StoredPreset{{
		Name: "general", RelativePath: projectconfig.PresetsDir + "/general.yaml",
		YAMLContent: "name: general\ntag: agent\nparams:\n  max_tool_calls: 2\n  tools:\n  - tag:coding:core\n",
	}})
	require.NoError(t, err)
	require.NoError(t, store.UpsertProjectConfigRecord(h.Ctx, h.Stack.Repo.ORM(), &db.ProjectConfigRecord{
		ProjectID: h.ProjectID, DaemonID: "replayfix-daemon-" + shortID(), ProjectPresetsJSON: presets, PushedAt: time.Now().UTC(),
	}), "a preset that caps the sub-agent")

	chatID := startLateMessageRun(t, h, "Please delegate a task to a sub-agent")
	chatIDs <- chatID
	require.NoError(t, (<-rings).err, "the wake must reach the ending run")
	h.eventually("the successor's turns", func() (bool, string) {
		return h.LLM.Exhausted() || h.LLM.Consumed() == h.LLM.Scripted(), "turns not yet consumed"
	})
	h.WaitTemporalWorkflowDone(chatID)
	h.WaitWorkflowStatus(chatID, db.Completed())
	h.ExportHistory(chatID, "stopped_agent_own_budget")
}
