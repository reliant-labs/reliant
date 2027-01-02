// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
	"time"

	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"

	"github.com/google/uuid"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/dbconn"
	"github.com/reliant-labs/reliant/internal/preset"
	"github.com/reliant-labs/reliant/internal/ptr"
	workflow_constants "github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/core"
	"github.com/reliant-labs/reliant/internal/workflow/machinewait"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/reliant-labs/reliant/internal/workflow/threadcancel"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
	"github.com/reliant-labs/reliant/internal/workflow/validation"
)

// reliantNamespace is a UUID v5 namespace for generating deterministic UUIDs
// This is a random UUID that serves as the namespace for all Reliant-generated UUIDs
var reliantNamespace = uuid.MustParse("f47ac10b-58cc-4372-a567-0e02b2c3d479")

// DeterministicWorkflowID generates a deterministic UUID based on parent workflow ID and a unique key.
// This is used for child workflows to ensure idempotency - if Temporal retries, we get the same ID.
// The key should be something stable across retries (e.g., tool_call_id, activity_id, step_id).
func DeterministicWorkflowID(parentWorkflowID, key string) string {
	return uuid.NewSHA1(reliantNamespace, []byte(parentWorkflowID+":"+key)).String()
}

// DeterministicThread generates a deterministic UUID for a thread path.
// Thread paths now correspond to child workflow UUIDs for message isolation.
func DeterministicThread(parentWorkflowID, key string) string {
	return DeterministicWorkflowID(parentWorkflowID, key)
}

// WorkflowInput contains everything needed to start a runtime workflow.
// ExecContext is the source of truth for execution state (thread, message, loop, parent).
// Inputs contains configuration parameters (model, temperature, tools, etc.)
type WorkflowInput struct {
	ChatID       string                 // Required: Chat this workflow operates on
	WorkflowName string                 // Required: Which workflow definition to load
	Inputs       map[string]interface{} // Configuration inputs (NOT trigger data)
	ExecContext  *ExecutionContext      // Required: Unified execution context
	// Resume, when non-nil, marks this run as a position-resume of an
	// interrupted (failed/terminated) predecessor for the same chat. The engine
	// skips graph entry (and any entry routers) and enters directly at the
	// resolved resume node, with thread history as conversation truth. See
	// resolveResumeTarget for target resolution order.
	Resume *ResumeInput
	// Trigger is the event that launched this chat, fixed for the chat's life.
	// Every restart of the chat (continue-as-new, SendMessage after completion,
	// ghost recovery) re-supplies it. The runtime exposes it to CEL as the
	// `trigger` namespace.
	Trigger *TriggerInfo
	// GreenfieldProbe asks this run to find out, before its first LLM call,
	// whether the chat's working directory holds any code, and to seed the
	// greenfield stack guidance when it does not (runGreenfieldProbe). Only
	// the start of a chat's FIRST turn sets it. Nothing that re-supplies an
	// input — continue-as-new, ghost recovery, a resume — carries it, so a
	// chat is probed at most once.
	//
	// omitempty keeps every run that does not probe byte-identical to a start
	// recorded before this field existed.
	GreenfieldProbe bool `json:"GreenfieldProbe,omitempty"`
	// AttentionHandoff is internal checkpoint-CAN state, never a user input.
	// It preserves the original actor/lease instead of renewing recovery on
	// every history compaction. Absent for ordinary starts and human replies.
	AttentionHandoff *AttentionHandoff `json:"attention_handoff,omitempty"`
}

// ResumeInput carries the position checkpoint of the interrupted predecessor
// run. A non-nil-but-empty ResumeInput still enables resume mode: the engine
// falls back to the workflow's resume_node / single top-level loop. Only an
// explicit RecoveryOnly input opts out of that positional behavior.
type ResumeInput struct {
	// RecoveryOnly restores unfinished agents without positional resumption:
	// execute the root graph from entry, including its setup nodes. Absent in
	// recorded inputs, so existing empty-NodeID positional resumes retain
	// their resume_node/single-loop fallback semantics.
	RecoveryOnly bool `json:"recovery_only,omitempty"`
	// NodeID is the top-level node recorded in the position checkpoint.
	// May be empty when the predecessor died before entering any node.
	NodeID string `json:"node_id,omitempty"`
	// CatalogPin is the workflow catalog the interrupted run started with,
	// read from its checkpoint (ResumeInputFromDurableState): the restart's
	// root load reads it, so the resumed position runs the same definitions.
	CatalogPin string `json:"catalog_pin,omitempty"`
	// LoopIteration is the loop iteration recorded in the checkpoint when
	// NodeID is a loop node (0 otherwise). The resumed loop re-enters at this
	// iteration so max-iteration guards keep counting from where they were;
	// thread history carries the actual content.
	LoopIteration int `json:"loop_iteration,omitempty"`
	// RunID is the interrupted run's AI-monitoring id (forge.ai.run.id), read
	// from its checkpoint: the resumed run's spans carry it, so they group with
	// the run they continue (runTelemetryFor). Empty when the checkpoint
	// recorded none; the run then starts an id of its own.
	RunID string `json:"run_id,omitempty"`
	// RunStartedAtMs is when the run a continue-as-new successor continues
	// began (unix ms): the run's outcome is judged from the node attempts
	// since then, the predecessor's included (run_outcome.go). Zero on a
	// resume that starts a run of its own.
	RunStartedAtMs int64 `json:"run_started_at_ms,omitempty"`
	// Spawns are the background spawns that were live when the predecessor
	// ended. The successor relaunches each one on its SAME tool call, thread
	// and child workflow id — no new thread, no seed message — before
	// entering the resume node. Filled by a continue-as-new handoff (exact
	// loop positions) and by the coarse fresh restart from durable tool_calls
	// rows (see ResumableSpawnsFromDurableState).
	Spawns []SpawnHandoff `json:"spawns,omitempty"`
	// AwaitSpawnsFirst: the predecessor's resume loop was parked waiting on
	// its background spawns, not about to take a turn, so the successor waits
	// on the relaunched spawns before its first iteration.
	AwaitSpawnsFirst bool `json:"await_spawns_first,omitempty"`
	// CapacityParked: the predecessor had given its workflow-capacity slot
	// back while it waited on a provider (capacity_slot.go), so the successor
	// takes it again before its first step. Carried by continue-as-new only.
	CapacityParked bool `json:"capacity_parked,omitempty"`
	// AnswerOwed: the predecessor held a question's answer no turn had read
	// (ThreadWakeSignal.ContinuesRun), so the successor owes it one. Carried
	// by continue-as-new only.
	AnswerOwed bool `json:"answer_owed,omitempty"`
	// AnswerLeavesUnattended: no input the predecessor had not read was the
	// owner's in person, so a run that continues for the owed answer is
	// unattended (ChildWorkflowTracker.unreadPersonWake). Set only with
	// AnswerOwed.
	AnswerLeavesUnattended bool `json:"answer_leaves_unattended,omitempty"`
	// RootMailboxOwed: the predecessor was continuing for a question's
	// answer and could not move it from the root thread's mailbox into the
	// transcript, so this run does before anything else
	// (drainOwedRootMailbox). Carried by that continue-as-new only.
	RootMailboxOwed bool `json:"root_mailbox_owed,omitempty"`
	// ToolGrants are the predecessor's load_tool grants, per thread, so a tool
	// an agent loaded before the boundary is still offered after it. Filled by
	// a continue-as-new handoff (the in-memory record) and by the coarse
	// fresh restart from the durable tool results (see
	// ToolGrantsFromDurableState). Relaunched spawns keep their thread, and
	// with it their grants.
	ToolGrants            map[string][]string `json:"tool_grants,omitempty"`
	AmbientMemoryExcluded map[string]bool     `json:"ambient_memory_excluded,omitempty"`
	// StoppedSpawns are the sub-agents that stopped on a failure in the
	// predecessor and can still be resumed by a message (subagent_resume.go).
	// Carried by a continue-as-new only; they are not relaunched, just
	// remembered.
	StoppedSpawns []SpawnHandoff `json:"stopped_spawns,omitempty"`
	// ResumeStopped are sub-agents that stopped on a failure and that a
	// message, queued before this run started, is waiting to resume. The run
	// resumes each one (resumeStoppedSpawn) before it enters its resume node,
	// parents before children, so a loop with AwaitSpawnsFirst waits on them.
	// Filled by the end-of-run check of a run that was ending when the
	// message arrived (stoppedAgentsSuccessorInput), and by SendAgentMessage
	// for a chat with no run, from durable state (StoppedSpawnFromDurableState).
	ResumeStopped []SpawnHandoff `json:"resume_stopped,omitempty"`
	// ResumeAllStopped means a user resumed one portion while no run was
	// open: discover and resume its unfinished siblings too. New input only,
	// so old histories cannot schedule this startup read.
	ResumeAllStopped bool `json:"resume_all_stopped,omitempty"`
	// ThreadInputs are the per-thread param changes the user made (a model
	// switch on one agent's thread), so a thread rebuilt after the boundary
	// keeps them (ChildWorkflowTracker.threadInputOverrides).
	ThreadInputs map[string]map[string]interface{} `json:"thread_inputs,omitempty"`
	// Budgets are the predecessor's running loop budgets with what each has
	// used (loop_budget.go). Carried by continue-as-new only: a restart from
	// durable state starts them afresh.
	Budgets []LoopBudgetState `json:"budgets,omitempty"`
	// RepeatedToolCalls are the predecessor's streaks of identical tool
	// calls, per thread (repeated_tool_call.go), so an agent stuck on one
	// call is still caught across the boundary. Carried by continue-as-new
	// only.
	RepeatedToolCalls map[string]ToolCallStreak `json:"repeated_tool_calls,omitempty"`
}

// SpawnHandoff is one background spawn carried across an execution boundary.
// Everything the successor needs to relaunch it in resume mode; its
// conversation state is the child thread's history, not anything here.
type SpawnHandoff struct {
	ToolCallID       string `json:"tool_call_id"`
	ParentThread     string `json:"parent_thread"`
	ChildThread      string `json:"child_thread"`
	ChildWorkflowID  string `json:"child_workflow_id"`
	ParentWorkflowID string `json:"parent_workflow_id"`
	Preset           string `json:"preset,omitempty"`
	Title            string `json:"title,omitempty"`
	// ProjectPath is the child's working directory when it differs from the
	// parent's (a thread-bound worktree); a relaunch restores it.
	ProjectPath string `json:"project_path,omitempty"`
	// ChildInputs are the spawn node's args (buildSpawnChildInputs output).
	// Empty for a record derived from durable state; the successor rebuilds
	// them from its own inputs.
	ChildInputs      map[string]interface{} `json:"child_inputs,omitempty"`
	SpawnDepth       int                    `json:"spawn_depth,omitempty"`
	ParentPermission string                 `json:"parent_permission,omitempty"`
	// LoopIteration is the agent-loop iteration the spawn resumes at: the
	// boundary it parked at, or its last recorded boundary if it was carried
	// by the hard backstop mid-iteration.
	LoopIteration int `json:"loop_iteration,omitempty"`
	// AwaitSpawnsFirst: the spawn was parked on its OWN background spawns,
	// so its relaunched loop waits on them before taking a turn.
	AwaitSpawnsFirst bool `json:"await_spawns_first,omitempty"`
	// Cancelled records a cancel_thread that reached the predecessor after
	// the spawn parked. The successor re-applies it before relaunching, so
	// the spawn stops at its first boundary instead of running on.
	Cancelled bool `json:"cancelled,omitempty"`
	// ReportID is the mailbox slot this run of the spawn reports its outcome
	// under, when it is not ToolCallID: a stopped sub-agent resumed by a
	// message reports under a fresh slot, because its tool call's one report
	// slot already holds the failure it stopped with (subagent_resume.go).
	ReportID string `json:"report_id,omitempty"`
	// Resumes counts the times a message has resumed this spawn after it
	// stopped; it numbers the fresh report slots.
	Resumes int `json:"resumes,omitempty"`
	// CapacityStop marks a stopped sub-agent whose failure was one capacity
	// can fix (capacityWakeRetries): a chat-wide capacity wake resumes it
	// (capacity_wake.go). Carried across a continue-as-new with the record.
	CapacityStop bool `json:"capacity_stop,omitempty"`
	// LastFailure is the digest (core.FailureReportDigest) of the failure report
	// this stopped sub-agent's parent last received from it. A resumed run that
	// fails again with the same report does not send it a second time
	// (runDetachedSpawnChild): every message resumes the whole chat, and a
	// deterministic failure would otherwise give the parent the same report,
	// and a turn to read it, on every one.
	LastFailure string `json:"last_failure,omitempty"`
	// PendingToolBatch is set when the spawn parked inside a blocking
	// ask_user wait: the successor re-enters iteration LoopIteration at its
	// execute_tools batch, with what already settled, instead of calling the
	// LLM again (ask_user_handoff.go).
	PendingToolBatch *PendingToolBatch `json:"pending_tool_batch,omitempty"`
	// Budget is the Key of the innermost loop budget the spawn runs under
	// (loop_budget.go), so what it uses after a relaunch still counts there.
	Budget string `json:"budget,omitempty"`
	// OwnBudgets are the budgets a stopped sub-agent set itself, with what each
	// has used. Filled only where its run continues as one that resumes stopped
	// agents (stoppedAgentsSuccessorInput): a continue-as-new mid-run carries
	// them in ResumeInput.Budgets.
	OwnBudgets []LoopBudgetState `json:"own_budgets,omitempty"`
}

// ChatContext provides chat-level data for CEL evaluation (chat.id)
// NOTE: auto_approve was removed - use inputs.mode instead
type ChatContext struct {
	ID string `json:"id"`
}

// ModelContext provides model info for CEL evaluation
type ModelContext struct {
	MaxTokens     int    `json:"max_tokens"`
	ContextWindow int    `json:"context_window"`
	Name          string `json:"name"`
	ID            string `json:"id"`
}

// WorkflowInputData is a helper for building WorkflowInput.Inputs as map[string]interface{}
// Use NewWorkflowInputs() to create, then chain Set() calls to add inputs.
// All workflow inputs are dynamic - activities have strong types, workflows don't.
type WorkflowInputData struct {
	data map[string]interface{}
}

// NewWorkflowInputs creates a new WorkflowInputData builder
func NewWorkflowInputs() *WorkflowInputData {
	return &WorkflowInputData{data: make(map[string]interface{})}
}

// Set sets a key-value pair and returns the builder for chaining
func (d *WorkflowInputData) Set(key string, value interface{}) *WorkflowInputData {
	if value != nil {
		d.data[key] = value
	}
	return d
}

// SetIfNotEmpty sets a string value only if non-empty
func (d *WorkflowInputData) SetIfNotEmpty(key, value string) *WorkflowInputData {
	if value != "" {
		d.data[key] = value
	}
	return d
}

// ToMap returns the built map[string]interface{} for WorkflowInput.Inputs
func (d *WorkflowInputData) ToMap() map[string]interface{} {
	return d.data
}

// GetExecContext returns the ExecutionContext for this workflow input.
// Panics if ExecContext is nil - callers must ensure it's set.
func (input *WorkflowInput) GetExecContext() *ExecutionContext {
	if input.ExecContext == nil {
		panic("WorkflowInput.ExecContext is required")
	}
	return input.ExecContext
}

// NewChatContext creates chat context for CEL evaluation
func NewChatContext(chatID string) *ChatContext {
	return &ChatContext{ID: chatID}
}

// ChildWorkflowTracker tracks active child workflows for signal forwarding
// and per-thread input maps for thread-scoped param queries and updates.
type ChildWorkflowTracker struct {
	// runStepDispatches counts the run's run-step dispatches, whichever
	// executor makes them: the n of each one's command id
	// (types.RunStepDispatchRequestID, run_redispatch.go).
	runStepDispatches int
	// actionWrites counts the run's action-step writes, whichever executor
	// makes them: the n of each one's id (write_redispatch.go).
	actionWrites int
	// budgets are the run's loop budgets still in use (loop_budget.go).
	budgets []*budgetMeter
	// chatProvider is the provider the chat is bound to (provider_switch.go),
	// "" when unbound; rootThread is the run's own thread, the one call that
	// is not a descendant's.
	chatProvider string
	rootThread   string
	// rootInputs is the run's own input map, which global updates (the
	// chat's model picks) write. Its "model" is the chat's model: what a
	// descendant falls back to on a bound chat (chatModel).
	rootInputs map[string]interface{}
	// providerUpdates, userResumes, durableResumes, lateCandidateChecks and
	// refusedAgents number the observations providerVersion asks about; providerVersions
	// caches each category's first new-code answer.
	providerUpdates     int
	providerVersions    map[string]bool
	providerPinCleanups map[string]bool
	userResumes         int
	durableResumes      int
	lateCandidateChecks int
	refusedAgents       int
	// durableLookupRunning and durableLookupAgain coalesce chat-wide stopped
	// lookups (reviveDurableStoppedAsync); durableLookupAsker is who the
	// calls waiting for the next one are from.
	durableLookupRunning bool
	durableLookupAgain   bool
	durableLookupAsker   resumeAsker
	// resumeWholeChat resumes every unfinished thread for a user's message;
	// switchProvider re-routes them after a binding change; retryWaits only
	// retries every usage-limit wait and provider-switch hold now. Set by the
	// run.
	resumeWholeChat func(workflow.Context)
	switchProvider  func(workflow.Context)
	retryWaits      func()
	children        map[string]bool                   // Map of child workflow IDs that are currently active
	threadInputs    map[string]map[string]interface{} // Map of thread -> subInputs for per-thread param access
	inheritedInputs []*inheritedInputs                // Running inline bodies with args, outermost first (inline_body_inputs.go)
	argInputs       []*argInputs                      // Live input maps with values an inline body's args set (inline_body_inputs.go)

	// threadOwnedKeys records, per thread, the input keys that thread set
	// EXPLICITLY for itself — from its preset or from its node args. A global
	// param update must not overwrite these.
	//
	// Without this, a global update carried every key it held into every
	// registered child. The root chat's update always carries the root's own
	// model, so a spawned agent running under a preset that pins a different
	// model had that pin silently replaced the moment the user sent another
	// message. Observed on the `implementer` preset (model tags [moderate] ->
	// claude-5-sonnet): threads began on sonnet and flipped mid-run to
	// claude-5-opus, the root's tags [flagship], with the opus adaptive
	// thinking/effort payload that comes with it.
	//
	// A thread-scoped update (the __thread key) still targets these
	// deliberately; only the blind global fan-out is held back.
	threadOwnedKeys map[string]map[string]bool

	// Reset state is captured before user overrides. Ownership here is only
	// preset/node ownership, never the additional ownership of a user override.
	// Keep it after unregister so stopped threads can still be reset.
	threadResetInputs    map[string]map[string]interface{}
	threadResetOwnedKeys map[string]map[string]bool

	// liveDetachedSpawns is every background
	// spawn currently in flight, keyed by its tool_call_id. This is the
	// registry the loop-exit gate (spec §6.1) and the terminal drain
	// (spec §6.7) both read: the former asks "does MY thread have any live
	// entries", the latter walks every entry to cancel and status them.
	liveDetachedSpawns map[string]*detachedSpawnRecord

	// resumingThreads holds a child thread from before waiting for its old
	// loop to stop until its replacement is registered (or dispatch fails).
	resumingThreads map[string]bool

	// detachedCompletions counts, per parent thread, how many of that
	// thread's background spawns have finished (successfully, cancelled, or
	// failed) since the tracker was created. The loop-exit gate wakes as
	// soon as its own thread's count advances past the value it last
	// observed, reacting to the FIRST finisher rather than waiting for every
	// one — the same "not wait for all agents" behavior the spec's rejected
	// CEL wait node would have implemented (§6.3), done here with a plain
	// int and workflow.AwaitWithTimeout instead.
	detachedCompletions map[string]int

	// detachedReports counts, per parent thread, the background-spawn reports
	// that have landed in that thread's mailbox (EnqueueAgentMessage
	// returned) since the tracker was created.
	//
	// A report is written BEFORE its spawn's terminal bookkeeping — the
	// child's status and the tool call's status — so it leads
	// detachedCompletions by two activities. That gap is what the loop-exit
	// gate reads this for: a report already in the mailbox when a turn began
	// was drained by that turn's call_llm, however late its spawn's
	// completion is counted. Counting completions alone, the gate re-entered
	// for a report the turn had just delivered, and the extra turn found
	// nothing new (chat 9fbaace8, Sentry ELECTRON-CM). See
	// awaitLiveDetachedSpawnsOrHandoff.
	detachedReports map[string]int

	// speculativeTurns marks the threads whose current loop turn was taken
	// on a hint rather than on known input — see setSpeculativeTurn.
	speculativeTurns map[string]bool

	// agentLoops is the run's agent-loop registry: the threads an agent loop
	// driven by the graph runs on now (agent_loop_threads.go).
	agentLoops map[string]*agentLoop
	// rootRanAgentLoop records that an agent loop ran on the root thread in
	// this execution, so a wake on that thread is input a turn can read.
	rootRanAgentLoop bool
	// repeatedToolErrors is the run's breaker, for the streaks a
	// continue-as-new carries (repeated_tool_call.go).
	repeatedToolErrors *RepeatedToolErrorBreaker
	// resumeTurns marks the threads whose next call_llm turn is the first of
	// a loop resumed mid-work — see markResumeTurn.
	resumeTurns map[string]bool

	// userInputs counts, per recipient thread, the thread wakes a PERSON
	// rang (ThreadWakeSignal.FromUser) — a subset of threadWakes. An ask_user
	// wait yields to these and not to another agent's spawn_send: the user
	// sending something else is an answer of sorts, a peer agent's message
	// is not. See ask_user_yield.go.
	userInputs map[string]int

	// threadWakes counts, per RECIPIENT thread, how many "there is something
	// for you to react to" notifications have arrived since the tracker was
	// created. Incremented by setupThreadWakeHandler from the
	// ThreadWakeSignalName signal.
	//
	// This exists because the loop-exit gate used to watch child completions
	// and nothing else, which made new input undeliverable for as long as
	// every child kept running. A thread parked in awaitLiveDetachedSpawns
	// never reaches another CallLLM, and CallLLM is where BOTH kinds of input
	// are picked up — it drains the thread's mailbox and then reads history.
	// So anything queued for a parked parent sat there until an unrelated
	// child happened to finish and wake the gate for its own reasons.
	//
	// Observed twice, once per sender:
	//   - mailbox: chat 0f80b069-c77e-41a5-a86d-403ab3eb9410, a human
	//     "continue" queued at 01:30:45 and delivered at 01:59:02 — 28
	//     minutes later and 303ms after a sub-agent completed.
	//   - user message: chat 7da3935c-97ec-4843-af78-c3807fe336cb, a message
	//     saved to the ROOT thread at 21:37:45 while that thread was parked
	//     on one live spawn. Nothing in the user-send path could wake this
	//     gate at all, so the root chat read as "blocked on its sub-agent".
	//
	// Deliberately counts wakes without distinguishing the reason: the gate's
	// response to either is the same (stop parking, take a turn), and the
	// turn itself is what works out whether there is a mailbox row, a new
	// history message, or both. Keeping one counter is what makes those two
	// senders genuinely interchangeable here rather than two near-copies.
	//
	// Counted rather than a bool so a notification that arrives while the
	// gate is between its snapshot and its Await is not lost: the gate
	// compares against the value it observed, exactly as it does for
	// completions.
	threadWakes map[string]int

	// turnStartWakes is threadWakes[thread] as it stood when the thread last
	// began a loop turn (recordTurnStart). A wake past it arrived after that
	// turn read its mailbox and history, so no turn has seen what it rang
	// for. A thread that has not taken a turn in this execution reads as 0:
	// every wake it got is unseen. See wakeSinceLastTurn.
	turnStartWakes map[string]int

	// identityWakes counts the wakes that keep the run's acting identity
	// (ThreadWakeSignal.KeepsRunIdentity), a subset of threadWakes, and
	// turnStartIdentityWakes is that count when the thread last began a turn.
	// See unreadWakesKeepIdentity.
	identityWakes          map[string]int
	turnStartIdentityWakes map[string]int

	// ownAgentWakes counts the wakes of one of the run's own agents
	// (ThreadWakeSignal.FromOwnAgent), a subset of threadWakes, and
	// turnStartOwnAgentWakes is that count when the thread last began a turn.
	// See unreadWakesFromOwnAgents.
	ownAgentWakes          map[string]int
	turnStartOwnAgentWakes map[string]int

	// rootBudgetUsedUp: the root thread's last loop ended on its budget
	// (loop_budget.go), and no turn began there since.
	rootBudgetUsedUp bool

	// usedUpBudgets are the loops of the run, by LoopBudgetState.Key, that
	// ended with their budget used up.
	usedUpBudgets map[string]bool

	// budgetRefusedResumes are the stopped sub-agents a message from the run's
	// own agents did not resume because the budget was used up.
	budgetRefusedResumes map[string]bool

	// continuationWakes counts the wakes the run itself must act on
	// (ThreadWakeSignal.ContinuesRun), a subset of threadWakes, and
	// turnStartContinuationWakes is that count when the thread last began a
	// turn. See unreadContinuationWake.
	continuationWakes          map[string]int
	turnStartContinuationWakes map[string]int

	// personWakes counts the wakes that make a run continued for an answer
	// attended (ThreadWakeSignal.LeavesUnattended), a subset of threadWakes,
	// and turnStartPersonWakes is that count when the thread last began a turn
	// that reads. See unreadPersonWake.
	personWakes          map[string]int
	turnStartPersonWakes map[string]int

	// ownerWakes counts the wakes that make a run continued for them attended
	// (ThreadWakeSignal.OwnerPresent), a subset of threadWakes, and
	// turnStartOwnerWakes is that count when the thread last began a turn. See
	// unreadOwnerWake.
	ownerWakes          map[string]int
	turnStartOwnerWakes map[string]int

	// ── Continue-as-new handoff (continue_as_new.go) ──────────────────────

	// handoffCapable is true while a top-level loop that can emit
	// ContinueAsNew is executing. Nothing requests a handoff otherwise: a
	// spawn that parked with no one able to hand off would wait forever.
	handoffCapable int
	// handoffRequested is set once history pressure crosses the soft
	// threshold while handoffCapable. Every spawn loop parks at its next
	// iteration boundary; the top-level loop hands off once all have.
	handoffRequested bool
	// loweredCAN is this run's answer to lowerContinueAsNewChangeID, once it
	// is yes (continue_as_new.go).
	loweredCAN bool
	// handoffHard is set past the hard threshold: stop waiting for spawns to
	// park and carry them from their last recorded boundary.
	handoffHard bool

	// chatID keys the test seam in currentHistoryPressure.
	chatID string
	// pauseArmed reports whether a pause is armed; an armed pause blocks the
	// handoff (a resume signal must not be dropped).
	pauseArmed func() bool

	// spawnCancelled reports whether a cancel_thread targeted a spawn, by
	// either of its ids. Read when building handoffs so a cancel that landed
	// after the spawn parked survives into the successor.
	spawnCancelled func(toolCallID, childThread string) bool

	// toolGrants records, per thread, every tool load_tool has granted in
	// this run (tool_capabilities.go). Each grant is also on its load_tool
	// result's row, which is what a restart from the checkpoint rebuilds this
	// from (ToolGrantsFromDurableState).
	toolGrants            map[string][]string
	ambientMemoryExcluded map[string]bool

	// ── Resuming a stopped sub-agent (subagent_resume.go) ─────────────────

	// stoppedSpawns is every background spawn that ended on a failure and
	// has not been resumed since, keyed by its child thread. A message to
	// one resumes it (resumeStopped).
	stoppedSpawns map[string]*detachedSpawnRecord
	// threadInputOverrides records, per thread, the params the user set on
	// that thread alone (a thread-scoped update_workflow_state). Applied on
	// top of the thread's inputs whenever its executor is built, so a thread
	// that is resumed or retried runs on what the user chose rather than on
	// what it started with.
	threadInputOverrides map[string]map[string]interface{}
	// lastThreadInputs is each finished thread's inputs as they were when it
	// stopped, for get_thread_inputs on a thread that is no longer running.
	lastThreadInputs map[string]map[string]interface{}
	// resumeStopped resumes the stopped sub-agent on thread, if there is one,
	// and reports whether it did. Set by DynamicWorkflow, which holds what a
	// relaunch needs; nil in tests that build a bare tracker.
	resumeStopped func(ctx workflow.Context, thread string) bool
	// wakeStopped is resumeStopped for a message, or provider capacity that
	// came back: on a used-up budget only a message to this sub-agent from
	// someone other than the run's own agents resumes it (loop_budget.go).
	wakeStopped func(ctx workflow.Context, thread string) bool
	// stoppedLookups is every thread whose doorbell is being answered by a
	// durable lookup (LookupStoppedSubAgent) that has not returned yet.
	stoppedLookups map[string]bool
	// notStopped is every thread a lookup found is not a stopped sub-agent,
	// so later doorbells for it in this execution do not ask again.
	notStopped map[string]bool
	// runEnding is set once the run has left its graph and is ending: a
	// stopped agent is no longer resumed in it, but by its successor.
	runEnding bool
	// capacitySlot is the run's workflow-capacity slot (capacity_slot.go),
	// read by a continue-as-new handoff so a parked slot stays parked.
	capacitySlot *capacitySlot
	// spawnLimits are the run's sub-agent concurrency caps, read once from
	// the root run's inputs (spawn_limits.go). The zero value is the defaults.
	spawnLimits types.SpawnLimits
	// spawnReservations are the slots of spawns admitted but not yet
	// dispatched, tool call id to parent thread (spawn_limits.go).
	spawnReservations map[string]string
	// runStartedAtMs is when this run began, across continue-as-new
	// (run_outcome.go); carried to a successor by its handoff.
	runStartedAtMs int64
	// runID is the run's id (forge.ai.run.id, rootRunIDFrom): every node
	// attempt of the run is recorded under it, so its outcome reads only its
	// own attempts (run_outcome.go). A continue-as-new successor keeps it
	// through its execution context's telemetry.
	runID string
	// reviewExecutions counts this execution's runs of each review node, by
	// where it ran (reviewSession): the ordinal in its session's thread id.
	reviewExecutions map[string]int
}

// detachedSpawnRecord is one live background spawn, tracked from the moment
// its tool result settles (with a handle) until its detached goroutine
// finishes. Everything the terminal drain (spec §6.7) needs to write a
// cancelled tool-call status without re-deriving it from the config.
type detachedSpawnRecord struct {
	ToolCallID   string
	ChatID       string
	ParentThread string
	ChildThread  string

	// handoff is everything a successor execution needs to relaunch this
	// spawn in resume mode (see SpawnHandoff). Its LoopIteration is kept at
	// the spawn loop's most recent iteration boundary.
	handoff SpawnHandoff

	// budget is the innermost loop budget the spawn runs under (loop_budget.go).
	budget *budgetScope

	// parked is set when the spawn stopped at an iteration boundary for a
	// continue-as-new handoff. A parked spawn is still LIVE — its parent
	// keeps waiting on it, the UI keeps showing it running — but it no
	// longer holds up the handoff.
	parked bool

	// resumeArmed makes the spawn's agent loop start at handoff.LoopIteration
	// (and, with handoff.AwaitSpawnsFirst, wait on its own children before
	// its first turn). Consumed by the first loop start, so a transient retry
	// of the relaunched spawn restarts at iteration 0 as any spawn retry does.
	resumeArmed bool
}

// registerDetachedSpawn records a new in-flight background spawn against its
// PARENT thread — the thread whose InlineLoopExecutor must not exit while
// this thread has any live entry.
func (t *ChildWorkflowTracker) registerDetachedSpawn(rec *detachedSpawnRecord) {
	if t.liveDetachedSpawns == nil {
		t.liveDetachedSpawns = make(map[string]*detachedSpawnRecord)
	}
	t.liveDetachedSpawns[rec.ToolCallID] = rec
}

// completeDetachedSpawn records that a background spawn has finished (any
// terminal outcome) and removes it from the live registry. Safe to call even
// if the entry is already gone (defensive against a double-report).
func (t *ChildWorkflowTracker) completeDetachedSpawn(toolCallID, parentThread string) {
	delete(t.liveDetachedSpawns, toolCallID)
	if t.detachedCompletions == nil {
		t.detachedCompletions = make(map[string]int)
	}
	t.detachedCompletions[parentThread]++
}

// recordDetachedReport records that a background spawn's report is now in
// parentThread's mailbox.
func (t *ChildWorkflowTracker) recordDetachedReport(parentThread string) {
	if t.detachedReports == nil {
		t.detachedReports = make(map[string]int)
	}
	t.detachedReports[parentThread]++
}

// detachedReportCount returns how many background-spawn reports have landed
// in thread's mailbox so far. Monotonic, and read like detachedCompletionCount.
func (t *ChildWorkflowTracker) detachedReportCount(thread string) int {
	return t.detachedReports[thread]
}

// setSpeculativeTurn records whether thread's current loop turn was taken on
// a hint: the loop-exit gate re-entered because a wake or a background
// spawn's report arrived after the previous turn began, and that turn may
// already have read it. The loop sets it at the start of every turn, so it
// describes exactly one turn; call_llm reads it (RuntimeContext.SpeculativeTurn)
// to tell a hint that was already consumed from a real fault.
func (t *ChildWorkflowTracker) setSpeculativeTurn(thread string, speculative bool) {
	if t == nil {
		return
	}
	if !speculative {
		delete(t.speculativeTurns, thread)
		return
	}
	if t.speculativeTurns == nil {
		t.speculativeTurns = make(map[string]bool)
	}
	t.speculativeTurns[thread] = true
}

// isSpeculativeTurn reports whether thread's current loop turn was taken on a
// hint (see setSpeculativeTurn).
func (t *ChildWorkflowTracker) isSpeculativeTurn(thread string) bool {
	return t != nil && t.speculativeTurns[thread]
}

// resumeCutOffTurnChangeID gates marking a resumed loop's first turn
// (markResumeTurn). A history recorded before it replays without the mark,
// and its turn yields on an assistant tail as it did.
const resumeCutOffTurnChangeID = "resume-continues-cut-off-turn"

// markResumeTurn records that thread's next call_llm turn is the first of a
// loop resumed after it stopped mid-work (RuntimeContext.ResumeTurn), under
// the resumeCutOffTurnChangeID gate. Workflow code only: the mark is part of
// the run's state, so a replay marks the same turn.
func (t *ChildWorkflowTracker) markResumeTurn(ctx workflow.Context, thread string) {
	if t == nil || thread == "" {
		return
	}
	if workflow.GetVersion(ctx, resumeCutOffTurnChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return
	}
	if t.resumeTurns == nil {
		t.resumeTurns = make(map[string]bool)
	}
	t.resumeTurns[thread] = true
}

// takeResumeTurn reports whether thread's turn about to run is the first of
// a resumed loop, and clears the mark: it describes exactly one turn.
func (t *ChildWorkflowTracker) takeResumeTurn(thread string) bool {
	if t == nil || !t.resumeTurns[thread] {
		return false
	}
	delete(t.resumeTurns, thread)
	return true
}

// hasLiveDetachedSpawns reports whether thread has any background spawns
// still in flight.
func (t *ChildWorkflowTracker) hasLiveDetachedSpawns(thread string) bool {
	for _, rec := range t.liveDetachedSpawns {
		if rec.ParentThread == thread {
			return true
		}
	}
	return false
}

// detachedCompletionCount returns how many of thread's background spawns
// have finished so far. Monotonically increasing for the life of the
// workflow execution — callers snapshot it before blocking and compare
// against the live value to detect "at least one more finished."
func (t *ChildWorkflowTracker) detachedCompletionCount(thread string) int {
	return t.detachedCompletions[thread]
}

// notifyThreadWake records that there is something new for thread to react to
// — a queued mailbox row, or a user message saved to its history — and that a
// parked loop for thread should wake and take a turn.
//
// Note this is a WAKE notification, not the content itself: whatever prompted
// it is already durable (agent_messages, or messages), and the actual delivery
// is done by CallLLM, which drains the mailbox and then reads history. Losing
// a notification therefore degrades to "picked up at the next CallLLM that
// happens for another reason" rather than losing anything.
func (t *ChildWorkflowTracker) notifyThreadWake(thread string) {
	if t.threadWakes == nil {
		t.threadWakes = make(map[string]int)
	}
	t.threadWakes[thread]++
}

// threadWakeCount returns how many wake notifications thread has received so
// far. Monotonically increasing for the life of the workflow execution, and
// read the same way detachedCompletionCount is: snapshot before blocking,
// compare against the live value to detect a new arrival.
func (t *ChildWorkflowTracker) threadWakeCount(thread string) int {
	if t == nil {
		return 0
	}
	return t.threadWakes[thread]
}

// recordThreadWake counts one thread-wake signal: a wake for its thread, and
// user input for it when a person sent it (ThreadWakeSignal.FromUser).
func (t *ChildWorkflowTracker) recordThreadWake(sig ThreadWakeSignal) {
	t.notifyThreadWake(sig.Thread)
	if sig.KeepsRunIdentity && !sig.FromUser {
		if t.identityWakes == nil {
			t.identityWakes = make(map[string]int)
		}
		t.identityWakes[sig.Thread]++
	} else if !sig.LeavesUnattended {
		if t.personWakes == nil {
			t.personWakes = make(map[string]int)
		}
		t.personWakes[sig.Thread]++
	}
	if sig.OwnerPresent {
		t.recordOwnerWake(sig.Thread)
	}
	if sig.FromOwnAgent && !sig.FromUser {
		if t.ownAgentWakes == nil {
			t.ownAgentWakes = make(map[string]int)
		}
		t.ownAgentWakes[sig.Thread]++
	}
	if sig.ContinuesRun {
		if t.continuationWakes == nil {
			t.continuationWakes = make(map[string]int)
		}
		t.continuationWakes[sig.Thread]++
	}
	if !sig.FromUser {
		return
	}
	if t.userInputs == nil {
		t.userInputs = make(map[string]int)
	}
	t.userInputs[sig.Thread]++
}

// recordOwnerWake counts one wake of thread that makes a run continued for it
// attended (ThreadWakeSignal.OwnerPresent).
func (t *ChildWorkflowTracker) recordOwnerWake(thread string) {
	if t.ownerWakes == nil {
		t.ownerWakes = make(map[string]int)
	}
	t.ownerWakes[thread]++
}

