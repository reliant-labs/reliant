// Copyright (c) 2026 Reliant Labs

//go:build replayfixtures

package replaytest

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/store"
	wfruntime "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// lateMessageWorkflowName is an agent on the root thread followed by a finally
// step that asks the model once more. That call is in flight after the agent's
// last turn, while the run is ending: the window a late wake is about.
const lateMessageWorkflowName = "replay-late-message"

const lateMessageWorkflowYAML = `name: replay-late-message
apiVersion: "0.0.5"

entry: [work]

inputs:
  model:
    type: model
    default:
      tags: [flagship]

nodes:
  - id: work
    type: workflow
    ref: builtin://agent
    args:
      model: "{{inputs.model}}"
      mode: auto

finally:
  sequence:
    - id: ask
      type: save_message
      args:
        role: user
        content: Close the work.
    - id: closing
      type: call_llm
      args:
        model: "{{inputs.model}}"
`

// startLateMessageRun starts the workflow and returns its chat's id.
func startLateMessageRun(t *testing.T, h *Harness, prompt string) string {
	t.Helper()
	now := time.Now().UTC()
	require.NoError(t, workflowdraftstest.New(t, h.Stack.Repo).CreateWorkflowDraft(h.Ctx, &db.WorkflowDraft{
		ID: uuid.NewString(), UserID: h.UserID, Name: lateMessageWorkflowName, Slug: lateMessageWorkflowName,
		Definition: lateMessageWorkflowYAML, Status: db.WorkflowDraftStatusComplete, CreatedAt: now, UpdatedAt: now,
	}), "create late message workflow draft")
	return h.StartChat(lateMessageWorkflowName, prompt, nil).Chat.Id
}

// rung is the execution a doorbell was rung in.
type rung struct {
	runID string
	err   error
}

// ringAsNoPerson rings thread's doorbell as another run's or agent's message
// does.
func ringAsNoPerson(h *Harness, chatID, thread string) rung {
	desc, err := h.Stack.Temporal.DescribeWorkflowExecution(h.Ctx, chatID, "")
	if err != nil {
		return rung{err: err}
	}
	return rung{
		runID: desc.GetWorkflowExecutionInfo().GetExecution().GetRunId(),
		err: h.Stack.Temporal.SignalWorkflow(h.Ctx, chatID, "", wfruntime.ThreadWakeSignalName,
			wfruntime.ThreadWakeSignal{Thread: thread, Reason: threadwake.ReasonMailbox, KeepsRunIdentity: true}),
	}
}

// exportEndedByWake exports the execution the doorbell rang in, which continued
// as new for it, once the chat's run is over.
func (h *Harness) exportEndedByWake(chatID string, first rung, name string) {
	h.T.Helper()
	require.NoError(h.T, first.err, "the wake must reach the ending run")
	h.eventually("the successor's turns", func() (bool, string) {
		return h.LLM.Exhausted() || h.LLM.Consumed() == h.LLM.Scripted(), "turns not yet consumed"
	})
	h.WaitTemporalWorkflowDone(chatID)
	h.WaitWorkflowStatus(chatID, db.Completed())
	h.ExportRunHistory(chatID, first.runID, name)
}

// TestGenerateFixture_LateMessageAtRunEnd pins a run woken on its root thread
// after its last turn by a message no person sent: it continues as a fresh run
// instead of completing. The history kept is that first execution's.
func TestGenerateFixture_LateMessageAtRunEnd(t *testing.T) {
	var h *Harness
	chatIDs := make(chan string, 1)
	rings := make(chan rung, 1)
	script := NewScriptedLLM(
		Turn{Text: "Done."},
		Turn{Text: "Closing.", During: func() {
			id := <-chatIDs
			if err := h.queueAgentMessage(id, id, "One more thing."); err != nil {
				rings <- rung{err: err}
				return
			}
			rings <- ringAsNoPerson(h, id, id)
		}},
		// The successor: its agent reads the message, then the finally step.
		Turn{Text: "Read it."},
		Turn{Text: "Closing again."},
	)
	h = newHarness(t, script)
	chatID := startLateMessageRun(t, h, "Do the work")
	chatIDs <- chatID
	h.exportEndedByWake(chatID, <-rings, "late_message_at_run_end")
}

