// Copyright (c) 2025 Reliant Labs
//
//go:build replayfixtures

// Fixture generators: each test drives one representative workflow shape
// end-to-end against a real (ephemeral) Temporal dev server through the
// production worker registration path, then exports the resulting history to
// fixtures/<name>.json. Run via `task replay-fixtures`.
//
// The scenarios deliberately mirror the e2e story suite's shapes
// (e2e/stories/story_*.go) so the pinned histories correspond to flows that
// are known-good end-to-end.

package replaytest

import (
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/chatmarkers"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/machinewait"
	wfruntime "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// TestGenerateFixture_AgentToolLoop pins the plain agent loop:
// StartChat(builtin://agent) → CallLLM → ExecuteTools (real bash through the
// local daemon execution path) → CallLLM → end turn → completion.
func TestGenerateFixture_AgentToolLoop(t *testing.T) {
	script := NewScriptedLLM(
		Turn{
			Text: "Let me run that command.",
			ToolCalls: []message.ToolCall{
				ToolCall("call-bash-1", tools.ShellToolName, `{"command":"echo replay-fixture-agent"}`),
			},
		},
		Turn{Text: "All done — the command ran successfully."},
	)
	h := newHarness(t, script)

	created := h.StartChat("builtin://agent", "Please echo something for me", map[string]any{
		"mode": "auto",
	})
	workflowID := created.WorkflowId

	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	assert.False(t, h.LLM.Exhausted(), "agent loop must not over-consume the script")

	h.ExportHistory(workflowID, "agent_tool_loop")
}

// TestGenerateFixture_StructuredAgentLoop pins the inline sub-workflow + loop
// shape (builtin://structured-agent): a loop node with an inline agent
// pipeline (call_llm → execute_tools edges), one regular-tool iteration and
// one response-tool iteration.
func TestGenerateFixture_StructuredAgentLoop(t *testing.T) {
	script := NewScriptedLLM(
		Turn{
			Text: "Let me check something first.",
			ToolCalls: []message.ToolCall{
				ToolCall("call-bash-1", tools.ShellToolName, `{"command":"echo replay-fixture-structured"}`),
			},
		},
		Turn{
			Text: "Done, submitting my response.",
			ToolCalls: []message.ToolCall{
				ToolCall("call-resp-1", "submit_response", `{"choice":"complete","value":"all good"}`),
			},
		},
	)
	h := newHarness(t, script)

	created := h.StartChat("builtin://structured-agent", "Do a check, then finish", map[string]any{
		"mode": "auto",
	})
	workflowID := created.WorkflowId

	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	assert.False(t, h.LLM.Exhausted())

	h.ExportHistory(workflowID, "structured_agent_loop")
}

// TestGenerateFixture_Spawn pins the spawn shape: a spawn tool call dispatches
// the child agent DETACHED — its own call_llm/execute_tools loop runs inside
// this same Temporal workflow execution (InlineWorkflowExecutor via
// dispatchSpawnBackground / runSpawnInlineChild — see workflow.go) via a
// tracked workflow.Go goroutine, while the spawn tool call itself settles
// immediately with a dispatch handle instead of waiting for the child.
//
// Because the parent no longer blocks on the child, its very next call_llm
// turn (the exit candidate, since it has no tool calls of its own) races the
// child's single turn — either may consume the scripted turn first depending
// on Temporal's coroutine scheduling. Whichever runs second still leaves the
// parent's loop blocked on InlineLoopExecutor.awaitLiveDetachedSpawns until
// the child's completion lands in the parent's mailbox, so the parent takes
// one more call_llm turn after that to react to it. Four scripted turns
// total: parent-turn-1 (spawn call) + {parent-exit-candidate, child's-turn}
// in either order + parent's final turn (after mailbox delivery).
//
// The spawn must name a preset the parent was OFFERED. builtin://agent offers
// spawn with its spawn_presets input, which defaults to general, researcher
// and code_reviewer, and the turn's capability set refuses a spawn naming any
// other preset at execution (#495). A refused spawn dispatches no child, so the
// child's turn and the parent's reaction to it never happen. This scenario
// used to name `implementer`, which builtin://agent has never declared; that
// ran only because presets were not checked against the declaration, and
// stopped exporting ("consumed 2 of 4 scripted turns") once they were.
func TestGenerateFixture_Spawn(t *testing.T) {
	spawnCall := ToolCall("call-spawn-1", "spawn", `{"preset":"general","prompt":"Echo something for the parent."}`)
	script := NewScriptedLLM(
		// Turn 1: parent delegates to a sub-agent via the spawn tool.
		Turn{
			Text:      "I'll delegate this to a sub-agent.",
			ToolCalls: []message.ToolCall{spawnCall},
		},
		// Turns 2-3: race between the parent's exit-candidate turn and the
		// spawned child's only turn — neither has tool calls, so either
		// ordering ends its respective loop the same way.
		Turn{Text: "No tool calls needed right now."},
		Turn{Text: "Child agent here — done."},
		// Turn 4: parent's final turn, reacting to the mailbox-delivered
		// spawn result, no more tool calls.
		Turn{Text: "The sub-agent finished; all done."},
	)
	h := newHarness(t, script)

	created := h.StartChat("builtin://agent", "Please delegate a small task to a sub-agent", map[string]any{
		"mode": "auto",
	})
	workflowID := created.WorkflowId

	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	assert.False(t, h.LLM.Exhausted(), "spawn must not over-consume the script")

	// Checked before ExportHistory so a refused spawn fails with the refusal
	// itself. Left to the turn count, it reads as an auxiliary request having
	// stolen a turn, which is not what happened.
	h.RequireToolCallStatus(spawnCall.ID, core.ToolCallStatusCompleted)

	h.ExportHistory(workflowID, "spawn")
}

// subAgentFailureMarker opens the spawned agent's prompt so the scripted
// driver can fail that agent's requests, and only those (see
// conversationMentions).
const subAgentFailureMarker = "[replay-fixture: this sub-agent's provider is failing]"

// TestGenerateFixture_SpawnFailure pins sub-agent failure isolation: a
// spawned sub-agent's call_llm fails on every attempt, its exhausted step ENDS
// THAT AGENT (subagent-exhaustion-fails-agent marker, a thread-scoped
// WorkflowError, the failed report into the parent's mailbox, the spawn's
// terminal "failed" status), and the parent — never paused — reacts to the
// failure on its next turn and finishes.
//
// The pre-isolation shape of this same scenario — the exhausted step
// self-pausing the whole run until a resume — is frozen in
// fixtures/frozen/2026-10-10-subagent-exhaustion-pauses-run.
func TestGenerateFixture_SpawnFailure(t *testing.T) {
	spawnCall := ToolCall("call-spawn-1", "spawn", `{"preset":"general","prompt":"`+subAgentFailureMarker+` Implement the change."}`)
	script := NewScriptedLLM(
		// Turn 1: the parent delegates.
		Turn{Text: "I'll delegate this to a sub-agent.", ToolCalls: []message.ToolCall{spawnCall}},
		// Turn 2: the parent's exit candidate; it parks on the live agent.
		// The agent's failing attempts consume no turns, so nothing races it.
		Turn{Text: "Waiting on the sub-agent."},
		// Turn 3: the parent reacts to the failed agent_result.
		Turn{Text: "The sub-agent failed; I'll carry on without it."},
	)
	script.FailWhen(func(msgs []message.Message) error {
		if conversationMentions(msgs, subAgentFailureMarker) {
			return errors.New("provider stream stalled: no content for 120s")
		}
		return nil
	})
	h := newHarness(t, script)

	created := h.StartChat("builtin://agent", "Please delegate a task to a sub-agent", map[string]any{
		"mode": "auto",
	})
	workflowID := created.WorkflowId

	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	h.WaitWorkflowStatus(wfruntime.DeterministicWorkflowID(workflowID, spawnCall.ID), db.Failed())
	h.RequireToolCallStatus(spawnCall.ID, core.ToolCallStatusFailed)

	h.ExportHistory(workflowID, "spawn_failure")
}

// stoppedAgentFailure is the error that stops a spawned agent for good: a
// provider that rejects the request outright, which CallLLM fails at once
// rather than retrying. (A provider usage window used to be this scenario's
// failure; it is waited out now — see TestGenerateFixture_UsageLimitWait — and
// the stop-and-report shape it recorded is frozen in
// fixtures/frozen/2026-10-18-usage-limit-pauses-run.)
func stoppedAgentFailure() error {
	return errors.New(`POST "https://api.example.com/v1/messages": 400 Bad Request invalid_request_error`)
}

// TestGenerateFixture_SpawnFailureResumedByMessage pins a stopped sub-agent
// resumed by a message (the 2026-10-13 prod shape, workflow 9fbaace8): the
// spawned agent's first call_llm is rejected by its provider and fails at once,
// the agent stops and reports to its parent, the user messages the stopped
// agent through the production SendAgentMessage handler, and the run relaunches
// it — the message-resumes-stopped-subagent marker, the agent's row and spawn
// card back to running — so its next call_llm reads that message. It reports
// its completion to the parent, which reacts and finishes.
func TestGenerateFixture_SpawnFailureResumedByMessage(t *testing.T) {
	const resumeText = "Switched you to another provider; carry on from where you stopped."
	spawnCall := ToolCall("call-spawn-1", "spawn", `{"preset":"general","prompt":"`+subAgentFailureMarker+` Implement the change."}`)

	var h *Harness
	chatIDs := make(chan string, 1)
	parentWaiting := make(chan struct{})
	sendResult := make(chan error, 1)
	script := NewScriptedLLM(
		// Turn 1: the parent delegates.
		Turn{Text: "I'll delegate this to a sub-agent.", ToolCalls: []message.ToolCall{spawnCall}},
		// Turn 2: the parent's exit candidate; it parks on the live agent.
		// The agent fails only once this turn has read its mailbox, so the
		// failure report always buys the parent the turn below.
		Turn{Text: "Waiting on the sub-agent.", During: func() { close(parentWaiting) }},
		// Turn 3: the parent reads the failure, and the user messages the
		// stopped agent while this turn is in flight.
		Turn{Text: "The sub-agent was rejected by its provider.", During: func() {
			chatID := <-chatIDs
			agentThread := wfruntime.DeterministicWorkflowID(chatID, spawnCall.ID)
			resp, err := h.SendAgentMessage(chatID, agentThread, resumeText)
			if err == nil && !resp.Success {
				err = fmt.Errorf("SendAgentMessage refused: %s", resp.Message)
			}
			sendResult <- err
		}},
		// Turn 4: the resumed agent's first turn, which reads the message.
		Turn{Text: "Picked up where I left off; the change is done."},
		// Turn 5: the parent reacts to the resumed agent's completion.
		Turn{Text: "The sub-agent finished after all."},
	)
	script.FailWhen(func(msgs []message.Message) error {
		if !conversationMentions(msgs, subAgentFailureMarker) || conversationMentions(msgs, resumeText) {
			return nil
		}
		<-parentWaiting
		return stoppedAgentFailure()
	})
	h = newHarness(t, script)

	created := h.StartChat("builtin://agent", "Please delegate a task to a sub-agent", map[string]any{
		"mode": "auto",
	})
	workflowID := created.WorkflowId
	chatIDs <- created.Chat.Id

	require.NoError(t, <-sendResult, "the message to the stopped sub-agent must be accepted")
	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	// The agent's row tells the agent's story: stopped, resumed, completed.
	// Its spawn call ended once, with the failure, and stays that way.
	h.WaitWorkflowStatus(wfruntime.DeterministicWorkflowID(workflowID, spawnCall.ID), db.Completed())
	h.RequireToolCallStatus(spawnCall.ID, core.ToolCallStatusFailed)

	h.ExportHistory(workflowID, "spawn_failure_resumed_by_message")
}

// replayRouterWorkflowYAML is a minimal pitch-deck-shaped workflow: an
// LLM-backed node router (like pitch-deck's `classify`) that dynamically
// dispatches to an inline builtin://agent sub-workflow node. It is stored as
// a user workflow draft so the production StartChat validation + runtime
// ActivityLoadWorkflow draft-loading paths are the ones captured in history.
const replayRouterWorkflowYAML = `name: replay-router
apiVersion: "0.0.5"
description: |
  Minimal router-dispatch workflow used to pin replay compatibility of the
  node-router path (pitch-deck-like classify -> phase dispatch).

entry: [classify]

inputs:
  model:
    type: model
    default:
      tags: [flagship]
  mode:
    type: enum
    enum: [manual, auto]
    default: auto
  tools:
    type: tools
    default: ["tag:coding:default"]

nodes:
  - id: classify
    type: router
    model:
      tags: [fast, smart]
    system_prompt: |
      Classify the user's request to determine which phase to run.
    nodes:
      - id: do_work
        description: "Run the working agent to handle the request."
      - id: skip_work
        description: "Nothing to do - acknowledge and stop."
    fallback: do_work

  - id: do_work
    type: workflow
    ref: builtin://agent
    args:
      tools: "{{inputs.tools}}"
      model: "{{inputs.model}}"
      mode: auto
    thread:
      mode: new
      inject:
        role: user
        content: "Do the work for this request."
    save_message:
      role: assistant
      content: |
        ## Work complete
        {{output.response_text}}

  - id: skip_work
    type: save_message
    args:
      role: assistant
      content: "Nothing to do."

outputs:
  selected: "{{nodes.classify.selected_node}}"
`

// TestGenerateFixture_UsageLimitWait pins a run held for a provider's usage
// limit: the spawned agent's first call_llm is refused with a window whose reset
// is a few seconds away, and instead of stopping and reporting a failure (the
// shape frozen/2026-10-18-usage-limit-pauses-run records) the agent writes its
// wait marker, parks on a durable timer, clears the marker, retries the same
// step and completes. The parent never sees a failure: it parks on the live
// agent, hears the completion and finishes. The reset is seconds out so the
// recording needs no clock tricks; the margin the run adds is shrunk the same
// way (usageLimitMargin is a constant, so the wait is ~30s of real time).
func TestGenerateFixture_UsageLimitWait(t *testing.T) {
	spawnCall := ToolCall("call-spawn-1", "spawn", `{"preset":"general","prompt":"`+subAgentFailureMarker+` Implement the change."}`)
	var refused atomic.Bool
	script := NewScriptedLLM(
		// Turn 1: the parent delegates.
		Turn{Text: "I'll delegate this to a sub-agent.", ToolCalls: []message.ToolCall{spawnCall}},
		// Turn 2: the parent's exit candidate; it parks on the live agent.
		Turn{Text: "Waiting on the sub-agent."},
		// Turn 3: the agent's retried step, after the wait.
		Turn{Text: "The change is done."},
		// Turn 4: the parent reacts to the agent's completion.
		Turn{Text: "The sub-agent finished after waiting out its limit."},
	)
	script.FailWhen(func(msgs []message.Message) error {
		if !conversationMentions(msgs, subAgentFailureMarker) || refused.Load() {
			return nil
		}
		refused.Store(true)
		sentence := chatmarkers.ProviderUsageLimitLead + " (Anthropic, 5-hour window) — resets in a few seconds"
		reset := time.Now().UTC().Add(5 * time.Second).Format(time.RFC3339)
		return fmt.Errorf("LLM streaming error: %s: 429 Too Many Requests",
			chatmarkers.Wrap(chatmarkers.KindProviderUsageLimit, reset, sentence))
	})
	h := newHarness(t, script)

	created := h.StartChat("builtin://agent", "Please delegate a task to a sub-agent", map[string]any{
		"mode": "auto",
	})
	workflowID := created.WorkflowId

	h.WaitTemporalWorkflowDoneWithin(workflowID, 3*time.Minute)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	h.WaitWorkflowStatus(wfruntime.DeterministicWorkflowID(workflowID, spawnCall.ID), db.Completed())
	h.RequireToolCallStatus(spawnCall.ID, core.ToolCallStatusCompleted)
	assert.True(t, refused.Load(), "the agent must have hit the usage limit")

	h.ExportHistory(workflowID, "usage_limit_wait")
}

// TestGenerateFixture_RouterDispatch pins the router-dispatch shape: an LLM
// routing decision (CallLLM with the node_routing_decision response tool)
// followed by dynamic dispatch into an inline agent sub-workflow.
func TestGenerateFixture_RouterDispatch(t *testing.T) {
	script := NewScriptedLLM(
		// Turn 1: the router's routing decision (response tool).
		Turn{
			ToolCalls: []message.ToolCall{
				ToolCall("call-route-1", "node_routing_decision", `{"selected_node":"do_work","reasoning":"The user asked for work to be done."}`),
			},
		},
		// Turn 2: the dispatched agent's final answer (no tools → end turn).
		Turn{Text: "The work is done."},
	)
	h := newHarness(t, script)

	// Store the router workflow as a usable user draft (production custom
	// workflow path).
	now := time.Now().UTC()
	require.NoError(t, workflowdraftstest.New(t, h.Stack.Repo).CreateWorkflowDraft(h.Ctx, &db.WorkflowDraft{
		ID:         uuid.New().String(),
		UserID:     h.UserID,
		Name:       "replay-router",
		Slug:       "replay-router",
		Definition: replayRouterWorkflowYAML,
		Status:     db.WorkflowDraftStatusComplete,
		CreatedAt:  now,
		UpdatedAt:  now,
	}), "create router workflow draft")

	created := h.StartChat("replay-router", "Please do the work", map[string]any{
		"mode": "auto",
	})
	workflowID := created.WorkflowId

	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	assert.False(t, h.LLM.Exhausted())

	h.ExportHistory(workflowID, "router_dispatch")
}

// TestGenerateFixture_PauseResume pins the signal machinery: an ask_question
// block (signal.question.*), a user pause (signal.pause) delivered while
// blocked, question resolution with feedback (loop re-enters and parks on the
// epoch-broadcast pause Await), resume (signal.resume), a second turn, and a
// final Continue that completes the workflow.
func TestGenerateFixture_PauseResume(t *testing.T) {
	script := NewScriptedLLM(
		// Turn 1: no tool calls + ask=true → ask_question blocks the loop.
		Turn{Text: "Here is my first answer."},
		// Turn 2: runs after feedback + resume.
		Turn{Text: "Updated answer incorporating your feedback."},
	)
	h := newHarness(t, script)

	created := h.StartChat("builtin://agent", "Answer, then wait for my feedback", map[string]any{
		"mode": "auto",
		"ask":  true,
	})
	chatID := created.Chat.Id
	workflowID := created.WorkflowId

	// 1. Block on the pending question.
	q1 := h.WaitPendingQuestion(chatID)

	// 2. User pause while blocked (signal.pause; DB status → paused).
	require.NoError(t, h.Pause.PauseWorkflow(h.Ctx, workflowID, chatID, "replay fixture pause"))

	// 3. Resolve WITH feedback → has_feedback=true → the loop wants to
	// re-enter, hits the pause boundary, and parks on workflow.Await until
	// the resume epoch advances. The sleep gives the workflow time to
	// actually reach the Await so the fixture pins the blocked→resumed shape.
	h.ResolveQuestion(q1.ID, []string{"Provide feedback"}, "Please also mention the weather.")
	// forge:lint-disable-next-line forge-test-fixed-sleep: parking on workflow.Await records no history event, so there is nothing to wait for; too short changes the recorded shape, it fails nothing
	time.Sleep(2 * time.Second)

	// 4. Resume (signal.resume) → turn 2 plays → ask_question again.
	require.NoError(t, h.Pause.ResumeWorkflow(h.Ctx, workflowID, chatID, nil))
	q2 := h.WaitPendingQuestion(chatID)
	require.NotEqual(t, q1.ID, q2.ID, "second ask_question must be a fresh question")

	// 5. Continue with no feedback → loop exits → completion.
	h.ResolveQuestion(q2.ID, []string{"Continue"}, "")

	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	assert.False(t, h.LLM.Exhausted())

	h.ExportHistory(workflowID, "pause_resume")
}

// TestGenerateFixture_Compaction pins the compaction edge: a scripted turn
// reports token usage far above a tiny compaction_threshold, so after
// execute_tools the loop routes into the compact node (summary via the
// scripted driver's canned compaction path), then the conversation continues
// in a fresh context window and completes.
func TestGenerateFixture_Compaction(t *testing.T) {
	script := NewScriptedLLM(
		Turn{
			Text: "Working on it.",
			ToolCalls: []message.ToolCall{
				ToolCall("call-bash-1", tools.ShellToolName, `{"command":"echo replay-fixture-compact"}`),
			},
			TokenCount: 5000,
		},
		Turn{Text: "All finished after compaction."},
	)
	h := newHarness(t, script)

	created := h.StartChat("builtin://agent", "Do something token-heavy", map[string]any{
		"mode": "auto",
		// compaction_threshold rides on the model input object (see
		// agent.yaml: args.compaction_threshold ← inputs.model.compaction_threshold).
		"model": map[string]any{"id": "mock", "compaction_threshold": 100},
	})
	workflowID := created.WorkflowId

	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	assert.False(t, h.LLM.Exhausted())

	h.ExportHistory(workflowID, "compaction")
}

// TestGenerateFixture_GreenfieldProbe pins a chat's first turn on the
// greenfield-probe path: StartChat starts the run with
// WorkflowInput.GreenfieldProbe, and the run schedules the GreenfieldProbe
// activity after its status bookkeeping and before its first CallLLM. The
// hermetic worker has no daemon router, so the probe settles as
// skipped_no_daemon_router — the command sequence is the same one a real
// daemon's answer produces, which is what replay pins.
func TestGenerateFixture_GreenfieldProbe(t *testing.T) {
	script := NewScriptedLLM(
		Turn{Text: "Here is how I would build that landing page."},
	)
	h := newHarness(t, script)

	created := h.StartChat("builtin://agent", "Build me a landing page", map[string]any{
		"mode": "auto",
	})
	workflowID := created.WorkflowId

	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	assert.False(t, h.LLM.Exhausted())

	h.ExportHistory(workflowID, "greenfield_probe")
}

// TestGenerateFixture_LateUserMessage pins the loop-exit gate re-entering for
// a thread-wake that arrived after the agent's LAST turn began
// (lateUserWakeChangeID): the run's only turn has no tool calls, nothing is
// queued when it probes its mailbox, so pending_inbox is false and nothing is
// live — and the gate still takes another turn, because the doorbell rang
// since the turn started.
//
// The wake is rung on its own, without a mailbox row. That is the production
// shape in which the input reached the in-flight turn anyway (queued between
// the workflow recording the turn's start and call_llm's drain), and it is the
// only way a generator can reach this gate: the scripted driver runs before
// the turn's end-of-turn mailbox probe, so a row it queued would be caught by
// pending_inbox instead — a different, older path. The second turn finds
// history ending with the assistant and yields without calling the provider,
// so the script holds one turn.
//
// What the gate does is the command sequence pinned here: the version marker
// and the second CallLLM. Which input that turn then reads is payload.
func TestGenerateFixture_LateUserMessage(t *testing.T) {
	var h *Harness
	chatIDs := make(chan string, 1)
	wakeErr := make(chan error, 1)
	script := NewScriptedLLM(
		Turn{
			Text: "Here is my answer.",
			During: func() {
				id := <-chatIDs
				wakeErr <- h.Stack.Temporal.SignalWorkflow(h.Ctx, id, "", wfruntime.ThreadWakeSignalName,
					wfruntime.ThreadWakeSignal{Thread: id, Reason: threadwake.ReasonMailbox})
			},
		},
	)
	h = newHarness(t, script)

	created := h.StartChat("builtin://agent", "Answer a quick question for me", map[string]any{
		"mode": "auto",
	})
	chatIDs <- created.Chat.Id
	workflowID := created.WorkflowId

	require.NoError(t, <-wakeErr, "the wake must reach the running workflow")
	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	assert.False(t, h.LLM.Exhausted())

	h.ExportHistory(workflowID, "late_user_message")
}

// TestGenerateFixture_MachineWait pins a run whose machine is still starting
// when it begins: the preflight check wakes it and polls through a whole wait
// slice without it attaching, the run keeps waiting, the machine attaches, and
// the held message is answered with no resend. The router reports the machine
// up machineWaitUpAfter after the run's first check, which is past the first
// slice (preflightWaitSlice, 60s), so the history always records the run
// continuing to wait after a slice ended — the path a change to how a run
// waits for its machine must keep replaying. Text-only: the router answers
// only what preflight asks.
func TestGenerateFixture_MachineWait(t *testing.T) {
	const machineWaitUpAfter = 65 * time.Second

	script := NewScriptedLLM(Turn{Text: "Your machine is up, and here is the answer."})
	router := &machineStartingRouter{upAfter: machineWaitUpAfter}
	h := newHarnessWith(t, script, toolexec.NewRemoteExecutor(router))

	created := h.StartChat("builtin://agent", "Answer this once my machine is up", map[string]any{
		"mode": "auto",
	})
	workflowID := created.WorkflowId

	h.WaitTemporalWorkflowDoneWithin(workflowID, 5*time.Minute)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	assert.False(t, h.LLM.Exhausted())

	h.ExportHistory(workflowID, "machine_wait")
}

// TestGenerateFixture_MachineWaitSignaled pins the same wait woken by its
// machine's signal (machinewait), as the api-server sends it when one of the
// user's machines connects: the run is asleep on its recheck timer after the
// first slice, the signal cancels the timer, and the check that follows finds
// the machine up — instead of the timer firing later.
func TestGenerateFixture_MachineWaitSignaled(t *testing.T) {
	const machineWaitUpAfter = 65 * time.Second

	script := NewScriptedLLM(Turn{Text: "Your machine is up, and here is the answer."})
	router := &machineStartingRouter{upAfter: machineWaitUpAfter}
	h := newHarnessWith(t, script, toolexec.NewRemoteExecutor(router))

	created := h.StartChat("builtin://agent", "Answer this once my machine is up", map[string]any{
		"mode": "auto",
	})
	workflowID := created.WorkflowId

	// The first slice ends at 60s and the first recheck timer would fire at
	// ~90s; the machine is up at 65s, so the connect signal at ~67s lands
	// while the run sleeps on that timer.
	h.eventually("the router's first check", func() (bool, string) {
		router.mu.Lock()
		defer router.mu.Unlock()
		return !router.firstCheck.IsZero(), "no check yet"
	})
	router.mu.Lock()
	signalAt := router.firstCheck.Add(machineWaitUpAfter + 2*time.Second)
	router.mu.Unlock()
	// forge:lint-disable-next-line forge-test-fixed-sleep: the signal must land after the machine is up, which the router decides on the real clock (upAfter); a lower bound load can only lengthen
	time.Sleep(time.Until(signalAt))
	require.NoError(t, h.Stack.Temporal.SignalWorkflow(h.Ctx, workflowID, "", machinewait.SignalName,
		machinewait.Signal{Reason: machinewait.ReasonMachineConnected}))

	h.WaitTemporalWorkflowDoneWithin(workflowID, 5*time.Minute)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	assert.False(t, h.LLM.Exhausted())

	h.ExportHistory(workflowID, "machine_wait_signaled")
}