// userInputCount returns how many of thread's wakes were input from a person
// so far — the subset of threadWakeCount an ask_user wait yields to.
// Monotonic, and read the same way: snapshot, then compare.
func (t *ChildWorkflowTracker) userInputCount(thread string) int {
	if t == nil {
		return 0
	}
	return t.userInputs[thread]
}

// recordTurnStart marks that thread is beginning a loop turn, whose call_llm
// drains the mailbox and reads history: every wake counted so far is one that
// turn can see.
func (t *ChildWorkflowTracker) recordTurnStart(thread string) {
	if t.turnStartWakes == nil {
		t.turnStartWakes = make(map[string]int)
		t.turnStartIdentityWakes = make(map[string]int)
		t.turnStartContinuationWakes = make(map[string]int)
		t.turnStartPersonWakes = make(map[string]int)
		t.turnStartOwnerWakes = make(map[string]int)
		t.turnStartOwnAgentWakes = make(map[string]int)
	}
	if thread == t.rootThread {
		t.rootBudgetUsedUp = false
	}
	t.turnStartWakes[thread] = t.threadWakes[thread]
	t.turnStartIdentityWakes[thread] = t.identityWakes[thread]
	t.turnStartOwnerWakes[thread] = t.ownerWakes[thread]
	t.turnStartOwnAgentWakes[thread] = t.ownAgentWakes[thread]
	// Only a loop that calls the model reads an answer: any loop records
	// its turns here, and one with no call_llm reads nothing.
	if t.agentLoops[thread] != nil {
		t.turnStartContinuationWakes[thread] = t.continuationWakes[thread]
		t.turnStartPersonWakes[thread] = t.personWakes[thread]
	}
}

// unreadContinuationWake reports whether thread holds input the run must act
// on (ThreadWakeSignal.ContinuesRun) that no turn of this execution has read.
func (t *ChildWorkflowTracker) unreadContinuationWake(thread string) bool {
	return t != nil && t.continuationWakes[thread] > t.turnStartContinuationWakes[thread]
}

// unreadPersonWake reports whether some input on thread that no turn of this
// execution has read makes the run that continues for it attended: a person's,
// not marked ThreadWakeSignal.LeavesUnattended.
func (t *ChildWorkflowTracker) unreadPersonWake(thread string) bool {
	return t.personWakes[thread] > t.turnStartPersonWakes[thread]
}

// unreadOwnerWake reports whether thread has input no turn has read whose
// owner is present (ThreadWakeSignal.OwnerPresent).
func (t *ChildWorkflowTracker) unreadOwnerWake(thread string) bool {
	return t.ownerWakes[thread] > t.turnStartOwnerWakes[thread]
}

// wakeSinceLastTurn reports whether thread has been woken since it last began
// a turn: a user message or mailbox row that no turn of this execution has
// read.
func (t *ChildWorkflowTracker) wakeSinceLastTurn(thread string) bool {
	return t.threadWakes[thread] > t.turnStartWakes[thread]
}

// unreadWakesKeepIdentity reports whether thread has wakes no turn has read
// and every one of them keeps the run's acting identity. One wake of any other
// kind, which may be a person's input, makes it false.
func (t *ChildWorkflowTracker) unreadWakesKeepIdentity(thread string) bool {
	unread := t.threadWakes[thread] - t.turnStartWakes[thread]
	return unread > 0 && unread == t.identityWakes[thread]-t.turnStartIdentityWakes[thread]
}

// unreadWakesFromOwnAgents reports whether thread has wakes no turn has read
// and the run's own agents sent every one of them.
func (t *ChildWorkflowTracker) unreadWakesFromOwnAgents(thread string) bool {
	unread := t.threadWakes[thread] - t.turnStartWakes[thread]
	return unread > 0 && unread == t.ownAgentWakes[thread]-t.turnStartOwnAgentWakes[thread]
}

// allUnreadWakesKeepIdentity is unreadWakesKeepIdentity for every thread that
// has unread wakes: whoever a successor resumes, no person asked for it.
func (t *ChildWorkflowTracker) allUnreadWakesKeepIdentity() bool {
	unread := false
	for thread := range t.threadWakes {
		if !t.wakeSinceLastTurn(thread) {
			continue
		}
		if !t.unreadWakesKeepIdentity(thread) {
			return false
		}
		unread = true
	}
	return unread
}

// listLiveDetachedSpawns returns every background spawn currently in flight,
// across all parent threads. Used by the terminal drain (spec §6.7) to find
// what to cancel on an abnormal termination path — there is no single
// "current thread" at that point, so every thread's live detached work must
// be swept.
//
// Sorted by tool_call_id: Go map iteration order is randomized, and this
// drives the order of ExecuteActivity commands the drain issues, which must
// be identical on replay.
func (t *ChildWorkflowTracker) listLiveDetachedSpawns() []*detachedSpawnRecord {
	records := make([]*detachedSpawnRecord, 0, len(t.liveDetachedSpawns))
	for _, rec := range t.liveDetachedSpawns {
		records = append(records, rec)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].ToolCallID < records[j].ToolCallID })
	return records
}

// liveSpawnFor returns the live detached spawn running on childThread, or nil.
//
// A run starts no second one on a thread (resumingThreads, refuseResumingLiveAgent).
// Two can still be live: in a history from before those checks, and in a run
// relaunched with two, which such a run carried or whose rows both still read as
// open. The first by tool_call_id is taken then, never the map's order, which a
// replay would not repeat.
func (t *ChildWorkflowTracker) liveSpawnFor(childThread string) *detachedSpawnRecord {
	if t == nil || childThread == "" {
		return nil
	}
	var live *detachedSpawnRecord
	for _, rec := range t.liveDetachedSpawns {
		if rec.ChildThread == childThread && (live == nil || rec.ToolCallID < live.ToolCallID) {
			live = rec
		}
	}
	return live
}

// allLiveSpawnsParked reports whether every live detached spawn has parked for
// the handoff (vacuously true when none are live).
func (t *ChildWorkflowTracker) allLiveSpawnsParked() bool {
	for _, rec := range t.liveDetachedSpawns {
		if !rec.parked {
			return false
		}
	}
	return true
}

// spawnHandoffs snapshots every live detached spawn as a SpawnHandoff, sorted
// by tool_call_id (deterministic order for the continuation input and for the
// successor's relaunch commands). A cancel that reached a parked spawn is
// folded in so the successor honours it.
func (t *ChildWorkflowTracker) spawnHandoffs() []SpawnHandoff {
	live := t.listLiveDetachedSpawns()
	if len(live) == 0 {
		return nil
	}
	out := make([]SpawnHandoff, 0, len(live))
	for _, rec := range live {
		h := rec.handoff
		if t.spawnCancelled != nil && t.spawnCancelled(rec.ToolCallID, rec.ChildThread) {
			h.Cancelled = true
		}
		out = append(out, h)
	}
	return out
}

// captureThreadResetInputs snapshots the resolved inputs before user overrides.
func (t *ChildWorkflowTracker) captureThreadResetInputs(thread string, inputs map[string]interface{}, ownedKeys map[string]bool) {
	if t == nil || thread == "" {
		return
	}
	if t.threadResetInputs == nil {
		t.threadResetInputs = make(map[string]map[string]interface{})
		t.threadResetOwnedKeys = make(map[string]map[string]bool)
	}
	t.threadResetInputs[thread] = deepCopyJSONMap(inputs)
	t.threadResetOwnedKeys[thread] = maps.Clone(ownedKeys)
}

func (t *ChildWorkflowTracker) getThreadResetInputs(thread string) (map[string]interface{}, error) {
	inputs, ok := t.threadResetInputs[thread]
	if !ok {
		return nil, fmt.Errorf("reset inputs unavailable for thread %q", thread)
	}
	return deepCopyJSONMap(inputs), nil
}

// This updates stopped threads too, and ignores user-override ownership: a
// user choice hides inheritance but must never freeze the reset destination.
func (t *ChildWorkflowTracker) updateThreadResetInputs(update map[string]interface{}) {
	for thread, inputs := range t.threadResetInputs {
		for key, value := range update {
			if _, exists := inputs[key]; exists && !strings.HasPrefix(key, "__") && !t.threadResetOwnedKeys[thread][key] {
				inputs[key] = deepCopyJSONValue(value)
			}
		}
	}
}

// consumeThreadResetKeys removes transport metadata and releases only the
// ownership introduced by user overrides. Concrete reset values stay in update
// for the running executor, but are not persisted as fresh user overrides.
func (t *ChildWorkflowTracker) consumeThreadResetKeys(thread string, update map[string]interface{}) map[string]interface{} {
	keys := make([]string, 0)
	switch v := update["__reset_keys"].(type) {
	case []string:
		keys = v
	case []interface{}:
		for _, key := range v {
			if s, ok := key.(string); ok {
				keys = append(keys, s)
			}
		}
	}
	delete(update, "__reset_keys")
	overrides := maps.Clone(update)
	for _, key := range keys {
		if _, present := update[key]; !present {
			continue
		}
		// A global update can land between the backend's query and this
		// signal. Reset to the current baseline, not that stale snapshot.
		// If reconstruction has not restored a baseline, retain the concrete
		// value supplied by the backend rather than assigning a missing/null value.
		if value, available := t.threadResetInputs[thread][key]; available {
			update[key] = deepCopyJSONValue(value)
		}
		delete(overrides, key)
		delete(t.threadInputOverrides[thread], key)
		if owned := t.threadOwnedKeys[thread]; owned != nil {
			if t.threadResetOwnedKeys[thread][key] {
				owned[key] = true
			} else {
				delete(owned, key)
			}
		}
		// The stopped-input query overlays stored overrides on this snapshot.
		if last := t.lastThreadInputs[thread]; last != nil {
			last[key] = update[key]
		}
	}
	return overrides
}

// RegisterThreadInputs registers the live executor's map for query/update access.
// ownedKeys protects preset/node args and restored user overrides from globals.
func (t *ChildWorkflowTracker) RegisterThreadInputs(thread string, inputs map[string]interface{}, ownedKeys map[string]bool) {
	if t.threadInputs == nil {
		t.threadInputs = make(map[string]map[string]interface{})
	}
	t.threadInputs[thread] = inputs

	if t.threadOwnedKeys == nil {
		t.threadOwnedKeys = make(map[string]map[string]bool)
	}
	t.threadOwnedKeys[thread] = ownedKeys
}

// UnregisterThreadInputs removes a thread's input map when execution completes.
// A background spawn's map is kept as its last inputs: if the spawn stopped on
// a failure, get_thread_inputs reports them, since they are what a message
// resumes it with (subagent_resume.go).
func (t *ChildWorkflowTracker) UnregisterThreadInputs(thread string) {
	if inputs, ok := t.threadInputs[thread]; ok && t.liveSpawnFor(thread) != nil {
		if t.lastThreadInputs == nil {
			t.lastThreadInputs = make(map[string]map[string]interface{})
		}
		t.lastThreadInputs[thread] = inputs
	}
	delete(t.threadInputs, thread)
	delete(t.threadOwnedKeys, thread)
}

// threadOwnsKey reports whether thread set key explicitly for itself, meaning a
// global param update must leave it alone.
func (t *ChildWorkflowTracker) threadOwnsKey(thread, key string) bool {
	return t.threadOwnedKeys[thread][key]
}

// GetThreadInputs returns the input map for a specific thread, or nil if not found.
func (t *ChildWorkflowTracker) GetThreadInputs(thread string) map[string]interface{} {
	if t.threadInputs == nil {
		return nil
	}
	return t.threadInputs[thread]
}

// GetAllThreadInputs returns a copy of all thread input maps for query handlers.
func (t *ChildWorkflowTracker) GetAllThreadInputs() map[string]map[string]interface{} {
	result := make(map[string]map[string]interface{}, len(t.threadInputs))
	for thread, inputs := range t.threadInputs {
		result[thread] = inputs
	}
	return result
}

// RunningInlineWorkflow tracks an in-flight inline workflow/agent execution.
// This enables parallel execution of workflow/agent steps using workflow.Go().
type RunningInlineWorkflow struct {
	StepID        string
	Node          *reliantv1.Node
	Event         *core.WorkflowEvent    // Triggering event
	DoneCh        workflow.Channel       // Completion signal channel
	Output        map[string]interface{} // Populated when done
	Error         error                  // Populated if execution failed
	EvalResult    *reliantv1.Node        // Resolved config for save_message resolution
	ChildExecCtx  *ExecutionContext      // Child execution context
	IsNodeRouting bool                   // True for node-routing routers (no child thread/context)
	// tolerated: the node failed and tolerates failure, so Output is the
	// {failed, error} that stands for it (tolerate_failure.go).
	tolerated bool
}

// removeRunningInlineWorkflow removes an inline workflow from the slice using pointer comparison.
// Returns a new slice with the workflow removed. Safe for use with nil pointers.
func removeRunningInlineWorkflow(workflows []*RunningInlineWorkflow, toRemove *RunningInlineWorkflow) []*RunningInlineWorkflow {
	for i, w := range workflows {
		if w == toRemove { // pointer comparison - always safe
			return append(workflows[:i], workflows[i+1:]...)
		}
	}
	return workflows
}

// DynamicWorkflow is the simplified runtime workflow engine.
// Philosophy: Keep workflows dead simple. Push complexity into activities.
//
// CEL Expression Evaluation:
// The workflow automatically evaluates CEL expressions in step inputs before execution.
// ALL string values are treated as CEL expressions. For literals, use quotes: "'literal'"
//
// CEL NAMESPACES:
//   - inputs.*             - Workflow input parameters
//   - workflow.*           - Workflow context (id, name, path, branch)
//   - nodes.<id>.*         - Outputs from previously completed nodes (nodes.call_llm.tool_calls)
//   - iter.*               - Loop iteration context (iter.iteration) - only inside loops
//   - output.*             - Current activity output (in save_message context)
//   - outputs.*            - Sub-workflow outputs (in loop while conditions)
//
// Examples:
//   - nodes.run_cmd.exit_code           → returns int (native type)
//   - nodes.run_cmd.exit_code == 0      → returns bool
//   - "'Error: ' + nodes.run_cmd.stderr" → returns string concatenation
//   - inputs.task                       → access workflow input parameters
//   - "'assistant'"                     → returns literal string
//
// See template_eval.go for implementation details.
// WorkflowResult contains the evaluated outputs from a workflow completion
type WorkflowResult struct {
	Outputs map[string]interface{} `json:"outputs"`
}