// TestGenerateFixture_LateMessageForStoppedAgent is the same window with the
// message for a sub-agent that stopped on an error: the run continues as one
// that resumes the agent.
func TestGenerateFixture_LateMessageForStoppedAgent(t *testing.T) {
	const resumeText = "Carry on from where you stopped."
	spawnCall := ToolCall("call-spawn-1", "spawn", `{"preset":"general","prompt":"`+subAgentFailureMarker+` Implement the change."}`)
	var h *Harness
	chatIDs := make(chan string, 1)
	parentWaiting := make(chan struct{})
	rings := make(chan rung, 1)
	script := NewScriptedLLM(
		Turn{Text: "I'll delegate this to a sub-agent.", ToolCalls: []message.ToolCall{spawnCall}},
		Turn{Text: "Waiting on the sub-agent.", During: func() { close(parentWaiting) }},
		Turn{Text: "The sub-agent stopped."},
		Turn{Text: "Closing.", During: func() {
			id := <-chatIDs
			agent := wfruntime.DeterministicWorkflowID(id, spawnCall.ID)
			if err := h.queueAgentMessage(id, agent, resumeText); err != nil {
				rings <- rung{err: err}
				return
			}
			rings <- ringAsNoPerson(h, id, agent)
		}},
		// The successor: the resumed agent and the root run a turn each, in
		// either order, then the root reads the agent's report.
		Turn{Text: "Carrying on."},
		Turn{Text: "Carrying on."},
		Turn{Text: "The sub-agent finished after all."},
		Turn{Text: "Closing again."},
	)
	// The agent's first request is refused, and only that one.
	var refused atomic.Bool
	script.FailWhen(func(msgs []message.Message) error {
		if !conversationMentions(msgs, subAgentFailureMarker) || refused.Load() {
			return nil
		}
		refused.Store(true)
		<-parentWaiting
		return stoppedAgentFailure()
	})
	h = newHarness(t, script)
	chatID := startLateMessageRun(t, h, "Please delegate a task to a sub-agent")
	chatIDs <- chatID
	h.exportEndedByWake(chatID, <-rings, "late_message_for_stopped_agent")
}

// TestGenerateFixture_ResumeByRunAtRunEnd is the same window with a resume
// instead of a message: another run resumes the chat (control_run), and the run
// continues as one that resumes its stopped agent.
func TestGenerateFixture_ResumeByRunAtRunEnd(t *testing.T) {
	spawnCall := ToolCall("call-spawn-1", "spawn", `{"preset":"general","prompt":"`+subAgentFailureMarker+` Implement the change."}`)
	var h *Harness
	chatIDs := make(chan string, 1)
	parentWaiting := make(chan struct{})
	rings := make(chan rung, 1)
	script := NewScriptedLLM(
		Turn{Text: "I'll delegate this to a sub-agent.", ToolCalls: []message.ToolCall{spawnCall}},
		Turn{Text: "Waiting on the sub-agent.", During: func() { close(parentWaiting) }},
		Turn{Text: "The sub-agent stopped."},
		Turn{Text: "Closing.", During: func() { rings <- resumeAsRun(h, <-chatIDs) }},
		// The successor's turns are the ones above.
		Turn{Text: "Carrying on."},
		Turn{Text: "Carrying on."},
		Turn{Text: "The sub-agent finished after all."},
		Turn{Text: "Closing again."},
	)
	// The agent's first request is refused, and only that one.
	var refused atomic.Bool
	script.FailWhen(func(msgs []message.Message) error {
		if !conversationMentions(msgs, subAgentFailureMarker) || refused.Load() {
			return nil
		}
		refused.Store(true)
		<-parentWaiting
		return stoppedAgentFailure()
	})
	h = newHarness(t, script)
	chatID := startLateMessageRun(t, h, "Please delegate a task to a sub-agent")
	chatIDs <- chatID
	h.exportEndedByWake(chatID, <-rings, "resume_by_run_at_run_end")
}

// resumeAsRun sends the wake a resume another run asked for sends. The mark is
// spelled as on the wire, so code from before it can record the history.
func resumeAsRun(h *Harness, chatID string) rung {
	desc, err := h.Stack.Temporal.DescribeWorkflowExecution(h.Ctx, chatID, "")
	if err != nil {
		return rung{err: err}
	}
	return rung{
		runID: desc.GetWorkflowExecutionInfo().GetExecution().GetRunId(),
		err: h.Stack.Temporal.SignalWorkflow(h.Ctx, chatID, "", wfruntime.CapacityWakeSignalName,
			map[string]any{"all_stopped": true, "keeps_run_identity": true}),
	}
}

// queueAgentMessage queues text for thread, as spawn_send does before it rings.
func (h *Harness) queueAgentMessage(chatID, thread, text string) error {
	return store.EnqueueAgentMessage(h.Ctx, h.Stack.Repo.ORM(), &core.AgentMessage{
		ID: uuid.NewString(), ChatID: chatID, FromThreadID: chatID, ToThreadID: thread,
		Kind: core.AgentMessageKindMessage, Subject: "carry on", Body: text,
		Status: core.AgentMessageStatusQueued, CreatedAt: time.Now(),
	})
}