func DynamicWorkflow(ctx workflow.Context, input WorkflowInput) (result *WorkflowResult, retErr error) {
	// Only the in-memory scenario wrapper supplies fixtures. Consume them at
	// entry so child workflows cannot inherit the root's seeded outputs.
	scenarioState, ctx := takeScenarioState(ctx)
	logger := workflow.GetLogger(ctx)
	info := workflow.GetInfo(ctx)
	workflowID := info.WorkflowExecution.ID

	logger.Info("[Workflow Runtime] Starting",
		"workflowID", workflowID,
		"chatID", input.ChatID,
		"workflowName", input.WorkflowName,
	)

	// Track active child workflows for signal forwarding
	childTracker := &ChildWorkflowTracker{
		children: make(map[string]bool),
	}
	// A resumed run starts with its predecessor's load_tool grants, so a
	// loaded tool is still offered after the boundary: a continue-as-new
	// carries them, and a coarse fresh restart rebuilds them from the durable
	// tool results (ToolGrantsFromDurableState).
	if input.Resume != nil {
		childTracker.seedToolGrants(input.Resume.ToolGrants)
		if input.Resume.AnswerOwed && input.ExecContext != nil {
			childTracker.recordThreadWake(ThreadWakeSignal{Thread: input.ExecContext.Thread, ContinuesRun: true, LeavesUnattended: input.Resume.AnswerLeavesUnattended})
		}
		for thread, excluded := range input.Resume.AmbientMemoryExcluded {
			if excluded {
				childTracker.excludeAmbientMemory(thread)
			}
		}
		// Likewise the sub-agents that stopped on a failure, which a message
		// can still resume, and the params the user set on single threads.
		childTracker.seedStoppedSpawns(ctx, input.Resume.StoppedSpawns)
		childTracker.seedThreadInputOverrides(input.Resume.ThreadInputs)
		childTracker.seedBudgets(ctx, input.Resume.Budgets)
	}

	// NOTE: Signal handler and query handler are set up AFTER ApplyDefaults (below)
	// to ensure they reference the final input.Inputs map, not a pre-defaults copy.

	// Initialize inputs map if nil
	if input.Inputs == nil {
		input.Inputs = make(map[string]interface{})
	}
	// Surface the launch event as the CEL `trigger` namespace. Injected before
	// the workflow loads so load-time templates see it too; it is a
	// RuntimeInjectedInput so schema validation and defaults leave it alone.
	if input.Trigger != nil {
		trigger := *input.Trigger
		trigger.LaunchDefinition = nil
		input.Inputs[wfcel.TriggerInputKey] = trigger.CELValue()
	}

	// Get execution context (required)
	execCtx := input.GetExecContext()
	// Set workflow ID from Temporal (authoritative source)
	execCtx.WorkflowID = workflowID
	// workflow.run_id. Read from workflow info, so replay sees the same value.
	execCtx.RunID = info.WorkflowExecution.RunID
	// The owner's sign-in the run acts as the user with, refreshed by the
	// signals that carry a newer one (run_session.go). Not a command.
	ctx = withRunSession(ctx, execCtx)
	// The run's identity on its spans (run_telemetry.go): which run — kept
	// across continue-as-new and a resume — and which workflow. Every
	// activity carries it from here.
	ctx = startRunTelemetry(ctx, input, execCtx)

	thread := execCtx.Thread
	forkedFromThread := execCtx.ForkedFrom

	// Delta identity: install the stream-id tracker in the workflow context
	// BEFORE the completion defer, so cancellation cleanup can finalize any
	// allocated-but-unfinalized assistant message ids. workflow.WithValue is
	// not a Temporal command — safe for all histories.
	ctx = WithStreamIDTracker(ctx, NewStreamIDTracker())
	// Numbers each spawn call's version decision (spawn_node.go); like the
	// tracker above, not a Temporal command.
	ctx = withSpawnVersionOccurrences(ctx)
	// The run's node-level machine placements (run_placement.go); like the
	// tracker above, not a Temporal command.
	ctx = withRunPlacements(ctx)

	// on_failure: where the run failed, the handler to run for it and the
	// outputs the run had produced when it did. The latter two are filled in
	// as the run loads and starts; the recorder is read by the completion
	// defer below.
	failRec := &failureRecorder{}
	ctx = withFailureRecorder(ctx, failRec)
	var onFailureHandler *reliantv1.Workflow
	var failureNodeOutputs map[string]interface{}
	runOutcomeNode := ""
	var onFailureRecord OnFailureRecord
	if err := workflow.SetQueryHandler(ctx, OnFailureQuery, func() (OnFailureRecord, error) {
		return onFailureRecord, nil
	}); err != nil {
		return nil, fmt.Errorf("failed to set on_failure query handler: %w", err)
	}
	// finally: the handler for however the run ends (finally.go), armed with
	// on_failure's and run by the same defer, after it.
	var finallyHandler *reliantv1.Workflow
	var finallyRecord FinallyRecord
	// check: the workflow's GitHub check, which a trigger's launch run
	// reports its start and end to (workflow_check.go). Armed when the
	// definition loads; reported by the completion defer below.
	var checkDecl *reliantv1.WorkflowCheck
	// carry: what the run remembers for its activation's next run
	// (activation_carry.go). carryWf is the workflow that declares it, armed
	// when the definition loads; carryTriggerID is the activation whose carry
	// this run reads and saves, "" when it saves none.
	var carryWf *reliantv1.Workflow
	var carryTriggerID string
	if err := workflow.SetQueryHandler(ctx, FinallyQuery, func() (FinallyRecord, error) {
		return finallyRecord, nil
	}); err != nil {
		return nil, fmt.Errorf("failed to set finally query handler: %w", err)
	}
	// The run's answer to a cooperative cancel (model.RunStopQuery): set the
	// moment the completion defer below is entered. A query handler is not a
	// command, so it is safe for every history.
	var runStop model.RunStopState
	if err := workflow.SetQueryHandler(ctx, model.RunStopQuery, func() (model.RunStopState, error) {
		return runStop, nil
	}); err != nil {
		return nil, fmt.Errorf("failed to set run stop query handler: %w", err)
	}

	logger.Debug("[Workflow Runtime] Using execution context",
		"thread", thread,
		"mode", execCtx.ThreadMode,
		"forkedFrom", forkedFromThread,
	)

	// STEP 4: Defer cleanup for cancellation, errors, and completion
	parentWorkflowID := ""
	if execCtx.Parent != nil {
		parentWorkflowID = execCtx.Parent.WorkflowID
	}
	// runOutcome is the VERDICT the graph stamped on this run: the outcome
	// declared by the last executed node that declares one (Node.outcome).
	// Empty means no node said, which is not the same as failure.
	//
	// It rides beside retErr into the completion handler because the two answer
	// different questions. retErr is "did the machinery break"; runOutcome is
	// "did the work pass". A run that routes to a `failed` terminal node returns
	// no error and completes normally — that is the whole reason the verdict
	// needs its own channel instead of being read off the lifecycle status.
	runOutcome := ""
	// The pointer is inherited by disconnected terminal cleanup contexts. It is
	// armed only after a valid opt-in launch policy is resolved below.
	attention := &runAttention{}
	ctx = workflow.WithValue(ctx, attentionContextKey{}, attention)
	// handlerDone stops the input-update handler (STEP 5.55) when the run
	// exits; nil until that handler starts.
	var handlerDone workflow.Channel
	// The run's timeout (workflow_timeout.go), armed once the definition
	// loads; nil when it declares none.
	var timeout *runTimeout
	var caught capturedPanic
	defer func() {
		// A panic anywhere on this coroutine was stopped by caught.capture,
		// below. Temporal's own panics are re-raised here, before anything
		// blocks; any other becomes the error the run fails with.
		if caught.value != nil {
			result, retErr = nil, recoveredPanic(ctx, caught)
		}
		// From here the run ends by itself; a cancel waiting on it must not
		// terminate it (runs.Service.Terminate), and neither may its timeout.
		runStop.Ending = true
		timeout.disarm()
		// From here a message to a stopped sub-agent is its successor's to
		// act on, not this run's (subagent_resume.go).
		childTracker.runEnding = true
		// Only send done signal if not cancelled - if cancelled, the handler
		// exits on its own via ctx.Err() check to avoid blocking on Send
		if handlerDone != nil && ctx.Err() == nil {
			handlerDone.Send(ctx, true)
		}
		// A run its timeout cancelled ends FAILED, not cancelled: the rest of
		// this defer reads it as a run that failed with the timeout's error,
		// on a context the timeout no longer cancels. A panic keeps its own
		// failure.
		var panicked *WorkflowPanicError
		timedOut := timeout.expired() && !errors.As(retErr, &panicked)
		if timedOut {
			ctx, _ = workflow.NewDisconnectedContext(ctx)
			result, retErr = nil, timeout.err()
		}
		// A run that gave up on its self-pause is ending, not paused, but its
		// rows still read paused: the ladder released the pause in memory
		// only, and the "started" a self-resume writes never came. Every agent
		// step of its terminal handlers was then refused as work on a stopped
		// run, so the on_failure that tells someone the run ended never ran
		// (prod 4ec667d0, control-plane main-red-fix, 2026-11-18). Un-pause
		// the rows first, exactly as a self-resume does.
		if endedUnattendedPause(retErr) &&
			workflow.GetVersion(ctx, unattendedGiveUpUnpausesChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion {
			_ = notifyWorkflowStatus(ctx, input.ChatID, workflowID, input.WorkflowName, "started", parentWorkflowID, thread, &workflowStatusOpts{Resumed: true})
		}
		// A failed run gets its on_failure handler, once, before the run is
		// reported failed. The run still fails: see on_failure.go.
		if onFailureHandler != nil && runFailed(ctx, retErr, runOutcome) &&
			workflow.GetVersion(ctx, onFailureChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion {
			runOnFailure(ctx, onFailureHandler, input, workflowID, execCtx, childTracker, failureNodeOutputs,
				failureFor(failRec, retErr, runOutcome, runOutcomeNode), &onFailureRecord)
		}
		// Every ending gets the finally handler, once, after on_failure and
		// before the run reports how it ended: a cancelled run included,
		// which is the ending it exists for.
		if finallyHandler != nil {
			if status, ending := runEnding(ctx, retErr, runOutcome); ending && finallyGate(ctx) {
				runFinallyAt(ctx, finallyHandler, input, workflowID, execCtx, childTracker, failureNodeOutputs,
					status, failureFor(failRec, retErr, runOutcome, runOutcomeNode), &finallyRecord, "")
			}
		}
		// The check hears how the run ended after every handler ran, and
		// before the run reports its status: the syncer prefers this report,
		// with the run's own check output, to the workflow row.
		if checkDecl != nil {
			if status, ending := runEnding(ctx, retErr, runOutcome); ending && workflowCheckGate(ctx) {
				reportCheckEnded(ctx, checkDecl, input, workflowID, execCtx, failureNodeOutputs, status, runOutcome)
			}
		}
		// The carry is saved last, after every handler: what it saves may
		// say how the run ended.
		if carryTriggerID != "" {
			if status, ending := runEnding(ctx, retErr, runOutcome); ending && activationCarryGate(ctx) {
				saveActivationCarry(ctx, carryWf, input, carryTriggerID, workflowID, execCtx, failureNodeOutputs,
					status, failureFor(failRec, retErr, runOutcome, runOutcomeNode))
			}
		}
		reportCompactionEnd(ctx, input, workflowID, thread, retErr, failureNodeOutputs)
		// Read at exit, off the final inputs map (ApplyDefaults replaces it).
		launchRun := IsLaunchRun(input.Inputs)
		// A root run woken after its last turn hands off to a fresh run
		// instead of completing (see late_wake.go). Assigning the named
		// return is what turns this completion into that continue-as-new.
		lateWake := func() error { return continueAsNewForLateWake(ctx, input, thread, childTracker) }
		if handoff := handleWorkflowCompletion(ctx, workflowID, input.ChatID, input.WorkflowName, parentWorkflowID, thread, forkedFromThread, retErr, runOutcome, runOutcomeNode, launchRun, childTracker, lateWake); handoff != nil {
			result, retErr = nil, handoff
		} else if timedOut {
			// The execution fails, non-retryably, with the same message:
			// FAILED in Temporal is what frees the run's trigger-capacity slot.
			retErr = timeout.temporalErr()
		}
	}()
	// Deferred after the completion handler above, so it runs FIRST when this
	// coroutine panics: it only stops the panic and records it, and the
	// handler then runs as on a normal return. It must be the last defer this
	// function registers — the completion bookkeeping blocks, and blocking
	// while a panic unwinds is a second panic that buries the first (see
	// capturedPanic).
	defer caught.capture()

	// An answer the predecessor could not read into the transcript. Before
	// everything else the run does: whatever stopped the predecessor writing
	// it (the database being away) would fail the load below, and a run that
	// ends with it still queued leaves it unread.
	if err := drainOwedRootMailbox(ctx, input, thread); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread, "mailbox_delivery_error",
			"Your answer was recorded but could not be added to the conversation, so this run stopped. Send it as a message to continue.")
		return nil, fmt.Errorf("deliver the queued answer: %w", err)
	}

	// STEP 5: Load workflow definition (YAML and JSON)
	rootPin := rootCatalogPin(input)
	loadedWf, err := loadWorkflowDefinition(ctx, input)
	if err != nil {
		// Notify user of the workflow parsing/loading error
		notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread, "workflow_parse_error", err.Error())
		return nil, fmt.Errorf("failed to load workflow definition: %w", err)
	}
	// Every later load of this run reads the catalog the root resolved
	// against (catalog_pin.go); a continue-as-new successor carries it in
	// the execution context.
	if loadedWf.CatalogPin != "" {
		if execCtx := input.ExecContext; execCtx != nil {
			execCtx.CatalogPin = loadedWf.CatalogPin
		}
		ctx = withCatalogPin(ctx, loadedWf.CatalogPin)
	}
	nameRunOrg(ctx, loadedWf.OrgID)
	// Whose session the run may hold (run_session.go).
	runSessionFrom(ctx).ownedBy(loadedWf.OwnerUserID)
	// Who the run's charges belong to, decided from the recorded load
	// (node_metering.go): every activity carries it from here, and an Engine
	// run reports the nodes it completes under it.
	ctx = startRunAttribution(ctx, loadedWf, execCtx)
	defer drainNodeExecutionReports(ctx)
	// Publish recorded provenance only after the actual root load confirms
	// the same pin, origin and raw bytes. Neither an old activity result
	// nor a later unpinned chat turn can supply launch evidence.
	if input.Trigger != nil && input.Trigger.LaunchDefinition != nil {
		input.Trigger = confirmLaunchDefinition(input.Trigger, rootPin, loadedWf)
		input.Inputs[wfcel.TriggerInputKey] = input.Trigger.CELValue()
	}

	// Parse the placeholder-resolved workflow to get input schemas
	wfWithPlaceholders, err := LoadWorkflow(loadedWf.WorkflowJSON)
	if err != nil {
		return nil, fmt.Errorf("parse workflow for validation: %w", err)
	}
	// A run recorded before llm_gateway's removal: its run nodes that set it
	// (handlers included, armed from this parse) refuse their command rather
	// than run without the step key (removed_definition_keys.go).
	markRecordedLLMGateway(wfWithPlaceholders, loadedWf.WorkflowJSON)

	// Before the handlers below are armed: one that runs after input
	// validation fails is part of the run too (written.go).
	setRootWrittenInputs(input.Inputs, loadedWf)

	// The on_failure handler is armed as soon as the definition parses, before
	// input validation or template resolution can fail: a run that dies there
	// is still a failed run, and the handler is what tells someone. Template
	// resolution leaves on_failure untouched (it is runtime-evaluated), so the
	// parsed definition's handler is the handler the resolved one carries.
	onFailureHandler = wfWithPlaceholders.GetOnFailure()
	finallyHandler = wfWithPlaceholders.GetFinally()
	// A check is armed with them: a launch run that dies validating its
	// inputs still reports that it failed.
	if reportsCheck(wfWithPlaceholders, input, parentWorkflowID) {
		checkDecl = wfWithPlaceholders.GetCheck()
	}
	if len(wfWithPlaceholders.GetCarry()) > 0 {
		carryWf = wfWithPlaceholders
		carryTriggerID = activationCarryTrigger(wfWithPlaceholders, input, parentWorkflowID)
	}
	// The run's timeout starts counting from here (workflow_timeout.go);
	// everything the run does from now on derives from the context it
	// cancels.
	ctx, timeout = armRunTimeout(ctx, wfWithPlaceholders, input.Resume, parentWorkflowID == "")
	// The run's CPU weight (placement.cpu_weight, run_cpu_weight.go): every
	// command it starts on a machine runs at it.
	ctx = withRunCPUWeight(ctx, wfWithPlaceholders, execCtx, parentWorkflowID == "")
	// And its CPU tier (run_cpu_weight.go): the machine's cgroup its
	// commands run under.
	ctx = withRunCPUTier(ctx, wfWithPlaceholders, input, execCtx, parentWorkflowID == "")

	// STEP 5.5: Validate and apply defaults from workflow input schemas
	// This ensures all inputs with defaults are available for CEL evaluation
	// Use AllInputs() to include grouped inputs (e.g., Implementer.model, Reviewer.temperature)
	allSchemas := model.AllInputs(wfWithPlaceholders.GetInputs())
	if len(allSchemas) > 0 {
		// Preserve runtime-injected inputs before filtering
		// These are internal values that shouldn't be validated but are needed for CEL evaluation
		runtimeInputs := make(map[string]interface{})
		for key, value := range input.Inputs {
			if workflow_constants.RuntimeInjectedInputs[key] {
				runtimeInputs[key] = value
			}
		}

		// Filter out runtime-injected inputs before validation
		// These are internal values that shouldn't be validated against the workflow schema
		filteredInputs := make(map[string]interface{})
		for key, value := range input.Inputs {
			if !workflow_constants.RuntimeInjectedInputs[key] {
				filteredInputs[key] = value
			}
		}

		// The launch boundary already wrapped a single valid item given for
		// a list input; a start that reached the run another way gets the
		// same reading here rather than a failed run.
		for _, c := range validation.CoerceSingleToList(filteredInputs, wfWithPlaceholders.GetInputs(), nil) {
			logger.Info("[Workflow Runtime] Coerced a single input value to a one-item list",
				"workflowName", input.WorkflowName, "input", c.Input, "item_type", c.Type)
		}

		validationResult := validation.ValidateInputs(&reliantv1.Workflow{
			Name:   wfWithPlaceholders.GetName(),
			Inputs: wfWithPlaceholders.GetInputs(),
		}, filteredInputs)
		if validationResult.HasErrors() {
			errMsg := validationResult.Error()
			notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread, "input_validation_error", errMsg)
			return nil, fmt.Errorf("workflow input validation failed: %s", errMsg)
		}

		// Apply defaults for any missing optional inputs (including grouped inputs)
		// ApplyDefaults produces nested structure directly for CEL access (inputs.agent.model)
		// IMPORTANT: Use original Inputs schema (with group structure) NOT allSchemas (flattened).
		// AllInputs() flattens groups to "GroupName.param" keys which ApplyDefaults can't reconstruct.
		// The original Inputs schema has group entries which ApplyDefaults handles correctly.
		input.Inputs = ApplyDefaultsForRuntime(filteredInputs, wfWithPlaceholders.GetInputs())

		// Restore runtime-injected inputs after ApplyDefaults
		// (they were filtered out for validation but are needed for CEL evaluation)
		for key, value := range runtimeInputs {
			input.Inputs[key] = value
		}

		logger.Debug("[Workflow Runtime] Applied input defaults",
			"workflowName", input.WorkflowName,
			"inputCount", len(input.Inputs),
			"schemaCount", len(allSchemas),
		)
	}

	// The run's memory namespaces: its preset's when the launcher applied one,
	// else this workflow's own `memory:` (memory_policy.go).
	if input.Inputs == nil {
		input.Inputs = map[string]interface{}{}
	}
	applyWorkflowMemoryPolicy(input.Inputs, wfWithPlaceholders.GetMemory())

	// Inject runtime-provided values AFTER validation (these are internal, not user-provided)
	// These are needed by node inputs for CEL expressions like inputs.chat_id
	if input.Inputs["chat_id"] == nil || input.Inputs["chat_id"] == "" {
		input.Inputs["chat_id"] = input.ChatID
	}
	if input.Inputs["workflow_id"] == nil || input.Inputs["workflow_id"] == "" {
		input.Inputs["workflow_id"] = workflowID
	}
	// unique_activity_id will be set per-step, but we set a default here for any early access
	if input.Inputs["unique_activity_id"] == nil {
		input.Inputs["unique_activity_id"] = workflowID + "-init"
	}
	// Inject spawned_by from ExecutionContext.Parent.StepPath
	// This is used to prevent recursive spawn in child workflows
	if input.ExecContext != nil && input.ExecContext.Parent != nil && input.ExecContext.Parent.StepPath != "" {
		input.Inputs["spawned_by"] = input.ExecContext.Parent.StepPath
	}
	// Inject spawn_depth from ExecutionContext for depth-based spawn limiting
	if input.ExecContext != nil && input.ExecContext.SpawnDepth > 0 {
		input.Inputs["spawn_depth"] = input.ExecContext.SpawnDepth
	}

	// Attention correlation is frozen from finalized inputs, never re-evaluated
	// at completion (a person may update inputs while the run is in flight).
	if policy := wfWithPlaceholders.GetAttention(); policy != nil && parentWorkflowID == "" && IsLaunchRun(input.Inputs) && IsUnattended(input.Inputs) &&
		workflow.GetVersion(ctx, attentionChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion {
		key, keyErr := attentionKeyForRun(policy, input.Inputs, input.AttentionHandoff)
		if keyErr != nil {
			notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread, "attention_input_error", keyErr.Error())
			return nil, keyErr
		}
		attention.policy, attention.key = policy, key
		attention.runID, attention.startedAt = info.WorkflowExecution.RunID, info.WorkflowStartTime
		if handoff := input.AttentionHandoff; handoff != nil {
			// Continue-as-new is still this recovery attempt, not a new owner.
			// Its stored policy/key were validated by the preceding execution.
			if handoff.RunID == "" || handoff.StartedAt.IsZero() || handoff.Policy == nil {
				return nil, fmt.Errorf("invalid attention continuation identity")
			}
			attention.policy, attention.key = handoff.Policy, handoff.Key
			attention.runID, attention.startedAt = handoff.RunID, handoff.StartedAt
		}
	}

	// STEP 5.55: Set up signal handler and query handler NOW (after ApplyDefaults).
	// ApplyDefaults creates a NEW map, so we must set up handlers after it runs
	// to ensure they reference the final input.Inputs map.
	// Create a done channel to signal the handler to exit when workflow completes.
	// Without this, the signal handler goroutine blocks forever and prevents Temporal
	// from marking the workflow as completed.
	// The completion defer sends on it at exit; a defer of its own here would
	// run while a panic unwinds, and must not block then (see capturedPanic).
	handlerDone = workflow.NewChannel(ctx)
	setupInputUpdateHandler(ctx, input.Inputs, childTracker, workflowID, handlerDone)

	// NOTE: Pause/resume is handled via signals to the workflow.
	// The shared worker pool is always running; paused workflows block on a signal channel.

	// STEP 5.58: Extract the project path. Set on execCtx as the single source
	// of truth — it flows to every child executor, to preset loading in spawned
	// workflows, and to workflow.path. Before template resolution, so load-time
	// templates see workflow.path too.
	projectPath := ""
	if path, ok := input.Inputs[inputKeyProjectPath].(string); ok {
		projectPath = path
		execCtx.ProjectPath = projectPath
	}

	// STEP 5.6: If workflow has templates, resolve them with actual inputs
	var wf *reliantv1.Workflow
	if loadedWf.HasTemplates {
		wf, err = ResolveAndParseWorkflow(loadedWf.YAML, input.Inputs,
			workflowContextToTyped(buildWorkflowContext(workflowID, input.WorkflowName, input.ChatID, input.Inputs, execCtx)))
		if err != nil {
			notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread, "template_resolution_error", err.Error())
			return nil, fmt.Errorf("failed to resolve workflow templates: %w", err)
		}
		logger.Debug("[Workflow Runtime] Resolved workflow templates",
			"workflowName", input.WorkflowName,
		)
	} else {
		// No templates - use the placeholder-resolved workflow directly
		wf = wfWithPlaceholders
	}

	// The template-resolved definition is a parse of its own: mark it too.
	if wf != wfWithPlaceholders {
		markRecordedLLMGateway(wf, loadedWf.WorkflowJSON)
	}

	onFailureHandler = wf.GetOnFailure()

	coreSemantics, err := CompileRuntimeSemantics(wf, input.WorkflowName)
	if err != nil {
		return nil, fmt.Errorf("compile runtime core semantics: %w", err)
	}

	// STEP 6: Initialize simplified state machine
	stateMachine := NewSimplifiedStateMachine(workflowID, wf).WithExecContext(execCtx)

	// The workflow's placement.priority orders its pool placements against
	// every other run waiting for the same pool (run_placement.go).
	runPlacementsFrom(ctx).setPlacementPriority(wf.GetPlacement().GetPriority())
	// And the disk they ask of a member.
	runPlacementsFrom(ctx).setPlacementDisk(wf.GetPlacement().GetMinFreeDisk(), wf.GetPlacement().GetDiskPerRun())

	// STEP 6.06: Evaluate workflow-level daemon selector
	// This sets the default daemon for all tool execution in this workflow.
	// Individual nodes can override with their own daemon field.
	var workflowDaemon *DaemonSelectorValue
	if wf.Daemon != nil {
		ds, err := ResolveCelDaemonSelector(wf.Daemon, workflowDaemonScope(workflowID, input.WorkflowName, input.ChatID, input.Inputs, execCtx))
		if err != nil {
			notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread, "daemon_resolution_error", err.Error())
			return nil, fmt.Errorf("failed to resolve workflow daemon selector: %w", err)
		}
		if ds != nil {
			execCtx.DaemonSelector = ds
			logger.Debug("[Workflow Runtime] Resolved daemon selector",
				"type", ds.Type,
				"name", ds.Name,
				"id", ds.ID,
				"pool", ds.Pool,
			)
		}
		workflowDaemon = ds
	}

	// STEP 6.065: Session-level daemon fallback
	// If no workflow-level daemon was set, use the session's active daemon.
	// Priority: workflow daemon > session daemon > default resolution.
	if execCtx.DaemonSelector == nil {
		if session := sessionDaemonSelector(input.Inputs); session != nil {
			execCtx.DaemonSelector = session
			logger.Debug("[Workflow Runtime] Using session daemon",
				"daemonID", session.ID,
			)
		}
	}

	// STEP 6.066: A workflow-level pool or labels-only selector is placed on
	// one machine, once per run (run_placement.go), and the run then routes
	// to that machine. It is placed with the preflight that waits for the
	// machine it picks, so after "started" (STEP 6.6): the run's workflows
	// row is what counts the placement among its member's live runs, and the
	// chat shows the run while it waits for a member. A history whose
	// preflight still runs before "started" predates placement, and reads
	// the gate's DefaultVersion wherever it is asked.
	placeWorkflow := func() error {
		if !workflowDaemon.NeedsPlacement() {
			return nil
		}
		ds, err := placeWorkflowDaemon(ctx, execCtx, input.ChatID, workflowID, workflowDaemon)
		if err != nil {
			if temporal.IsCanceledError(err) {
				return err
			}
			notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread, "daemon_resolution_error", preflightFailureMessage(err))
			return fmt.Errorf("failed to place the workflow on a machine: %w", err)
		}
		if ds == nil {
			// Placed nowhere (the chat has an end user, or a scenario): the
			// workflow configures no machine after all, so the chat's pin
			// applies as it would.
			ds = sessionDaemonSelector(input.Inputs)
		}
		execCtx.DaemonSelector = ds
		return nil
	}

	// STEP 6.07: Preflight daemon check, and WHERE it runs. A run that needs a
	// daemon checks (and if need be waits for) it before graph entry — after
	// the "started" notification (STEP 6.6), so the running workflow row exists
	// and the chat can surface WAITING_FOR_DAEMON while it waits. Runs recorded
	// before that order existed checked here instead, and must keep doing so on
	// replay; see preflightAfterStartedChangeID.
	preflightAfterStarted := false
	runPreflight := placeWorkflow
	runNeedsDaemon := RequiresDaemon(wf, buildPreflightConfig())
	// A run whose every machine-bound node is placed on a pool (its own
	// `daemon: {pool:}` or an enclosing loop's or workflow node's) never
	// routes to the machine it inherits, so it does not wait on, fail for or
	// check requirements on that one: each pool wakes its member, and checks
	// the run's requirements there, when a step is first placed on it.
	onlyPools := runNeedsDaemon && onlyPoolsNeedAMachine(wf, buildPreflightConfig())
	// withoutMachine: the run was paused for the whole wait and goes on
	// without its machine, to the pause.
	withoutMachine := false
	if runNeedsDaemon {
		preflightAfterStarted = workflow.GetVersion(ctx, preflightAfterStartedChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion
		runPreflight = func() error {
			if err := placeWorkflow(); err != nil {
				return err
			}
			if onlyPools {
				logger.Info("[Workflow Runtime] Skipping the preflight machine check: every machine-bound node is placed on a pool")
				return nil
			}
			var err error
			withoutMachine, err = preflightDaemonCheck(ctx, input, execCtx, workflowID, thread)
			return err
		}
	}
	if !preflightAfterStarted {
		if err := runPreflight(); err != nil {
			return nil, err
		}
	}

	// STEP 6.1: Initialize thread tracker for runtime thread tracking
	threadTracker := NewThreadTracker()
	threadTracker.Mapping.RecordThreadResolution(ThreadRoot, thread)

	// Register thread status query handler
	err = workflow.SetQueryHandler(ctx, "get_thread_statuses", func() ([]*ThreadStatus, error) {
		return threadTracker.GetAllThreadStatuses(), nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to set thread liveness query handler: %w", err)
	}

	// Which threads an agent is reading now, for routing input addressed to
	// the run (agent_loop_threads.go).
	err = workflow.SetQueryHandler(ctx, AgentLoopThreadsQuery, func() ([]AgentLoopThread, error) {
		return childTracker.agentLoopThreads(), nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to set agent loop threads query handler: %w", err)
	}

	// Register workflow inputs query handler (for checking if params actually changed)
	err = workflow.SetQueryHandler(ctx, "get_workflow_inputs", func() (map[string]interface{}, error) {
		return input.Inputs, nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to set workflow inputs query handler: %w", err)
	}

	// Register the satisfied-joins query handler.
	//
	// A join node dispatches no activity and has no children, so it is the one
	// node type whose entry is otherwise unobservable from outside the
	// workflow. The observer is attached to ctx so every nested executor —
	// loop bodies, inline sub-workflows, parallel iterations — reports into
	// this same one, and it records only what processJoinEvents has already
	// decided.
	joinObs := newJoinObserver()
	ctx = withJoinObserver(ctx, joinObs)
	err = workflow.SetQueryHandler(ctx, JoinsSatisfiedQuery, func() ([]string, error) {
		return joinObs.snapshot(), nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to set joins satisfied query handler: %w", err)
	}

	// Register the completed-structural-nodes query handler.
	//
	// A `loop` or `workflow` node runs no activity of its own — its BODY does —
	// so the node's own outputs and the moment it finished are computed
	// in-workflow and written straight to the node-output store, where no
	// activity-level observer can see them. Like the join observer this only
	// records what the executors have already returned, and is attached to ctx
	// so nested nodes report their qualified paths into this same one.
	structuralObs := newStructuralObserver()
	ctx = withStructuralObserver(ctx, structuralObs)
	err = workflow.SetQueryHandler(ctx, StructuralNodesCompletedQuery, func() ([]StructuralCompletion, error) {
		return structuralObs.snapshot(), nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to set structural nodes completed query handler: %w", err)
	}

	// Register per-thread inputs query handler.
	// Returns the subInputs map for a specific thread, or the root inputs if thread not found.
	err = workflow.SetQueryHandler(ctx, "get_thread_inputs", func(thread string) (map[string]interface{}, error) {
		if threadInputs := childTracker.GetThreadInputs(thread); threadInputs != nil {
			return threadInputs, nil
		}
		// A stopped sub-agent's are the inputs it will resume with.
		if stoppedInputs := childTracker.stoppedThreadInputs(thread); stoppedInputs != nil {
			return stoppedInputs, nil
		}
		// Fall back to root inputs if thread not registered (e.g. root thread or completed)
		return input.Inputs, nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to set thread inputs query handler: %w", err)
	}

	// Additive query only: baseline bookkeeping emits no history commands.
	err = workflow.SetQueryHandler(ctx, "get_thread_reset_inputs", childTracker.getThreadResetInputs)
	if err != nil {
		return nil, fmt.Errorf("failed to set thread reset inputs query handler: %w", err)
	}

	// STEP 6.5: Notify UI that workflow has started and create workflow record
	var statusOpts *workflowStatusOpts
	if execCtx.Parent != nil || forkedFromThread != "" {
		// Extract title for child workflow thread updates
		// Prefer preset name over prompt for spawn tool calls
		title := ""
		if presetVal, ok := input.Inputs["preset"].(string); ok && presetVal != "" {
			// Use preset name as title for spawned workflows
			title = presetVal
		} else if promptVal, ok := input.Inputs["prompt"].(string); ok {
			title = promptVal
			if len(title) > 100 {
				title = title[:97] + "..."
			}
		}
		var loopIter *int64
		if execCtx.Loop != nil {
			iter := int64(execCtx.Loop.Iteration)
			loopIter = &iter
		}
		spawnedByNode := ""
		if execCtx.Parent != nil {
			spawnedByNode = execCtx.Parent.StepPath
		}
		// Determine thread title: use exec context's ThreadTitle if set,
		// otherwise default to the spawning node ID
		threadTitle := execCtx.ThreadTitle
		if threadTitle == "" && spawnedByNode != "" {
			threadTitle = spawnedByNode
		}
		statusOpts = &workflowStatusOpts{
			Title:           title,
			ThreadTitle:     threadTitle,
			SpawnedByNodeID: spawnedByNode,
			LoopIteration:   loopIter,
		}
	}
	// The run records where its definitions come from (db.RunWorkflowSource)
	// on the row "started" creates or revives.
	if len(loadedWf.WorkflowSource) > 0 {
		if statusOpts == nil {
			statusOpts = &workflowStatusOpts{}
		}
		statusOpts.WorkflowSource = loadedWf.WorkflowSource
	}
	statusErr := notifyWorkflowStatus(ctx, input.ChatID, workflowID, input.WorkflowName, "started", parentWorkflowID, thread, statusOpts)
	sourceFailureHandling := statusErr != nil && startedSourceFailureHandling(ctx)
	if sourceFailureHandling && (isWorkflowSourceStale(statusErr) || (len(loadedWf.WorkflowSource) > 0 && statusRanOutOfBudget(statusErr))) {
		// The row may still hold a digest of other definitions than this run
		// executes (nothing could replace or clear it, or the database did
		// not answer for the whole retry budget): a grant approved against
		// that digest must not apply here. The only status failures that
		// end a run they would not otherwise.
		//
		// The run's handlers are disarmed: on_failure and finally are the
		// workflow's own nodes, and running them is running the workflow's
		// definitions over that digest.
		onFailureHandler, finallyHandler = nil, nil
		return nil, &TerminalError{Message: "could not record the workflow's definition digest; the run did not start", Cause: statusErr}
	}
	if statusErr != nil && attention.policy != nil {
		// Do not let a repair run suppress attention without durable ownership.
		if sourceFailureHandling && len(loadedWf.WorkflowSource) > 0 && !isStatusAfterSource(statusErr) {
			// This "started" carried the run's workflow source, and it failed
			// for good without the source being known to have landed: the
			// row may still hold the digest of other definitions, so the
			// run's own nodes (on_failure, finally) must not run over it, as
			// on the ending above. A failure after the source was recorded
			// leaves nothing stale, and the run ends as it always did.
			onFailureHandler, finallyHandler = nil, nil
		}
		return nil, fmt.Errorf("record attention owner: %w", statusErr)
	}

	// STEP 6.6: Preflight daemon check, for every run recorded since the check
	// moved after "started" (see STEP 6.07).
	if preflightAfterStarted {
		if err := runPreflight(); err != nil {
			return nil, err
		}
	}

	// STEP 6.7: The workflow's declared requires: (tools, integrations,
	// checkouts), checked on the machine preflight just made ready, before any
	// node can have a side effect.
	// Checked on the inherited machine only when some node routes there; a
	// pool member is checked when a step is first placed on it.
	legacyCLILogin := legacyRequiresCLILogin(ctx, loadedWf.WorkflowJSON, execCtx)
	if err := checkRequirements(ctx, input, execCtx, wf, workflowID, thread, !onlyPools, legacyCLILogin); err != nil {
		return nil, err
	}
	requirementsCheckedID := ""
	if !onlyPools {
		if sel, ok := preflightTarget(input, execCtx)["daemon_selector"].(map[string]interface{}); ok {
			requirementsCheckedID, _ = sel["id"].(string)
		}
	}
	placedReqs := newPlacedRequirements(input, execCtx, wf, workflowID, requirementsCheckedID, legacyCLILogin)

	// STEP 6.8: Greenfield probe, the last thing before graph entry so the
	// guidance it may seed is in the thread when the first LLM call reads it,
	// and after preflight so a daemon preflight just woke can answer it.
	if input.GreenfieldProbe {
		runGreenfieldProbe(ctx, input, execCtx, workflowID, thread)
	}

	// STEP 6.85: The first node is next: the workflow's check moves to
	// in_progress now, not while a machine was still waking.
	if checkDecl != nil && workflowCheckGate(ctx) {
		reportCheckStarted(ctx, input.ChatID)
	}
	// STEP 6.86: the activation's carry, read once before the first node
	// and exposed as `previous` (activation_carry.go).
	if carryWf != nil {
		readActivationCarry(ctx, carryWf, input, carryTriggerID)
	}

	// STEP 6.9: Resume-at-position. When this run resumes an interrupted
	// (failed/terminated) predecessor, enter directly at the resolved resume
	// node instead of graph entry. Thread history is the conversation truth;
	// node outputs from the prior run are NOT reconstructed, so templated
	// references to prior nodes must tolerate absence — the has()-guard
	// execution-order validation (validation/node_order.go) enforces exactly
	// this for cross-node references. Dangling tool calls at the thread tail
	// are stubbed by the layered orphan repair in LoadMessagesForLLM before
	// the first LLM call.
	resumeTarget, resumeLoopIteration := resolveResumeTarget(wf, input.Resume, logger)
	// The resume position applies to the first entry into the resume loop
	// only; later triggers of the same loop (e.g. via edges) start fresh.
	resumeLoopApplied := false
	var pendingResumeStep *core.TriggeredNode
	if resumeTarget != nil {
		logger.Info("[Workflow Runtime] Resume mode: entering directly at resume node",
			"resumeNode", resumeTarget.GetId(),
			"resumeNodeType", resumeTarget.GetType(),
			"loopIteration", resumeLoopIteration,
			"checkpointNode", input.Resume.NodeID,
			"yamlOverride", wf.GetResumeNode(),
		)
		// The predecessor stopped inside this loop (it failed, was lost, or
		// handed off mid-loop), so an assistant turn at the root thread's
		// tail was cut off. A successor run that only resumes stopped agents
		// is not one: its root's loop had finished.
		if input.Resume != nil && !input.Resume.RecoveryOnly && len(input.Resume.ResumeStopped) == 0 && !input.Resume.ResumeAllStopped {
			childTracker.markResumeTurn(ctx, thread)
		}
		pendingResumeStep = &core.TriggeredNode{
			Node: resumeTarget,
			Event: &core.WorkflowEvent{
				ID:           fmt.Sprintf("resume-%s", workflowID),
				WorkflowID:   workflowID,
				ChatID:       input.ChatID,
				WorkflowName: input.WorkflowName,
				StepID:       "", // Synthetic start event targeted at the resume node
				Data:         input.Inputs,
			},
		}
	} else if input.Resume != nil {
		logger.Info("[Workflow Runtime] Resume mode requested but no resume target resolved - entering at graph start with thread history",
			"checkpointNode", input.Resume.NodeID,
		)
	}

	// STEP 7: Construct initial event from workflow input
	// The initial event has StepID="" to indicate workflow start (matches "workflow.started" edge trigger)
	initialEvent := &core.WorkflowEvent{
		ID:           fmt.Sprintf("start-%s", workflowID),
		WorkflowID:   workflowID,
		ChatID:       input.ChatID,
		WorkflowName: input.WorkflowName,
		StepID:       "", // Empty StepID = workflow started
		Data:         input.Inputs,
	}

	var events []*core.WorkflowEvent
	if pendingResumeStep == nil {
		events = []*core.WorkflowEvent{initialEvent}
	}
	// In resume mode the initial "workflow started" event is suppressed:
	// entry nodes (including entry routers) must not fire — the resume node
	// is injected directly into the first batch of triggered steps below.
	// Track outputs from completed nodes using NodeOutputStore for centralized management
	nodeOutputStore := NewNodeOutputStore(input.WorkflowName)
	nodeOutputStore.MergeMap(scenarioState)
	nodeOutputs := nodeOutputStore.AsMap() // Backwards compatible - existing code can use the map directly
	failureNodeOutputs = nodeOutputs

	// STEP 7.5: Initialize join state for synchronization nodes
	joinState := NewJoinState()
	joinState.InitializeJoins(wf)
	if len(joinState.Progress) > 0 {
		logger.Debug("[Workflow Runtime] Initialized join nodes",
			"joinCount", len(joinState.Progress),
			"joinState", joinState.String())
	}

	// Track running steps (using RunningStep from StepExecutor)
	var runningSteps []*RunningStep

	// heartbeatRestarts bounds how many fresh retry ladders each step may be
	// granted after losing one to heartbeat RPC failures. See
	// heartbeat_ladder.go.
	var heartbeatRestarts ladderRestarts

	// Track running inline workflows for parallel execution of workflow/agent steps
	var runningInlineWorkflows []*RunningInlineWorkflow

	// STEP 8: Set up signal-based pause infrastructure (see pauseCoordinator).
	// Replay-versioning gate for the resume-hold behavior: a resume signal
	// arriving while no pause is armed is held until one arms, instead of
	// being consumed as a no-op — the fix for reset-and-replay of a
	// self-paused workflow swallowing the resume and re-parking forever.
	// Histories recorded before this change must keep the old behavior on
	// replay (GetVersion returns DefaultVersion for them, 1 for new runs).
	resumeHoldEnabled := workflow.GetVersion(ctx, resumeHoldVersionGate, workflow.DefaultVersion, 1) >= 1
	pauser := newPauseCoordinator(ctx, workflowID, pauseOptions{
		HoldResume: resumeHoldEnabled,
		// An unattended run has nobody to send signal.resume, so a self-pause
		// would park it forever. See selfPauseBackoff.
		Unattended: IsUnattended(input.Inputs),
	})
	getActivityCtx := pauser.ActivityCtx
	checkPause := pauser.CheckPause
	requestPause := pauser.RequestPause
	usageLimitWaiter := newUsageLimitWaiter(pauser, childTracker, input.ChatID, workflowID, input.WorkflowName)
	// The run's workflow-capacity slot, given back while it waits on a
	// provider (capacity_slot.go). nil unless trigger-launched.
	capacitySlot := newCapacitySlot(ctx, input.Trigger, input.Resume != nil && input.Resume.CapacityParked)
	pauser.slot = capacitySlot
	childTracker.capacitySlot = capacitySlot
	childTracker.chatProvider, _ = input.Inputs[InputKeyProviderSwitch].(string)
	childTracker.rootThread = thread
	childTracker.rootInputs = input.Inputs
	// A user's message (or a thread-scoped model edit on a bound chat)
	// resumes the whole unfinished chat: every usage-limit wait and
	// provider-switch hold retries now, a capacity self-pause is released, and
	// every stopped descendant this execution holds or the database remembers
	// is resumed. A thread's fallback lease is kept: an ordinary message is not
	// a way back to the provider whose limit it is waiting out.
	childTracker.retryWaits = func() { usageLimitWaiter.retryEpoch++ }
	childTracker.resumeWholeChat = func(wakeCtx workflow.Context) {
		usageLimitWaiter.retryEpoch++
		wakeBlockedThreads(wakeCtx, pauser, childTracker, workflowID, true, true)
		childTracker.reviveDurableStoppedAsync(wakeCtx, input.ChatID, resumeAsker{withinBudget: true})
	}
	// A binding change also drops every fallback lease: a stay on another
	// provider is exactly what the switched (or unbound) chat replaces.
	childTracker.switchProvider = func(wakeCtx workflow.Context) {
		usageLimitWaiter.leases = map[string]*fallbackLease{}
		if usageLimitWaiter.manualModel != "" {
			// A banner click still being processed must not re-create the stay
			// after the picker has changed the binding.
			usageLimitWaiter.useModel, usageLimitWaiter.manualModel = "", ""
			usageLimitWaiter.manualEpoch = 0
		}
		childTracker.resumeWholeChat(wakeCtx)
	}
	// A capacity wake (an account added, the provider switched, Resume) goes
	// on with every thread the provider blocked, not only those in a
	// usage-limit wait (capacity_wake.go). Histories recorded before it
	// listen only from their first usage-limit wait.
	if workflow.GetVersion(ctx, capacityWakeChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion {
		usageLimitWaiter.listenFromStart(func(wakeCtx workflow.Context, sig CapacityWakeSignal) {
			wakeBlockedThreads(wakeCtx, pauser, childTracker, workflowID, sig.AllStopped, !sig.AllStopped)
			if sig.AllStopped {
				childTracker.reviveDurableStoppedAsync(wakeCtx, input.ChatID, resumeAsker{run: sig.KeepsRunIdentity, ownerPresent: sig.OwnerPresent})
			}
		})
	}

	// STEP 8.54: Machine wake on resume (machine_resume_wake.go). A run that
	// needs its machine wakes it before the first machine step after a hold,
	// in any thread. Its clock starts now, right after preflight.
	var machineWake *machineResumeWaker
	if runNeedsDaemon {
		machineWake = newMachineResumeWaker(ctx, preflightTarget(input, execCtx))
		machineWake.root.neverUp = withoutMachine
	}

	// STEP 8.55: Daemon-offline circuit breaker.
	// Counts consecutive daemon-targeted step completions that failed with
	// "no daemon connected" — across the main loop AND inline loop/workflow
	// executors, because the breaker rides on the shared PauseController and
	// is observed at the StepExecutor.HandleCompletion chokepoint. At
	// DaemonOfflinePauseThreshold it pauses the workflow via the same
	// cooperative pause machinery used for user pause and retry-exhaustion,
	// with a user-facing chat message. It resumes when the chat's machine
	// connects (queueddelivery marks the pause via PausedForMachine), or when
	// the user sends a message (SendMessage routes paused chats through
	// PauseService.ResumeWorkflow).
	repeatedToolErrors := NewRepeatedToolErrorBreaker(RepeatedToolErrorLimit)
	if input.Resume != nil {
		repeatedToolErrors.seedCalls(input.Resume.RepeatedToolCalls)
	}
	childTracker.repeatedToolErrors = repeatedToolErrors
	daemonOfflineBreaker := NewDaemonOfflineCircuitBreaker(DaemonOfflinePauseThreshold, func(callerCtx workflow.Context, streak int) {
		// A run that already gave up is ending: nothing may park any more
		// (StepExecutor.HandleCompletion fails the step instead).
		if pauser.GaveUp() != nil {
			return
		}
		logger.Warn("[Workflow Runtime] Pausing: daemon offline for consecutive steps",
			"workflowID", workflowID,
			"chatID", input.ChatID,
			"consecutiveSteps", streak,
			"threshold", DaemonOfflinePauseThreshold,
		)

		// Surface a clear, user-facing message BEFORE flipping the pause flag
		// (the message activity must run on a non-cancelled context).
		errorCtx := workflow.WithActivityOptions(callerCtx, workflow.ActivityOptions{
			StartToCloseTimeout: 30 * time.Second,
			RetryPolicy: &temporal.RetryPolicy{
				MaximumAttempts: 3,
			},
		})
		var errorResult map[string]interface{}
		_ = workflow.ExecuteActivity(errorCtx, "WorkflowError", map[string]interface{}{
			"chat_id":       input.ChatID,
			"workflow_id":   workflowID,
			"workflow_name": input.WorkflowName,
			"error_message": DaemonOfflinePauseMessage,
			"error_type":    "daemon_offline_pause",
			"error_summary": DaemonOfflinePauseMessage,
			"thread":        thread,
		}).Get(callerCtx, &errorResult)

		// Update DB status to paused so the UI reflects it and SendMessage
		// routes through the resume path instead of starting a new workflow.
		// PausedForMachine marks the chat so the api-server resumes it when
		// the machine connects (internal/queueddelivery) — and only this pause:
		// a user's own pause must stay paused.
		forMachine := !pauser.pausedFromOutside()
		_ = notifyWorkflowStatus(callerCtx, input.ChatID, workflowID, input.WorkflowName, "paused", parentWorkflowID, thread, &workflowStatusOpts{PausedForMachine: forMachine})
		if forMachine && pauser.keepsOutsidePause() {
			// The user paused during that write, which may have put the mark
			// back after their pause cleared it.
			_ = notifyWorkflowStatus(callerCtx, input.ChatID, workflowID, input.WorkflowName, "paused", parentWorkflowID, thread, nil)
		}

		// Signal-based pause: arm the pause and block until resume.
		// Mirrors the retry-exhaustion self-pause. We deliberately do NOT
		// cancel in-flight activities: anything still running either fails
		// with the same daemon-offline condition or proves the daemon is back.
		pauser.Arm()
		pauser.noteSelfPauseCause(errors.New(strings.TrimSuffix(DaemonOfflinePauseMessage, ".")))
		checkPause(callerCtx)
		// Yield to scheduler after pause/resume to prevent deadlock detection during replay.
		_ = workflow.Sleep(callerCtx, 0)

		// Resumed — update DB status back to running. The breaker's streak is
		// NOT reset here: if the machine is still down, the next offline step
		// re-pauses after a single round-trip; any daemon success resets it.
		_ = notifyWorkflowStatus(callerCtx, input.ChatID, workflowID, input.WorkflowName, "started", parentWorkflowID, thread, &workflowStatusOpts{Resumed: true})
	})

	// makeThreadPauseCtrl creates a per-thread PauseController that inherits
	// pause/activity-context (and the shared daemon-offline breaker) from the
	// shared one.
	// Threads the user has cancelled. A spawn runs inline in THIS execution
	// (dispatchSpawnBackground / runSpawnInlineChild), so cancelling one is
	// not a Temporal operation — it is this set plus the spawn's own loop
	// checking it at step boundaries.
	// Keyed by both the spawn's thread and the tool call that started it,
	// because the UI can only name the latter.
	cancelledThreads := map[string]bool{}

	makeThreadPauseCtrl := func(thread string) *PauseController {
		return &PauseController{
			CheckPause:         checkPause,
			ActivityCtxFn:      getActivityCtx,
			RequestPause:       requestPause,
			DaemonOffline:      daemonOfflineBreaker,
			UsageLimit:         usageLimitWaiter,
			RepeatedToolErrors: repeatedToolErrors,
			MachineWake:        machineWake,
			PlacedRequirements: placedReqs,
			CapacitySlot:       capacitySlot,
			GaveUp:             pauser.GaveUp,
			Cancelled:          func() bool { return cancelledThreads[thread] },
			ResetCancelled: func() {
				delete(cancelledThreads, thread)
			},
		}
	}

	// Receive cancel-thread signals. A spawn has no Temporal execution of its
	// own to cancel, so the request arrives here as a signal on the PARENT and
	// is recorded for the spawn's loop to observe.
	setupCancelThreadHandler(ctx, cancelledThreads, workflowID)

	// Sub-agent concurrency caps (spawn_limits.go): one setting for the run,
	// read from the root run's inputs, whatever depth spawns.
	childTracker.spawnLimits = types.SpawnLimitsFromInputs(input.Inputs)
	// When the run began, and which run it is, for judging its outcome
	// (run_outcome.go).
	childTracker.runStartedAtMs = runStartedAtMs(ctx, input.Resume)
	childTracker.runID = rootRunIDFrom(ctx)

	// Continue-as-new handoff state (continue_as_new.go).
	childTracker.chatID = input.ChatID
	childTracker.pauseArmed = pauser.PauseArmed
	childTracker.spawnCancelled = func(toolCallID, childThread string) bool {
		return cancelledThreads[toolCallID] || cancelledThreads[childThread]
	}

	interruptCoordinator := NewThreadInterruptCoordinator(ctx, workflowID)
	makeThreadInterrupt := func(thread string) *ThreadInterrupt {
		return interruptCoordinator.ForThread(thread)
	}

	// A message to a sub-agent that stopped on a failure resumes it, in this
	// execution, under the parent it reports to (subagent_resume.go).
	resumeDeps := stoppedSpawnResumeDeps{
		rootThread:          execCtx.Thread,
		chatID:              input.ChatID,
		projectPath:         execCtx.ProjectPath,
		workflowInputs:      input.Inputs,
		childTracker:        childTracker,
		cancelledThreads:    cancelledThreads,
		makeThreadPauseCtrl: makeThreadPauseCtrl,
		makeThreadInterrupt: makeThreadInterrupt,
	}
	childTracker.resumeStopped = func(resumeCtx workflow.Context, stoppedThread string) bool {
		return resumeStoppedSubAgent(resumeCtx, stoppedThread, resumeDeps)
	}
	wakeDeps := resumeDeps
	wakeDeps.withinBudget = true
	childTracker.wakeStopped = func(resumeCtx workflow.Context, stoppedThread string) bool {
		return resumeStoppedSubAgent(resumeCtx, stoppedThread, wakeDeps)
	}

	// Receive mailbox doorbells so a thread parked on its background spawns
	// wakes to drain a queued message instead of waiting for a child to
	// finish. Registered unconditionally: an execution that never receives
	// the signal just leaves the channel empty.
	setupThreadWakeHandler(ctx, childTracker, workflowID)

	// STEP 8.6: Create shared PauseController for all executors
	pauseCtrl := &PauseController{
		CheckPause:         checkPause,
		ActivityCtxFn:      getActivityCtx,
		RequestPause:       requestPause,
		DaemonOffline:      daemonOfflineBreaker,
		UsageLimit:         usageLimitWaiter,
		RepeatedToolErrors: repeatedToolErrors,
		MachineWake:        machineWake,
		PlacedRequirements: placedReqs,
		CapacitySlot:       capacitySlot,
		GaveUp:             pauser.GaveUp,
	}

	// STEP 8.7: Create step executor for unified step lifecycle
	executor := NewStepExecutor(
		ctx,
		workflowID,
		input.ChatID,
		input.WorkflowName,
		input.Inputs,
		nodeOutputs,
		childTracker,
	).WithThreadTracker(threadTracker).
		WithExecContext(execCtx).
		WithProjectPath(projectPath).
		WithWorkflow(wf).
		WithPauseController(pauseCtrl).
		WithMakeThreadPauseCtrl(makeThreadPauseCtrl).
		WithThreadInterrupts(makeThreadInterrupt(execCtx.Thread)).
		WithMakeThreadInterrupt(makeThreadInterrupt)

	// Create save message function for join nodes. A failed save fails the
	// join like any other node failure; processJoinEvents has no error
	// channel, so the error is held here and checked right after it returns.
	var joinSaveErr error
	joinSaveMessageFunc := func(node *reliantv1.Node, output map[string]interface{}) {
		if node.GetSaveMessage() == nil || joinSaveErr != nil {
			return
		}
		workflowContext := buildWorkflowContext(workflowID, input.WorkflowName, input.ChatID, input.Inputs, execCtx)
		_, err := executeSaveMessageInline(
			withRunTelemetry(ctx, execCtx.Telemetry),
			node,
			output,
			workflowContext,
			input.ChatID,
			workflowID,
			"", // Join nodes don't have loop context
			0,
			nil,
			"", // No pre-allocated assistant message id for join nodes
		)
		if err != nil {
			logger.Error("[Workflow Runtime] Join save_message failed",
				"joinID", node.GetId(),
				"error", err,
			)
			joinSaveErr = fmt.Errorf("save_message for join %s: %w", node.GetId(), err)
		}
	}

	// STEP 8.9: Relaunch background spawns the predecessor carried across
	// its boundary (continue-as-new handoff, or the coarse fresh restart's
	// durable-state derivation), before the resume node is entered so the
	// resumed loop sees them live and waits on them rather than exiting.
	if input.Resume != nil && len(input.Resume.Spawns) > 0 {
		// execCtx.ProjectPath, not the local projectPath: the spawn path reads
		// rtx.ProjectPath, which is the execution context's.
		relaunchCarriedSpawns(ctx, input.Resume.Spawns, input.ChatID, execCtx.ProjectPath, input.Inputs,
			childTracker, cancelledThreads, makeThreadPauseCtrl, makeThreadInterrupt)
	}
	// Likewise the stopped sub-agents a message was queued for before this
	// run started (ResumeInput.ResumeStopped), after the live ones, so an
	// agent whose parent was carried live finds it running.
	if input.Resume != nil && len(input.Resume.ResumeStopped) > 0 {
		childTracker.seedStoppedSpawns(ctx, input.Resume.ResumeStopped)
		for _, stopped := range input.Resume.ResumeStopped {
			childTracker.resumeStopped(ctx, stopped.ChildThread)
		}
	}

	if input.Resume != nil && input.Resume.ResumeAllStopped {
		// Who this run acts as was settled when it was started.
		childTracker.reviveDurableStopped(ctx, input.ChatID, resumeAsker{run: true})
	}

	// STEP 9: Main workflow loop
	for {
		// Yield to the Temporal scheduler to prevent deadlock detection during replay.
		// With large histories, replay can take several seconds of CPU-bound work.
		_ = workflow.Sleep(ctx, 0)

		// Check for workflow cancellation at the start of each iteration
		// This ensures we respond to CancelWorkflow requests promptly
		if ctx.Err() != nil {
			logger.Info("[Workflow Runtime] Cancelled, exiting main loop",
				"workflowID", workflowID,
				"chatID", input.ChatID,
			)
			return nil, ctx.Err()
		}

		// Check for pause signal at step boundary
		checkPause(ctx)

		// STEP 9.1: Process events through join nodes first
		// This updates join state and may generate join completion events
		events = processJoinEvents(events, joinState, wf, workflowID, input.ChatID, input.WorkflowName, nodeOutputs, logger, joinSaveMessageFunc, func(joinID string) {
			// Top level: a node's path is its own id.
			recordJoinSatisfied(ctx, joinID)
		}, workflow.Now(ctx))
		if joinSaveErr != nil {
			notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread,
				"save_message_error", joinSaveErr.Error())
			return nil, joinSaveErr
		}

		// Collect node router completion events before they're consumed by FindTriggeredNodes.
		// These need fallback dispatch if no edges match.
		var nodeRouterCompletionStepIDs []string
		for _, evt := range events {
			if evt.StepID != "" {
				if n := model.FindNode(wf, evt.StepID); n != nil && n.GetType() == model.NodeTypeRouter && model.IsNodeRouterMode(n) {
					nodeRouterCompletionStepIDs = append(nodeRouterCompletionStepIDs, evt.StepID)
				}
			}
		}

		// Find triggered steps from pending events
		triggeredSteps, err := stateMachine.FindTriggeredNodes(events, nodeOutputs, input.Inputs)
		if err != nil {
			return nil, fmt.Errorf("find triggered steps: %w", err)
		}
		events = nil // Clear processed events

		// Resume mode: inject the resume node as the first (and only) entry
		// step, bypassing graph entry / entry routers. Consumed exactly once.
		if pendingResumeStep != nil {
			triggeredSteps = append(triggeredSteps, pendingResumeStep)
			pendingResumeStep = nil
		}

		// For node routing routers: if edges produced triggered nodes, great. Otherwise,
		// dynamically dispatch to the selected_node from the router output.
		for _, routerStepID := range nodeRouterCompletionStepIDs {
			// Check if any triggered node came from an edge originating at this router
			edgeTriggered := false
			for _, step := range triggeredSteps {
				if step.Event != nil && step.Event.StepID == routerStepID {
					edgeTriggered = true
					break
				}
			}
			if edgeTriggered {
				continue
			}

			// No edges matched — dynamically dispatch to selected_node
			routerOutput, _ := nodeOutputs[routerStepID].(map[string]interface{})
			selectedNodeID, _ := routerOutput["selected_node"].(string)
			if selectedNodeID == "" {
				logger.Error("[Workflow Runtime] Node router completed but selected_node is empty and no edges matched",
					"routerStepID", routerStepID,
				)
				return nil, fmt.Errorf("node router %s completed with empty selected_node and no matching edges", routerStepID)
			}

			targetNode := model.FindNode(wf, selectedNodeID)
			if targetNode == nil {
				logger.Error("[Workflow Runtime] Node router selected_node not found in workflow",
					"routerStepID", routerStepID,
					"selectedNode", selectedNodeID,
				)
				return nil, fmt.Errorf("node router %s selected node %q not found in workflow", routerStepID, selectedNodeID)
			}

			logger.Debug("[Workflow Runtime] Node router dynamic dispatch (no edges matched)",
				"routerStepID", routerStepID,
				"selectedNode", selectedNodeID,
			)
			triggeredSteps = append(triggeredSteps, &core.TriggeredNode{
				Node: targetNode,
				Event: &core.WorkflowEvent{
					ID:           fmt.Sprintf("node-router-dispatch-%s-%d", routerStepID, workflow.Now(ctx).UnixNano()),
					WorkflowID:   workflowID,
					ChatID:       input.ChatID,
					WorkflowName: input.WorkflowName,
					StepID:       routerStepID,
					Data:         routerOutput,
				},
			})
		}

		// Execute all triggered steps (activities or child workflows) in parallel
		// Filter out join steps and loop steps - they need special handling
		for _, step := range triggeredSteps {
			// Skip join steps - they are handled by processJoinEvents
			if step.Node.GetType() == model.NodeTypeJoin {
				continue
			}

			// Check node condition - if false, skip execution
			skipped, skipEvt, condErr := skipNodeIfConditionFalse(
				ctx, step.Node, nodeOutputs, input.Inputs,
				workflowID, input.ChatID, input.WorkflowName, execCtx, logger,
				nil,
				"", // top level: the node's path is its own id
			)
			if condErr != nil {
				recordFailedNode(ctx, step.Node.GetId(), 1)
				return nil, condErr
			}
			if skipped {
				events = append(events, skipEvt)
				continue
			}

			// Record the verdict this node declares, if any. Done at entry —
			// after the condition check, so a skipped node stamps nothing —
			// because a terminal node's own activity failing must not erase the
			// fact that the graph decided the run did not pass. Deterministic
			// (derived from the same replayed history), so replay-safe.
			if outcome := model.NodeOutcome(step.Node); outcome != "" {
				runOutcome = outcome
				runOutcomeNode = step.Node.GetId()
				logger.Info("[Workflow Runtime] Node declared run outcome",
					"stepID", step.Node.GetId(),
					"outcome", outcome,
				)
			}

			// Position checkpoint: record entry into this top-level node so an
			// interrupted run can resume here. Loop nodes are excluded — the
			// loop executor checkpoints per iteration ({loopID, iteration}),
			// which both marks the position and preserves iteration progress.
			// Cheap boundary: one write per node entry, never per activity.
			if step.Node.GetType() != model.NodeTypeLoop {
				notifyWorkflowCheckpoint(ctx, input.ChatID, workflowID, step.Node.GetId(), 0)
			}

			// Handle loop steps - execute inline within this workflow
			if step.Node.GetType() == model.NodeTypeLoop {
				contract, contractErr := coreSemantics.RequireContractForNode(step.Node.GetId(), model.NodeTypeLoop)
				if contractErr != nil {
					return nil, contractErr
				}
				if contract.WorkflowIdentity == "" {
					return nil, fmt.Errorf("missing workflow identity in core semantics contract for loop node %q", step.Node.GetId())
				}

				loopArgs := model.GetLoopArgs(step.Node)
				logger.Debug("[Workflow Runtime] Executing loop step",
					"stepID", step.Node.GetId(),
					"while", model.DirectCelExpr(loopArgs.GetWhile()),
					"workflowIdentity", contract.WorkflowIdentity,
				)

				// Determine project path for the loop - check if node specifies one
				loopProjectPath := projectPath
				loopExecCtx := execCtx
				if p := loopArgs.GetProject(); p != nil && model.CelStringRaw(p.GetPath()) != "" {
					// Evaluate project path CEL expression
					evalResult, evalErr := EvaluateNodeConfig(
						step.Node,
						nodeOutputs,
						workflowID,
						input.WorkflowName,
						input.Inputs,
						nil, // Not in a nested loop
						nil, // loopOutputs - not in a loop
						execCtx,
					)
					if evalErr != nil {
						return nil, fmt.Errorf("failed to evaluate loop node project path for step %s: %w", step.Node.GetId(), evalErr)
					}
					if model.NodeProjectPath(evalResult) != "" {
						loopProjectPath = model.NodeProjectPath(evalResult)
						// Create a child context with the overridden project path
						loopExecCtx = execCtx.Clone()
						loopExecCtx.ProjectPath = loopProjectPath
						logger.Debug("[Workflow Runtime] Loop using custom project path",
							"stepID", step.Node.GetId(),
							"projectPath", loopProjectPath,
						)
					}
				}

				// Create inline loop executor
				loopExecutor, err := NewInlineLoopExecutor(
					ctx,
					workflowID,
					input.ChatID,
					input.WorkflowName,
					input.Inputs,
					nodeOutputs,
					childTracker,
					step,
				)
				if err != nil {
					logger.Error("[Workflow Runtime] Failed to create loop executor",
						"stepID", step.Node.GetId(),
						"error", err,
					)
					// Fail fast - loop executor creation errors should halt the workflow
					return nil, fmt.Errorf("failed to create loop executor for step %s: %w", step.Node.GetId(), err)
				}
				loopStepID := step.Node.GetId()
				loopExecutor = loopExecutor.WithThreadTracker(threadTracker).
					WithExecContext(loopExecCtx).
					WithProjectPath(loopProjectPath).
					WithPauseController(makeThreadPauseCtrl(loopExecCtx.Thread)).
					WithMakeThreadPauseCtrl(makeThreadPauseCtrl).
					WithThreadInterrupts(makeThreadInterrupt(loopExecCtx.Thread)).
					WithMakeThreadInterrupt(makeThreadInterrupt).
					WithInvocationContract(contract)
				// Position checkpoint per loop iteration: {loopID, iteration}
				// marks the position AND preserves iteration progress so a
				// resumed run re-enters at the recorded iteration (keeping
				// max-iteration guards honest). Top-level loops only — nested
				// loops are not resume targets.
				loopExecutor = loopExecutor.WithIterationCheckpoint(func(iteration int) {
					notifyWorkflowCheckpoint(ctx, input.ChatID, workflowID, loopStepID, iteration)
				})

				// ContinueAsNew before the history grows past the point where
				// Temporal terminates the run. Top-level loops only: this ends
				// the entire execution, so a nested loop must not reach it.
				//
				// Live background spawns are carried across, not waited out:
				// a requested handoff parks each at its own iteration
				// boundary, and the check fires once all have parked (or the
				// hard threshold is passed). The await variant runs while the
				// loop is parked on its spawns, which takes no boundary.
				loopExecutor = loopExecutor.WithContinueAsNewCheck(func(iteration int) error {
					if !readyToContinueAsNew(ctx, childTracker, pauser.PauseArmed()) {
						return nil
					}
					return newContinueAsNewError(ctx, input, loopStepID, iteration, childTracker, false)
				}).WithContinueAsNewAwaitCheck(func(iteration int) error {
					if !childTracker.handoffReady(ctx) {
						return nil
					}
					return newContinueAsNewError(ctx, input, loopStepID, iteration, childTracker, true)
				})

				// Resume mode: re-enter the resume-target loop at the recorded
				// iteration. Applied once — subsequent triggers of the same
				// loop (e.g. via edges) start fresh at iteration 0.
				if resumeTarget != nil && loopStepID == resumeTarget.GetId() && !resumeLoopApplied {
					loopExecutor = loopExecutor.WithStartIteration(resumeLoopIteration).
						WithAwaitSpawnsFirst(input.Resume != nil && input.Resume.AwaitSpawnsFirst)
					resumeLoopApplied = true
				}

				// Execute loop inline with retry-on-exhaustion support
				var loopOutput *reliantv1.LoopOutput
				// toleratedLoop is the loop's outputs when it failed and
				// tolerates failure (tolerate_failure.go).
				var toleratedLoop map[string]interface{}
				childTracker.handoffCapable++
			retryLoop:
				for {
					var execErr error
					loopOutput, execErr = loopExecutor.Execute()
					if execErr != nil {
						// A CanceledError surfaced from the loop itself, rather than
						// from a step inside it.
						//
						// PAUSE no longer arrives here: both nested executors now
						// block and re-dispatch the cancelled step in place
						// (loop_executor.go / inline_workflow_executor.go), which is
						// what keeps a paused run from re-entering its node and
						// re-running on-entry side effects — see
						// nested_pause_resume_test.go.
						//
						// What still reaches this branch is a genuine
						// CancelWorkflow: the loop's own top-of-iteration guard
						// returns e.ctx.Err(), and workflow ctx.Err() is
						// temporal.ErrCanceled (a *CanceledError), so it matches
						// here. checkPause returns immediately on a cancelled root
						// and the ctx.Err() check below unwinds — which is the
						// behavior this branch exists for now.
						var canceledErr *temporal.CanceledError
						if errors.As(execErr, &canceledErr) {
							logger.Info("[Workflow Runtime] Loop returned cancelled; unwinding unless this is a pause",
								"stepID", step.Node.GetId(),
							)
							checkPause(ctx)
							// If root context is genuinely cancelled (CancelWorkflow, not just pause),
							// propagate the error instead of retrying to avoid an infinite loop.
							if ctx.Err() != nil {
								return nil, ctx.Err()
							}
							// Yield to scheduler after pause/resume to prevent deadlock detection during replay.
							_ = workflow.Sleep(ctx, 0)
							continue retryLoop
						}

						// ContinueAsNew is a deliberate handoff, not a failure.
						// It must be returned VERBATIM: the SDK matches it to
						// emit a CONTINUE_AS_NEW command, and the paths below
						// would otherwise wrap it in a "loop step failed"
						// error and post that to the user's chat.
						if isContinueAsNew(execErr) {
							logger.Info("[Workflow Runtime] Loop requested continue-as-new",
								"stepID", step.Node.GetId(),
								"historyLength", workflow.GetInfo(ctx).GetCurrentHistoryLength(),
							)
							return nil, execErr
						}

						if out, ok := toleratedFailure(step.Node, execErr); ok {
							logToleratedFailure(logger, step.Node.GetId(), execErr)
							recordToleratedFailure(ctx, toleratedScope{WorkflowID: workflowID, StepID: step.Node.GetId(), NodePath: step.Node.GetId()}, execErr)
							toleratedLoop = out
							break retryLoop
						}

						logger.Error("[Workflow Runtime] Loop step execution failed",
							"stepID", step.Node.GetId(),
							"error", execErr,
						)
						notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread,
							"loop_execution_error",
							fmt.Sprintf("Loop step '%s' failed: %s", step.Node.GetId(), execErr.Error()))
						recordFailedNode(ctx, step.Node.GetId(), 1)
						return nil, fmt.Errorf("loop step %s failed: %w", step.Node.GetId(), execErr)
					}

					// Success - break out of retry loop
					break retryLoop
				}
				childTracker.handoffCapable--

				// Store loop output for edge routing
				// Sub-workflow outputs are surfaced directly: nodes.loop_id.field
				// ProtoLoopOutputToMap handles both sequential and parallel loop output formats.
				loopOutputMap := model.ProtoLoopOutputToMap(loopOutput)
				if toleratedLoop != nil {
					loopOutputMap = toleratedLoop
				}
				nodeOutputStore.Set(step.Node.GetId(), loopOutputMap)

				// Execute save_message if configured on the loop node
				// Consistent with all other node types: save_message fires on completion.
				// A tolerated failure did not complete: nothing to say.
				if step.Node.GetSaveMessage() != nil && toleratedLoop == nil {
					_, err := ExecuteSaveMessageForNode(
						ctx,
						step.Node,
						loopOutputMap,
						workflowID,
						input.WorkflowName,
						input.ChatID,
						input.Inputs,
						execCtx,
						"", // Not inside a nested loop
						0,  // Not inside a nested loop
					)
					if err != nil {
						logger.Error("[Workflow Runtime] save_message failed for loop",
							"stepID", step.Node.GetId(),
							"error", err,
						)
						notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread,
							"save_message_error",
							fmt.Sprintf("Loop step '%s' save_message failed: %s", step.Node.GetId(), err.Error()))
						return nil, fmt.Errorf("save_message for loop step %s: %w", step.Node.GetId(), err)
					}
				}

				// Update thread liveness - mark loop step as completed
				if threadTracker != nil {
					threadTracker.Mapping.MarkStepCompleted(step.Node.GetId())
				}

				// Create completion event for the loop
				events = append(events, &core.WorkflowEvent{
					ID:           fmt.Sprintf("loop-complete-%s-%d", step.Node.GetId(), workflow.Now(ctx).UnixNano()),
					WorkflowID:   workflowID,
					ChatID:       input.ChatID,
					WorkflowName: input.WorkflowName,
					StepID:       step.Node.GetId(),
					Data:         loopOutputMap,
				})
				continue
			}

			// Handle workflow steps - execute inline within this workflow
			// This replaces the old Temporal child workflow spawning
			if step.Node.GetType() == model.NodeTypeWorkflow {
				contract, contractErr := coreSemantics.RequireContractForNode(step.Node.GetId(), model.NodeTypeWorkflow)
				if contractErr != nil {
					return nil, contractErr
				}
				if contract.WorkflowIdentity == "" {
					return nil, fmt.Errorf("missing workflow identity in core semantics contract for workflow node %q", step.Node.GetId())
				}
				logger.Debug("[Workflow Runtime] Executing workflow step",
					"stepID", step.Node.GetId(),
					"stepType", string(step.Node.GetType()),
					"workflowIdentity", contract.WorkflowIdentity,
				)

				// Evaluate node config
				evalResult, err := EvaluateNodeConfig(
					step.Node,
					nodeOutputs,
					workflowID,
					input.WorkflowName,
					input.Inputs,
					nil, // Not in a loop
					nil, // loopOutputs - not in a loop
					execCtx,
				)
				if err != nil {
					logger.Error("[Workflow Runtime] Failed to evaluate workflow step config",
						"stepID", step.Node.GetId(),
						"error", err,
					)
					// Notify UI of the error
					notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread,
						"config_evaluation_error",
						fmt.Sprintf("Step '%s' config evaluation failed: %s", step.Node.GetId(), err.Error()))
					// Fail fast - CEL evaluation errors should halt the workflow, not silently continue
					recordFailedNode(ctx, step.Node.GetId(), 1)
					return nil, fmt.Errorf("step %s config evaluation failed: %w", step.Node.GetId(), err)
				}

				// Create inline workflow executor
				inlineExecutor, err := NewInlineWorkflowExecutor(
					ctx,
					workflowID,
					input.ChatID,
					input.WorkflowName,
					input.Inputs,
					nodeOutputs,
					childTracker,
					step.Node,
					evalResult,
					"", // No parent loop
					-1, // No loop iteration
				)
				if err != nil {
					logger.Error("[Workflow Runtime] Failed to create inline workflow executor",
						"stepID", step.Node.GetId(),
						"error", err,
					)
					// Notify UI of the error
					notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread,
						"executor_creation_error",
						fmt.Sprintf("Failed to create executor for step '%s': %s", step.Node.GetId(), err.Error()))
					// Fail fast - executor creation errors should halt the workflow
					recordFailedNode(ctx, step.Node.GetId(), 1)
					return nil, fmt.Errorf("failed to create executor for step %s: %w", step.Node.GetId(), err)
				}

				// Derive child context for the inline workflow (before launching so it's available for tracking)
				var childExecCtx *ExecutionContext
				inlineExecutor = inlineExecutor.WithInvocationContract(contract)
				childExecCtx = workflowNodeContext(ctx, childTracker, execCtx, step.Node, step.Node.GetId(), model.NodeThreadMode(evalResult), contract.WorkflowIdentity, true)

				// Create child thread and optionally save inject message
				// For non-inherit modes, this creates the thread with proper fork metadata
				if model.NodeThreadMode(evalResult) != model.ThreadModeInherit {
					injectMsg := buildInjectMessageConfig(model.NodeInjectConfig(evalResult), logger)

					// Determine thread title for child workflow: preset name > node ID
					var childThreadTitle *string
					if wfArgs := model.GetSubWorkflowArgs(step.Node); wfArgs != nil && len(wfArgs.GetPresets()) > 0 {
						if defaultPreset, ok := wfArgs.GetPresets()["default"]; ok && defaultPreset != "" {
							childThreadTitle = &defaultPreset
						}
					}
					if childThreadTitle == nil {
						nodeID := step.Node.GetId()
						childThreadTitle = &nodeID
					}

					if initErr := initChildWorkflow(ChildWorkflowInitOpts{
						Ctx:                  ctx,
						ChatID:               input.ChatID,
						ParentWorkflowID:     parentWorkflowID,
						ChildWorkflowID:      workflowID, // Inline workflows use parent's workflow ID
						ChildThreadID:        childExecCtx.Thread,
						ExcludeAmbientMemory: childExecCtx.ExcludeAmbientMemory || model.NodeThreadConfig(evalResult).GetExcludeAmbientMemory(),
						WorkflowName:         contract.WorkflowIdentity,
						ThreadTitle:          childThreadTitle,
						ThreadMode:           model.NodeThreadMode(evalResult),
						ForkFromThread:       childExecCtx.ForkedFrom,
						ParentThread:         thread, // Current execution's thread
						SpawnedByNodeID:      step.Node.GetId(),
						InjectMessage:        injectMsg,
						Logger:               logger,
					}); initErr != nil {
						logger.Error("[Workflow Runtime] Failed to initialize child workflow thread",
							"stepID", step.Node.GetId(),
							"error", initErr,
						)
						return nil, fmt.Errorf("failed to initialize child workflow thread for step %s: %w", step.Node.GetId(), initErr)
					}
				} else if flatInput := buildInjectSaveMessageInput(input.ChatID, childExecCtx.Thread, workflowID, model.NodeInjectConfig(evalResult), logger); flatInput != nil {
					// For inherit mode, just save the inject message (thread already exists)
					activityCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
						StartToCloseTimeout: 30 * time.Second,
						RetryPolicy: &temporal.RetryPolicy{
							InitialInterval:    time.Second,
							BackoffCoefficient: 2.0,
							MaximumInterval:    10 * time.Second,
							MaximumAttempts:    3,
						},
					})
					rtx := types.RuntimeContext{
						ChatID:      input.ChatID,
						Thread:      childExecCtx.Thread,
						WorkflowID:  workflowID,
						Attribution: runAttributionFrom(ctx),
					}
					saveInput := types.ActivityInput{Runtime: rtx, Node: buildSaveMessageNode(flatInput)}
					if err := workflow.ExecuteActivity(activityCtx, "SaveMessage", saveInput).Get(ctx, nil); err != nil {
						logger.Error("[Workflow Runtime] Failed to save inject message to inherited thread",
							"stepID", step.Node.GetId(),
							"thread", childExecCtx.Thread,
							"error", err,
						)
						return nil, fmt.Errorf("failed to save inject message for step %s: %w", step.Node.GetId(), err)
					}
					logger.Debug("[Workflow Runtime] Pre-saved inject message to inherited thread",
						"stepID", step.Node.GetId(),
						"thread", childExecCtx.Thread,
					)
				}

				// Override project path if the node specifies one
				// This allows sub-workflows to run in a different working directory
				childProjectPath := projectPath
				if model.NodeProjectPath(evalResult) != "" {
					childProjectPath = model.NodeProjectPath(evalResult)
					childExecCtx.ProjectPath = childProjectPath
				}
				inlineExecutor = inlineExecutor.WithThreadTracker(threadTracker).
					WithExecContext(childExecCtx).
					WithProjectPath(childProjectPath).
					WithPauseController(makeThreadPauseCtrl(childExecCtx.Thread)).
					WithMakeThreadPauseCtrl(makeThreadPauseCtrl).
					WithThreadInterrupts(makeThreadInterrupt(childExecCtx.Thread)).
					WithMakeThreadInterrupt(makeThreadInterrupt)
				// Start workflow execution in parallel using workflow.Go()
				// This enables multiple workflow/agent steps to run concurrently
				doneCh := workflow.NewChannel(ctx)
				running := &RunningInlineWorkflow{
					StepID:       step.Node.GetId(),
					Node:         step.Node,
					Event:        step.Event,
					DoneCh:       doneCh,
					EvalResult:   evalResult,
					ChildExecCtx: childExecCtx,
				}

				// Capture variables for the goroutine closure
				executorCopy := inlineExecutor
				runningCopy := running

				workflow.Go(ctx, func(gCtx workflow.Context) {
					// CRITICAL: Override the workflow context to use the goroutine's context.
					// Each workflow.Go() goroutine must use its own context for blocking operations
					// to avoid "trying to block on coroutine which is already blocked" errors.
					executorCopy = executorCopy.WithWorkflowContext(gCtx)

					// Execute the inline workflow. A panic in it fails this
					// node, not the workflow task.
					output, execErr := executeRecovering(gCtx, executorCopy.Execute)
					runningCopy.Output = output
					runningCopy.Error = execErr
					// Signal completion
					runningCopy.DoneCh.Send(gCtx, true)
				})

				// Track the running inline workflow for later completion handling
				runningInlineWorkflows = append(runningInlineWorkflows, running)
				logger.Debug("[Workflow Runtime] Started inline workflow in parallel",
					"stepID", step.Node.GetId(),
					"totalRunningInline", len(runningInlineWorkflows),
				)
				continue
			}

			// Handle node routing routers - LLM-driven node selection (no child thread/sub-workflow)
			if step.Node.GetType() == model.NodeTypeRouter && model.IsNodeRouterMode(step.Node) {
				logger.Debug("[Workflow Runtime] Executing node router step",
					"stepID", step.Node.GetId(),
				)

				// Evaluate node config (resolve CEL expressions)
				evalResult, err := EvaluateNodeConfig(
					step.Node,
					nodeOutputs,
					workflowID,
					input.WorkflowName,
					input.Inputs,
					nil, // Not in a loop
					nil, // loopOutputs - not in a loop
					execCtx,
				)
				if err != nil {
					logger.Error("[Workflow Runtime] Failed to evaluate node router step config",
						"stepID", step.Node.GetId(),
						"error", err,
					)
					notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread,
						"config_evaluation_error",
						fmt.Sprintf("Node router step '%s' config evaluation failed: %s", step.Node.GetId(), err.Error()))
					return nil, fmt.Errorf("node router step %s config evaluation failed: %w", step.Node.GetId(), err)
				}

				// Create router executor — node routing only needs CallLLM, no child thread/context
				routerExec := NewRouterExecutor(
					ctx,
					workflowID,
					input.ChatID,
					input.WorkflowName,
					input.Inputs,
					nodeOutputs,
					childTracker,
					step.Node,
					evalResult,
				)

				// Node routing needs the current execution context so the synthetic CallLLM
				// activity can load conversation history from the active thread, but it does
				// not create child threads or use the thread tracker.
				routerExec = routerExec.
					WithExecContext(execCtx).
					WithPauseController(makeThreadPauseCtrl(execCtx.Thread)).
					WithThreadInterrupts(makeThreadInterrupt(execCtx.Thread)).
					WithMakeThreadInterrupt(makeThreadInterrupt)

				// Launch in workflow.Go for proper Temporal activity context
				doneCh := workflow.NewChannel(ctx)
				running := &RunningInlineWorkflow{
					StepID:        step.Node.GetId(),
					Node:          step.Node,
					Event:         step.Event,
					DoneCh:        doneCh,
					EvalResult:    evalResult,
					IsNodeRouting: true,
				}

				routerCopy := routerExec
				runningCopy := running

				workflow.Go(ctx, func(gCtx workflow.Context) {
					routerCopy = routerCopy.WithWorkflowContext(gCtx)
					output, execErr := executeRecovering(gCtx, routerCopy.Execute)
					runningCopy.Output = output
					runningCopy.Error = execErr
					runningCopy.DoneCh.Send(gCtx, true)
				})

				runningInlineWorkflows = append(runningInlineWorkflows, running)
				logger.Debug("[Workflow Runtime] Started node router in parallel",
					"stepID", step.Node.GetId(),
					"totalRunningInline", len(runningInlineWorkflows),
				)
				continue
			}

			// Handle workflow routing routers - LLM-driven workflow selection and execution
			if step.Node.GetType() == model.NodeTypeRouter {
				logger.Debug("[Workflow Runtime] Executing router step",
					"stepID", step.Node.GetId(),
				)

				// Evaluate node config (resolve CEL expressions)
				evalResult, err := EvaluateNodeConfig(
					step.Node,
					nodeOutputs,
					workflowID,
					input.WorkflowName,
					input.Inputs,
					nil, // Not in a loop
					nil, // loopOutputs - not in a loop
					execCtx,
				)
				if err != nil {
					logger.Error("[Workflow Runtime] Failed to evaluate router step config",
						"stepID", step.Node.GetId(),
						"error", err,
					)
					notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread,
						"config_evaluation_error",
						fmt.Sprintf("Router step '%s' config evaluation failed: %s", step.Node.GetId(), err.Error()))
					return nil, fmt.Errorf("router step %s config evaluation failed: %w", step.Node.GetId(), err)
				}

				// Create router executor
				routerExec := NewRouterExecutor(
					ctx,
					workflowID,
					input.ChatID,
					input.WorkflowName,
					input.Inputs,
					nodeOutputs,
					childTracker,
					step.Node,
					evalResult,
				)

				// Derive child execution context
				childThreadMode := routerThreadMode(evalResult)
				childIdentity := routerWorkflowIdentity(step.Node)
				childExecCtx := execCtx.ForChild(step.Node.GetId(), childThreadMode, childIdentity, true)

				// Initialize child thread for non-inherit modes
				if childThreadMode != model.ThreadModeInherit {
					nodeID := step.Node.GetId()
					if initErr := initChildWorkflow(ChildWorkflowInitOpts{
						Ctx:                  ctx,
						ChatID:               input.ChatID,
						ParentWorkflowID:     parentWorkflowID,
						ChildWorkflowID:      workflowID,
						ChildThreadID:        childExecCtx.Thread,
						ExcludeAmbientMemory: childExecCtx.ExcludeAmbientMemory || model.NodeThreadConfig(evalResult).GetExcludeAmbientMemory(),
						WorkflowName:         childIdentity,
						ThreadTitle:          &nodeID,
						ThreadMode:           childThreadMode,
						ForkFromThread:       childExecCtx.ForkedFrom,
						ParentThread:         thread,
						SpawnedByNodeID:      step.Node.GetId(),
						Logger:               logger,
					}); initErr != nil {
						logger.Error("[Workflow Runtime] Failed to initialize router child thread",
							"stepID", step.Node.GetId(),
							"error", initErr,
						)
						return nil, fmt.Errorf("failed to initialize router child thread for step %s: %w", step.Node.GetId(), initErr)
					}
				}

				// Override project path if needed
				childProjectPath := projectPath
				if model.NodeProjectPath(evalResult) != "" {
					childProjectPath = model.NodeProjectPath(evalResult)
					childExecCtx.ProjectPath = childProjectPath
				}

				routerExec = routerExec.
					WithExecContext(childExecCtx).
					WithProjectPath(childProjectPath).
					WithThreadTracker(threadTracker).
					WithPauseController(makeThreadPauseCtrl(childExecCtx.Thread)).
					WithMakeThreadPauseCtrl(makeThreadPauseCtrl).
					WithThreadInterrupts(makeThreadInterrupt(childExecCtx.Thread)).
					WithMakeThreadInterrupt(makeThreadInterrupt)

				// Launch router execution in parallel (same pattern as workflow nodes)
				doneCh := workflow.NewChannel(ctx)
				running := &RunningInlineWorkflow{
					StepID:       step.Node.GetId(),
					Node:         step.Node,
					Event:        step.Event,
					DoneCh:       doneCh,
					EvalResult:   evalResult,
					ChildExecCtx: childExecCtx,
				}

				routerCopy := routerExec
				runningCopy := running

				workflow.Go(ctx, func(gCtx workflow.Context) {
					routerCopy = routerCopy.WithWorkflowContext(gCtx)
					output, execErr := executeRecovering(gCtx, routerCopy.Execute)
					runningCopy.Output = output
					runningCopy.Error = execErr
					runningCopy.DoneCh.Send(gCtx, true)
				})

				runningInlineWorkflows = append(runningInlineWorkflows, running)
				logger.Debug("[Workflow Runtime] Started router workflow in parallel",
					"stepID", step.Node.GetId(),
					"totalRunningInline", len(runningInlineWorkflows),
				)
				continue
			}

			// Handle approval nodes inline (signal-based). StepExecutor treats
			// an approval node as a bug and fails it, so a top-level approval —
			// migrate.yaml's `confirm` gate, for one — needs the same inline
			// dispatch a sub-workflow body and a loop body get.
			if step.Node.GetType() == model.NodeTypeApproval {
				exec, err := approvalExecutionFromNode(
					step.Node, nodeOutputs, input.Inputs,
					workflowID, input.WorkflowName,
					nil, // not in a loop
					nil,
					execCtx, input.ChatID,
					"", 0, // not in a loop
					step.Node.GetId(), // top level: path is the bare id
					logger,
				)
				if err != nil {
					recordFailedNode(ctx, step.Node.GetId(), 1)
					return nil, fmt.Errorf("approval %s failed: %w", step.Node.GetId(), err)
				}
				approvalOutput, err := executeApprovalSignalFlow(ctx, exec)
				if err != nil {
					return nil, fmt.Errorf("approval %s failed: %w", step.Node.GetId(), err)
				}
				// Reported once resolved: the wait is never charged.
				reportNodeExecution(ctx, execCtx, step.Node.GetId(), model.NodeTypeApproval)
				nodeOutputs[step.Node.GetId()] = approvalOutput
				events = append(events, &core.WorkflowEvent{
					ID:           fmt.Sprintf("approval-%s-%s", workflowID, step.Node.GetId()),
					WorkflowID:   workflowID,
					ChatID:       input.ChatID,
					WorkflowName: input.WorkflowName,
					StepID:       step.Node.GetId(),
					Data:         approvalOutput,
				})
				continue
			}

			logger.Debug("[Workflow Runtime] Executing step",
				"stepID", step.Node.GetId(),
				"type", string(step.Node.GetType()))

			// Start step execution via StepExecutor
			running := executor.Start(step)
			runningSteps = append(runningSteps, running)
		}

		// If no running steps (activities or inline workflows) and no events, we're done!
		if len(runningSteps) == 0 && len(runningInlineWorkflows) == 0 && len(events) == 0 {
			logger.Debug("[Workflow Runtime] Completed - evaluating outputs")

			// Build workflow context for output evaluation
			workflowContext := buildWorkflowContext(workflowID, input.WorkflowName, input.ChatID, input.Inputs, execCtx)

			// Evaluate workflow outputs
			outputs, err := EvaluateDeclaredOutputs(wf.Outputs, nodeOutputs, workflowContext, wf, logger)
			if err != nil {
				logger.Error("[Workflow Runtime] Failed to evaluate outputs", "error", err)
				return nil, fmt.Errorf("failed to evaluate workflow outputs: %w", err)
			}

			return &WorkflowResult{Outputs: outputs}, nil
		}

		// Wait for at least one step (activity or inline workflow) to complete
		// Unless this pass produced events of its own (a skipped node), which are
		// routed first (routePendingFirst).
		if (len(runningSteps) > 0 || len(runningInlineWorkflows) > 0) && !routePendingFirst(ctx, len(events)) {
			completedSteps, completedInline := waitForAnyCompletion(ctx, runningSteps, runningInlineWorkflows)

			// Check for pause signal after completion before processing results
			checkPause(ctx)

			// Process completed activity steps via StepExecutor
			for _, running := range completedSteps {
				stepEvent := executor.HandleCompletion(running)
				runningSteps = removeRunningStep(runningSteps, running)

				// Handle CanceledError - activity was cancelled by the shared activityCtx
				// (e.g., due to pause). Block until resume, then re-start the step.
				if stepEvent.Error != nil {
					var canceledErr *temporal.CanceledError
					if errors.As(stepEvent.Error, &canceledErr) {
						logger.Info("[Workflow Runtime] Activity cancelled, blocking until resume then retrying",
							"stepID", running.StepID,
							"cause", executor.cancelCause(running),
						)
						checkPause(ctx)
						// If root context is genuinely cancelled (CancelWorkflow, not just pause),
						// propagate the error instead of retrying to avoid an infinite loop.
						if ctx.Err() != nil {
							return nil, ctx.Err()
						}
						// Yield to scheduler after pause/resume to prevent deadlock detection during replay.
						_ = workflow.Sleep(ctx, 0)
						// Resumed - re-start the step with fresh activity
						// context. A call_llm the pause cut off continues its
						// partial; a tool batch an interrupt cancelled is
						// settled instead of run again (interrupt_settle.go).
						executor.noteCancelled(running)
						newRunning := executor.startAgain(running, stepEvent.Error)
						runningSteps = append(runningSteps, newRunning)
						continue
					}
				}

				// A ladder spent entirely on heartbeat RPC failures is not a
				// failed step; see the matching comment in loop_executor.go.
				if stepEvent.RetryExhausted && heartbeatCancelExhausted(stepEvent.Error) &&
					heartbeatRestarts.grantRestart(running.StepID) {
					logger.Warn("[Workflow Runtime] Retry ladder consumed by heartbeat RPC failures; re-dispatching with a fresh ladder instead of pausing",
						"stepID", running.StepID,
						"activityID", running.ActivityID,
						"restart", heartbeatRestarts[running.StepID],
						"maxRestarts", maxHeartbeatLadderRestarts,
						"error", stepEvent.Error,
					)
					_ = workflow.Sleep(ctx, 0)
					newRunning := executor.startAgain(running, stepEvent.Error)
					runningSteps = append(runningSteps, newRunning)
					continue
				}

				// A compaction a person asked for neither waits nor pauses
				// (compaction_run.go).
				if stepEvent.RetryExhausted && endsOnStepFailure(ctx, input.WorkflowName) {
					recordFailedNode(ctx, running.StepID, 1)
					return nil, fmt.Errorf("step %s failed: %w", running.StepID, stepEvent.Error)
				}

				// A provider usage limit holds the step until the limit resets
				// and then retries it; it neither pauses the run nor fails it.
				if stepEvent.RetryExhausted {
					if waited := pauseCtrl.waitOutUsageLimit(ctx, thread, running.StepID, stepEvent.Error); waited.Handled {
						if waited.Err != nil {
							return nil, waited.Err
						}
						newRunning := executor.startAgain(running, stepEvent.Error)
						runningSteps = append(runningSteps, newRunning)
						continue
					}
				}

				// Handle retry exhaustion - pause workflow and retry on resume
				if stepEvent.RetryExhausted {
					// Unless pausing would only hold the run for nothing: see
					// endsRunInsteadOfPausing.
					if endErr := pauseCtrl.endsRunInsteadOfPausing(running.StepID, stepEvent.Error); endErr != nil {
						logger.Warn("[Workflow Runtime] Step failed; ending the run instead of pausing",
							"stepID", running.StepID,
							"error", endErr,
						)
						recordFailedNode(ctx, running.StepID, 1)
						return nil, endErr
					}
					logger.Warn("[Workflow Runtime] Activity exhausted retries; pausing until resume",
						"stepID", running.StepID,
						"activityID", running.ActivityID,
						"error", stepEvent.Error,
					)

					// Emit error to UI so user knows what happened
					errorCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
						StartToCloseTimeout: 30 * time.Second,
						RetryPolicy: &temporal.RetryPolicy{
							MaximumAttempts: 3,
						},
					})
					var errorResult map[string]interface{}
					errStr := stepEvent.Error.Error()
					exhaustion := retryExhaustionError{
						ChatID:       input.ChatID,
						WorkflowID:   workflowID,
						WorkflowName: input.WorkflowName,
						Message:      humanizeRetryError(running.StepID, stepEvent.Error),
						Thread:       thread,
						Err:          stepEvent.Error,
					}
					if summary := extractLLMErrorSummary(errStr); summary != "" {
						exhaustion.Summary = pausedSummary(summary)
					}
					_ = workflow.ExecuteActivity(errorCtx, "WorkflowError", exhaustion.payload()).Get(ctx, &errorResult)

					// Update DB status to paused so the UI reflects it and SendMessage
					// routes through the resume path instead of starting a new workflow.
					_ = notifyWorkflowStatus(ctx, input.ChatID, workflowID, input.WorkflowName, "paused", parentWorkflowID, thread, nil)

					// Signal-based pause: arm the pause directly and block until resume.
					// A pause on a provider-capacity failure is also released by a
					// capacity wake (capacity_wake.go).
					pauser.Arm()
					pauser.noteSelfPauseCause(stepEvent.Error)
					checkPause(ctx)
					// An unattended run whose pause outlived its self-resume
					// ladder ends here, with the cause (pause_coordinator.go).
					if gaveUp := pauser.GaveUp(); gaveUp != nil {
						recordFailedNode(ctx, running.StepID, 1)
						return nil, gaveUp
					}
					// Yield to scheduler after pause/resume to prevent deadlock detection during replay.
					_ = workflow.Sleep(ctx, 0)

					// Resumed! Update DB status back to running.
					_ = notifyWorkflowStatus(ctx, input.ChatID, workflowID, input.WorkflowName, "started", parentWorkflowID, thread, &workflowStatusOpts{Resumed: true})

					logger.Info("[Workflow Runtime] Resumed after pause, retrying step",
						"stepID", running.StepID,
					)

					newRunning := executor.startAgain(running, stepEvent.Error)
					runningSteps = append(runningSteps, newRunning)
					continue
				}

				events = append(events, stepEvent.ToEvent())

				// The step got through, so forget any ladders it lost to an
				// earlier burst — a later, unrelated one deserves the full
				// allowance rather than a spent one.
				heartbeatRestarts.clear(running.StepID)

				// Update thread liveness - mark step as completed
				if threadTracker != nil && running.StepID != "" {
					threadTracker.Mapping.MarkStepCompleted(running.StepID)
				}
			}

			// Process completed inline workflows
			for _, running := range completedInline {
				logger.Debug("[Workflow Runtime] Inline workflow completed",
					"stepID", running.StepID,
					"hasError", running.Error != nil,
				)

				// Remove from tracking slice using pointer comparison
				runningInlineWorkflows = removeRunningInlineWorkflow(runningInlineWorkflows, running)

				// Handle errors from inline workflow execution
				if running.Error != nil {
					// Handle CanceledError - activity inside inline workflow was cancelled by pause.
					// Block until resume, then re-launch the inline workflow.
					var canceledErr *temporal.CanceledError
					if errors.As(running.Error, &canceledErr) {
						logger.Info("[Workflow Runtime] Inline workflow cancelled (pause), blocking until resume then retrying",
							"stepID", running.StepID,
						)
						checkPause(ctx)
						// If root context is genuinely cancelled (CancelWorkflow, not just pause),
						// propagate the error instead of retrying to avoid an infinite loop.
						if ctx.Err() != nil {
							return nil, ctx.Err()
						}
						// Yield to scheduler after pause/resume to prevent deadlock detection during replay.
						_ = workflow.Sleep(ctx, 0)
						// Resumed - re-launch the inline workflow with fresh activity context
						doneCh := workflow.NewChannel(ctx)
						retryRunning := &RunningInlineWorkflow{
							StepID:        running.StepID,
							Node:          running.Node,
							Event:         running.Event,
							DoneCh:        doneCh,
							EvalResult:    running.EvalResult,
							ChildExecCtx:  running.ChildExecCtx,
							IsNodeRouting: running.IsNodeRouting,
						}

						// Distinguish between router nodes and regular workflow nodes
						nodeType := running.Node.GetType()
						if nodeType == model.NodeTypeRouter && running.IsNodeRouting {
							// Re-create RouterExecutor for node routing routers on the current thread.
							routerExec := NewRouterExecutor(
								ctx,
								workflowID,
								input.ChatID,
								input.WorkflowName,
								input.Inputs,
								nodeOutputs,
								childTracker,
								running.Node,
								running.EvalResult,
							)
							routerExec = routerExec.
								WithExecContext(execCtx).
								WithPauseController(makeThreadPauseCtrl(execCtx.Thread)).
								WithThreadInterrupts(makeThreadInterrupt(execCtx.Thread)).
								WithMakeThreadInterrupt(makeThreadInterrupt)

							routerCopy := routerExec
							runningCopy := retryRunning
							workflow.Go(ctx, func(gCtx workflow.Context) {
								routerCopy = routerCopy.WithWorkflowContext(gCtx)
								output, execErr := executeRecovering(gCtx, routerCopy.Execute)
								runningCopy.Output = output
								runningCopy.Error = execErr
								runningCopy.DoneCh.Send(gCtx, true)
							})
						} else if nodeType == model.NodeTypeRouter {
							// Re-create RouterExecutor for workflow routing routers
							routerExec := NewRouterExecutor(
								ctx,
								workflowID,
								input.ChatID,
								input.WorkflowName,
								input.Inputs,
								nodeOutputs,
								childTracker,
								running.Node,
								running.EvalResult,
							)
							routerExec = routerExec.
								WithExecContext(running.ChildExecCtx).
								WithProjectPath(running.ChildExecCtx.ProjectPath).
								WithThreadTracker(threadTracker).
								WithPauseController(makeThreadPauseCtrl(running.ChildExecCtx.Thread)).
								WithMakeThreadPauseCtrl(makeThreadPauseCtrl).
								WithThreadInterrupts(makeThreadInterrupt(running.ChildExecCtx.Thread)).
								WithMakeThreadInterrupt(makeThreadInterrupt)

							routerCopy := routerExec
							runningCopy := retryRunning
							workflow.Go(ctx, func(gCtx workflow.Context) {
								routerCopy = routerCopy.WithWorkflowContext(gCtx)
								output, execErr := executeRecovering(gCtx, routerCopy.Execute)
								runningCopy.Output = output
								runningCopy.Error = execErr
								runningCopy.DoneCh.Send(gCtx, true)
							})
						} else {
							// Regular workflow node - use InlineWorkflowExecutor
							retryContract, contractErr := coreSemantics.RequireContractForNode(running.StepID, model.NodeTypeWorkflow)
							if contractErr != nil {
								return nil, contractErr
							}

							retryExecutor, retryErr := NewInlineWorkflowExecutor(
								ctx,
								workflowID,
								input.ChatID,
								input.WorkflowName,
								input.Inputs,
								nodeOutputs,
								childTracker,
								running.Node,
								running.EvalResult,
								"", // No parent loop
								-1, // No loop iteration
							)
							if retryErr != nil {
								return nil, fmt.Errorf("failed to re-create executor for step %s after pause: %w", running.StepID, retryErr)
							}
							retryExecutor = retryExecutor.WithInvocationContract(retryContract).
								WithThreadTracker(threadTracker).
								WithExecContext(running.ChildExecCtx).
								WithProjectPath(running.ChildExecCtx.ProjectPath).
								WithPauseController(makeThreadPauseCtrl(running.ChildExecCtx.Thread)).
								WithMakeThreadPauseCtrl(makeThreadPauseCtrl).
								WithThreadInterrupts(makeThreadInterrupt(running.ChildExecCtx.Thread)).
								WithMakeThreadInterrupt(makeThreadInterrupt)

							executorCopy := retryExecutor
							runningCopy := retryRunning
							workflow.Go(ctx, func(gCtx workflow.Context) {
								executorCopy = executorCopy.WithWorkflowContext(gCtx)
								output, execErr := executeRecovering(gCtx, executorCopy.Execute)
								runningCopy.Output = output
								runningCopy.Error = execErr
								runningCopy.DoneCh.Send(gCtx, true)
							})
						}
						runningInlineWorkflows = append(runningInlineWorkflows, retryRunning)
						logger.Info("[Workflow Runtime] Re-launched inline workflow after pause",
							"stepID", running.StepID,
							"nodeType", nodeType,
						)
						continue
					}

					// A node that tolerates failure is optional: the run goes
					// on with outputs that say it failed (tolerate_failure.go).
					if out, ok := toleratedFailure(running.Node, running.Error); ok {
						logToleratedFailure(logger, running.StepID, running.Error)
						recordToleratedFailure(ctx, toleratedScope{WorkflowID: workflowID, StepID: running.StepID, NodePath: running.StepID}, running.Error)
						running.Output, running.Error, running.tolerated = out, nil, true
					}

					if running.Error != nil {
						// A panicked node fails the run, and the completion
						// handler shows the panic; a second card here would
						// describe the same failure twice.
						var panicErr *WorkflowPanicError
						if !errors.As(running.Error, &panicErr) {
							logFailure(logger, running.Error, "[Workflow Runtime] Inline workflow execution failed",
								"stepID", running.StepID,
								"error", running.Error,
							)
							notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread,
								"inline_workflow_error",
								fmt.Sprintf("Inline workflow '%s' failed: %s", running.StepID, running.Error.Error()))
						}
						recordFailedNode(ctx, running.StepID, 1)
						return nil, fmt.Errorf("inline workflow %s failed: %w", running.StepID, running.Error)
					}
				}

				// Store output for edge routing
				if !running.tolerated {
					running.Output = publishWorkflowNodeOutputs(ctx, running.Node, running.Output)
					if running.Node.GetType() == model.NodeTypeWorkflow {
						reportNodeExecution(ctx, execCtx, running.StepID, model.NodeTypeWorkflow)
					}
				}
				nodeOutputStore.Set(running.StepID, running.Output)

				// Execute save_message if configured on the workflow node
				// Use parent's execCtx so the message is saved to the parent's thread
				// (not for a tolerated failure: the node did not complete).
				if running.Node.GetSaveMessage() != nil && !running.tolerated {
					_, err := ExecuteSaveMessageForNode(
						ctx,
						running.Node,
						running.Output,
						workflowID,
						input.WorkflowName,
						input.ChatID,
						input.Inputs,
						execCtx, // Parent's context
						"",      // Not in a loop
						0,       // Not in a loop
					)
					if err != nil {
						logger.Error("[Workflow Runtime] save_message failed for inline workflow",
							"stepID", running.StepID,
							"error", err,
						)
						notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread,
							"save_message_error",
							fmt.Sprintf("Inline workflow '%s' save_message failed: %s", running.StepID, err.Error()))
						return nil, fmt.Errorf("save_message for inline workflow %s: %w", running.StepID, err)
					}
				}

				// Create completion event
				events = append(events, &core.WorkflowEvent{
					ID:           fmt.Sprintf("workflow-complete-%s-%d", running.StepID, workflow.Now(ctx).UnixNano()),
					WorkflowID:   workflowID,
					ChatID:       input.ChatID,
					WorkflowName: input.WorkflowName,
					StepID:       running.StepID,
					Data:         running.Output,
				})

				// Update thread liveness - mark step as completed
				if threadTracker != nil {
					threadTracker.Mapping.MarkStepCompleted(running.StepID)
				}
			}
		}

		// NOTE: daemon-offline handling happens per step completion inside
		// StepExecutor.HandleCompletion (see DaemonOfflineCircuitBreaker),
		// not at the turn boundary. The breaker PAUSES the workflow (resumable
		// by a user message) instead of the previous terminal halt, and it
		// also covers inline loop/workflow executors whose step completions
		// never surface here.
	}
}

// setupInputUpdateHandler starts a background goroutine that listens for
// "update_workflow_state" signals and applies them to the running workflow's
// input maps. It is the runtime counterpart to the two-model input propagation
// described in InlineWorkflowExecutor.buildSubWorkflowInputs.
//
// Signal dispatch follows two paths depending on the __thread key:
//
//  1. Thread-scoped updates (__thread present):
//     Applied directly to the registered thread input map
//     (ChildWorkflowTracker.GetThreadInputs). This is how the UI sends
//     per-thread param overrides to a specific ref-based sub-workflow.
//
//  2. Global updates (no __thread key):
//     Applied to the root workflowInputs map, then propagated to every
//     registered thread input map, then forwarded as signals to Temporal
//     child workflows. This three-layer fan-out ensures:
//     - Inline sub-workflows see the update immediately (they share the
//     root map by reference, so the first write is sufficient).
//     - Ref-based inline sub-workflows see the update because their
//     separate input maps are written to in the propagation loop.
//     - Temporal child workflows (non-inline) receive a forwarded signal
//     so their own setupInputUpdateHandler can apply it.
//
// The doneCh channel signals the handler to exit when the workflow completes.
// CancelThreadSignalName is the signal a client sends to stop ONE spawned
// thread without touching the rest of the run.
//
// Aliased from the threadcancel leaf package, as ThreadWakeSignalName is from
// threadwake: the senders (internal/handlers/tool_call, and internal/llm/tools via
// internal/temporal) cannot import this package, so the contract has to live
// somewhere both ends can reach. The aliases stay because the runtime's own
// tests and read sites spell it this way.
const CancelThreadSignalName = threadcancel.SignalName

// CancelThreadSignal names the spawn to stop. Either identifier may be set:
// Thread is the spawn's own thread id, ToolCallID is the spawn tool call that
// created it — the only id a user cancelling from the UI can name.
type CancelThreadSignal = threadcancel.Signal

// setupCancelThreadHandler records cancel-thread signals for spawned threads to
// observe at their next step boundary.
//
// A spawn is NOT a child Temporal workflow — dispatchSpawnBackground runs it
// inside this execution via workflow.Go. So there is nothing for Temporal to cancel,
// and the previous implementation's TerminateWorkflow(child_workflow_id)
// always failed with "workflow not found for ID": that id names a thread and a
// DB row, not a Temporal execution. Because the failure was best-effort, the
// tool call was still marked cancelled and the UI said "cancelled" while the
// spawn kept running.
//
// Writing a plain map from this goroutine is safe: Temporal workflow
// goroutines are cooperatively scheduled on a single thread, so there is no
// parallel access to guard against.
func setupCancelThreadHandler(ctx workflow.Context, cancelled map[string]bool, workflowID string) {
	logger := workflow.GetLogger(ctx)
	ch := workflow.GetSignalChannel(ctx, CancelThreadSignalName)

	workflow.Go(ctx, func(gCtx workflow.Context) {
		for {
			if gCtx.Err() != nil {
				return
			}
			var sig CancelThreadSignal
			if !ch.Receive(gCtx, &sig) {
				return
			}
			// Record under both ids. The UI knows the tool call; the spawn
			// knows its thread. Marking both means either side can name it.
			if sig.Thread != "" {
				cancelled[sig.Thread] = true
			}
			if sig.ToolCallID != "" {
				cancelled[sig.ToolCallID] = true
			}
			logger.Info("[Workflow Runtime] Thread cancellation requested",
				"workflowID", workflowID, "thread", sig.Thread, "toolCallID", sig.ToolCallID)
		}
	})
}

// ThreadWakeSignalName is the signal a client sends to wake a thread that is
// parked waiting on its background spawns, so it takes a turn instead of
// sleeping until an unrelated child finishes. Two senders ring it: a mailbox
// row queued into agent_messages, and a user message saved to a live thread's
// history.
//
// The signal is a doorbell, not a delivery mechanism: it carries only the
// recipient thread and a diagnostic reason. Whatever prompted it is read from
// the database by the woken turn — DrainAgentMessagesActivity for a mailbox
// row, LoadCurrentMessages for history — exactly as it always was. That keeps
// the durable row the single source of truth, and makes a dropped or
// duplicated signal harmless: a duplicate finds nothing new to do, and a drop
// falls back to the old next-boundary behavior rather than losing anything.
//
// Aliased from threadwake so senders that cannot import this package (it
// imports internal/llm/tools, so a tools-side sender would cycle) still use
// the identical name and payload.
const ThreadWakeSignalName = threadwake.SignalName

// ThreadWakeSignal names the thread to wake, and why.
type ThreadWakeSignal = threadwake.Signal

// setupThreadWakeHandler records wake notifications so a parked loop-exit gate
// can wake and take a turn.
//
// Writing the tracker's plain map from this goroutine is safe for the same
// reason setupCancelThreadHandler's map write is: Temporal workflow
// goroutines are cooperatively scheduled on a single thread, so there is no
// parallel access to guard against.
func setupThreadWakeHandler(ctx workflow.Context, childTracker *ChildWorkflowTracker, workflowID string) {
	logger := workflow.GetLogger(ctx)
	ch := workflow.GetSignalChannel(ctx, ThreadWakeSignalName)

	workflow.Go(ctx, func(gCtx workflow.Context) {
		for {
			if gCtx.Err() != nil {
				return
			}
			var sig ThreadWakeSignal
			if !ch.Receive(gCtx, &sig) {
				return
			}
			// The owner's current sign-in, when it was the owner's input
			// (run_session.go). Taken before the thread is woken, so the
			// turn the wake buys acts with it.
			runSessionFrom(gCtx).offer(gCtx, sig.UserJWT)
			// A signal with no thread names no gate. Counting it against
			// the empty string would be a wake nothing is waiting on, so
			// drop it rather than inventing a recipient.
			if sig.Thread == "" {
				continue
			}
			childTracker.recordThreadWake(sig)
			if sig.FromUser {
				childTracker.userResumes++
			}
			// Any message from the user resumes the whole unfinished chat,
			// not only the thread it is for.
			if sig.FromUser && childTracker.resumeWholeChat != nil && childTracker.providerVersion(gCtx, "resume-whole-chat", childTracker.userResumes) {
				childTracker.resumeWholeChat(gCtx)
			}
			logger.Info("[ThreadWake] Wake notification received",
				"workflowID", workflowID, "thread", sig.Thread, "reason", string(sig.Reason), "fromUser", sig.FromUser)
			// The doorbell of a sub-agent that stopped on a failure has no
			// parked gate behind it: the agent's loop has exited. What it
			// rang for is a message to that agent, and a message resumes it.
			if childTracker.wakeStopped != nil {
				childTracker.wakeStopped(gCtx, sig.Thread)
			}
		}
	})
}

func setupInputUpdateHandler(ctx workflow.Context, workflowInputs map[string]interface{}, childTracker *ChildWorkflowTracker, workflowID string, doneCh workflow.ReceiveChannel) {
	logger := workflow.GetLogger(ctx)
	updateSignal := workflow.GetSignalChannel(ctx, "update_workflow_state")

	workflow.Go(ctx, func(ctx workflow.Context) {
		for {
			// Check for workflow cancellation
			if ctx.Err() != nil {
				return
			}

			// Use a selector to wait for either a signal update or the done signal
			selector := workflow.NewSelector(ctx)
			done := false

			// Listen for workflow state updates
			selector.AddReceive(updateSignal, func(c workflow.ReceiveChannel, more bool) {
				var update map[string]interface{}
				c.Receive(ctx, &update)

				// Which inputs are written is the runtime's to say (written.go).
				delete(update, InputKeyWrittenInputs)

				// Keys only: input values are user-supplied settings and prompts.
				targetThread, isThreadScoped := update["__thread"].(string)
				if isThreadScoped {
					delete(update, "__thread") // Remove meta key before applying
				}
				logger.Info("[Workflow Runtime] State update received",
					"workflowID", workflowID,
					"thread", targetThread,
					"keys", getMapKeys(update),
				)

				// Check if this is a thread-scoped update (contains __thread key)
				if isThreadScoped {
					// Remembered for the thread itself, not only applied to
					// the run in flight: a thread that is retried or resumed
					// rebuilds its inputs, and must rebuild them with this.
					overrides := childTracker.consumeThreadResetKeys(targetThread, update)
					childTracker.recordThreadInputOverride(targetThread, overrides)
					threadInputs := childTracker.GetThreadInputs(targetThread)
					if threadInputs != nil {
						for key, value := range update {
							logger.Debug("[Workflow Runtime] Thread input updated via signal",
								"thread", targetThread,
								"key", key,
							)
							threadInputs[key] = value
						}
						childTracker.syncInheritedInputs()
						// On a bound chat a thread held at a model call
						// retries on its new model at once.
						if _, changed := update["model"]; changed && childTracker.chatProvider != "" && childTracker.retryWaits != nil {
							childTracker.retryWaits()
						}
					} else {
						logger.Info("[Workflow Runtime] Thread-scoped update for a thread that is not running; kept for its next run",
							"thread", targetThread,
							"stoppedSubAgent", childTracker.stoppedSpawnFor(targetThread) != nil,
						)
					}
				} else {
					delete(update, "__reset_keys")
					childTracker.updateThreadResetInputs(update)
					switchedProvider := childTracker.applyProviderSwitch(ctx, workflowInputs, update)
					// Global update: apply to root workflowInputs
					for key, value := range update {
						logger.Debug("[Workflow Runtime] Input updated via signal",
							"key", key,
						)
						workflowInputs[key] = value
					}

					// Propagate global updates to all registered inline thread inputs.
					// Ref-based sub-workflows register their own input maps via
					// RegisterThreadInputs. Updating these maps directly ensures that
					// in-flight executors (e.g. a loop evaluating its while condition)
					// see the latest values without requiring a separate signal path.
					//
					// NOTE: Inlined sub-workflows share the parent's map reference
					// (see InlineWorkflowExecutor.buildSubWorkflowInputs) and see the
					// root update above automatically. This loop covers ref-based
					// children whose inputs are separate maps.
					for threadID, threadInputs := range childTracker.GetAllThreadInputs() {
						for key, value := range update {
							// A key the thread set for itself (preset param or
							// node arg) is authoritative for that thread. The
							// root's value must not replace it — that is what
							// silently demoted preset-pinned models to the
							// root's own model mid-run.
							if childTracker.threadOwnsKey(threadID, key) {
								logger.Debug("[Workflow Runtime] Global update skipped for thread-owned input",
									"thread", threadID,
									"key", key,
								)
								continue
							}
							logger.Debug("[Workflow Runtime] Propagating global update to thread inputs",
								"thread", threadID,
								"key", key,
							)
							threadInputs[key] = value
						}
					}
					childTracker.syncInheritedInputs()

					// Apply routing state before any wake yields and re-dispatches
					// a model call. Never cancel in-flight tools.
					if switchedProvider && childTracker.switchProvider != nil {
						childTracker.switchProvider(ctx)
					}
					// Forward state updates to all active child workflows.
					// Sort child IDs for deterministic signal ordering across replays.
					childIDs := make([]string, 0, len(childTracker.children))
					for childWorkflowID := range childTracker.children {
						childIDs = append(childIDs, childWorkflowID)
					}
					sort.Strings(childIDs)
					for _, childWorkflowID := range childIDs {
						logger.Debug("[Workflow Runtime] Forwarding state update to child workflow",
							"parentWorkflowID", workflowID,
							"childWorkflowID", childWorkflowID,
						)
						workflow.SignalExternalWorkflow(ctx, childWorkflowID, "", "update_workflow_state", update)
					}
				}
			})

			// Listen for done signal to exit the handler
			selector.AddReceive(doneCh, func(c workflow.ReceiveChannel, more bool) {
				var v bool
				c.Receive(ctx, &v)
				done = true
			})

			selector.Select(ctx)

			if done {
				return
			}
		}
	})
}

// LoadedWorkflow contains both raw YAML and placeholder-resolved JSON from the activity
// Raw YAML is needed for runtime template resolution with actual inputs
type LoadedWorkflow struct {
	YAML         []byte `json:"yaml"`
	WorkflowJSON []byte `json:"workflow_json"`
	HasTemplates bool   `json:"has_templates"`
	// CatalogPin is the project catalog the load resolved against
	// (catalog_pin.go); empty from a worker that predates pins.
	CatalogPin string `json:"catalog_pin,omitempty"`
	// ProjectDefinition is the origin and raw-byte hash returned by the loader.
	ProjectDefinition *types.ProjectDefinition `json:"project_definition,omitempty"`
	// OrgID is the org of the run's chat, for the run's own span
	// (nameRunOrg); empty from a worker that predates it.
	OrgID string `json:"org_id,omitempty"`
	// OwnerUserID is the user who owns the run's chat: the only user whose
	// session the run may hold (run_session.go). Empty from a worker that
	// predates it, or when the chat could not be read.
	OwnerUserID string `json:"owner_user_id,omitempty"`
	// EngineMetered, EndUserID and EngineAppID are the run's billing
	// identity beyond its org, from the root load
	// (handlers.LoadWorkflowOutput): the run's RunAttribution
	// (run_attribution.go). Empty from a worker that predates them.
	EngineMetered bool   `json:"engine_metered,omitempty"`
	EndUserID     string `json:"end_user_id,omitempty"`
	// EndUserInputs is where an end user's run got its start inputs
	// (types.EndUserInputsFromApp or FromElsewhere); "" for a run with no end
	// user.
	EndUserInputs string `json:"end_user_inputs,omitempty"`
	EngineAppID   string `json:"engine_app_id,omitempty"`
	// WorkflowSource is where the run's definitions come from (the
	// db.RunWorkflowSource JSON), from a root load: the run records it with
	// its "started" status. Empty from a worker that predates it.
	WorkflowSource json.RawMessage `json:"workflow_source,omitempty"`
}

// loadWorkflowDefinition loads the workflow YAML definition and returns both raw YAML
// (for template resolution) and placeholder-resolved JSON (for input validation)
func loadWorkflowDefinition(ctx workflow.Context, input WorkflowInput) (*LoadedWorkflow, error) {
	logger := workflow.GetLogger(ctx)

	activityOpts := workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    3,
		},
	}

	// Load workflow from database/file
	// Pass ChatID to allow the activity to resolve project-relative workflow paths
	loadInput := types.LoadWorkflowInput{
		ChatID:       input.ChatID,
		WorkflowName: input.WorkflowName,
		// A continue-as-new successor of a pinned run, or a restart from
		// its checkpoint, loads its root from the pin too.
		CatalogPin: rootCatalogPin(input),
		// The root load describes where the run's definitions come from,
		// which the run records with its "started" status.
		Root: true,
	}
	var result LoadedWorkflow
	if err := executeBookkeeping(ctx, activityOpts, "ActivityLoadWorkflow", loadInput).Get(ctx, &result); err != nil {
		logger.Error("[Workflow Runtime] Failed to load workflow", "error", err)
		return nil, err
	}

	return &result, nil
}

// buildWorkflowContext creates the workflow.* context map for node config evaluation
// This provides the workflow namespace available in all CEL expressions
//
// Thread is auto-generated by DynamicWorkflow and passed via ExecutionContext.
// execCtx is the evaluating scope's execution context: it supplies
// workflow.path and the rest of the scope environment (addScopeEnvironment).
func buildWorkflowContext(
	workflowID string,
	workflowName string,
	chatID string,
	workflowInputs map[string]interface{},
	execCtx *ExecutionContext,
) map[string]interface{} {
	context := make(map[string]interface{})
	context[workflowContextKeyID] = workflowID
	context[workflowContextKeyName] = workflowName
	context[workflowContextKeyChatID] = chatID
	addScopeEnvironment(context, execCtx, workflowInputs)

	// Expose workflow inputs - only set values that are actually present
	// CEL expressions should use has() to check for optional values
	if workflowInputs != nil {
		context[workflowContextKeyInputs] = workflowInputs

		// Mode is the single source of truth for execution mode
		if val, ok := workflowInputs[workflowContextKeyMode].(string); ok {
			context[workflowContextKeyMode] = val
		}

		if val, ok := workflowInputs[workflowContextKeyAgentName].(string); ok {
			context[workflowContextKeyAgentName] = val
		}

		if prompt, ok := workflowInputs[workflowContextKeyPrompt].(string); ok {
			context[workflowContextKeyPrompt] = prompt
		}

		if spawnedBy, ok := workflowInputs[workflowContextKeySpawnedBy].(string); ok {
			context[workflowContextKeySpawnedBy] = spawnedBy
		}
	} else {
		context[workflowContextKeyInputs] = map[string]interface{}{}
	}

	return context
}

// toolCallSplit holds the result of splitting tool calls into regular and spawn calls
type protoToolCallSplit struct {
	regularToolCalls []*reliantv1.ToolCallMsg
	spawnToolCalls   []*reliantv1.ToolCallMsg
	askUserToolCalls []*reliantv1.ToolCallMsg
}

// splitProtoToolCalls separates proto tool calls into regular tools and spawn tools.
func splitProtoToolCalls(toolCalls []*reliantv1.ToolCallMsg) protoToolCallSplit {
	var result protoToolCallSplit
	for _, tc := range toolCalls {
		switch tc.GetName() {
		case "spawn":
			result.spawnToolCalls = append(result.spawnToolCalls, tc)
		case "ask_user":
			result.askUserToolCalls = append(result.askUserToolCalls, tc)
		default:
			result.regularToolCalls = append(result.regularToolCalls, tc)
		}
	}
	return result
}

// buildSpawnChildInputs forwards only spawn-relevant parent inputs to the child agent.
//
// The child's model and thinking are intentionally NOT inherited from the parent.
// A spawned agent runs under its own preset (config.presetName), whose declared
// model/thinking is authoritative. Node args override preset params in
// buildSubWorkflowInputs, so forwarding the parent's model here would clobber the
// preset's choice — the exact bug this omission prevents. With no model arg the
// preset supplies the model, and when a preset declares none the sub-workflow's
// own input default applies — never the parent's model.
//
// parent_permission is propagated so the child's resolved permission is capped
// to be at most as permissive as the parent's.
//
// unattended is propagated for the same reason parent_permission is capped: a
// spawned fan-out unit runs in the same world as its parent, and the forge preset
// hands it `ask_user`. Without this, one spawned unit calling ask_user parks the
// whole unattended run on a gate nobody will ever answer.
func buildSpawnChildInputs(workflowInputs map[string]interface{}) map[string]interface{} {
	childInputs := map[string]interface{}{}
	// The spawn, not the author, chose what a sub-agent runs.
	if isEndUserRun(workflowInputs) {
		childInputs[InputKeyWrittenInputs] = writtenNothing
	}
	if excludesAmbientMemory(workflowInputs) {
		childInputs[ambientMemoryInput] = true
	}

	mode := getModeFromInputs(workflowInputs)
	if mode != "" {
		childInputs["mode"] = mode
	}

	propagateUnattended(workflowInputs, childInputs)
	propagateActingIdentity(workflowInputs, childInputs)
	propagateTrigger(workflowInputs, childInputs)
	propagateFailure(workflowInputs, childInputs)
	// The parent's provider preference and policy are NOT copied here: these
	// inputs are the child's node args, which beat its preset, so an inherited
	// value would shadow the preset's `providers:`. The inline executor that
	// runs the child applies propagateProviderPreference last, with the child's
	// own (spawn args > preset) in place. See provider_preference.go.

	// Derive parent_permission so child permission is capped to parent's level.
	// If the parent already has a parent_permission (chained spawn), propagate the
	// most restrictive. Otherwise derive from mode.
	if parentPerm := resolveParentPermission(workflowInputs); parentPerm != "" {
		childInputs["parent_permission"] = parentPerm
	}

	// The parent's DECLARED TOOL SET is deliberately not propagated, unlike its
	// permission. The two constrain different things and only one of them
	// composes.
	//
	// A permission cap composes because it is a tier: a child at or below its
	// parent's tier is always meaningful. A tool set does not — an orchestrator's
	// filter describes the orchestrator's own job, not its children's. The
	// builtin `code_reviewer` preset is the worked example: it holds a narrow
	// filter (view, code_context, shell, web) and spawns `researcher`, whose work
	// needs a different set entirely. Intersecting parent into child would leave
	// every spawned unit with the orchestrator's tools, which is precisely what
	// presets exist to avoid.
	//
	// A child's set comes from its own preset, and is enforced against that set
	// by the same rules as any other agent. The permission cap remains the
	// constraint that crosses the boundary.

	return childInputs
}

// resolveParentPermission determines the effective permission level of the parent workflow.
// It checks for an explicitly inherited parent_permission first (chained spawns),
// then falls back to deriving from mode.
func resolveParentPermission(workflowInputs map[string]interface{}) string {
	if workflowInputs == nil {
		return ""
	}

	// If parent itself has a parent_permission constraint, propagate it
	if pp, ok := workflowInputs["parent_permission"].(string); ok && pp != "" {
		return pp
	}

	// Every live mode maps to the same tier. Plan mode used to derive "readonly",
	// which promised more than it delivered — the shell was granted at that tier
	// too, so a plan-mode agent could always write. What keeps write out of a
	// planning agent's hands is its `tools:` filter (['tag:coding:plan', 'tag:shell']),
	// which is enforced: a call outside the turn's capability set is refused
	// at execution (research/TOOL_CAPABILITIES.md).
	//
	// The mode switch is kept rather than collapsed to a constant because an
	// unrecognized mode must still return "" — "don't constrain" is a different
	// answer from "constrain to the base tier", and a spawned child of an unknown
	// mode should inherit no cap rather than a guessed one.
	// The literal matches tools.PermissionMutating, spelled out because
	// internal/llm/tools imports this package (workflow_discovery.go) and the
	// dependency cannot run the other way.
	mode := getModeFromInputs(workflowInputs)
	switch mode {
	case "plan", "manual", "auto":
		return "mutating"
	default:
		return "" // Unknown mode, don't constrain
	}
}

// spawnChildWorkflowConfig holds configuration for spawning a child workflow via spawn tool
type spawnChildWorkflowConfig struct {
	childWorkflowID string
	childThread     string
	isResumption    bool
	promptStr       string
	toolCallID      string
	presetName      string // Preset name from spawn tool call
	title           string // Optional human-readable title for the thread
	worktree        string // Optional worktree name/id the child works in instead of the chat's
	worktreeProject string // Optional: which of the chat's projects worktree is in (spawn's `project`)
	// providers is the spawn call's own provider policy; nil when absent. It
	// beats the preset's and what the child inherits.
	providers *preset.ProviderRouting
	// rawInput is the unwrapped spawn tool input JSON, carried so the durable
	// tool_calls row records what the LLM actually asked for.
	rawInput string
	// reportID, when set, is the mailbox slot the outcome is reported under
	// instead of toolCallID (see SpawnHandoff.ReportID).
	reportID string
}

// reportKey is the tool_call_id the spawn's outcome is reported to its parent
// under.
func (c *spawnChildWorkflowConfig) reportKey() string {
	if c.reportID != "" {
		return c.reportID
	}
	return c.toolCallID
}

// parseSpawnToolCall parses a spawn tool call and returns the configuration
// for spawning a child workflow.
func parseSpawnToolCall(ctx workflow.Context, spawnToolCall *reliantv1.ToolCallMsg, parentWorkflowID string) (*spawnChildWorkflowConfig, error) {
	logger := workflow.GetLogger(ctx)
	toolCallID := spawnToolCall.GetId()

	// See spawn_node.go for what a spawn tool call says.
	parsed, err := parseSpawnToolInput(spawnToolCall.GetInput())
	if parsed.providersFromString &&
		workflow.GetVersion(ctx, nextSpawnStringProvidersVersionID(ctx, toolCallID), workflow.DefaultVersion, spawnStringProvidersVersion) == workflow.DefaultVersion {
		// Recorded by a build that refused a stringified `providers`:
		// refuse it again, or the replay would start a child it never did.
		err = parsed.strictProvidersErr
	}
	if err != nil {
		// The model wrote these arguments, and the error goes back to it as
		// the tool's result to correct: an outcome of the run, not a fault.
		logger.Warn("[ExecuteTools] Failed to parse spawn tool input",
			"error", err, "tool_call_id", toolCallID, "preset", parsed.preset)
		return nil, err
	}
	promptStr := parsed.prompt
	presetName := parsed.preset
	agentID := parsed.agentID

	config := &spawnChildWorkflowConfig{
		promptStr:  promptStr,
		toolCallID: toolCallID,
		presetName: presetName,
		title:      parsed.title, // May be empty - will default to preset name
		worktree:   parsed.worktree,
		providers:  parsed.providers,
		rawInput:   parsed.rawInput,
	}
	config.worktreeProject = parsed.worktreeProject

	if agentID != "" {
		// Resuming an existing conversation
		config.childThread = agentID
		config.childWorkflowID = DeterministicWorkflowID(parentWorkflowID, toolCallID)
		config.isResumption = true
		logger.Info("[ExecuteTools] Resuming existing spawn conversation",
			"tool_call_id", toolCallID,
			"child_workflow_id", config.childWorkflowID,
			"resuming_thread", config.childThread,
			"preset", presetName,
			"prompt_len", len(promptStr))
	} else {
		// New conversation
		config.childWorkflowID = DeterministicWorkflowID(parentWorkflowID, toolCallID)
		config.childThread = config.childWorkflowID
		config.isResumption = false
		logger.Info("[ExecuteTools] Spawning new child workflow via spawn tool",
			"tool_call_id", toolCallID,
			"child_workflow_id", config.childWorkflowID,
			"child_thread", config.childThread,
			"preset", presetName,
			"prompt_len", len(promptStr))
	}

	return config, nil
}

// isTransientSpawnExecutionError returns true for errors that should trigger a retry
// in the spawn execution loop (e.g., worker restarts, heartbeat timeouts).
// Terminal errors (auth failures, validation errors) are not transient.
//
// The retry loop this feeds is UNBOUNDED by design — a spawn must survive any
// number of worker restarts — which makes this classifier the only thing
// standing between a deterministic failure and a run that never ends. It must
// therefore recognize a terminal error in BOTH shapes the runtime produces:
// a *TerminalError raised directly by in-workflow code, and the
// temporal.ApplicationError an activity's failure arrives as. Checking only
// the latter (as this did) silently classified every plain in-workflow error
// as transient, so a spawn whose SETUP could never succeed — "project path not
// set, cannot load presets" is the observed one — was retried forever at the
// 30s backoff ceiling. It never reached completeDetachedSpawn, so the parent
// loop stayed parked in awaitLiveDetachedSpawns even after its `while`
// condition had correctly gone false, and the whole workflow hung.
//
// This mirrors registry.go's isTerminal, which has always checked both; the
// two classifiers disagreeing was the defect.
func isTransientSpawnExecutionError(err error) bool {
	if err == nil {
		return false
	}
	// A *TerminalError raised in-workflow never becomes an ApplicationError —
	// nothing marshals it across an activity boundary — so it must be matched
	// on its own type or it reads as transient.
	var terminalErr *TerminalError
	if errors.As(err, &terminalErr) {
		return false
	}
	// Non-retryable ApplicationErrors are terminal
	var appErr *temporal.ApplicationError
	if errors.As(err, &appErr) {
		if appErr.Type() == "TerminalError" || appErr.NonRetryable() {
			return false
		}
	}
	return true
}

// spawnInlineResult is the typed result of an inline spawn execution.
type spawnInlineResult struct {
	ToolCallID string
	Content    string
	IsError    bool
	// Cancelled distinguishes a user-cancelled spawn from any other
	// non-error outcome. IsError alone cannot: a cancellation deliberately
	// sets IsError=false (spec: cancelling is not the agent's fault), so a
	// detached spawn reporting its outcome to the mailbox needs this to pick
	// the right AgentMessageKind (spec §5.1: 2=completion, 3=cancelled,
	// 4=failed).
	Cancelled bool
	// terminalStatus is the "completed"/"failed"/"cancelled" verb a deferred
	// runSpawnInlineChild did NOT notify; the caller notifies it after the
	// mailbox report is written. Empty when nothing is owed.
	terminalStatus string
	// capacityStop is set on a failure capacity can fix (see
	// SpawnHandoff.CapacityStop).
	capacityStop bool
	// refused is set when the model provider declined the agent's last turn
	// (refused_agent.go).
	refused bool
}

// toToolResult converts to the map format expected by the tool result pipeline.
func (r *spawnInlineResult) toToolResult() map[string]interface{} {
	return map[string]interface{}{
		"tool_call_id": r.ToolCallID,
		"content":      r.Content,
		"is_error":     r.IsError,
	}
}

// spawnPrepResult is the outcome of the pre-execution setup shared by both
// the blocking and detached spawn paths: create the child thread/workflow
// row, resolve its execution context, and notify the UI the spawn exists.
// Neither path runs the child's turns yet.
type spawnPrepResult struct {
	// earlyResult is set when prep itself failed (thread validation, child
	// init) and execution must not proceed at all — the caller returns this
	// directly.
	earlyResult *spawnInlineResult

	targetWorkflow   string
	childExecContext *ExecutionContext
	spawnNode        *reliantv1.Node
	evalResult       *reliantv1.Node
	threadTitle      string
	spawnStatusOpts  *toolCallStatusOpts
	pauseCtrl        *PauseController
}

// resumeClearsStopChangeID gates clearing a thread's stale cancellation when a
// spawn resumes it (workflow.GetVersion): replaying histories from before the
// fix must keep the resumption cancelled exactly as it was recorded.
const resumeClearsStopChangeID = "spawn-resume-clears-stale-stop"

// prepareSpawnInline runs everything about starting a spawn that must happen
// before its tool result can settle: validate resumption ownership, create
// the child thread/workflow row (and inject the seed message), and notify
// the UI the spawn now exists.
func prepareSpawnInline(
	ctx workflow.Context,
	config *spawnChildWorkflowConfig,
	projectPath string,
	chatID string,
	parentWorkflowID string,
	parentThread string,
	workflowInputs map[string]interface{},
	makeThreadPauseCtrl func(string) *PauseController,
) *spawnPrepResult {
	pauseCtrl := makeThreadPauseCtrl(config.childThread)

	// A user cancels a spawn by naming its TOOL CALL — that is the only id the
	// UI has. Widen this thread's cancellation check to match either id. And
	// mark the thread a sub-agent: a step it exhausts ends it and is reported
	// to its parent, rather than pausing the run (failsAlone).
	if pauseCtrl != nil {
		pauseCtrl.SubAgent = true
		threadCancelled := pauseCtrl.Cancelled
		toolCallCancelled := makeThreadPauseCtrl(config.toolCallID).Cancelled
		pauseCtrl.Cancelled = func() bool {
			return (threadCancelled != nil && threadCancelled()) ||
				(toolCallCancelled != nil && toolCallCancelled())
		}
	}
	logger := workflow.GetLogger(ctx)

	// Validate thread ownership for resumptions - threads cannot be resumed across chat branches
	if config.isResumption {
		validateCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: 10 * time.Second,
			RetryPolicy: &temporal.RetryPolicy{
				InitialInterval:    time.Second,
				BackoffCoefficient: 2.0,
				MaximumInterval:    5 * time.Second,
				MaximumAttempts:    3,
			},
		})
		validateInput := map[string]interface{}{
			"thread_id":        config.childThread,
			"expected_chat_id": chatID,
		}
		var validateResult map[string]interface{}
		err := workflow.ExecuteActivity(validateCtx, "ValidateThreadOwnership", validateInput).Get(ctx, &validateResult)
		if err != nil {
			logger.Error("[SpawnInline] Failed to validate thread ownership",
				"toolCallID", config.toolCallID,
				"error", err,
			)
			return &spawnPrepResult{earlyResult: &spawnInlineResult{
				ToolCallID: config.toolCallID,
				Content:    fmt.Sprintf("Failed to validate thread ownership: %v", err),
				IsError:    true,
			}}
		}
		valid, _ := validateResult["valid"].(bool)
		if !valid {
			errorMessage, _ := validateResult["error_message"].(string)
			if errorMessage == "" {
				errorMessage = "Thread ownership validation failed. Threads cannot be resumed across chat branches."
			}
			logger.Warn("[SpawnInline] Thread ownership validation failed",
				"toolCallID", config.toolCallID,
				"childThread", config.childThread,
				"chatID", chatID,
			)
			return &spawnPrepResult{earlyResult: &spawnInlineResult{
				ToolCallID: config.toolCallID,
				Content:    errorMessage,
				IsError:    true,
			}}
		}
		logger.Debug("[SpawnInline] Thread ownership validated",
			"toolCallID", config.toolCallID,
			"childThread", config.childThread,
			"chatID", chatID,
		)

		// A stop aimed at this agent's earlier run was recorded under the
		// thread id, which this resumption reuses. The tool-call key already
		// scopes a cancel to one run, so drop the stale thread-keyed flag now
		// that a new run owns the thread. A stop sent after this point names
		// the new tool call (and the thread) and cancels it normally.
		if pauseCtrl != nil && pauseCtrl.ResetCancelled != nil &&
			workflow.GetVersion(ctx, resumeClearsStopChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion {
			pauseCtrl.ResetCancelled()
		}
	}

	targetWorkflow := spawnTargetWorkflow

	// Build child inputs - only pass actual workflow inputs (mode, model)
	childInputs := buildSpawnChildInputs(workflowInputs)
	for key, value := range config.providers.Inputs() {
		childInputs[key] = value
	}

	// Determine thread title: use explicit title if provided, otherwise preset name
	threadTitle := config.title
	if threadTitle == "" {
		threadTitle = config.presetName
	}

	// Build ExecContext for the spawned workflow
	// New spawns get fresh context (no inheritance from parent)
	// Resumptions use their existing thread
	threadMode := model.ThreadModeNew
	forkedFrom := ""
	if config.isResumption {
		threadMode = model.ThreadModeInherit
	}

	// Create child workflow+thread atomically and optionally save inject message
	// This ensures thread exists with proper fork metadata before any messages are saved
	var injectMsg *InjectMessageConfig
	if config.promptStr != "" {
		injectMsg = &InjectMessageConfig{
			Role:         defaultInjectRole,
			DisplayStyle: defaultInjectDisplayStyle,
			Content:      config.promptStr,
		}
	}

	var threadWorktreePath string
	if err := initChildWorkflow(ChildWorkflowInitOpts{
		Ctx:                  ctx,
		ChatID:               chatID,
		ParentWorkflowID:     parentWorkflowID,
		ChildWorkflowID:      config.childWorkflowID,
		ChildThreadID:        config.childThread,
		ExcludeAmbientMemory: excludesAmbientMemory(workflowInputs),
		WorkflowName:         targetWorkflow,
		ThreadTitle:          ptr.StringIfNotEmpty(threadTitle),
		ThreadMode:           threadMode,
		ForkFromThread:       forkedFrom,
		ParentThread:         parentThread,
		Origin:               model.ThreadOriginSpawn,
		Worktree:             config.worktree,
		WorktreeProject:      config.worktreeProject,
		WorktreePath:         &threadWorktreePath,
		InjectMessage:        injectMsg,
		Logger:               logger,
	}); err != nil {
		var refusal *ChildInitRefusal
		if errors.As(err, &refusal) {
			return &spawnPrepResult{earlyResult: &spawnInlineResult{
				ToolCallID: config.toolCallID,
				Content:    refusal.Reason,
				IsError:    true,
			}}
		}
		logger.Error("[SpawnInline] Failed to initialize child workflow",
			"toolCallID", config.toolCallID,
			"childWorkflowID", config.childWorkflowID,
			"error", err,
		)
		return &spawnPrepResult{earlyResult: &spawnInlineResult{
			ToolCallID: config.toolCallID,
			Content:    fmt.Sprintf("Failed to initialize spawn: %v", err),
			IsError:    true,
		}}
	}

	// Calculate child spawn depth: read parent's depth from workflowInputs and increment
	parentSpawnDepth := 0
	if sd, ok := workflowInputs["spawn_depth"]; ok {
		switch v := sd.(type) {
		case int:
			parentSpawnDepth = v
		case float64:
			parentSpawnDepth = int(v)
		case int64:
			parentSpawnDepth = int(v)
		}
	}

	// Resolve parent permission for the child to inherit
	parentPermission := resolveParentPermission(workflowInputs)

	// A thread with its own worktree works THERE: its working directory is
	// that checkout, not the parent's, so workflow.path and preset loading
	// agree with the tools.
	childProjectPath := projectPath
	if threadWorktreePath != "" {
		childProjectPath = threadWorktreePath
	}

	childExecContext := &ExecutionContext{
		WorkflowID:           config.childWorkflowID,
		ChatID:               chatID,
		WorkflowName:         targetWorkflow,
		Thread:               config.childThread,
		ThreadMode:           threadMode,
		ThreadTitle:          threadTitle,
		ForkedFrom:           forkedFrom,
		ParentThread:         parentThread,
		ProjectPath:          childProjectPath, // Inherits the parent's unless the thread has its own worktree
		SpawnDepth:           parentSpawnDepth + 1,
		ParentPermission:     parentPermission,
		ExcludeAmbientMemory: excludesAmbientMemory(childInputs),
		// A sub-agent is a run of its own on the parent's trace (run_telemetry.go).
		Telemetry: spawnRunTelemetry(ctx, config.childWorkflowID, parentWorkflowID, targetWorkflow, config.presetName),
		// A sub-agent's commands are its run's work: they run at its weight,
		// in its tier.
		CPUWeight: runCPUWeightFrom(ctx),
		CPUTier:   runCPUTierFrom(ctx),
		Parent: &ParentContext{
			WorkflowID: parentWorkflowID,
			StepPath:   "spawn_tool",
		},
	}

	// Build proto V2Node for the InlineWorkflowExecutor — see spawn_node.go.
	spawnNode := newSpawnNode(config.toolCallID, targetWorkflow, config.presetName, childInputs)

	// Spawn nodes are already fully resolved (no CEL), so use the proto node directly.
	evalResult := spawnNode

	logger.Debug("[SpawnInline] Starting inline spawn execution",
		"toolCallID", config.toolCallID,
		"childWorkflowID", config.childWorkflowID,
		"thread", config.childThread,
		"preset", config.presetName,
		"targetWorkflow", targetWorkflow,
	)

	// Notify workflow status "started" for UI swim lane
	// Thread and workflow already created by parent via initChildWorkflow/V2_CreateWorkflowWithThread
	_ = notifyWorkflowStatus(ctx, chatID, config.childWorkflowID, targetWorkflow, "started", parentWorkflowID, config.childThread, &workflowStatusOpts{
		Title:               config.presetName,
		ThreadTitle:         threadTitle,
		Origin:              model.ThreadOriginSpawn,
		SpawnedByToolCallID: config.toolCallID,
	})

	spawnStatusOpts := &toolCallStatusOpts{
		ChildWorkflowID: config.childWorkflowID,
		Input:           config.rawInput,
	}

	return &spawnPrepResult{
		targetWorkflow:   targetWorkflow,
		childExecContext: childExecContext,
		spawnNode:        spawnNode,
		evalResult:       evalResult,
		threadTitle:      threadTitle,
		spawnStatusOpts:  spawnStatusOpts,
		pauseCtrl:        pauseCtrl,
	}
}

// notifySpawnTerminal writes a detached spawn's terminal state: the child
// workflow row and the spawn tool call's status.
//
// A run that a message resumed after the agent stopped (it reports under a
// slot of its own, config.reportID) writes the child row only. Its tool call
// already ended — failed, with the agent — and a call ends once
// (db.UpsertToolCallStatus pins the first outcome); the agent's card reads the
// child row, which is what moves.
//
// outcome is the verdict stored beside the status (refusedOutcome), "" for
// none.
func notifySpawnTerminal(ctx workflow.Context, chatID string, config *spawnChildWorkflowConfig, prep *spawnPrepResult, parentWorkflowID, status, outcome string) {
	_ = notifyWorkflowStatus(ctx, chatID, config.childWorkflowID, prep.targetWorkflow, status, parentWorkflowID, config.childThread, &workflowStatusOpts{
		SpawnedByToolCallID: config.toolCallID,
		Outcome:             outcome,
	})
	if config.reportID != "" {
		return
	}
	notifyToolCallStatus(ctx, chatID, config.toolCallID, "spawn", status, prep.spawnStatusOpts)
}

func deferredStatus(deferred bool, status string) string {
	if deferred {
		return status
	}
	return ""
}

// spawnReportBeforeTerminalChangeID gates writing a detached spawn's mailbox
// report BEFORE its terminal child/tool-call status. See
// dev-docs/incidents/2026-10-04-spawn-report-collision.md.
const spawnReportBeforeTerminalChangeID = "spawn-report-before-terminal-status"

// runSpawnInlineChild runs the child's turns to completion (or terminal
// failure/cancellation) using an already-prepared spawnPrepResult, including
// the transient-error retry loop and the completion/failure status
// notifications. Called from a detached workflow.Go goroutine — its return
// value is reported via the parent's mailbox (see dispatchSpawnBackground).
//
// Returns nil when the spawn PARKED for a continue-as-new handoff: nothing is
// reported, and the spawn stays registered as live for the successor to
// relaunch.
func runSpawnInlineChild(
	ctx workflow.Context,
	config *spawnChildWorkflowConfig,
	chatID string,
	parentWorkflowID string,
	projectPath string,
	workflowInputs map[string]interface{},
	childTracker *ChildWorkflowTracker,
	makeThreadPauseCtrl func(string) *PauseController,
	makeThreadInterrupt func(string) *ThreadInterrupt,
	prep *spawnPrepResult,
	deferTerminalStatus bool,
) *spawnInlineResult {
	logger := workflow.GetLogger(ctx)
	ctx = withBudgetSpawn(ctx, config.toolCallID)
	targetWorkflow := prep.targetWorkflow
	spawnNode := prep.spawnNode
	evalResult := prep.evalResult
	childExecContext := prep.childExecContext
	pauseCtrl := prep.pauseCtrl

	// Retry loop for transient errors (worker restarts, heartbeat timeouts).
	// Spawn tool calls are long-running and must survive any number of worker restarts.
	// Unlike regular activities, workflow.Go() goroutines are NOT automatically retried
	// by Temporal — we must handle retries ourselves.
	backoff := time.Second
	const maxBackoff = 30 * time.Second

	var execErr error
	// result is the agent's answer, fetched as soon as its loop exits when the
	// terminal status is deferred (see subAgentOwesLateMessageTurn).
	var result *spawnInlineResult
	// end is how the agent's last turn ended, by its workflow's outputs.
	var end agentEnd
	for attempt := 0; ; attempt++ {
		// Create a fresh inline executor for each attempt.
		// The executor is stateful, so we must re-create it after a transient error.
		// The thread's persisted messages ensure we resume from where we left off.
		inlineExecutor, err := NewInlineWorkflowExecutor(
			ctx,
			config.childWorkflowID,
			chatID,
			targetWorkflow,
			workflowInputs,
			make(map[string]interface{}), // Fresh node outputs for the spawned workflow
			childTracker,
			spawnNode,
			evalResult,
			"", // No parent loop node
			0,  // No loop iteration
		)
		if err != nil {
			logger.Error("[SpawnInline] Failed to create inline executor",
				"toolCallID", config.toolCallID,
				"error", err,
			)
			if !deferTerminalStatus {
				notifySpawnTerminal(ctx, chatID, config, prep, parentWorkflowID, "failed", "")
			}
			return &spawnInlineResult{
				ToolCallID:     config.toolCallID,
				Content:        spawnFailureReport(prep.threadTitle, config.childThread, fmt.Errorf("could not start: %w", err)),
				IsError:        true,
				terminalStatus: deferredStatus(deferTerminalStatus, "failed"),
			}
		}

		inlineExecutor = inlineExecutor.
			WithExecContext(childExecContext).
			WithProjectPath(projectPath).
			WithPauseController(pauseCtrl).
			WithMakeThreadPauseCtrl(makeThreadPauseCtrl)
		if makeThreadInterrupt != nil {
			inlineExecutor = inlineExecutor.
				WithThreadInterrupts(makeThreadInterrupt(childExecContext.Thread)).
				WithMakeThreadInterrupt(makeThreadInterrupt)
		}

		var outputs map[string]interface{}
		outputs, execErr = inlineExecutor.Execute()
		childTracker.keepSpawnBudgets(config.toolCallID)
		if execErr == nil {
			end = childTracker.agentEnded(ctx, outputs)
			if !deferTerminalStatus {
				break // Success: terminal status first, then the result (below)
			}
			// The same activity, in the same place, as before: the loop
			// exited, and nothing else runs before the result is fetched.
			result = fetchSpawnResult(ctx, chatID, config.childThread, config.toolCallID, end)
			// A message that reached the agent after its loop-exit gate is
			// owed a turn before the agent completes.
			if subAgentOwesLateMessageTurn(ctx, childTracker, config.toolCallID, config.childThread, pauseCtrl) {
				logger.Info("[SpawnInline] Message reached the sub-agent after its last turn; taking one more turn before completing",
					"toolCallID", config.toolCallID,
					"childThread", config.childThread,
				)
				result = nil
				backoff = time.Second
				childTracker.reuseSpawnBudgets(ctx, config.toolCallID)
				continue
			}
			break // Success
		}

		// Parked for a continue-as-new handoff: not a completion, not a
		// failure. Report nothing — the successor relaunches this spawn on
		// the same tool call and thread, and IT reports the outcome.
		if errors.Is(execErr, errSpawnHandoff) {
			logger.Info("[SpawnInline] Spawn parked for continue-as-new handoff",
				"toolCallID", config.toolCallID,
				"childWorkflowID", config.childWorkflowID,
			)
			return nil
		}

		// A user cancellation is terminal and must NOT be retried — retrying
		// would restart the very work the user asked to stop.
		if errors.Is(execErr, ErrThreadCancelled) {
			logger.Info("[SpawnInline] Spawn cancelled by user",
				"toolCallID", config.toolCallID,
				"childWorkflowID", config.childWorkflowID,
			)
			if !deferTerminalStatus {
				notifySpawnTerminal(ctx, chatID, config, prep, parentWorkflowID, "cancelled", "")
			}
			return &spawnInlineResult{
				ToolCallID:     config.toolCallID,
				Content:        "Spawn cancelled by the user before it finished.",
				IsError:        false,
				Cancelled:      true,
				terminalStatus: deferredStatus(deferTerminalStatus, "cancelled"),
			}
		}

		// A step that exhausted its retries ended this agent (failsAlone). It
		// is terminal HERE even though its cause is usually transient: whether
		// to try again is the parent's decision, made from the report below,
		// and retrying it in this loop would just be the run-wide pause again
		// with a backoff instead of a banner.
		var exhausted *subAgentFailedError
		if errors.As(execErr, &exhausted) {
			break
		}

		// Transient errors (worker restart, heartbeat timeout) — retry with backoff.
		// Spawn tool calls must survive any number of worker restarts. The thread's
		// persisted messages ensure the agent resumes from where it left off.
		//
		// Not on a used-up budget, which ends the attempts.
		if isTransientSpawnExecutionError(execErr) {
			if usedUp := childTracker.usedUpForSpawn(ctx, config.toolCallID); usedUp != "" {
				execErr = fmt.Errorf("%w (not tried again, its budget is used up: %s)", execErr, usedUp)
				break
			}
			childTracker.reuseSpawnBudgets(ctx, config.toolCallID)
			logger.Info("[SpawnInline] Transient error, retrying spawn execution",
				"toolCallID", config.toolCallID,
				"childWorkflowID", config.childWorkflowID,
				"attempt", attempt,
				"backoff", backoff,
				"error", execErr,
			)
			if sleepErr := workflow.Sleep(ctx, backoff); sleepErr != nil {
				// Sleep failed (workflow cancelled) — return the original transient error
				return &spawnInlineResult{
					ToolCallID: config.toolCallID,
					Content:    fmt.Sprintf("Spawned workflow failed: %v", execErr),
					IsError:    true,
				}
			}
			// Exponential backoff capped at maxBackoff
			backoff = time.Duration(float64(backoff) * 2)
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}

		// Non-transient error — permanent failure
		break
	}

	if execErr != nil {
		logFailure(logger, execErr, "[SpawnInline] Inline execution failed",
			"toolCallID", config.toolCallID,
			"childWorkflowID", config.childWorkflowID,
			"error", execErr,
		)
		if !deferTerminalStatus {
			notifySpawnTerminal(ctx, chatID, config, prep, parentWorkflowID, "failed", "")
		}
		return &spawnInlineResult{
			ToolCallID:     config.toolCallID,
			Content:        spawnFailureReport(prep.threadTitle, config.childThread, execErr),
			IsError:        true,
			terminalStatus: deferredStatus(deferTerminalStatus, "failed"),
			capacityStop:   capacityWakeRetries(ctx, execErr),
		}
	}

	if !deferTerminalStatus {
		notifySpawnTerminal(ctx, chatID, config, prep, parentWorkflowID, "completed", refusedOutcome(end.refused))
		// Fetch the last message from the child's thread as the spawn result
		result = fetchSpawnResult(ctx, chatID, config.childThread, config.toolCallID, end)
	} else {
		result.terminalStatus = "completed"
	}

	logger.Info("[SpawnInline] Inline spawn completed",
		"toolCallID", config.toolCallID,
		"childWorkflowID", config.childWorkflowID,
	)

	return result
}

// spawnResultKindForMailbox maps a finished detached spawn's outcome onto the
// mailbox's AgentMessageKind (spec §5.1: 2=completion, 3=cancelled,
// 4=failed). Kind, not a boolean, because the parent's drained envelope
// renders each differently (drain_agent_messages.go:buildEnvelope).
func spawnResultKindForMailbox(result *spawnInlineResult) int32 {
	switch {
	case result.Cancelled:
		return 3 // core.AgentMessageKindCancelled
	case result.IsError:
		return 4 // core.AgentMessageKindFailed
	default:
		return 2 // core.AgentMessageKindCompletion
	}
}

// dispatchSpawnBackground starts a spawn tool call in DETACHED mode: it runs
// prep synchronously — the child thread must exist before the handle text
// below can name its agent_id — then hands
// the child's actual turns to a workflow.Go goroutine tracked on childTracker
// and returns a handle immediately. The detached goroutine reports its
// outcome into the PARENT's mailbox (spec §5) when it finishes; the parent's
// next CallLLM delivers it — this function never writes into the parent
// thread's history directly.
//
// The parent thread whose InlineLoopExecutor must not exit while this spawn
// is live is parentThread — the caller's own thread, not the child's.
func dispatchSpawnBackground(
	ctx workflow.Context,
	config *spawnChildWorkflowConfig,
	projectPath string,
	chatID string,
	parentWorkflowID string,
	parentThread string,
	workflowInputs map[string]interface{},
	childTracker *ChildWorkflowTracker,
	makeThreadPauseCtrl func(string) *PauseController,
	makeThreadInterrupt func(string) *ThreadInterrupt,
) *spawnInlineResult {
	// The slot admitSpawns reserved is held until this returns: by then the
	// spawn is registered live, or it never started (spawn_limits.go).
	defer childTracker.settleSpawnReservation(config.toolCallID)
	if refusal := refuseSpawnOnUsedUpBudget(ctx, config); refusal != nil {
		return refusal
	}
	if config.isResumption && workflow.GetVersion(ctx, "claim-spawn-resumption-thread", workflow.DefaultVersion, 1) != workflow.DefaultVersion {
		if childTracker.resumingThreads[config.childThread] {
			return &spawnInlineResult{
				ToolCallID: config.toolCallID,
				IsError:    true,
				Content:    fmt.Sprintf("Agent %q is already being resumed. Nothing was started. Use spawn_status to check on it.", config.childThread),
			}
		}
		if childTracker.resumingThreads == nil {
			childTracker.resumingThreads = make(map[string]bool)
		}
		childTracker.resumingThreads[config.childThread] = true
		defer delete(childTracker.resumingThreads, config.childThread)
	}
	// An agent is one loop on one thread. A message can resume a stopped
	// agent behind its parent's back (subagent_resume.go), so the parent may
	// ask to resume one that is already running again; a second loop on the
	// same thread would interleave two conversations in one history.
	if refusal := refuseResumingLiveAgent(ctx, config, childTracker, makeThreadInterrupt); refusal != nil {
		return refusal
	}
	prep := prepareSpawnInline(ctx, config, projectPath, chatID, parentWorkflowID, parentThread, workflowInputs, makeThreadPauseCtrl)
	if prep.earlyResult != nil {
		// Prep itself failed (thread validation, child init) — nothing was
		// detached, so this is exactly as synchronous as any other spawn
		// parse/setup error. No registry entry to clean up.
		return prep.earlyResult
	}
	// The parent resumed it, so it is no longer a stopped agent waiting for
	// a message.
	if config.isResumption {
		if stopped := childTracker.stoppedSpawnFor(config.childThread); stopped != nil {
			childTracker.dropSpawnBudgets(stopped.ToolCallID)
		}
		childTracker.forgetStoppedSpawn(config.childThread)
	}

	// tool_calls.status = 6 (backgrounded): a result was returned to the LLM
	// while the work continues (spec §7.1). Distinct from "executing", which
	// the sync path uses and which the UI/reconciler would otherwise read as
	// "still blocking this tool result."
	notifyToolCallStatus(ctx, chatID, config.toolCallID, "spawn", "backgrounded", prep.spawnStatusOpts)

	handoff := spawnHandoffFor(config, prep, parentWorkflowID, parentThread)
	if budget := budgetScopeFrom(ctx).current(ctx); budget != nil {
		handoff.Budget = budget.Key
	}
	budget := childTracker.startedBudgetScope(ctx, handoff)
	ctx = withBudgetScope(ctx, budget)
	childTracker.registerDetachedSpawn(&detachedSpawnRecord{
		ToolCallID:   config.toolCallID,
		ChatID:       chatID,
		ParentThread: parentThread,
		ChildThread:  config.childThread,
		handoff:      handoff,
		budget:       budget,
	})

	startDetachedSpawn(ctx, config, chatID, parentWorkflowID, parentThread, projectPath, workflowInputs, childTracker, makeThreadPauseCtrl, makeThreadInterrupt, prep)

	// Determine thread title for the handle text: explicit title if
	// provided, otherwise preset name — same rule prepareSpawnInline used to
	// create the thread.
	threadTitle := prep.threadTitle
	if threadTitle == "" {
		threadTitle = config.childThread
	}

	handleText := fmt.Sprintf(
		"Spawned %q as agent_id: %s (status: running)\n\n"+
			"<system>\n"+
			"This agent is running in the background. Its result is NOT in this tool result.\n"+
			"You will be notified when it finishes. Continue with other work, or use spawn_send\n"+
			"to give it new instructions, or spawn_status to check its progress.\n"+
			"</system>",
		threadTitle, config.childThread,
	)

	return &spawnInlineResult{
		ToolCallID: config.toolCallID,
		Content:    handleText,
		IsError:    false,
	}
}

// startDetachedSpawn runs a registered background spawn's turns on a
// workflow.Go goroutine and reports its outcome into the PARENT's mailbox when
// it finishes. Shared by a fresh dispatch and by a successor execution's
// relaunch of a carried spawn — which is what gives the parent exactly one
// report per spawn however many executions it spans.
func startDetachedSpawn(
	ctx workflow.Context,
	config *spawnChildWorkflowConfig,
	chatID string,
	parentWorkflowID string,
	parentThread string,
	projectPath string,
	workflowInputs map[string]interface{},
	childTracker *ChildWorkflowTracker,
	makeThreadPauseCtrl func(string) *PauseController,
	makeThreadInterrupt func(string) *ThreadInterrupt,
	prep *spawnPrepResult,
) {
	logger := workflow.GetLogger(ctx)
	workflow.Go(outsideParallelLoops(ctx), func(gCtx workflow.Context) {
		// A panic inside this coroutine cannot be caught by DynamicWorkflow's
		// deferred recover() — recover only works within the goroutine that
		// panicked. Left unguarded, the Temporal dispatcher surfaces it
		// as a panicError and, under the default BlockWorkflow policy, wedges
		// the ENTIRE parent workflow task in a retry loop. One malformed child
		// would take down a run that is otherwise healthy, which is a strictly
		// worse outcome than losing that child's result. Contain it here: mark
		// the spawn failed, let the parent's Await see it complete, and let the
		// run continue.
		//
		// Except Temporal's own panics: a replay divergence must keep failing
		// the task as non-deterministic, so a fixed worker can replay it (see
		// recoveredPanic). Marking the spawn failed would issue commands the
		// recorded history does not have.
		//
		// The containment runs after runRecovering returns, not in a deferred
		// recover: it blocks on an activity, and blocking while the panic
		// unwinds is the SDK's "yield during panic unwinding" panic — which
		// is what this guard used to raise in place of containing anything.
		panicErr := runRecovering(gCtx, func() {
			runDetachedSpawnChild(gCtx, config, chatID, parentWorkflowID, parentThread, projectPath, workflowInputs, childTracker, makeThreadPauseCtrl, makeThreadInterrupt, prep)
		})
		if panicErr == nil {
			return
		}
		// recoveredPanic has reported the panic, with its stack, at ERROR.
		logger.Warn("[SpawnBackground] Detached spawn panicked; containing to this spawn",
			"toolCallID", config.toolCallID,
			"childThread", config.childThread,
			"panic", panicErr,
		)
		notifyToolCallStatus(gCtx, chatID, config.toolCallID, "spawn", "failed", prep.spawnStatusOpts)
		childTracker.completeDetachedSpawn(config.toolCallID, parentThread)
	})
}

// runDetachedSpawnChild is a detached spawn's coroutine body: run the child
// inline, deliver its result to the parent's mailbox, and settle the spawn.
func runDetachedSpawnChild(
	gCtx workflow.Context,
	config *spawnChildWorkflowConfig,
	chatID, parentWorkflowID, parentThread, projectPath string,
	workflowInputs map[string]interface{},
	childTracker *ChildWorkflowTracker,
	makeThreadPauseCtrl func(string) *PauseController,
	makeThreadInterrupt func(string) *ThreadInterrupt,
	prep *spawnPrepResult,
) {
	logger := workflow.GetLogger(gCtx)
	// The sweep treats "terminal child + no report" as stranded, so the
	// report must land before the child goes terminal; otherwise a stalled
	// workflow task lets the reconciler write a placeholder first. The old
	// order is kept for histories recorded before this version.
	reportFirst := workflow.GetVersion(gCtx, spawnReportBeforeTerminalChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion
	result := runSpawnInlineChild(gCtx, config, chatID, parentWorkflowID, projectPath, workflowInputs, childTracker, makeThreadPauseCtrl, makeThreadInterrupt, prep, reportFirst)
	if result == nil {
		// Parked for a continue-as-new handoff. Still live; the
		// successor relaunches it and reports its outcome.
		return
	}

	enqueueCtx := workflow.WithActivityOptions(gCtx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    10 * time.Second,
			MaximumAttempts:    3,
		},
	})
	enqueueInput := map[string]interface{}{
		"chat_id":        chatID,
		"from_thread_id": config.childThread,
		"to_thread_id":   parentThread,
		"kind":           spawnResultKindForMailbox(result),
		"body":           result.Content,
		"tool_call_id":   config.reportKey(),
	}
	// The failure a resumed agent stopped on again, word for word, is one its
	// parent already has: it is not reported twice.
	failure := ""
	if result.IsError && !result.Cancelled && !result.refused {
		failure = failureReportDigest(result.Content)
	}
	reported := false
	if repeatedFailureReport(gCtx, config, childTracker, failure) {
		logger.Info("[SpawnBackground] Resumed sub-agent failed again with the report its parent already has; not reporting it again",
			"toolCallID", config.toolCallID,
			"parentThread", parentThread,
			"childThread", config.childThread,
		)
		reported = true
	} else {
		var enqueueOutput map[string]interface{}
		if err := workflow.ExecuteActivity(enqueueCtx, "EnqueueAgentMessage", enqueueInput).Get(gCtx, &enqueueOutput); err != nil {
			// Best-effort by the same rule as every other mailbox write: a
			// failed enqueue here means the parent never learns this spawn
			// finished until the stranded-spawn reconciler sweep catches it
			// (spec §7.1) — logged, not fatal to this goroutine or the run.
			logger.Warn("[SpawnBackground] Failed to enqueue completion to parent mailbox",
				"toolCallID", config.toolCallID,
				"parentThread", parentThread,
				"childThread", config.childThread,
				"error", err,
			)
		} else {
			childTracker.recordDetachedReport(parentThread)
			reported = true
		}
	}

	if result.terminalStatus != "" {
		notifySpawnTerminal(gCtx, chatID, config, prep, parentWorkflowID, result.terminalStatus, refusedOutcome(result.refused))
	}

	// An agent that stopped on a failure is not finished: remember it, so a
	// message can resume it. Recorded before the completion is counted, so
	// a parent woken by that count already finds the agent resumable. One the
	// provider refused is finished (refused_agent.go).
	stopped := result.IsError && !result.Cancelled && !result.refused
	if stopped {
		// Only a report the parent has (or already had) is remembered as
		// its last: one that never reached the mailbox is sent next time.
		if !reported {
			failure = ""
		}
		childTracker.recordStoppedSpawn(config.toolCallID, result.capacityStop, failure)
		delete(childTracker.notStopped, config.childThread)
	} else {
		if childTracker.notStopped == nil {
			childTracker.notStopped = map[string]bool{}
		}
		childTracker.notStopped[config.childThread] = true
		childTracker.forgetLastThreadInputs(config.childThread)
		childTracker.dropSpawnBudgets(config.toolCallID)
	}
	childTracker.completeDetachedSpawn(config.toolCallID, parentThread)

	// A message that reached the agent while it was reporting its failure
	// rang a doorbell nothing acted on: the agent was still registered live,
	// so the doorbell only counted. Nothing will read that message unless the
	// agent resumes for it now.
	if stopped && childTracker.wakeSinceLastTurn(config.childThread) && childTracker.wakeStopped != nil {
		childTracker.wakeStopped(gCtx, config.childThread)
	}
}

// spawnHandoffFor is the record a successor execution needs to relaunch this
// spawn (see SpawnHandoff).
func spawnHandoffFor(config *spawnChildWorkflowConfig, prep *spawnPrepResult, parentWorkflowID, parentThread string) SpawnHandoff {
	h := SpawnHandoff{
		ToolCallID:       config.toolCallID,
		ParentThread:     parentThread,
		ChildThread:      config.childThread,
		ChildWorkflowID:  config.childWorkflowID,
		ParentWorkflowID: parentWorkflowID,
		Preset:           config.presetName,
		Title:            config.title,
	}
	if prep != nil && prep.childExecContext != nil {
		h.SpawnDepth = prep.childExecContext.SpawnDepth
		h.ParentPermission = prep.childExecContext.ParentPermission
		h.ProjectPath = prep.childExecContext.ProjectPath
	}
	if prep != nil && prep.spawnNode != nil {
		h.ChildInputs = map[string]interface{}{}
		for key, value := range prep.spawnNode.GetWorkflow().GetArgs() {
			h.ChildInputs[key] = value.AsInterface()
		}
	}
	return h
}

// relaunchCarriedSpawns restarts every background spawn a predecessor
// execution carried across its boundary (ResumeInput.Spawns), BEFORE the
// successor enters its resume node — so the resumed loop sees them live.
//
// Each relaunch is RESUME mode on the existing machinery: same tool call id,
// same child workflow id and thread, no new thread and no seed message (the
// thread already holds the spawn's conversation), re-registered in the live
// registry so the parent waits on it and its eventual report lands exactly
// once. A cancel that reached the spawn in the predecessor is re-applied
// first, so it stops at its first boundary.
//
// Order matters only for determinism: handoffs arrive sorted (parents before
// children for a durable-state derivation, by tool_call_id otherwise).
func relaunchCarriedSpawns(
	ctx workflow.Context,
	spawns []SpawnHandoff,
	chatID string,
	projectPath string,
	workflowInputs map[string]interface{},
	childTracker *ChildWorkflowTracker,
	cancelledThreads map[string]bool,
	makeThreadPauseCtrl func(string) *PauseController,
	makeThreadInterrupt func(string) *ThreadInterrupt,
) {
	logger := workflow.GetLogger(ctx)
	for _, handoff := range spawns {
		if handoff.ToolCallID == "" || handoff.ChildThread == "" || handoff.ParentThread == "" {
			logger.Warn("[SpawnRelaunch] Skipping incomplete carried spawn", "toolCallID", handoff.ToolCallID)
			continue
		}
		if handoff.Cancelled {
			cancelledThreads[handoff.ToolCallID] = true
			cancelledThreads[handoff.ChildThread] = true
		}
		config := &spawnChildWorkflowConfig{
			toolCallID:      handoff.ToolCallID,
			childWorkflowID: handoff.ChildWorkflowID,
			childThread:     handoff.ChildThread,
			presetName:      handoff.Preset,
			title:           handoff.Title,
			isResumption:    true,
			reportID:        handoff.ReportID,
		}
		if config.childWorkflowID == "" {
			config.childWorkflowID = DeterministicWorkflowID(handoff.ParentWorkflowID, handoff.ToolCallID)
		}
		prep := prepareSpawnRelaunch(config, handoff, chatID, projectPath, workflowInputs, makeThreadPauseCtrl)
		prep.childExecContext.Telemetry = spawnRunTelemetry(ctx, config.childWorkflowID, handoff.ParentWorkflowID, prep.targetWorkflow, config.presetName)
		prep.childExecContext.CPUWeight = runCPUWeightFrom(ctx)
		prep.childExecContext.CPUTier = runCPUTierFrom(ctx)

		rec := &detachedSpawnRecord{
			ToolCallID:   handoff.ToolCallID,
			ChatID:       chatID,
			ParentThread: handoff.ParentThread,
			ChildThread:  handoff.ChildThread,
			handoff:      handoff,
			budget:       childTracker.spawnBudgetScope(handoff),
			resumeArmed:  true,
		}
		rec.handoff.Cancelled = false
		childTracker.registerDetachedSpawn(rec)
		logger.Info("[SpawnRelaunch] Relaunching carried background spawn",
			"toolCallID", handoff.ToolCallID,
			"childThread", handoff.ChildThread,
			"loopIteration", handoff.LoopIteration,
			"awaitSpawnsFirst", handoff.AwaitSpawnsFirst,
		)
		startDetachedSpawn(withBudgetScope(ctx, rec.budget), config, chatID, handoff.ParentWorkflowID, handoff.ParentThread, projectPath, workflowInputs, childTracker, makeThreadPauseCtrl, makeThreadInterrupt, prep)
	}
}

// prepareSpawnRelaunch is prepareSpawnInline for a carried spawn: the thread
// and workflow rows already exist and the tool result has long settled, so
// there is nothing to create, validate or announce — only the execution
// context and spawn node to rebuild, from the handoff rather than from a
// freshly parsed tool call.
func prepareSpawnRelaunch(
	config *spawnChildWorkflowConfig,
	handoff SpawnHandoff,
	chatID string,
	projectPath string,
	workflowInputs map[string]interface{},
	makeThreadPauseCtrl func(string) *PauseController,
) *spawnPrepResult {
	pauseCtrl := makeThreadPauseCtrl(config.childThread)
	if pauseCtrl != nil {
		// As in prepareSpawnInline: a relaunched spawn is still a sub-agent.
		pauseCtrl.SubAgent = true
		threadCancelled := pauseCtrl.Cancelled
		toolCallCancelled := makeThreadPauseCtrl(config.toolCallID).Cancelled
		pauseCtrl.Cancelled = func() bool {
			return (threadCancelled != nil && threadCancelled()) ||
				(toolCallCancelled != nil && toolCallCancelled())
		}
	}

	childInputs := handoff.ChildInputs
	if childInputs == nil {
		childInputs = buildSpawnChildInputs(workflowInputs)
	}
	if excludesAmbientMemory(workflowInputs) {
		childInputs = copyMap(childInputs)
		childInputs[ambientMemoryInput] = true
	}
	if isEndUserRun(workflowInputs) {
		childInputs = copyMap(childInputs)
		childInputs[InputKeyWrittenInputs] = writtenNothing
	}
	threadTitle := config.title
	if threadTitle == "" {
		threadTitle = config.presetName
	}
	spawnDepth := handoff.SpawnDepth
	if spawnDepth == 0 {
		spawnDepth = 1
	}
	parentPermission := handoff.ParentPermission
	if parentPermission == "" {
		parentPermission = resolveParentPermission(workflowInputs)
	}
	childProjectPath := projectPath
	if handoff.ProjectPath != "" {
		childProjectPath = handoff.ProjectPath
	}
	childExecContext := &ExecutionContext{
		WorkflowID:           config.childWorkflowID,
		ChatID:               chatID,
		WorkflowName:         spawnTargetWorkflow,
		Thread:               config.childThread,
		ThreadMode:           model.ThreadModeInherit,
		ThreadTitle:          threadTitle,
		ParentThread:         handoff.ParentThread,
		ProjectPath:          childProjectPath,
		SpawnDepth:           spawnDepth,
		ParentPermission:     parentPermission,
		ExcludeAmbientMemory: excludesAmbientMemory(childInputs),
		Parent: &ParentContext{
			WorkflowID: handoff.ParentWorkflowID,
			StepPath:   "spawn_tool",
		},
	}
	spawnNode := newSpawnNode(config.toolCallID, spawnTargetWorkflow, config.presetName, childInputs)
	return &spawnPrepResult{
		targetWorkflow:   spawnTargetWorkflow,
		childExecContext: childExecContext,
		spawnNode:        spawnNode,
		evalResult:       spawnNode,
		threadTitle:      threadTitle,
		spawnStatusOpts:  &toolCallStatusOpts{ChildWorkflowID: config.childWorkflowID},
		pauseCtrl:        pauseCtrl,
	}
}

// fetchSpawnResult fetches the result from a completed spawn child workflow
func fetchSpawnResult(
	ctx workflow.Context,
	chatID string,
	childThread string,
	toolCallID string,
	end agentEnd,
) *spawnInlineResult {
	logger := workflow.GetLogger(ctx)

	fetchInput := map[string]interface{}{
		"chat_id": chatID,
		"thread":  childThread,
	}
	if end.stopReason != "" {
		fetchInput["stop_reason"] = end.stopReason
	}

	// Use short timeout for this lightweight activity
	fetchCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    3,
		},
	})

	var fetchResult map[string]interface{}
	err := workflow.ExecuteActivity(fetchCtx, "FetchThreadResult", fetchInput).Get(ctx, &fetchResult)
	if err != nil {
		logger.Error("[ExecuteTools] Failed to fetch child thread result",
			"toolCallID", toolCallID,
			"error", err)
		return &spawnInlineResult{
			ToolCallID: toolCallID,
			Content:    fmt.Sprintf("Spawned workflow completed but failed to fetch result: %v", err),
			IsError:    true,
			refused:    end.refused,
		}
	}

	content, _ := fetchResult["content"].(string)
	isError, _ := fetchResult["is_error"].(bool)
	// Prefix the result with the thread path for future resumption
	prefixedContent := fmt.Sprintf("<system>Use agent_id: %s for future resumption</system>\n\n%s", childThread, content)
	if end.refused {
		prefixedContent = fmt.Sprintf("<system>agent_id: %s</system>\n\n%s", childThread, content)
	}
	return &spawnInlineResult{
		ToolCallID: toolCallID,
		Content:    prefixedContent,
		IsError:    isError,
		refused:    end.refused,
	}
}

// toolBatchAssembledByWorkflow reports whether an execute_tools batch's result
// is assembled by the workflow (it contains spawn or ask_user calls, which run
// workflow-side and are merged with the regular tools' results) rather than
// being the ExecuteTools activity's own result. It decides who executes the
// node, and therefore who writes its save_message.
func toolBatchAssembledByWorkflow(evalNode *reliantv1.Node) bool {
	split := splitProtoToolCalls(evalNode.GetExecuteTools().GetResolvedToolCalls())
	return len(split.spawnToolCalls) > 0 || len(split.askUserToolCalls) > 0
}

// executeToolsWithSpawnSupport handles ExecuteTools action with special support for "spawn" tool calls.
// It splits tool calls into regular tools (executed via ExecuteTools activity) and spawn tools (spawned as child workflows).
// rtx is the pre-built RuntimeContext from the caller.
// evalNode is the CEL-evaluated proto node with resolved_tool_calls populated.
func executeToolsWithSpawnSupport(
	ctx workflow.Context,
	activityCtx workflow.Context,
	rtx types.RuntimeContext,
	evalNode *reliantv1.Node,
	workflowInputs map[string]interface{},
	childTracker *ChildWorkflowTracker,
	makeThreadPauseCtrl func(string) *PauseController,
	makeThreadInterrupt ...func(string) *ThreadInterrupt,
) workflow.Future {
	logger := workflow.GetLogger(ctx)

	logger.Debug("[executeToolsWithSpawnSupport] Received inputs",
		"step_id", rtx.StepID,
		"loop_node_id", rtx.LoopNodeID,
		"loop_iteration", rtx.LoopIteration,
	)

	// Helper to build ActivityInput from RuntimeContext + a proto Node.
	makeInput := func(node *reliantv1.Node) types.ActivityInput {
		return types.ActivityInput{Runtime: rtx, Node: node}
	}

	etArgs := evalNode.GetExecuteTools()
	if etArgs == nil {
		// No execute_tools args — pass through as-is
		return workflow.ExecuteActivity(activityCtx, "ExecuteTools", makeInput(evalNode))
	}

	toolCalls := etArgs.GetResolvedToolCalls()
	if len(toolCalls) == 0 {
		// No resolved tool calls — pass through as-is
		return workflow.ExecuteActivity(activityCtx, "ExecuteTools", makeInput(evalNode))
	}

	// Split tool calls into regular tools and spawn tools. A spawn or ask_user
	// the turn's capability set does not allow joins the regular batch, where
	// the activity refuses it like any other call.
	split := withCapabilitiesApplied(splitProtoToolCalls(toolCalls), etArgs.GetCapabilities())
	var threadInterruptFactory func(string) *ThreadInterrupt
	if len(makeThreadInterrupt) > 0 {
		threadInterruptFactory = makeThreadInterrupt[0]
	}

	var regularToolsFuture workflow.Future

	// A batch a successor re-enters after its spawn parked in an ask_user
	// wait resumes from what had settled: its regular tools, spawns and
	// earlier answers are not run again (ask_user_handoff.go).
	batchPark := toolBatchHandoffFrom(ctx)
	resume := batchPark.takeResume()

	// Execute regular tools via ExecuteTools activity
	if len(split.regularToolCalls) > 0 && resume == nil {
		regularNode := &reliantv1.Node{
			Id:   evalNode.GetId(),
			Type: model.NodeTypeExecuteTools,
			Args: &reliantv1.Node_ExecuteTools{ExecuteTools: &reliantv1.ExecuteToolsArgs{
				ResolvedToolCalls:     split.regularToolCalls,
				ExpectedResponseTools: etArgs.GetExpectedResponseTools(),
				ResponseToolSchemas:   etArgs.GetResponseToolSchemas(),
				CompactionThreshold:   etArgs.GetCompactionThreshold(),
				Capabilities:          etArgs.GetCapabilities(),
			}},
		}

		logger.Debug("[executeToolsWithSpawnSupport] Executing regular tools",
			"step_id", rtx.StepID,
			"count", len(split.regularToolCalls),
			"loop_node_id", rtx.LoopNodeID,
			"loop_iteration", rtx.LoopIteration,
		)

		// Activation cards first, then the cards of calls that paused for a
		// person's input, each paused call replayed with its decision
		// (mcp_input_flow.go).
		regularToolsFuture = executeWithInputRequired(ctx, activityCtx, rtx, regularNode, IsUnattended(workflowInputs))
		// A wait in the batch must not hold a continue-as-new handoff
		// (wait_release.go).
		releaseBatchWaits(ctx, rtx, split.regularToolCalls, regularToolsFuture)
	}

	// OPTIMIZATION: If only regular tools, return directly to avoid goroutine wrapper
	if len(split.spawnToolCalls) == 0 && len(split.askUserToolCalls) == 0 && regularToolsFuture != nil {
		return regularToolsFuture
	}

	// Execute spawn tool calls inline and combine with regular tool results.
	// The execution policy is runtime-authored, not a model spawn argument.
	if rtx.ExcludeAmbientMemory || childTracker.excludesAmbientMemory(rtx.Thread) {
		workflowInputs = copyMap(workflowInputs)
		workflowInputs[ambientMemoryInput] = true
	}
	// The sub-agents this agent starts sit one level below it.
	workflowInputs = withSpawnerDepth(workflowInputs, rtx.SpawnDepth)
	var spawnConfigs []*spawnChildWorkflowConfig
	var spawnParseErrors []interface{}
	spawnToolCalls := split.spawnToolCalls
	if resume != nil {
		spawnToolCalls = nil
	}
	for _, spawnToolCall := range spawnToolCalls {
		config, err := parseSpawnToolCall(ctx, spawnToolCall, rtx.WorkflowID)
		if err == nil && rtx.EndUserRun && (config.worktree != "" || config.worktreeProject != "") &&
			// A history recorded without the refusal replays as it ran.
			workflow.GetVersion(ctx, endUserSpawnPlaceChangeID, workflow.DefaultVersion, 1) == 1 {
			err = errors.New("`worktree` and `project` are not available in an end user's run: leave them out")
		}
		if err != nil {
			// Return error as a tool result so the LLM can learn and retry
			spawnParseErrors = append(spawnParseErrors, map[string]interface{}{
				"tool_call_id": spawnToolCall.GetId(),
				"content":      fmt.Sprintf("Spawn failed: %v", err),
				"is_error":     true,
			})
			continue
		}
		spawnConfigs = append(spawnConfigs, config)
	}
	// A spawn past the run's concurrency caps is refused, not started.
	spawnConfigs, capRefusals := childTracker.admitSpawns(ctx, rtx.Thread, spawnConfigs)
	spawnParseErrors = append(spawnParseErrors, capRefusals...)

	// Create a future that runs all spawns inline and combines results
	resultFuture, resultSettable := workflow.NewFuture(ctx)

	workflow.Go(ctx, func(gCtx workflow.Context) {
		var progress toolBatchProgress
		if resume != nil {
			progress = *resume
		}

		// Include any spawn parse errors as tool results
		progress.Results = append(progress.Results, spawnParseErrors...)

		// Wait for regular tools first (if any)
		if regularToolsFuture != nil {
			result, err := processRegularToolsFuture(gCtx, regularToolsFuture, logger)
			if err != nil {
				// The admitted spawns never dispatch: free their slots.
				for _, cfg := range spawnConfigs {
					childTracker.settleSpawnReservation(cfg.toolCallID)
				}
				resultSettable.SetError(err)
				return
			}
			if result.messageOutput != nil {
				progress.MessageOutput = result.messageOutput
			}
			progress.Results = append(progress.Results, result.toolResults...)
			progress.GrantedTools = result.grantedTools
		}

		// Every spawn dispatches detached. Each call to dispatchSpawnBackground
		// only blocks for its own prep (thread creation) before returning a
		// handle — the child's actual turns run detached, tracked on
		// childTracker, and report back via the mailbox. Parallel across
		// multiple spawns so prep for one does not gate prep for another.
		if len(spawnConfigs) == 1 {
			result := dispatchSpawnBackground(gCtx, spawnConfigs[0], rtx.ProjectPath, rtx.ChatID, rtx.WorkflowID, rtx.Thread, workflowInputs, childTracker, makeThreadPauseCtrl, threadInterruptFactory)
			progress.Results = append(progress.Results, result.toToolResult())
		} else if len(spawnConfigs) > 1 {
			resultCh := workflow.NewChannel(gCtx)
			for _, cfg := range spawnConfigs {
				workflow.Go(gCtx, func(spawnCtx workflow.Context) {
					result := dispatchSpawnBackground(spawnCtx, cfg, rtx.ProjectPath, rtx.ChatID, rtx.WorkflowID, rtx.Thread, workflowInputs, childTracker, makeThreadPauseCtrl, threadInterruptFactory)
					resultCh.Send(spawnCtx, result)
				})
			}
			for range spawnConfigs {
				var result *spawnInlineResult
				resultCh.Receive(gCtx, &result)
				progress.Results = append(progress.Results, result.toToolResult())
			}
		}

		// Execute ask_user tool calls inline (question system). The wait
		// yields to the user's new input for the asking thread — a message
		// or an interrupt — so it needs the thread's doorbell and interrupt
		// epoch.
		askThreadInput := askUserThreadInput{
			tracker:   childTracker,
			interrupt: resolveThreadInterrupt(threadInterruptFactory, nil, rtx.Thread),
		}
		// A background spawn's blocking wait can park the spawn for a
		// continue-as-new handoff, carrying what this batch has settled
		// (ask_user_handoff.go); a resumed batch starts at its first
		// unsettled ask_user.
		for i := progress.NextAsk; i < len(split.askUserToolCalls); i++ {
			progress.NextAsk = i
			if batchPark != nil {
				askThreadInput.park = &askUserPark{batch: batchPark, progress: progress}
			}
			askThreadInput.resumeBlocking = resume != nil && i == resume.NextAsk
			result := executeAskUserInline(
				gCtx, split.askUserToolCalls[i],
				rtx.ChatID, rtx.WorkflowID, rtx.Thread,
				rtx.StepID, rtx.LoopNodeID, rtx.LoopIteration,
				IsUnattended(workflowInputs),
				askThreadInput,
				logger,
			)
			progress.Results = append(progress.Results, result)
		}

		// Return in ExecuteToolsOutput format. The regular batch's load_tool
		// grants ride along: the step completion records them for the thread
		// whichever way the batch was assembled.
		finalResult := buildFinalToolResult(progress.Results, progress.MessageOutput)
		if len(progress.GrantedTools) > 0 {
			finalResult["granted_tools"] = progress.GrantedTools
		}
		resultSettable.SetValue(finalResult)
	})

	return resultFuture
}

// executeAskUserInline handles an ask_user tool call by creating a question
// record. By default the question is async: it is posted and the call returns
// at once (askUserAsync). With blocking: true it waits for a signal, using the
// same QuestionCreate/signal.question system as the DAG ask_question node.
//
// A blocking wait also ends when the user gives the asking thread something else to
// react to — a message to it, or an interrupt of it (see awaitAskUserYield).
// The question is then resolved unanswered and the model is told why, so the
// loop reaches its next call_llm, which is what delivers the message.
func executeAskUserInline(
	ctx workflow.Context,
	tc *reliantv1.ToolCallMsg,
	chatID, workflowID, threadID string,
	stepID, loopNodeID string,
	loopIteration int,
	unattended bool,
	thread askUserThreadInput,
	logger log.Logger,
) map[string]interface{} {
	const questionTimeout = 24 * time.Hour

	toolCallID := tc.GetId()
	rawInput := tc.GetInput()

	// Unwrap __reliant_tool_meta__ envelope if present. An explicit outer
	// task value takes precedence over the inner value, even when false.
	var envelope map[string]interface{}
	var outerTask, hasOuterTask bool
	if err := json.Unmarshal([]byte(rawInput), &envelope); err == nil {
		if _, hasMeta := envelope["__reliant_tool_meta__"]; hasMeta {
			if inner, ok := envelope["input"].(string); ok {
				_, hasOuterTask = envelope["task"]
				outerTask = askUserInputFlag(envelope, "task")
				rawInput = inner
			}
		}
	}

	// Build metadata JSON with question info and tool_call_id.
	// Parse the LLM's input to extract questions at the top level for the frontend.
	metaObj := map[string]interface{}{
		"type":         "ask_user",
		"tool_call_id": toolCallID,
	}
	// Try to merge questions into metadata directly for frontend consumption.
	// Only persist an actual JSON array: the LLM sometimes emits `questions` as
	// a JSON-encoded string (double-encoded) or a single object, and persisting
	// that verbatim crashes the frontend (questions.map is not a function).
	var toolInput map[string]interface{}
	if err := json.Unmarshal([]byte(rawInput), &toolInput); err == nil {
		if questions, ok := toolInput["questions"]; ok {
			switch q := questions.(type) {
			case []interface{}:
				metaObj["questions"] = q
			case string:
				// Double-encoded: attempt to recover the array from the string.
				var arr []interface{}
				if err := json.Unmarshal([]byte(q), &arr); err == nil {
					metaObj["questions"] = arr
				} else {
					logger.Warn("[AskUserInline] Dropping non-array questions from metadata",
						"toolCallID", toolCallID,
						"questionsType", fmt.Sprintf("%T", questions),
					)
				}
			default:
				logger.Warn("[AskUserInline] Dropping non-array questions from metadata",
					"toolCallID", toolCallID,
					"questionsType", fmt.Sprintf("%T", questions),
				)
			}
		}
	}
	// A task is a to-do for the user, not a question (ask_user_task.go). It
	// is orthogonal to blocking: only the wording the model and the user see
	// changes, never the path.
	task := askUserInputFlag(toolInput, "task")
	if hasOuterTask {
		task = outerTask
	}
	if task {
		metaObj["task"] = true
	}
	metaBytes, _ := json.Marshal(metaObj)
	metadata := string(metaBytes)

	logger.Debug("[AskUserInline] Built question metadata",
		"toolCallID", toolCallID,
		"metadataLen", len(metadata),
		"hasQuestions", metaObj["questions"] != nil,
	)

	// Unattended: hand the question straight back to the model. No QuestionCreate,
	// so no questions row and nothing to wait on.
	//
	// The MODEL is the right resolver here — unlike an ask_question node's fixed
	// option list, an ask_user question is open-ended and the agent that raised it
	// already holds the context needed to settle it. So nothing is chosen on the
	// user's behalf; the agent is told there is no human, decides, and is required
	// to say what it decided and why, which puts the auto-resolution in the
	// transcript where forensics can read it.
	//
	// The tool is deliberately NOT withheld in unattended mode. Leaving it callable
	// is what makes "the charter is still provoking questions" measurable — a model
	// that cannot see the tool teaches you nothing about the prompt that made it
	// want to ask.
	if unattended {
		logger.Info("[Unattended] ask_user auto-resolved with no answer",
			"toolCallID", toolCallID,
			"stepID", stepID,
			"loopNodeID", loopNodeID,
			"loopIteration", loopIteration,
		)
		return map[string]interface{}{
			"tool_call_id": toolCallID,
			"content":      unattendedAskUserResponse(metadata),
		}
	}

	temporalWorkflowID := workflow.GetInfo(ctx).WorkflowExecution.ID

	// Async — the default: post the question and return at once
	// (askUserAsync). The rule is versioned per call (askUserIsAsync), so a
	// history recorded when a call without a flag blocked replays that wait.
	if !thread.resumeBlocking && askUserIsAsync(ctx, toolCallID, toolInput) {
		metaObj["async"] = true
		asyncMeta, _ := json.Marshal(metaObj)
		return askUserAsync(ctx, toolCallID, askUserQuestionInput{
			chatID: chatID, workflowID: workflowID, temporalWorkflowID: temporalWorkflowID, threadID: threadID,
			stepID: stepID, loopNodeID: loopNodeID, loopIteration: loopIteration, metadata: string(asyncMeta),
			task: task,
		}, logger)
	}

	// STEP 1: Call QuestionCreate activity
	createCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 3},
	})

	questionInput := map[string]interface{}{
		"chat_id":              chatID,
		"workflow_id":          workflowID,
		"temporal_workflow_id": temporalWorkflowID,
		"thread_id":            threadID,
		"step_id":              stepID,
		"loop_node_id":         loopNodeID,
		"loop_iteration":       loopIteration,
		"metadata":             metadata,
		"tool_call_id":         toolCallID,
	}

	var createOutput struct {
		QuestionID      string `json:"question_id"`
		AlreadyResolved bool   `json:"already_resolved"`
		ResponseData    string `json:"response_data"`
	}
	if err := workflow.ExecuteActivity(createCtx, "QuestionCreate", questionInput).Get(ctx, &createOutput); err != nil {
		logger.Error("[AskUser] QuestionCreate failed", "error", err, "toolCallID", toolCallID)
		return map[string]interface{}{
			"tool_call_id": toolCallID,
			"content":      fmt.Sprintf("ask_user failed: %v", err),
			"is_error":     true,
		}
	}

	// STEP 2: If already resolved (replay), return immediately
	if createOutput.AlreadyResolved {
		logger.Debug("[AskUser] Already resolved (replay)", "questionID", createOutput.QuestionID)
		return map[string]interface{}{
			"tool_call_id": toolCallID,
			"content":      formatAskUserResult("reply", createOutput.ResponseData, task),
		}
	}

	// STEP 3: Wait for an answer, new input for the thread, or timeout
	signalName := "signal.question." + createOutput.QuestionID
	signalCh := workflow.GetSignalChannel(ctx, signalName)
	timeoutCtx, cancelTimer := withScopedCancel(ctx)
	timeoutFuture := workflow.NewTimer(timeoutCtx, questionTimeout)

	selector := workflow.NewSelector(ctx)
	var action string
	var responseData string
	receiveAnswer := func(ch workflow.ReceiveChannel) {
		var signalData map[string]interface{}
		ch.Receive(ctx, &signalData)
		runSessionFrom(ctx).offerFromSignal(ctx, signalData)
		if a, ok := signalData["action"].(string); ok {
			action = a
		}
		if rd, ok := signalData["response_data"].(string); ok {
			responseData = rd
		}
	}

	selector.AddReceive(signalCh, func(ch workflow.ReceiveChannel, more bool) {
		receiveAnswer(ch)
		cancelTimer()
	})

	selector.AddFuture(timeoutFuture, func(f workflow.Future) {
		action = "timeout"
	})

	yieldCtx, stopYieldWatch := workflow.WithCancel(ctx)
	yieldCh := awaitAskUserYield(yieldCtx, createOutput.QuestionID, threadID, thread)
	var yield askUserYield
	selector.AddReceive(yieldCh, func(ch workflow.ReceiveChannel, more bool) {
		ch.Receive(ctx, &yield)
		cancelTimer()
	})

	// A handoff requested while this waits parks the spawn here, with the
	// question still pending; the successor reattaches to it. The wait goes
	// on meanwhile, and a wait that ends before the handoff unparks it.
	parkCtx, stopParkWatch := workflow.WithCancel(ctx)
	parked := awaitAskUserPark(parkCtx, createOutput.QuestionID, thread.park)

	selector.Select(ctx)
	stopYieldWatch()
	stopParkWatch()
	if *parked {
		thread.park.batch.unpark()
	}

	// An answer that landed in the same moment as the yield wins: the user
	// did answer, and the answer is what the model asked for.
	if yield != askUserYieldNone && signalCh.Len() > 0 {
		receiveAnswer(signalCh)
		yield = askUserYieldNone
	}

	// STEP 3b: The thread was given new input instead of an answer. Close the
	// question, so it stops reading as pending, and hand the model a result
	// that says what happened; its next call_llm reads the input.
	if yield != askUserYieldNone {
		return resolveYieldedAskUser(ctx, toolCallID, createOutput.QuestionID, yield, task, logger)
	}

	// STEP 4: On timeout, resolve in DB
	if action == "timeout" {
		var closed closedQuestion
		if err := workflow.ExecuteActivity(closeCardContext(ctx), "QuestionResolve", map[string]interface{}{
			"question_id":   createOutput.QuestionID,
			"response_data": "",
		}).Get(ctx, &closed); err != nil {
			logger.Warn("[AskUser] Failed to resolve question as timeout",
				"questionID", createOutput.QuestionID, "error", err)
		} else if closed.Answer != nil && takesSavedDecision(ctx) {
			return map[string]interface{}{
				"tool_call_id": toolCallID,
				"content":      formatAskUserResult("reply", *closed.Answer, task),
			}
		}
		content := "The user did not respond in time."
		if task {
			content = askUserTaskTimedOut
		}
		return map[string]interface{}{
			"tool_call_id": toolCallID,
			"content":      content,
		}
	}

	// Format and return the response as a tool result
	if action == "" {
		action = "reply"
	}
	return map[string]interface{}{
		"tool_call_id": toolCallID,
		"content":      formatAskUserResult(action, responseData, task),
	}
}

// formatAskUserResponse formats the question response data into a human-readable
// string for the LLM to consume as a tool result.
func formatAskUserResponse(action, responseData string) string {
	if action == "continue" && responseData == "" {
		return "The user continued without providing a specific answer."
	}
	if responseData == "" {
		return "The user replied via chat message. Check the conversation for their response."
	}

	// Try to parse structured answer
	var parsed struct {
		Answers []struct {
			Question string   `json:"question"`
			Selected []string `json:"selected"`
			Freetext string   `json:"freetext"`
		} `json:"answers"`
	}
	if err := json.Unmarshal([]byte(responseData), &parsed); err != nil || len(parsed.Answers) == 0 {
		// Not structured — return raw
		return responseData
	}

	// Format each Q&A pair
	var parts []string
	for _, a := range parsed.Answers {
		answer := strings.Join(a.Selected, ", ")
		if a.Freetext != "" {
			if answer != "" {
				answer += fmt.Sprintf(" (note: %s)", a.Freetext)
			} else {
				answer = fmt.Sprintf("(note: %s)", a.Freetext)
			}
		}
		parts = append(parts, fmt.Sprintf("Q: %s\nA: %s", a.Question, answer))
	}
	return strings.Join(parts, "\n\n")
}

// regularToolsResult holds the result of processing regular tools
type regularToolsResult struct {
	toolResults   []interface{}
	messageOutput map[string]interface{}
	grantedTools  []interface{}
}

// processRegularToolsFuture waits for and processes the regular tools future
func processRegularToolsFuture(ctx workflow.Context, future workflow.Future, logger log.Logger) (*regularToolsResult, error) {
	var result map[string]interface{}
	if err := future.Get(ctx, &result); err != nil {
		logger.Error("[ExecuteTools] Regular tools failed", "error", err)
		return nil, err
	}

	res := &regularToolsResult{}

	// Preserve the message field
	if msg, hasMsg := result["message"]; hasMsg {
		if msgMap, ok := msg.(map[string]interface{}); ok {
			res.messageOutput = msgMap
		}
	}

	// Extract tool_results array
	if toolResults, ok := result["tool_results"].([]interface{}); ok {
		res.toolResults = toolResults
	}
	if granted, ok := result["granted_tools"].([]interface{}); ok {
		res.grantedTools = granted
	}

	return res, nil
}

// buildFinalToolResult constructs the final combined tool result
func buildFinalToolResult(combinedResults []interface{}, messageOutput map[string]interface{}) map[string]interface{} {
	finalResult := map[string]interface{}{
		"tool_results": combinedResults,
	}

	// Include message field - either from ExecuteTools or create one for spawn-only results
	if messageOutput != nil {
		finalResult["message"] = messageOutput
	} else if len(combinedResults) > 0 {
		// Create a message output for spawn-only tool results
		finalResult["message"] = map[string]interface{}{
			"role": "tool",
			"text": "",
		}
	}

	return finalResult
}

// waitForStepCompletions waits for at least one step to complete using Selector
func waitForStepCompletions(ctx workflow.Context, runningSteps []*RunningStep) []*RunningStep {
	selector := workflow.NewSelector(ctx)
	var completed []*RunningStep

	// Add all running steps to selector
	for _, step := range runningSteps {
		s := step // Capture for closure
		selector.AddFuture(s.Future, func(f workflow.Future) {
			completed = append(completed, s)
		})
	}

	// Wait for at least one to complete
	selector.Select(ctx)

	return completed
}

// waitForAnyCompletion waits for either an activity step or an inline workflow to complete.
// Returns the completed activity steps and inline workflows.
// This enables unified waiting on both types of concurrent executions.
func waitForAnyCompletion(
	ctx workflow.Context,
	runningSteps []*RunningStep,
	runningInlineWorkflows []*RunningInlineWorkflow,
) ([]*RunningStep, []*RunningInlineWorkflow) {
	selector := workflow.NewSelector(ctx)
	var completedSteps []*RunningStep
	var completedInline []*RunningInlineWorkflow

	// Add activity futures to selector
	for _, step := range runningSteps {
		s := step // Capture for closure
		selector.AddFuture(s.Future, func(f workflow.Future) {
			completedSteps = append(completedSteps, s)
		})
	}

	// Add inline workflow channels to selector
	for _, iw := range runningInlineWorkflows {
		w := iw // Capture for closure
		selector.AddReceive(w.DoneCh, func(c workflow.ReceiveChannel, more bool) {
			completedInline = append(completedInline, w)
		})
	}

	// Wait for at least one to complete
	selector.Select(ctx)

	return completedSteps, completedInline
}

// workflowStatusOpts contains optional parameters for workflow status notifications
type workflowStatusOpts struct {
	// WorkflowSource is the run's db.RunWorkflowSource JSON, on "started"
	// (LoadedWorkflow.WorkflowSource).
	WorkflowSource      json.RawMessage
	Title               string
	ThreadTitle         string // Human-readable title for the thread (stored in threads table)
	SpawnedByToolCallID string
	SpawnedByNodeID     string // Node ID that spawned this child workflow
	// Origin is how the thread came to exist (db.ThreadOrigin*). Sent on the
	// status update so the live UI classifies a thread the same way a reload
	// does — before the execution tree is refetched, the stream is all it has.
	Origin        string
	LoopIteration *int64 // Iteration index when spawned by a loop node
	// Resumed marks a "started" notification that follows a self-pause resume
	// (as opposed to a workflow/spawn starting). The activity un-pauses the
	// chat's workflow rows chat-wide for it — a resume un-parks the ENTIRE
	// Temporal execution, not just the notifying (possibly nested) workflow.
	Resumed bool
	// Outcome is the run's verdict ("success" / "failure") as declared by the
	// terminal node the graph reached. Set only on the terminal notification.
	// Empty means the workflow declared no outcome and the stored value is left
	// alone — absence is not failure.
	Outcome string
	// OutcomeNode is the top-level node that declared a failure or skipped
	// Outcome.
	OutcomeNode string
	// RunStartedAtMs is when the run began (ChildWorkflowTracker.runStartedAtMs),
	// on a terminal notification: the status activity records the run's
	// duration from it, and on "completed" judges the run's outcome from the
	// node attempts since then when it has no RunID.
	RunStartedAtMs int64
	// RunID is the run's id (ChildWorkflowTracker.runID), on a "completed"
	// notification: the status activity judges the run's outcome from the
	// node attempts recorded under it.
	RunID string
	// Error is why the run failed, on a "failed" notification. It is what a
	// workflow-event trigger reports as the source run's error.
	Error string
	// LaunchRun marks a terminal notification of the chat's launch run
	// (IsLaunchRun), as opposed to a run a person's reply started.
	LaunchRun bool
	// PausedForMachine marks the "paused" notification of the daemon-offline
	// breaker, so the chat is resumed when its machine connects.
	PausedForMachine bool
}

// maxStatusErrorBytes bounds the error text a status notification carries; it
// lands in the activity's history event and in a trigger payload.
const maxStatusErrorBytes = 4096

// failureText is the error a failed run reports, bounded for history.
func failureText(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if len(text) > maxStatusErrorBytes {
		text = text[:maxStatusErrorBytes]
	}
	return text
}

// Terminal status delivery budget (workflowStatusActivityOptions). Variables
// so a test can shrink them.
var (
	// terminalStatusAttemptTimeout bounds one attempt: long enough for the
	// status transaction on a loaded database, short enough that a hung
	// connection is abandoned and retried.
	terminalStatusAttemptTimeout = 30 * time.Second
	// terminalStatusDeadline bounds every attempt together. Past it the run
	// ends without its status written, and the reconciler, which compares
	// every running row with Temporal, repairs the row on its next pass.
	terminalStatusDeadline = 10 * time.Minute
)

// isTerminalWorkflowStatus reports whether a WorkflowStatus notification
// ends its workflow row's run: the last status write it will ever get.
func isTerminalWorkflowStatus(status string) bool {
	switch status {
	case "completed", "failed", "cancelled":
		return true
	}
	return false
}

// workflowStatusActivityOptions is how hard a WorkflowStatus notification is
// tried.
//
// A terminal status is the run's last word on its row: nothing after it will
// ever write the row again, so a lost one leaves the chat reading as running
// over a run that has ended. It used to share the in-flight statuses' budget
// — 5s per attempt, three attempts, ~20s in all — and on a loaded database
// every attempt timed out and the run ended with its row still ACTIVE (e2e
// story 05). It is now retried until it lands, each attempt bounded and the
// whole bounded by terminalStatusDeadline, and the activity fails a terminal
// write it could not make instead of reporting success over it
// (WorkflowStatusActivity.Execute), so Temporal's retry carries it.
//
// The in-flight statuses (started, paused) keep the short budget: each is
// superseded by the next status the run writes, and a run should not wait
// on one.
//
// Changing these options is replay-safe: Temporal matches a replayed
// activity by type and id, not by its options.
func workflowStatusActivityOptions(status string) workflow.ActivityOptions {
	if isTerminalWorkflowStatus(status) {
		return workflow.ActivityOptions{
			StartToCloseTimeout:    terminalStatusAttemptTimeout,
			ScheduleToCloseTimeout: terminalStatusDeadline,
			RetryPolicy: &temporal.RetryPolicy{
				InitialInterval:    time.Second,
				BackoffCoefficient: 2.0,
				MaximumInterval:    30 * time.Second,
				// Unlimited: ScheduleToCloseTimeout is the bound.
				MaximumAttempts: 0,
			},
		}
	}
	return workflow.ActivityOptions{
		StartToCloseTimeout: time.Second * 5,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    5 * time.Second,
			MaximumAttempts:    3,
		},
	}
}

// Delivery budget of a "started" status that carries the run's workflow
// source (statusActivityOptions). Variables so a test can shrink them.
var (
	// startedSourceAttemptTimeout bounds one attempt: long enough for the
	// activity wrapper to hold the attempt through a database outage
	// (ActivityWrapper.awaitDatabase) and still return its retryable error.
	startedSourceAttemptTimeout = 2 * time.Minute
	// startedSourceDeadline bounds every attempt together. Past it the run
	// fails before any node runs (see DynamicWorkflow): it waits for the
	// database, and gives up only after this long.
	startedSourceDeadline = 10 * time.Minute
)

// statusActivityOptions is workflowStatusActivityOptions, with the one
// in-flight status that must not be lost to a short outage: the "started"
// that records the run's workflow source. It is the write that replaces the
// closure digest on the run's row, so the run waits for it, retried until it
// lands within startedSourceDeadline, instead of the three short attempts
// every other started status gets. No node runs meanwhile.
func statusActivityOptions(status string, opts *workflowStatusOpts) workflow.ActivityOptions {
	if status == "started" && opts != nil && len(opts.WorkflowSource) > 0 {
		return workflow.ActivityOptions{
			StartToCloseTimeout:    startedSourceAttemptTimeout,
			ScheduleToCloseTimeout: startedSourceDeadline,
			RetryPolicy: &temporal.RetryPolicy{
				InitialInterval:    time.Second,
				BackoffCoefficient: 2.0,
				MaximumInterval:    30 * time.Second,
				// Unlimited: ScheduleToCloseTimeout is the bound.
				MaximumAttempts: 0,
			},
		}
	}
	return workflowStatusActivityOptions(status)
}

// statusRanOutOfBudget reports whether a "started" status that carries the
// run's workflow source failed because its retries ran out, not because the
// write was refused for good. It is retried without a count, so the only way
// it stops is its deadline: the failure is then the last attempt's retryable
// error (the server's retry state is TIMEOUT), or a timeout of its own. A
// non-retryable failure, which is a verdict and not a lack of time, and a
// cancellation are not this: they keep what they always did.
func statusRanOutOfBudget(err error) bool {
	var activityErr *temporal.ActivityError
	if !errors.As(err, &activityErr) {
		return false
	}
	switch cause := errors.Unwrap(activityErr).(type) {
	case *temporal.ApplicationError:
		// A failure after the source was recorded says nothing about the
		// digest on the row, whatever its retry state.
		if isStatusAfterSource(cause) {
			return false
		}
		return !cause.NonRetryable()
	case *temporal.TimeoutError:
		return true
	}
	return false
}

// isStatusAfterSource reports whether err is a "started" status that failed
// after the run's workflow source was recorded (or with nothing to record it
// on), which says nothing about the digest on the row.
func isStatusAfterSource(err error) bool {
	var app *temporal.ApplicationError
	return errors.As(err, &app) && app.Type() == types.WorkflowStatusAfterSourceErrType
}

// isWorkflowSourceStale reports whether err is the status activity's refusal
// to let a run start over a closure digest it could not replace or clear.
func isWorkflowSourceStale(err error) bool {
	var app *temporal.ApplicationError
	return errors.As(err, &app) && app.Type() == types.WorkflowSourceStaleErrType
}

// notifyWorkflowStatus sends workflow status updates to chat_updates for UI notifications
// and tracks workflow hierarchy in the database.
// This is a fire-and-forget notification - errors are logged but don't fail the workflow;
// the returned error matters only to callers that persist an attention transition
// (the rest discard it with _ =). opts can include agent info for UI swim lanes and fork metadata for context inheritance
func notifyWorkflowStatus(ctx workflow.Context, chatID, workflowID, workflowName, status, parentWorkflowID, thread string, opts *workflowStatusOpts) error {
	logger := workflow.GetLogger(ctx)

	// If the workflow context is cancelled (e.g., during cleanup after cancellation),
	// we need a disconnected context to execute the status notification activity.
	// A disconnected context is not affected by the parent workflow's cancellation.
	baseCtx := ctx
	if ctx.Err() != nil {
		// Create a disconnected context for cleanup activities
		baseCtx, _ = workflow.NewDisconnectedContext(ctx)
		logger.Debug("[Workflow Runtime] Using disconnected context for status notification",
			"status", status,
			"workflowID", workflowID)
	}

	activityCtx := workflow.WithActivityOptions(baseCtx, statusActivityOptions(status, opts))

	// Use map with correct JSON field names (snake_case) to avoid import cycle
	input := map[string]interface{}{
		"chat_id":            chatID,
		"workflow_id":        workflowID,
		"workflow_name":      workflowName,
		"status":             status,
		"parent_workflow_id": parentWorkflowID,
		"thread":             thread,
	}

	// Add optional fields if provided
	if opts != nil {
		if opts.Title != "" {
			input["title"] = opts.Title
		}
		if len(opts.WorkflowSource) > 0 {
			input["workflow_source"] = opts.WorkflowSource
		}
		if opts.ThreadTitle != "" {
			input["thread_title"] = opts.ThreadTitle
		}
		if opts.SpawnedByToolCallID != "" {
			input["spawned_by_tool_call_id"] = opts.SpawnedByToolCallID
		}
		if opts.SpawnedByNodeID != "" {
			input["spawned_by_node_id"] = opts.SpawnedByNodeID
		}
		if opts.Origin != "" {
			input["origin"] = opts.Origin
		}
		if opts.LoopIteration != nil {
			input["loop_iteration"] = *opts.LoopIteration
		}
		if opts.Resumed {
			input["resumed"] = true
		}
		if opts.Outcome != "" {
			input["outcome"] = opts.Outcome
		}
		if opts.OutcomeNode != "" {
			input["outcome_node"] = opts.OutcomeNode
		}
		if opts.RunStartedAtMs != 0 {
			input["run_started_at_ms"] = opts.RunStartedAtMs
		}
		if opts.RunID != "" {
			input["run_id"] = opts.RunID
		}
		if opts.Error != "" {
			input["error"] = opts.Error
		}
		if opts.LaunchRun {
			input["launch_run"] = true
		}
		if opts.PausedForMachine {
			input["paused_for_machine"] = true
		}
	}

	if update := attentionForStatus(ctx, chatID, status, opts); update != nil {
		input["attention"] = update
	}
	var result map[string]interface{}
	// Use baseCtx (which may be disconnected) for the Get() call as well
	err := workflow.ExecuteActivity(activityCtx, "WorkflowStatus", input).Get(baseCtx, &result)
	if err != nil && isTerminalWorkflowStatus(status) {
		// Retried for terminalStatusDeadline and still not written: the row
		// reads running over a run that is ending, until the reconciler's
		// next pass repairs it. Not a workflow failure — the run's work is
		// done — but nobody should have to notice it from a stuck chat.
		logger.Error("[Workflow Runtime] Terminal workflow status was not written; the reconciler will repair the row",
			"status", status,
			"workflowID", workflowID,
			"error", err)
	} else if err != nil {
		// Log error but don't fail workflow
		logger.Warn("[Workflow Runtime] Failed to notify workflow status",
			"status", status,
			"workflowID", workflowID,
			"error", err)
	} else {
		logger.Info("[Workflow Runtime] Notified workflow status",
			"status", status,
			"workflowID", workflowID)
	}
	return err
}

// notifyWorkflowCheckpoint persists the workflow's position checkpoint: the
// top-level node just entered and, for loop nodes, the loop iteration in
// flight. Written at cheap boundaries only (node entry / loop iteration), NOT
// per activity. Fire-and-forget: a failed checkpoint write must never fail the
// workflow — it only degrades a future resume to the fallback target.
func notifyWorkflowCheckpoint(ctx workflow.Context, chatID, workflowID, nodeID string, loopIteration int) {
	logger := workflow.GetLogger(ctx)

	activityOpts := workflow.ActivityOptions{
		StartToCloseTimeout: 5 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    5 * time.Second,
			MaximumAttempts:    2,
		},
	}

	input := types.WorkflowCheckpointInput{
		ChatID:        chatID,
		WorkflowID:    workflowID,
		NodeID:        nodeID,
		LoopIteration: int64(loopIteration),
		// The run's catalog rides its position: a restart from this
		// checkpoint loads the definitions the run started with
		// (ResumeInput.CatalogPin).
		CatalogPin: catalogPinFrom(ctx),
		// So does its AI-monitoring run id: a restart from here continues
		// the same run (ResumeInput.RunID).
		RunID: rootRunIDFrom(ctx),
	}

	var result map[string]interface{}
	if err := executeBookkeeping(ctx, activityOpts, "WorkflowCheckpoint", input).Get(ctx, &result); err != nil {
		logger.Warn("[Workflow Runtime] Failed to persist position checkpoint",
			"nodeID", nodeID,
			"loopIteration", loopIteration,
			"workflowID", workflowID,
			"error", err)
	}
}

// resolveResumeTarget resolves the node a resumed run should enter directly,
// bypassing graph entry (and any entry routers, whose re-classification of a
// resume message is exactly the bug this exists to fix). Resolution order:
//
//  1. The workflow's resume_node YAML override, when set and valid.
//  2. The node recorded in the position checkpoint (resume.NodeID), when it
//     still exists in the graph (the workflow may have changed since).
//  3. The workflow's main agent loop: the single top-level loop node, when
//     exactly one exists.
//  4. nil — fall back to normal graph entry (fresh start with thread history).
//
// Returns the target node and the loop iteration to re-enter at (only
// meaningful for loop targets; 0 when the target differs from the checkpoint
// node, since the recorded iteration belongs to the checkpoint node).
func resolveResumeTarget(wf *reliantv1.Workflow, resume *ResumeInput, logger log.Logger) (*reliantv1.Node, int) {
	if resume == nil || resume.RecoveryOnly {
		return nil, 0
	}

	// 1. Workflow-level YAML override.
	if rn := wf.GetResumeNode(); rn != "" {
		if node := model.FindNode(wf, rn); node != nil {
			iter := 0
			if resume.NodeID == rn {
				iter = resume.LoopIteration
			}
			return node, iter
		}
		logger.Warn("[Workflow Runtime] resume_node references unknown node, ignoring override",
			"resumeNode", rn)
	}

	// 2. Position checkpoint.
	if resume.NodeID != "" {
		if node := model.FindNode(wf, resume.NodeID); node != nil {
			return node, resume.LoopIteration
		}
		logger.Warn("[Workflow Runtime] Checkpoint node no longer exists in workflow, falling back",
			"checkpointNode", resume.NodeID)
	}

	// 3. Main agent loop heuristic: exactly one top-level loop node.
	var loops []*reliantv1.Node
	for _, n := range wf.GetNodes() {
		if n.GetType() == model.NodeTypeLoop {
			loops = append(loops, n)
		}
	}
	if len(loops) == 1 {
		return loops[0], 0
	}

	// 4. Graph start.
	return nil, 0
}

// toolCallStatusOpts carries the spawn-specific fields that only the workflow
// knows, for the durable tool_calls row the EmitToolCallStatus activity writes.
type toolCallStatusOpts struct {
	// ChildWorkflowID makes a spawn's completion a join from the tool call to
	// the workflow it started, instead of reconstructing the link by matching
	// strings later.
	ChildWorkflowID string
	// Input is the spawn tool's raw JSON arguments.
	Input string
}

// notifyToolCallStatus emits a tool call status update so the UI can show
// per-tool-call progress (e.g. spawn tool calls starting/completing independently),
// and — via the same activity — persists the durable tool_calls row.
// Keyed by the LLM tool-call id, which is what the UI looks status up by.
//
// The write goes through the activity rather than the repository because this
// is Temporal workflow code: a direct DB call here would be non-deterministic
// and break replay. The activity is the deterministic boundary.
//
// Fire-and-forget: errors are logged but don't fail the workflow.
func notifyToolCallStatus(ctx workflow.Context, chatID, toolCallID, toolName, status string, opts *toolCallStatusOpts) {
	logger := workflow.GetLogger(ctx)

	activityCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 5 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    5 * time.Second,
			MaximumAttempts:    2,
		},
	})

	input := map[string]interface{}{
		"chat_id":      chatID,
		"tool_call_id": toolCallID,
		"tool_name":    toolName,
		"status":       status,
	}
	if opts != nil {
		if opts.ChildWorkflowID != "" {
			input["child_workflow_id"] = opts.ChildWorkflowID
		}
		if opts.Input != "" {
			input["input"] = opts.Input
		}
	}

	var result map[string]interface{}
	err := workflow.ExecuteActivity(activityCtx, "EmitToolCallStatus", input).Get(ctx, &result)
	if err != nil {
		logger.Warn("[notifyToolCallStatus] Failed",
			"toolCallID", toolCallID, "status", status, "error", err)
	}
}

// notifyWorkflowError writes a workflow error to chat_updates for UI display.
// This is a fire-and-forget notification - errors are logged but don't fail the workflow.
//
// thread scopes the error to the thread that produced it. An error carrying no
// thread is chat-scoped, and the timeline has nothing to filter on — one
// "Paused: no machine is connected" from the main thread then rendered inside
// EVERY thread of the chat, including spawns that started hours later and had
// nothing to do with it.
func notifyWorkflowError(ctx workflow.Context, chatID, workflowID, workflowName, thread, errorType, errorMessage string) {
	logger := workflow.GetLogger(ctx)

	// Execute workflow error activity with short timeout
	activityCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Second * 5,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    5 * time.Second,
			MaximumAttempts:    3,
		},
	})

	// Use map with correct JSON field names (snake_case) to avoid import cycle
	input := map[string]interface{}{
		"chat_id":       chatID,
		"workflow_id":   workflowID,
		"workflow_name": workflowName,
		"error_type":    errorType,
		"error_message": errorMessage,
	}
	if thread != "" {
		input["thread"] = thread
	}

	var result map[string]interface{}
	err := workflow.ExecuteActivity(activityCtx, "WorkflowError", input).Get(ctx, &result)
	if err != nil {
		// Log error but don't fail workflow
		logger.Warn("[Workflow Runtime] Failed to notify workflow error",
			"errorType", errorType,
			"workflowID", workflowID,
			"error", err)
	} else {
		logger.Info("[Workflow Runtime] Notified workflow error",
			"errorType", errorType,
			"workflowID", workflowID)
	}
}

// handleWorkflowCompletion handles workflow completion, errors, and cancellation
// Note: Temporal is the source of truth for workflow execution state.
// The workflows table tracks parent-child hierarchy for debugging and tracing.
// The retErr parameter captures the workflow's return error (via named returns),
// allowing us to distinguish between successful completion and error returns.
//
// runOutcome is the ORTHOGONAL fact: the verdict the graph reached (the outcome
// declared by the terminal node it routed to). "The graph reached an end state"
// and "the work succeeded" are different questions, and collapsing them is how a
// run that failed every gate lane and routed to its `failed` node reported
// COMPLETED to every supervision surface. Status stays the lifecycle; the
// outcome rides alongside it.
//
// launchRun says whether this run is the chat's launch run (IsLaunchRun) or one
// a person's reply started; it rides on every terminal notification, because
// who is waiting on the run decides whether its finish notifies.
//
// lateWake runs last on a ROOT run's normal completion, after its "completed"
// bookkeeping; a non-nil error it returns (a continue-as-new for input that
// arrived after the run's last turn, see late_wake.go) is handed back for the
// workflow to return in place of completing. Nil disables it.
//
// Whatever non-nil error this returns is what the workflow returns: the
// late-wake continue-as-new, or the failure of a run a panic ended.
func handleWorkflowCompletion(ctx workflow.Context, workflowID, chatID, workflowName, parentWorkflowID, thread, forkedFromThread string, retErr error, runOutcome, runOutcomeNode string, launchRun bool, childTracker *ChildWorkflowTracker, lateWake func() error) error {
	logger := workflow.GetLogger(ctx)

	// Create a disconnected context that will survive cancellation
	// This allows us to run cleanup activities even when the workflow is cancelled
	cleanupCtx, _ := workflow.NewDisconnectedContext(ctx)

	// A panic in workflow code, recovered on this coroutine or on a node's
	// (recoveredPanic, executeRecovering) and handed in as retErr. Checked before
	// cancellation: the run ends FAILED in Temporal whatever else was in
	// flight, so the row must say failed too. The user is shown the panic,
	// and the run fails for good — retrying the task replays the same code
	// into the same panic, which is how a panicking run used to wedge.
	var panicErr *WorkflowPanicError
	if errors.As(retErr, &panicErr) {
		logger.Info("[Workflow Runtime] Failing the run on a recovered panic", "workflowID", workflowID, "error", retErr)
		finalizeOutstandingStreams(ctx, streamReasonAborted)
		terminalDrainDetachedSpawns(cleanupCtx, chatID, childTracker)
		runCleanupActivities(cleanupCtx, chatID, workflowID, workflowName, thread)
		notifyWorkflowPanic(cleanupCtx, chatID, workflowID, workflowName, thread, panicErr)
		_ = notifyWorkflowStatus(cleanupCtx, chatID, workflowID, workflowName, "failed", parentWorkflowID, thread,
			&workflowStatusOpts{Error: failureText(retErr), LaunchRun: launchRun, RunStartedAtMs: childTracker.startedAtMs()})
		return runFailureForPanic(retErr)
	}

	// Check if workflow was cancelled. A run whose user continued without its
	// machine ends itself cancelled, with nobody having cancelled it (see
	// errMachineWaitAbandoned); Temporal records that as CANCELED, so the row
	// must say cancelled too.
	if ctx.Err() != nil || isMachineWaitAbandoned(retErr) {
		logger.Info("[Workflow Runtime] Cancelled", "workflowID", workflowID)
		// Delta identity: finalize any outstanding message ids (aborted).
		// emitStreamFinalized detects the cancelled ctx and switches to a
		// disconnected context itself; ids only exist post-GetVersion-gate.
		finalizeOutstandingStreams(ctx, streamReasonAborted)
		// Spec §6.7: the wait node/loop-lifetime rule only handles the NORMAL
		// exit; an abnormal termination never reaches it, so any detached
		// spawn still in flight is drained here instead.
		terminalDrainDetachedSpawns(cleanupCtx, chatID, childTracker)
		// Run cleanup activities (cancel pending approvals, etc.)
		runCleanupActivities(cleanupCtx, chatID, workflowID, workflowName, thread)
		// Notify UI that workflow was cancelled and update workflow record
		if err := notifyWorkflowStatus(cleanupCtx, chatID, workflowID, workflowName, "cancelled", parentWorkflowID, thread,
			&workflowStatusOpts{LaunchRun: launchRun, RunStartedAtMs: childTracker.startedAtMs()}); err != nil && attentionHandoff(ctx) != nil {
			// The same backstop as normal completion's, below. The exhausted
			// write rolled back this run's action_required and its cancelled
			// lifecycle together. Ended CANCELED, the reconciler would repair
			// the row to Cancelled, which the legacy failure projection does
			// not count, and a key-only observer opened no incident and holds
			// no lease to expire: the attention this policy promises would be
			// lost for good. Ended FAILED, the reconciler repairs the row to
			// Failed and the legacy projection shows the unfinished actor.
			return fmt.Errorf("persist workflow attention terminal status: %w", err)
		}
		return nil
	}

	// ContinueAsNew is not a termination: the execution is handing off to a
	// fresh one under the SAME workflow ID, which re-enters at the checkpoint
	// and keeps going. Treating it like an error here would be actively
	// destructive, not just cosmetic — it would mark the chat failed in the UI
	// while its replacement is starting, and runCleanupActivities would cancel
	// pending approvals and orphan tool calls that the continuation still
	// needs. Say nothing and let the successor report its own status.
	if isContinueAsNew(retErr) {
		logger.Info("[Workflow Runtime] Continuing as new, handing off to successor run",
			"workflowID", workflowID,
			"chatID", chatID,
			"historyLength", workflow.GetInfo(ctx).GetCurrentHistoryLength(),
		)
		return nil
	}

	// Check if the workflow returned an error
	if retErr != nil {
		logFailure(logger, retErr, "[Workflow Runtime] Failed with error", "workflowID", workflowID, "error", retErr)
		// Delta identity: finalize any outstanding message ids (aborted).
		finalizeOutstandingStreams(ctx, streamReasonAborted)
		terminalDrainDetachedSpawns(cleanupCtx, chatID, childTracker)
		// Run cleanup activities for failed workflows
		runCleanupActivities(cleanupCtx, chatID, workflowID, workflowName, thread)
		// Notify UI that workflow failed and update workflow record
		_ = notifyWorkflowStatus(cleanupCtx, chatID, workflowID, workflowName, "failed", parentWorkflowID, thread,
			&workflowStatusOpts{Error: failureText(retErr), LaunchRun: launchRun, RunStartedAtMs: childTracker.startedAtMs()})
		return nil
	}

	// Normal completion - don't run cleanup for successful completions
	// Cleanup should only run for cancelled/failed workflows to avoid race conditions
	//
	// "Ran to the end of the graph" is NOT "the work passed": a run that routed
	// to a failure-outcome terminal node arrives here with no error at all. Say
	// which one happened rather than logging success over both.
	switch runOutcome {
	case model.OutcomeFailure:
		logger.Info("[Workflow Runtime] Ran to completion with outcome FAILURE",
			"workflowID", workflowID)
	case model.OutcomeSkipped:
		// Not a failure: the run chose not to do its work this time.
		logger.Info("[Workflow Runtime] Ran to completion with outcome SKIPPED",
			"workflowID", workflowID, "node", runOutcomeNode)
	default:
		logger.Info("[Workflow Runtime] Completed successfully", "workflowID", workflowID, "outcome", runOutcome)
	}
	// Belt and braces (spec §6.7): a detached spawn can still be live here if
	// awaitLiveDetachedSpawns hit its ceiling and the loop exited normally
	// with the child still running. That is a normal, expected outcome for a
	// wedged child (not an error), and this run is about to end regardless —
	// so drain it the same way the abnormal paths do, rather than abandoning
	// it silently.
	terminalDrainDetachedSpawns(cleanupCtx, chatID, childTracker)
	// Only run cleanup for root workflows (not child workflows) to avoid cleaning up parent workflows' tool calls
	if parentWorkflowID == "" {
		runCleanupActivities(cleanupCtx, chatID, workflowID, workflowName, thread)
	}
	// Notify UI that the workflow finished and update the workflow record. The
	// lifecycle status is "completed" — the Temporal execution really did finish
	// — and the verdict travels beside it so no surface has to guess.
	// A failure verdict names the node that declared it, so the status
	// activity can mark that node failed: its own activity succeeded, and
	// without the mark no diagnostic surface can say where the run ended.
	// A skip names its node too, so a reader can say where the run stood
	// down; nothing marks that node failed.
	outcomeNode := ""
	if runOutcome == model.OutcomeFailure || runOutcome == model.OutcomeSkipped {
		outcomeNode = runOutcomeNode
	}
	if err := notifyWorkflowStatus(cleanupCtx, chatID, workflowID, workflowName, "completed", parentWorkflowID, thread,
		&workflowStatusOpts{Outcome: runOutcome, OutcomeNode: outcomeNode, LaunchRun: launchRun, RunStartedAtMs: childTracker.startedAtMs(), RunID: childTracker.outcomeRunID()}); err != nil && attentionHandoff(ctx) != nil {
		// Exhausting durable terminal bookkeeping is a real execution error,
		// not a different verdict on the job. In particular, do not let the
		// reconciler convert an unwritten semantic failure into a successful
		// completed execution. Its existing failed-Temporal repair is the final
		// backstop if the status/receipt transaction never committed.
		return fmt.Errorf("persist workflow attention terminal status: %w", err)
	}

	// Last, so a wake that landed during the bookkeeping above counts too.
	// Child runs are never signalled — every wake addresses the chat's root
	// execution — so only a root run asks.
	if parentWorkflowID == "" && lateWake != nil {
		return lateWake()
	}
	return nil
}

// terminalDrainDetachedSpawns is spec §6.7's belt-and-braces: the loop-exit
// gate (awaitLiveDetachedSpawns) only runs on the NORMAL loop-exit path. An
// abnormal termination — workflow cancellation, panic, or an unrecovered
// error — unwinds straight to handleWorkflowCompletion without ever reaching
// it, so a detached spawn could otherwise be abandoned with its tool_calls
// row stuck at "backgrounded" forever: not a ghost `threads.status='running'`
// row exactly (the child thread genuinely is still running), but a parent
// tool call that will never resolve, which is the same class of problem
// cancelOrphanedToolCalls exists to repair for every other tool.
//
// This does NOT touch cancelOrphanedToolCalls' territory: that repair only
// fires for a tool_call with no result block that ISN'T still live per
// callIsStillLive (which already special-cases spawn's child_workflow_id).
// A detached spawn's tool_call already carries a result (the handle,
// written when it was dispatched) — cancelOrphanedToolCalls only orphans
// calls with NO result at all — so the two repairs never double-fire on the
// same row. This one instead moves the STATUS from backgrounded to
// cancelled, and best-effort notifies the child's own thread so a reload
// doesn't show it as silently still running.
func terminalDrainDetachedSpawns(ctx workflow.Context, chatID string, childTracker *ChildWorkflowTracker) {
	if childTracker == nil {
		return
	}
	live := childTracker.listLiveDetachedSpawns()
	if len(live) == 0 {
		return
	}
	logger := workflow.GetLogger(ctx)
	logger.Warn("[Workflow Runtime] Terminal drain: cancelling live detached spawns",
		"chatID", chatID,
		"count", len(live),
	)
	for _, rec := range live {
		notifyToolCallStatus(ctx, chatID, rec.ToolCallID, "spawn", "cancelled", &toolCallStatusOpts{})
		childTracker.completeDetachedSpawn(rec.ToolCallID, rec.ParentThread)
	}
}

// runCleanupActivities executes cleanup tasks such as cancelling pending approvals
// Only cleans up tool calls from the specified workflow/thread to avoid race conditions
func runCleanupActivities(ctx workflow.Context, chatID, workflowID, workflowName, thread string) {
	if leavesChatAsItWas(ctx, workflowName) {
		return
	}
	logger := workflow.GetLogger(ctx)

	// Execute cleanup activity with short timeout
	activityCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Second * 10,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    10 * time.Second,
			MaximumAttempts:    3,
		},
	})

	input := map[string]interface{}{
		"chat_id":     chatID,
		"workflow_id": workflowID,
		"thread":      thread,
	}

	var result map[string]interface{}
	err := workflow.ExecuteActivity(activityCtx, "Cleanup", input).Get(ctx, &result)
	if err != nil {
		// Log error but don't fail workflow - cleanup is best-effort
		logger.Warn("[Workflow Runtime] Failed to run cleanup activities",
			"chatID", chatID,
			"workflowID", workflowID,
			"thread", thread,
			"error", err)
	} else {
		logger.Info("[Workflow Runtime] Cleanup completed",
			"chatID", chatID,
			"workflowID", workflowID,
			"thread", thread)
	}
}

// Helper functions to extract state from inputs with defaults
func getBoolInput(inputs map[string]interface{}, key string, defaultVal bool) bool {
	if val, ok := inputs[key]; ok {
		if boolVal, ok := val.(bool); ok {
			return boolVal
		}
	}
	return defaultVal
}

func getStringInput(inputs map[string]interface{}, key string, defaultVal string) string {
	if val, ok := inputs[key]; ok {
		if strVal, ok := val.(string); ok {
			return strVal
		}
	}
	return defaultVal
}

// humanizeRetryError extracts a clean, actionable error message from a retry exhaustion error.
func humanizeRetryError(stepID string, err error) string {
	errStr := err.Error()
	// Matched without Temporal's frames: their event ids and worker identity
	// (a pid, a host name) can hold a "403" or "dns" that says nothing.
	lower := strings.ToLower(cleanTemporalError(errStr))

	var hint string
	switch {
	case writeCutOffSummary(errStr) != "":
		hint = writeCutOffSummary(errStr)
	case isFirstTokenTimeout(lower):
		hint = firstTokenTimeoutSummary
	case dbconn.UnavailableText(lower):
		// Before the network patterns: the database's own "connection refused"
		// says nothing about the user's connection.
		hint = strings.TrimSuffix(databaseUnavailableSummary, retryingSuffix)
	case strings.Contains(lower, "no such host") || strings.Contains(lower, "dns"):
		hint = "DNS resolution failed — check your internet connection and DNS settings"
	case strings.Contains(lower, "429") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "too many requests"):
		hint = "Rate limited by API provider — wait a few minutes before retrying"
	case strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline exceeded"):
		hint = "Request timed out — the API may be experiencing high load"
	case strings.Contains(lower, "connection refused") || strings.Contains(lower, "connection reset"):
		hint = "Connection failed — check your internet connection"
	case strings.Contains(lower, "unauthorized") || strings.Contains(lower, "forbidden") || strings.Contains(lower, "401") || strings.Contains(lower, "403"):
		hint = "Authentication failed — check your API key in Settings"
	default:
		// No recognized pattern, so the raw error is the best hint available —
		// but strip Temporal's event bookkeeping before showing it to a user.
		hint = cleanTemporalError(errStr)
	}

	return fmt.Sprintf("Step '%s' failed: %s. Workflow paused — send a message to retry.", stepID, hint)
}

// getMapKeys returns the keys from a map for logging
func getMapKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// preflightAfterStartedChangeID gates WHERE a run's preflight daemon check
// sits in its startup sequence (workflow.GetVersion).
//
// #641 moved the check from before the "started" WorkflowStatus notification
// to after it, so a run waiting for its machine has a running workflow row to
// surface WAITING_FOR_DAEMON on. It shipped without a gate and regenerated the
// replay fixtures, and on the 2026-10-09 deploy every in-flight run recorded
// with the old order (PreflightDaemonCheck as activity 11, WorkflowStatus as
// 17) failed its next workflow task with TMPRL1100 — chats 97654413 and
// 3f03dc31 retried it for hours. A history without this marker therefore runs
// the check first, as it was recorded; a run that records the marker runs it
// after "started".
//
// Histories recorded by #641's own build carry no marker either, so on replay
// they take the old order and do not match. That trade is deliberate: the
// alternative leaves every run older than #641 wedged, and a marker-less run
// that wedges is recovered by the reconciler. Pinned by the frozen fixture set
// replaytest/fixtures/frozen/2026-10-08-preflight-before-started.
const preflightAfterStartedChangeID = "preflight-after-started"

// preflightTarget is the machine a run targets, as the preflight and resume
// wake activities take it: the chat, and the daemon selector the run resolved
// (workflow level, else the session's daemon).
func preflightTarget(input WorkflowInput, execCtx *ExecutionContext) map[string]interface{} {
	target := map[string]interface{}{
		"chat_id": input.ChatID,
	}
	// Pass daemon selector if one was resolved at workflow level
	// The chat's pin stays marked as one (session), so the activities let it
	// yield to the chat's workspace owner as tool execution does.
	if execCtx.DaemonSelector != nil {
		sel := map[string]interface{}{
			"id":   execCtx.DaemonSelector.ID,
			"name": execCtx.DaemonSelector.Name,
			"type": execCtx.DaemonSelector.Type,
		}
		if execCtx.DaemonSelector.Session {
			sel["session"] = true
		}
		target["daemon_selector"] = sel
	}
	// Also check session daemon from inputs
	if sessionDaemonID, ok := input.Inputs["session_daemon_id"].(string); ok && sessionDaemonID != "" {
		if _, hasDaemonSelector := target["daemon_selector"]; !hasDaemonSelector {
			target["daemon_selector"] = map[string]interface{}{
				"id":      sessionDaemonID,
				"session": true,
			}
		}
	}
	return target
}

// sessionDaemonSelector is the chat's pin (session_daemon_id) as a selector
// marked as one, or nil when the run has none.
func sessionDaemonSelector(inputs map[string]interface{}) *DaemonSelectorValue {
	if sessionDaemonID, ok := inputs["session_daemon_id"].(string); ok && sessionDaemonID != "" {
		return &DaemonSelectorValue{ID: sessionDaemonID, Session: true}
	}
	return nil
}

// preflightDaemonCheck runs a daemon-requiring run's preflight: check the
// daemon, and if it exists but is still coming up, wait for it (bounded). Only
// a missing daemon, a refused wake or an exhausted budget fails the run. The
// returned error is DynamicWorkflow's to return. withoutMachine is
// waitForDaemon's.
func preflightDaemonCheck(ctx workflow.Context, input WorkflowInput, execCtx *ExecutionContext, workflowID, thread string) (withoutMachine bool, err error) {
	preflightInput := preflightTarget(input, execCtx)
	// A run continuing an earlier one wakes its machine the way any resuming
	// run does: its predecessor may have been held long enough for the
	// machine to sleep and its session token to expire.
	if input.Resume != nil {
		preflightInput["run_resume"] = true
	}

	withoutMachine, err = waitForDaemon(ctx, preflightInput)
	if err != nil {
		if temporal.IsCanceledError(err) {
			// Cancelled (CancelWorkflow): not a daemon failure, so no error card.
			return false, err
		}
		notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread, "daemon_unavailable", preflightFailureMessage(err))
		return false, fmt.Errorf("preflight daemon check failed: %w", err)
	}
	workflow.GetLogger(ctx).Debug("[Workflow Runtime] Preflight daemon check passed")
	return withoutMachine, nil
}

const (
	// preflightWaitSlice is how long the first PreflightDaemonCheck polls a
	// machine that is coming up (every 2s, inside the activity): a resume
	// usually attaches within it and is picked up within seconds. After it,
	// the run waits on a timer (waitForMachine).
	preflightWaitSlice = 60 * time.Second
	// preflightHeartbeatTimeout deliberately differs from
	// activityHeartbeatTimeout so resolveMaxAttempts does not treat the check
	// as a retried graph step. It must still leave room for several heartbeat
	// windows: the SDK heartbeats every min(0.8x this, the worker's 15s
	// throttle) = 15s, so 45s is three windows (20s left one).
	preflightHeartbeatTimeout = 45 * time.Second
	preflightSliceMargin      = 30 * time.Second

	// preflightMachineWaitCap is the safety net behind the machine's own
	// states: a run whose machine is still neither up, failed nor removed
	// after this long stops holding a workflow. Its message is not dropped —
	// the activity queues it for the machine (chats.queued_for_machine_at),
	// so a forgotten chat costs nothing and still gets its answer.
	preflightMachineWaitCap = 6 * time.Hour
	// machineRecheckFirst and machineRecheckMax bound the timer a waiting run
	// sleeps on between checks, doubling from one to the other. A machine
	// that connects signals the run (machinewait), so these only decide how
	// late it notices what sends no signal: a machine that failed or was
	// removed, or a connect whose signal was lost. machineRecheckMax stays
	// under the reconciler's progress-stall window (10m), so a waiting run's
	// history moves often enough never to read as stalled. Over the whole
	// cap that is ~75 checks, about a thousand history events.
	machineRecheckFirst = 30 * time.Second
	machineRecheckMax   = 5 * time.Minute
	// machineRecheckSlice is how long one recheck polls: long enough to ride
	// out the gap between a machine's connect signal and its attachment
	// lease landing, short enough that a recheck holds an activity slot
	// briefly.
	machineRecheckSlice = 15 * time.Second
)

// preflightFailureMessage is the text the daemon_unavailable card shows: the
// activity's own message, which is written for the user. err.Error() leads
// with Temporal's "activity error (type: …, scheduledEventID: …, identity: …):"
// wrapping, which buried it. The returned error keeps the full chain — resume
// resets to the activity it names.
func preflightFailureMessage(err error) string {
	var appErr *temporal.ApplicationError
	if errors.As(err, &appErr) && appErr.Message() != "" {
		return appErr.Message()
	}
	return err.Error()
}

// waitForDaemon runs PreflightDaemonCheck, and while it reports the machine
// still coming up, waits for it (waitForMachine). The ready path is a single
// activity. Every way the wait ends badly is the activity's own error (it must
// stay an activity error: resume resets to the decision that scheduled the
// failing activity).
//
// The wait needs no version gate. It used to poll in 60s slices with a 2s
// timer between them and give up after 10 minutes, which a cold start with an
// image pull — or a crash-looping machine the controller later rolls — could
// outlast, leaving the message unsent. It now sleeps on a longer timer between
// shorter checks, bounded by the machine's own states and a cap of hours; but
// a slice-and-timer is still an activity then a timer, and Temporal matches a
// replayed timer by its id, not its duration, and an activity by its type, not
// its input. So a run recorded by the old loop replays through this one
// command for command, and simply keeps waiting longer — which the frozen
// fixture set replaytest/fixtures/frozen/2026-10-10-machine-wait-ten-minute-budget
// (recorded by the old loop) pins.
//
// withoutMachine is true when the run was paused to the end of the wait and
// goes on without its machine.
func waitForDaemon(ctx workflow.Context, preflightInput map[string]interface{}) (withoutMachine bool, err error) {
	actCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: preflightWaitSlice + preflightSliceMargin,
		HeartbeatTimeout:    preflightHeartbeatTimeout,
		RetryPolicy:         preflightRetryPolicy(),
	})
	waitStart := workflow.Now(ctx)
	in := preflightSliceInput(ctx, preflightInput, preflightWaitSlice, preflightMachineWaitCap, false)
	var result map[string]interface{}
	if err := workflow.ExecuteActivity(actCtx, "PreflightDaemonCheck", in).Get(ctx, &result); err != nil {
		return false, err
	}
	if waiting, _ := result["waiting"].(bool); !waiting {
		return false, nil
	}
	return waitForMachine(ctx, actCtx, preflightInput, waitStart, result["failed_since"])
}

// preflightRetryPolicy is PreflightDaemonCheck's retry ladder: a few quick
// attempts, so one lost heartbeat (a worker restarting mid-slice) or a
// database blip does not fail the user's run (obs 5a36f26f). Every failure
// the check decides itself is non-retryable
// (handlers.PreflightDaemonCheckFailedErrType), so a missing machine, a
// refused wake or an exhausted wait still fails at once.
//
// No version gate: a retry policy is an attribute of the ScheduleActivityTask
// command, and replay matches an activity by its id and type, not its
// options. Every replay fixture that waits for a daemon was recorded with
// MaximumAttempts 1 and replays through this (TestReplayFixtures). An
// in-flight run picks the ladder up at its next check.
func preflightRetryPolicy() *temporal.RetryPolicy {
	return &temporal.RetryPolicy{
		InitialInterval:    2 * time.Second,
		BackoffCoefficient: 2.0,
		MaximumInterval:    10 * time.Second,
		MaximumAttempts:    preflightActivityMaxAttempts,
	}
}

// waitForMachine is the rest of a run's wait for a machine that is still
// coming up after the first slice. The run sleeps on a durable timer — no
// activity holds a worker slot meanwhile — until its machine signals
// (machinewait: one of the user's machines connected, or the user continued
// without it) or the timer comes due, then checks once.
//
// It ends when the check finds the machine attached (nil), when the check
// itself ends the wait — the machine was removed, or its failure to start has
// held (machinefailure), or the
// final check past preflightMachineWaitCap still finds it down; the activity
// queues the message for the machine and returns the reason — or when the
// user gives up on the machine, which ends the run cancelled.
//
// failedSince is the start of the machine's run of Failed reports as the last
// check returned it (nil: none), handed to the next check unread: a Failed
// report ends the wait only once it has held for machinefailure.Settle, which
// is longer than any one check, so the run of reports lives here, in the
// workflow, between them. It is an activity result read back from history,
// so replay sees the same value.
func waitForMachine(ctx, actCtx workflow.Context, preflightInput map[string]interface{}, waitStart time.Time, failedSince interface{}) (withoutMachine bool, err error) {
	signals := workflow.GetSignalChannel(ctx, machinewait.SignalName)
	recheck := machineRecheckFirst
	for {
		signaled, abandon, err := awaitMachineChange(ctx, signals, recheck)
		if err != nil {
			return false, err
		}
		if abandon {
			workflow.GetLogger(ctx).Info("[Workflow Runtime] Machine wait ended: the user continued without the machine")
			return false, errMachineWaitAbandoned()
		}

		// Past the cap this is the last check, and it polls a whole slice: a
		// run reset to this point long after it began (a resume) gets the same
		// grace a fresh wait does before it gives up again.
		final := workflow.Now(ctx).Sub(waitStart) >= preflightMachineWaitCap
		slice := machineRecheckSlice
		if final {
			slice = preflightWaitSlice
		}
		in := preflightSliceInput(ctx, preflightInput, slice, preflightMachineWaitCap, final)
		if failedSince != nil {
			in["failed_since"] = failedSince
		}
		var result map[string]interface{}
		if err := workflow.ExecuteActivity(actCtx, "PreflightDaemonCheck", in).Get(ctx, &result); err != nil {
			return false, err
		}
		if waiting, _ := result["waiting"].(bool); !waiting {
			withoutMachine, _ = result["without_machine"].(bool)
			return withoutMachine, nil
		}
		failedSince = result["failed_since"]
		// A connect that was not this run's machine (another of the user's)
		// is no reason to look less often; only a quiet interval backs off.
		if !signaled {
			recheck = min(recheck*2, machineRecheckMax)
		}
	}
}

// errMachineWaitAbandoned is how a run ends when its user continued without
// the machine it was waiting for: cancelled — a CanceledError returned from
// the workflow is recorded as CANCELED — with the reason as its detail, so
// handleWorkflowCompletion can tell it from any other error and record the
// run cancelled rather than failed. Nothing is resumed or delivered after it:
// the conversation continues in the no-machine branch.
func errMachineWaitAbandoned() error {
	return temporal.NewCanceledError(machinewait.ReasonContinuedWithoutMachine)
}

// isMachineWaitAbandoned reports whether err is errMachineWaitAbandoned's.
func isMachineWaitAbandoned(err error) bool {
	var canceled *temporal.CanceledError
	if !errors.As(err, &canceled) || !canceled.HasDetails() {
		return false
	}
	var reason string
	return canceled.Details(&reason) == nil && reason == machinewait.ReasonContinuedWithoutMachine
}

// awaitMachineChange blocks until the machine's signal arrives or recheck
// elapses. It reports whether a signal woke it and whether any signal received
// (a burst is drained and coalesced) asked to abandon the wait. A cancelled
// run returns the cancellation.
func awaitMachineChange(ctx workflow.Context, signals workflow.ReceiveChannel, recheck time.Duration) (signaled, abandon bool, err error) {
	timerCtx, cancelTimer := workflow.WithCancel(ctx)
	defer cancelTimer()
	timer := workflow.NewTimer(timerCtx, recheck)

	receive := func(s machinewait.Signal) {
		signaled = true
		abandon = abandon || s.Abandon
	}
	var timerErr error
	sel := workflow.NewSelector(ctx)
	sel.AddFuture(timer, func(f workflow.Future) { timerErr = f.Get(timerCtx, nil) })
	sel.AddReceive(signals, func(c workflow.ReceiveChannel, _ bool) {
		var s machinewait.Signal
		c.Receive(ctx, &s)
		receive(s)
	})
	sel.Select(ctx)
	for {
		var s machinewait.Signal
		if !signals.ReceiveAsync(&s) {
			break
		}
		receive(s)
	}

	if ctx.Err() != nil {
		if timerErr != nil {
			return false, false, timerErr
		}
		return false, false, temporal.NewCanceledError()
	}
	return signaled, abandon, nil
}

// preflightSliceInput is one PreflightDaemonCheck's input: the run's
// preflight input plus how long this execution may wait, the workflow's whole
// budget (for the terminal message), whether it is the last check, and the
// session the run holds now, which the check may have to wake the machine with.
func preflightSliceInput(ctx workflow.Context, preflightInput map[string]interface{}, slice, budget time.Duration, final bool) map[string]interface{} {
	in := make(map[string]interface{}, len(preflightInput)+4)
	for k, v := range preflightInput {
		in[k] = v
	}
	in["wait_seconds"] = int(slice / time.Second)
	in["wait_budget_seconds"] = int(budget / time.Second)
	in["final"] = final
	if session := runSessionFrom(ctx).held(); session != "" {
		in["user_jwt"] = session
	}
	return in
}

// rootCatalogPin is the catalog a run's root load reads: the one its
// execution context carries (a continue-as-new successor), else the one its
// interrupted predecessor's checkpoint recorded (a restart), else "" (a new
// run, which pins the current catalog).
func rootCatalogPin(input WorkflowInput) string {
	if input.ExecContext != nil && input.ExecContext.CatalogPin != "" {
		return input.ExecContext.CatalogPin
	}
	if input.Resume != nil {
		return input.Resume.CatalogPin
	}
	return ""
}
