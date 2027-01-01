// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

type SpawnAgentInfo struct {
	AgentID      string `json:"agent_id"`
	Title        string `json:"title,omitempty"`
	Preset       string `json:"preset,omitempty"`
	Status       string `json:"status"`
	ElapsedMs    int64  `json:"elapsed_ms"`
	LastActivity string `json:"last_activity,omitempty"`
	TurnCount    int    `json:"turn_count"`
	GatedOnAgent bool   `json:"gated,omitempty"`
	GateReason   string `json:"gate_reason,omitempty"`
	GateUnknown  bool   `json:"gate_unknown,omitempty"`
	// Declined is set when the model provider declined the agent's last turn:
	// it is completed, and did not do its work.
	Declined bool `json:"declined,omitempty"`
	// WaitingUntil is set while the agent is parked until a provider's usage
	// limit resets (RFC 3339 UTC): it is waiting, not failed, and retries by
	// itself. WaitingFor names the provider when known.
	WaitingUntil string `json:"waiting_until,omitempty"`
	WaitingFor   string `json:"waiting_for,omitempty"`
	// WaitingProbing is true when the provider named no reset, so WaitingUntil
	// is only the agent's next probe.
	WaitingProbing bool `json:"waiting_probing,omitempty"`
	// InheritedFrom is the owning thread when this agent was inherited
	// through a branch rather than spawned by the caller. Read-only.
	InheritedFrom string `json:"inherited_from,omitempty"`
}

type SpawnStatusParams struct {
	// AgentID selects a single agent to inspect and (optionally) wait on. If
	// omitted, this lists ALL of the caller's own sub-agents.
	AgentID string `json:"agent_id,omitempty" jsonschema:"description=The agent_id (thread id) of a sub-agent you spawned. An unambiguous prefix of at least 4 characters is accepted. Omit to list your sub-agents."`
	// Status narrows a listing (no agent_id): "running" lists only live
	// agents, "finished" only the rest. Empty lists both, running first.
	Status string `json:"status,omitempty" jsonschema:"enum=running,enum=finished,description=Listing only: 'running' lists only agents still working and 'finished' only the ones that stopped. Omit for both (running first)."`
	// Wait blocks until agent_id reaches a terminal state, or the timeout
	// budget elapses — mirrors shell_wait. Requires agent_id.
	Wait bool `json:"wait,omitempty" jsonschema:"description=Block until the agent reaches a terminal state (completed/failed/cancelled/expired). Requires agent_id. Ignored when listing all agents."`
	// TimeoutSeconds bounds THIS call, not the agent's total runtime.
	// Timing out is not an error — see shell_wait's TimeoutSeconds doc.
	TimeoutSeconds int `json:"timeout_seconds,omitempty" jsonschema:"description=Maximum seconds to block when wait is true (default: 1200, maximum: 1200). Timing out does NOT stop the agent — call again to keep waiting."`
}

type SpawnStatusResponseMetadata struct {
	// Populated in listing mode (no agent_id). Total/Running count the
	// caller's own children; Inherited* count those it can see read-only
	// because its chat was branched from their owner.
	TotalAgents            int `json:"total_agents,omitempty"`
	RunningAgents          int `json:"running_agents,omitempty"`
	InheritedAgents        int `json:"inherited_agents,omitempty"`
	InheritedRunningAgents int `json:"inherited_running_agents,omitempty"`

	// Populated in single-agent mode (agent_id set).
	AgentID   string `json:"agent_id,omitempty"`
	Status    string `json:"status,omitempty"`
	HasExited bool   `json:"has_exited,omitempty"`
	// WaitedMs is how long this call blocked when wait was requested.
	WaitedMs int64 `json:"waited_ms,omitempty"`
	// TimedOut reports that a wait's budget elapsed with the agent still
	// running. Distinct from an error: the agent is fine and the call can be
	// repeated.
	TimedOut bool `json:"timed_out,omitempty"`
	// StoppedEarly reports that a wait was cut short before its budget —
	// preempted by a message for the caller, or interrupted — with the agent
	// still running. Like TimedOut, not an error.
	StoppedEarly bool `json:"stopped_early,omitempty"`
}

type spawnStatusTool struct {
	repo      spawnStatusStore
	questions SpawnQuestions
	tree      SpawnTree
	backoff   providerBackoffReader
	threads   *threads.Service
}

const (
	SpawnStatusToolName = "spawn_status"

	// spawnStatusDefaultTimeout/MaxTimeout are shell_wait's budget, shared via
	// MaxBlockingToolWait so the two blocking waiters cannot drift apart:
	// toolexec.DefaultToolTimeout is derived from that constant with headroom,
	// so both tools return "still running, call again" before the executor
	// cancels them mid-flight.
	//
	// Waiting on an AGENT is the case that made 4 minutes wrong. A background
	// agent routinely works for tens of minutes, so a short budget turned a
	// single "wait for my child" into a string of polls that reported nothing
	// new each time.
	spawnStatusDefaultTimeout = MaxBlockingToolWait
	spawnStatusMaxTimeout     = MaxBlockingToolWait

	// spawnStatusPollInterval trades responsiveness against DB chatter. The
	// wait is server-side, so this costs no model round-trips: it is a loop
	// in one tool call, not one call per poll.
	spawnStatusPollInterval = 500 * time.Millisecond

	spawnStatusDescription = `Check on the sub-agents you (the calling thread) have spawned — list them all, or inspect and optionally wait on one.

WORKSPACE SCOPING:
- Only shows/waits on agents YOU spawned (your direct children), never a
  sibling's or another thread's sub-agents.
- Exception: if this chat was BRANCHED from a conversation that had already
  spawned agents, those are listed too, marked "Inherited … (read-only)". You
  can inspect them (agent_id without wait), but they still belong to the
  original conversation: their results are delivered there, and only it can
  wait on, message, or stop them.

TWO MODES:
1. LISTING (omit agent_id): returns the sub-agents you spawned — agent_id,
   title, preset, status, elapsed time, last activity time, turn count, and
   whether it appears gated on a question or approval (best-effort — this
   signal can be unavailable and is never a hard guarantee). Running agents
   come first, newest first, then the most recent finished ones; each agent
   is listed once however often it was resumed. status: "running" or
   "finished" narrows the list.
2. SINGLE AGENT (agent_id set): returns that agent's status and its LAST
   ASSISTANT MESSAGE — "is it done, and what did it say?" without cancelling
   it. An unambiguous prefix of the agent_id (at least 4 characters) works
   here and in spawn_send and spawn_stop.

WAITING:
Set wait: true with agent_id to block server-side until that agent reaches a
terminal state (completed/failed/cancelled/expired), instead of polling this
tool yourself. One call, no round-trips, no lost work — the same shape as
shell_wait.

TIMEOUTS ARE NOT FAILURES:
If the agent is still running when the budget elapses, this returns normally
with timed_out: true and the agent untouched. Call spawn_status again with
wait: true to keep waiting.

RETURNS EARLY WHEN A MESSAGE ARRIVES:
If a message arrives for you while you wait — from the user, your parent, or
ANY of your sub-agents finishing or reporting — the wait ends early so you can
read it; the message follows the result. The agent you were waiting on is NOT
stopped. Call spawn_status with wait: true again to keep waiting.

Use spawn_send to message an agent that is still running.`
)

// NewSpawnStatusTool builds the spawn_status tool.
func NewSpawnStatusTool(deps SpawnStatusDeps) Tool {
	return NewToolWrapper[SpawnStatusParams, ToolResponse](&spawnStatusTool{repo: deps.Store, questions: deps.Questions, tree: deps.Tree, backoff: deps.Backoff, threads: threads.New(threads.Deps{Repo: deps.Store})})
}

func (s *spawnStatusTool) Name() string {
	return SpawnStatusToolName
}

func (s *spawnStatusTool) Description() string {
	return spawnStatusDescription
}

func (s *spawnStatusTool) RequiresPermission(params SpawnStatusParams) (bool, error) {
	return false, nil
}

func (s *spawnStatusTool) Execute(rctx *rctx.ToolContext, params SpawnStatusParams) (ToolResponse, error) {
	if s.repo == nil || s.questions == nil || s.tree == nil {
		return NewTextErrorResponse("This tool requires a database connection and is not available in daemon-only mode"), nil
	}
	threadID := rctx.Thread
	if threadID == "" {
		return NewTextErrorResponse("Thread context required"), nil
	}

	if params.AgentID == "" {
		return s.listChildren(rctx, threadID, params.Status)
	}
	resolved, err := resolveSpawnAgentID(rctx, s.tree, threadID, params.AgentID)
	if err != nil {
		return NewTextErrorResponse(err.Error()), nil
	}
	params.AgentID = resolved
	return s.singleAgent(rctx, threadID, params)
}

// spawnStatusListFinishedLimit caps how many FINISHED agents one listing
// renders. Running agents are never capped: they are the ones a parent can
// still act on. An orchestrator with hundreds of children otherwise produced
// a listing the output budget cut off before it reached any recent agent.
const spawnStatusListFinishedLimit = 40

// listChildren returns the sub-agents the caller has spawned, with
// best-effort gating signals — running ones first, then the most recent
// finished ones — followed by any it INHERITED by being a branch of the
// conversation that spawned them, listed read-only.
func (s *spawnStatusTool) listChildren(rctx *rctx.ToolContext, threadID, statusFilter string) (ToolResponse, error) {
	statusFilter = strings.ToLower(strings.TrimSpace(statusFilter))
	switch statusFilter {
	case "", "running", "finished":
	default:
		return NewTextErrorResponse(fmt.Sprintf("status %q is not a listing filter: use \"running\", \"finished\", or omit it", statusFilter)), nil
	}
	children, err := s.tree.ListSpawnChildren(rctx.Context, threadID)
	if err != nil {
		return NewTextErrorResponse(fmt.Sprintf("Failed to list spawned agents: %v", err)), nil
	}
	children = latestSpawnPerAgent(children)
	// Inheritance is advisory context for a branch, never a reason to fail
	// the listing of the caller's own children.
	inherited, inhErr := s.tree.ListInheritedSpawnChildren(rctx.Context, threadID)
	if inhErr != nil {
		inherited = nil
	}
	if len(children) == 0 && len(inherited) == 0 {
		return NewTextResponse("No sub-agents spawned from this thread."), nil
	}

	now := time.Now()
	signalsByChat := map[string]*spawnSignals{}
	signalsFor := func(chatID string) *spawnSignals {
		if signals, ok := signalsByChat[chatID]; ok {
			return signals
		}
		signals := s.loadSignals(rctx, chatID)
		signalsByChat[chatID] = signals
		return signals
	}

	// Newest first within each group: ListSpawnChildren is in request order.
	var runningInfos, finishedInfos []SpawnAgentInfo
	for i := len(children) - 1; i >= 0; i-- {
		info, running := s.describeChild(rctx, children[i], signalsFor(rctx.ChatID), now)
		if running {
			runningInfos = append(runningInfos, info)
		} else {
			finishedInfos = append(finishedInfos, info)
		}
	}
	total := len(runningInfos) + len(finishedInfos)

	shown := make([]SpawnAgentInfo, 0, total)
	if statusFilter != "finished" {
		shown = append(shown, runningInfos...)
	}
	omitted := 0
	if statusFilter != "running" {
		visible := finishedInfos
		if len(visible) > spawnStatusListFinishedLimit {
			omitted = len(visible) - spawnStatusListFinishedLimit
			visible = visible[:spawnStatusListFinishedLimit]
		}
		shown = append(shown, visible...)
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "=== Sub-Agents (%d: %d running, %d finished) ===\n\n", total, len(runningInfos), len(finishedInfos))
	switch {
	case total == 0:
		sb.WriteString("None spawned from this thread.\n")
	case len(shown) == 0:
		fmt.Fprintf(&sb, "No %s sub-agents.\n", statusFilter)
	}
	writeSpawnAgentInfos(&sb, shown)
	if omitted > 0 {
		fmt.Fprintf(&sb, "\n---\n\n%d older finished agents are not shown. spawn_status(agent_id=...) still inspects any of them.\n", omitted)
	}

	metadata := SpawnStatusResponseMetadata{
		TotalAgents:   total,
		RunningAgents: len(runningInfos),
	}

	// Grouped by owning conversation, nearest first — the order
	// ListInheritedSpawnChildren returns them in.
	for start := 0; start < len(inherited); {
		end := start
		for end < len(inherited) && inherited[end].SourceThreadID == inherited[start].SourceThreadID {
			end++
		}
		group := inherited[start:end]
		groupInfos := make([]SpawnAgentInfo, 0, len(group))
		for _, child := range group {
			info, running := s.describeChild(rctx, &child.SpawnChild, signalsFor(child.SourceChatID), now)
			info.InheritedFrom = child.SourceThreadID
			if running {
				metadata.InheritedRunningAgents++
			}
			groupInfos = append(groupInfos, info)
		}
		metadata.InheritedAgents += len(groupInfos)

		fmt.Fprintf(&sb, "\n=== Inherited from %s (read-only, %d) ===\n\n", inheritedSourceLabel(group[0]), len(groupInfos))
		fmt.Fprintf(&sb,
			"This chat was branched from that conversation after it spawned these agents. They still belong to its thread %s: "+
				"their results are delivered there, not here, and only it can wait on, message, or stop them. "+
				"spawn_status(agent_id=...) without wait shows their progress and latest answer.\n\n",
			group[0].SourceThreadID)
		writeSpawnAgentInfos(&sb, groupInfos)
		start = end
	}

	return WithResponseMetadata(NewTextResponse(sb.String()), metadata), nil
}

// latestSpawnPerAgent keeps one entry per agent: the latest spawn call that
// names it. Resuming an agent (spawn with agent_id) is a new spawn call for
// the same thread, so without this an agent resumed twice was listed three
// times. Calls whose child has not landed yet (no thread) are kept as they
// are. Request order is preserved, by each agent's latest call.
func latestSpawnPerAgent(children []*core.SpawnChild) []*core.SpawnChild {
	latest := make(map[string]int, len(children))
	for i, child := range children {
		if child.ChildThreadID != nil {
			latest[*child.ChildThreadID] = i
		}
	}
	out := make([]*core.SpawnChild, 0, len(children))
	for i, child := range children {
		if child.ChildThreadID != nil && latest[*child.ChildThreadID] != i {
			continue
		}
		out = append(out, child)
	}
	return out
}

// spawnSignals is the best-effort per-chat context a listing decorates each
// agent with. Gating is keyed by chat, and an inherited agent lives in the
// conversation it was spawned in, not the caller's.
type spawnSignals struct {
	pendingQuestions        map[string]*db.Question
	pendingApprovalThreads  map[string]bool
	approvalSignalAvailable bool
	lastActivity            map[string]time.Time
	// usageWaits holds the threads parked on a provider usage limit.
	usageWaits map[string]core.ProviderBackoff
}

// loadSignals reads the gating and activity signals for one chat. Neither
// call failing (nor approvals.thread_id being NULL on a row) should block the
// listing — gating is advisory, not load-bearing.
func (s *spawnStatusTool) loadSignals(rctx *rctx.ToolContext, chatID string) *spawnSignals {
	signals := &spawnSignals{
		pendingApprovalThreads:  map[string]bool{},
		approvalSignalAvailable: true,
	}
	if questions, qErr := s.questions.PendingQuestionsByThread(rctx.Context, chatID); qErr == nil {
		signals.pendingQuestions = questions
	}
	if approvals, aErr := s.repo.ListPendingApprovalsByChat(rctx.Context, chatID); aErr == nil {
		for _, a := range approvals {
			if a.ThreadID != nil && *a.ThreadID != "" {
				signals.pendingApprovalThreads[*a.ThreadID] = true
			}
		}
	} else {
		signals.approvalSignalAvailable = false
	}
	if lastActivity, laErr := s.repo.LastThreadActivityByChat(rctx.Context, chatID); laErr == nil {
		signals.lastActivity = lastActivity
	}
	if s.backoff == nil {
		return signals
	}
	if backoffs, bErr := s.backoff.ProviderBackoffByChat(rctx.Context, chatID); bErr == nil {
		signals.usageWaits = map[string]core.ProviderBackoff{}
		for thread, b := range backoffs {
			if b.Waiting() && b.IsUsageLimit() {
				signals.usageWaits[thread] = b
			}
		}
	}
	return signals
}

// describeChild renders one spawn call as a listing entry, and reports
// whether the agent is still running.
func (s *spawnStatusTool) describeChild(rctx *rctx.ToolContext, child *core.SpawnChild, signals *spawnSignals, now time.Time) (SpawnAgentInfo, bool) {
	info := SpawnAgentInfo{
		Status: toolCallStatusLabel(child.ToolCallStatus),
	}

	preset, title := spawnInputPresetAndTitle(child.ToolInput)
	info.Preset = preset
	info.Title = title

	if child.ChildThreadID != nil {
		info.AgentID = *child.ChildThreadID
	}
	if child.ThreadTitle != nil && *child.ThreadTitle != "" {
		info.Title = *child.ThreadTitle
	}
	if info.AgentID == "" {
		// Child rows have not landed yet (dispatch race) — the tool
		// call itself is the only identifier available so far.
		info.AgentID = child.ToolCallID
		info.Status = "starting"
	}

	elapsedEnd := now
	if child.CompletedAt != nil {
		elapsedEnd = *child.CompletedAt
	} else if child.WorkflowCompleted != nil {
		elapsedEnd = *child.WorkflowCompleted
	}
	info.ElapsedMs = elapsedEnd.Sub(child.RequestedAt).Milliseconds()
	if info.ElapsedMs < 0 {
		info.ElapsedMs = 0
	}

	isRunning := child.WorkflowStatus != nil && child.WorkflowStatus.Live()
	if isRunning {
		if info.Status != "starting" {
			info.Status = "running"
		}
	} else if child.WorkflowStatus != nil {
		info.Status = child.WorkflowStatus.Label()
		info.Declined = declinedLastTurn(child)
	}

	if info.AgentID != "" {
		if last, ok := signals.lastActivity[info.AgentID]; ok {
			info.LastActivity = last.Format(time.RFC3339)
		}
		if count, cErr := s.repo.CountMessagesInThread(rctx.Context, info.AgentID); cErr == nil {
			info.TurnCount = count
		}
		if wait, ok := signals.usageWaits[info.AgentID]; ok && isRunning {
			info.Status = "waiting for usage limit"
			info.WaitingUntil = wait.ResumeAt.UTC().Format(time.RFC3339)
			info.WaitingFor = wait.Provider
			info.WaitingProbing = wait.Reason == core.ReasonUsageLimitProbe
		}
		if q, ok := signals.pendingQuestions[info.AgentID]; ok && q != nil {
			info.GatedOnAgent = true
			info.GateReason = "pending question"
		} else if signals.pendingApprovalThreads[info.AgentID] {
			info.GatedOnAgent = true
			info.GateReason = "pending approval"
		}
	}
	if !signals.approvalSignalAvailable {
		info.GateUnknown = true
	}
	return info, isRunning
}

func writeSpawnAgentInfos(sb *strings.Builder, infos []SpawnAgentInfo) {
	for i, info := range infos {
		if i > 0 {
			sb.WriteString("\n---\n\n")
		}
		fmt.Fprintf(sb, "agent_id: %s\n", info.AgentID)
		if info.Title != "" {
			fmt.Fprintf(sb, "Title: %s\n", info.Title)
		}
		if info.Preset != "" {
			fmt.Fprintf(sb, "Preset: %s\n", info.Preset)
		}
		fmt.Fprintf(sb, "Status: %s\n", info.Status)
		if info.Declined {
			fmt.Fprintf(sb, "Outcome: failure. %s\n", declinedAgentNote)
		}
		if info.WaitingUntil != "" {
			fmt.Fprintf(sb, "Waiting: %s\n", usageWaitSentence(info.WaitingFor, info.WaitingUntil, info.WaitingProbing))
		}
		fmt.Fprintf(sb, "Elapsed: %s\n", formatDuration(time.Duration(info.ElapsedMs)*time.Millisecond))
		if info.LastActivity != "" {
			fmt.Fprintf(sb, "Last activity: %s\n", info.LastActivity)
		}
		fmt.Fprintf(sb, "Turns: %d\n", info.TurnCount)
		if info.GatedOnAgent {
			fmt.Fprintf(sb, "Gated: %s\n", info.GateReason)
		} else if info.GateUnknown {
			sb.WriteString("Gated: unknown (gating signal unavailable)\n")
		}
	}
}

// singleAgent reports one agent's status and last assistant message, with an
// optional server-side wait for its thread to reach a terminal status.
func (s *spawnStatusTool) singleAgent(rctx *rctx.ToolContext, threadID string, params SpawnStatusParams) (ToolResponse, error) {
	// Verify ownership BEFORE committing to any wait — a wait on a
	// nonexistent or not-owned agent must fail fast, not park for the full
	// budget only to report "not found".
	//
	// An agent this chat inherited through a branch may be INSPECTED —
	// status and latest answer — but not waited on. Waiting is how an
	// orchestrator collects a result to act on, and the original
	// conversation, which still receives that result, is its one owner.
	var inherited *core.InheritedSpawnChild
	if err := verifyIsOwnChild(rctx, s.tree, threadID, params.AgentID); err != nil {
		inherited = findInheritedSpawnChild(rctx, s.tree, threadID, params.AgentID)
		if inherited == nil {
			return NewTextErrorResponse(err.Error()), nil
		}
		if params.Wait {
			return NewTextErrorResponse(inheritedSpawnRefusal("wait on", inherited, params.AgentID)), nil
		}
		resp, err := s.lastMessageSnapshot(rctx, params, 0)
		if err == nil && !resp.IsError {
			resp.Content = inheritedReadOnlyNote(inherited) + resp.Content
		}
		return resp, err
	}

	if params.Wait {
		return s.waitForTerminal(rctx, params)
	}
	return s.lastMessageSnapshot(rctx, params, 0)
}

// waitForTerminal polls the agent's thread status server-side until it goes
// terminal or the budget elapses. Modeled directly on shell_wait's loop.
func (s *spawnStatusTool) waitForTerminal(rctx *rctx.ToolContext, params SpawnStatusParams) (ToolResponse, error) {
	budget := spawnStatusDefaultTimeout
	if params.TimeoutSeconds > 0 {
		budget = time.Duration(params.TimeoutSeconds) * time.Second
		if budget > spawnStatusMaxTimeout {
			// Clamp rather than reject: the caller wants to wait longer, and
			// the right answer is to wait as long as one call allows and
			// tell them to call again — not to fail and make them guess a
			// number.
			budget = spawnStatusMaxTimeout
		}
	}

	start := time.Now()
	deadline := start.Add(budget)

	thread, err := s.repo.GetThread(rctx.Context, params.AgentID)
	if err != nil || thread == nil {
		// Completion can preempt the call during its very first read, not
		// just inside the polling loop. Retry only a cancelled read, never
		// an unrelated store failure that happens to coincide with it.
		if rctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			return s.stoppedEarly(rctx, nil, params, time.Since(start))
		}
		return NewTextErrorResponse(fmt.Sprintf("Agent %q could not be found.", params.AgentID)), nil
	}

	for {
		if core.ThreadStatusIsTerminal(thread.Status) {
			// The completion report itself can cancel the wait while reading
			// its answer, even if the status read beat it by a moment.
			checkCtx, cancel := context.WithTimeout(context.WithoutCancel(rctx.Context), stoppedEarlyCheckTimeout)
			defer cancel()
			return s.terminalResponse(rctx.WithContext(checkCtx), thread, params, time.Since(start))
		}

		if time.Now().After(deadline) {
			return s.stillRunningResponse(thread, time.Since(start))
		}

		// Honour cancellation of the surrounding tool call. Without this the
		// loop would keep polling the DB for a call nobody is waiting on.
		select {
		case <-rctx.Done():
			return s.stoppedEarly(rctx, thread, params, time.Since(start))
		case <-time.After(spawnStatusPollInterval):
		}

		refreshed, refreshErr := s.repo.GetThread(rctx.Context, params.AgentID)
		if refreshErr != nil || refreshed == nil {
			// A transient read failure is not a reason to abandon a wait
			// that may be nearly done; keep the last known state and retry.
			continue
		}
		thread = refreshed
	}
}

func (s *spawnStatusTool) terminalResponse(rctx *rctx.ToolContext, thread *db.Thread, params SpawnStatusParams, waited time.Duration) (ToolResponse, error) {
	resp, err := s.lastMessageSnapshot(rctx, params, waited.Milliseconds())
	if err != nil {
		return resp, err
	}
	prefix := fmt.Sprintf("Agent %s reached %s after %s.\n\n", thread.ID, core.ThreadStatusLabel(thread.Status), formatWaitDuration(waited))
	resp.Content = prefix + resp.Content
	return resp, nil
}

// stillRunningResponse is a SUCCESSFUL result, not an error: the agent is
// healthy and the only news is that it is not done yet. Returning an error
// here would train the model to treat a slow sub-agent as a failure.
func (s *spawnStatusTool) stillRunningResponse(thread *db.Thread, waited time.Duration) (ToolResponse, error) {
	output := fmt.Sprintf(
		"Agent %s is STILL RUNNING after %s — not an error, and it has not been stopped.\n\n"+
			"Call spawn_status(agent_id=%q, wait=true) again to keep waiting, or omit wait to peek at its progress so far.",
		thread.ID, formatWaitDuration(waited), thread.ID)

	metadata := SpawnStatusResponseMetadata{
		AgentID:   thread.ID,
		Status:    core.ThreadStatusLabel(thread.Status),
		HasExited: false,
		WaitedMs:  waited.Milliseconds(),
		TimedOut:  true,
	}
	return WithResponseMetadata(NewTextResponse(output), metadata), nil
}

// stoppedEarly answers a wait that was cut short — preempted by a message for
// the caller (ToolDefinition.Preemptable), or interrupted. It takes one last
// look first, and the look matters more here than anywhere: the agent being
// waited on finishing is ITSELF a message to the caller (its completion
// report), so the most common reason this wait is preempted is that it was
// about to succeed. Reporting "still running" then would be wrong, and would
// cost the caller a turn to find out otherwise.
//
// The look runs on a detached, bounded context, because the call's own context
// is the one that just died.
func (s *spawnStatusTool) stoppedEarly(rctx *rctx.ToolContext, thread *db.Thread, params SpawnStatusParams, waited time.Duration) (ToolResponse, error) {
	checkCtx, cancel := context.WithTimeout(context.WithoutCancel(rctx.Context), stoppedEarlyCheckTimeout)
	defer cancel()
	settle := rctx.WithContext(checkCtx)

	if latest, err := s.repo.GetThread(settle.Context, params.AgentID); err == nil && latest != nil {
		thread = latest
		if core.ThreadStatusIsTerminal(thread.Status) {
			return s.terminalResponse(settle, thread, params, waited)
		}
	}
	if thread == nil {
		// The initial read was cancelled and the bounded last look could not
		// establish that the agent exists. Do not invent a running state.
		return NewTextErrorResponse(fmt.Sprintf("Agent %q could not be found.", params.AgentID)), nil
	}

	output := fmt.Sprintf(
		"Stopped waiting on agent %s after %s. It is STILL RUNNING and has not been stopped.\n\n"+
			"Call spawn_status(agent_id=%q, wait=true) again to keep waiting, or omit wait to peek at its progress so far.",
		thread.ID, formatWaitDuration(waited), thread.ID)

	metadata := SpawnStatusResponseMetadata{
		AgentID:      thread.ID,
		Status:       core.ThreadStatusLabel(thread.Status),
		HasExited:    false,
		WaitedMs:     waited.Milliseconds(),
		StoppedEarly: true,
	}
	return WithResponseMetadata(NewTextResponse(output), metadata), nil
}

// lastMessageSnapshot returns an agent's status and its last assistant
// message — "is it done, and what did it say?" rather than a windowed
// transcript. Reuses threads.Service.LastAssistantMessage, the same
// extraction the FetchThreadResult workflow activity uses to hand a spawn's
// result back to its parent. waitedMs is folded into the metadata when this
// is called as part of a completed wait.
func (s *spawnStatusTool) lastMessageSnapshot(rctx *rctx.ToolContext, params SpawnStatusParams, waitedMs int64) (ToolResponse, error) {
	thread, err := s.repo.GetThread(rctx.Context, params.AgentID)
	if err != nil || thread == nil {
		return NewTextErrorResponse(fmt.Sprintf("Agent %q could not be found.", params.AgentID)), nil
	}
	metadata := SpawnStatusResponseMetadata{
		AgentID:   params.AgentID,
		Status:    core.ThreadStatusLabel(thread.Status),
		HasExited: core.ThreadStatusIsTerminal(thread.Status),
		WaitedMs:  waitedMs,
	}

	result, err := s.threads.LastAssistantMessage(rctx.Context, params.AgentID)
	if err != nil {
		return NewTextErrorResponse(fmt.Sprintf("Failed to read agent activity: %v", err)), nil
	}
	// A missing assistant message does not mean execution never started. Surface
	// the same persisted wait/activity signals as listing mode, including a
	// provider wait before the first model response.
	signals := s.loadSignals(rctx, thread.ChatID)
	var wait core.ProviderBackoff
	waiting := false
	if !metadata.HasExited {
		wait, waiting = signals.usageWaits[params.AgentID]
		if waiting {
			metadata.Status = "waiting for usage limit"
		}
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "=== %s: %s ===\n\n", params.AgentID, metadata.Status)
	if waiting {
		fmt.Fprintf(&sb, "Waiting: %s\n", usageWaitSentence(wait.Provider, wait.ResumeAt.UTC().Format(time.RFC3339), wait.Reason == core.ReasonUsageLimitProbe))
	}
	if last := signals.lastActivity[params.AgentID]; !last.IsZero() {
		fmt.Fprintf(&sb, "Last activity: %s\n", last.UTC().Format(time.RFC3339))
	}
	if q := signals.pendingQuestions[params.AgentID]; q != nil {
		sb.WriteString("Gated: pending question\n")
	} else if signals.pendingApprovalThreads[params.AgentID] {
		sb.WriteString("Gated: pending approval\n")
	}
	if metadata.HasExited && s.lastTurnDeclined(rctx, params.AgentID) {
		fmt.Fprintf(&sb, "Outcome: failure. %s\n", declinedAgentNote)
	}
	if !result.Found {
		sb.WriteString("No assistant message yet. This alone does not establish whether execution has started or is blocked.\n")
		return WithResponseMetadata(NewTextResponse(sb.String()), metadata), nil
	}
	sb.WriteString("\n")
	if result.Warning != "" {
		fmt.Fprintf(&sb, "[WORKFLOW_WARNING] %s\n\nLast response before warning:\n", result.Warning)
	}
	content := result.Content
	if content == "" {
		content = "(no text response)"
	}
	// An agent that is still at work has yet to answer; one that has exited
	// never will, and its last message is no answer.
	if metadata.HasExited && result.Unanswered {
		sb.WriteString("It ended without answering the input it was last given (" + unansweredNote + "):\n\n")
	}
	sb.WriteString(content)

	output := sb.String()
	if truncated := TruncateOutput(SpawnStatusToolName, output, true); truncated != output {
		output = truncated
	}
	// "failed" reads as final, and for a sub-agent it is not: one that
	// stopped on an error resumes where it stopped when it gets a message.
	if thread.Origin == core.ThreadOriginSpawn && thread.Status == core.ThreadStatusFailed {
		output += fmt.Sprintf("\n\n<system>Agent %s stopped on an error; it has not finished. "+
			"spawn_send(agent_id=%q, ...) or spawn(agent_id=%q, prompt=...) resumes it where it stopped.</system>",
			params.AgentID, params.AgentID, params.AgentID)
	}
	return WithResponseMetadata(NewTextResponse(output), metadata), nil
}

// declinedAgentNote is what a parent is told of an agent whose last turn the
// model provider declined, as its report said (handlers.refusedAgentReport).
const declinedAgentNote = "The model provider's safety system declined this agent's last turn, so it stopped without finishing. " +
	"Resuming it with the same history will probably be declined again: do not resume it, and do not send the same work again in other words."

// declinedLastTurn reports whether child ended because the model provider
// declined its last turn: the only end of an agent stored with a verdict
// (runtime.refusedOutcome).
func declinedLastTurn(child *core.SpawnChild) bool {
	return child.WorkflowStatus != nil && *child.WorkflowStatus == core.Completed() &&
		child.WorkflowOutcome != nil && *child.WorkflowOutcome == model.OutcomeFailure
}

// lastTurnDeclined is declinedLastTurn for the latest run of agentID, a
// sub-agent of the caller or one it inherited. Best-effort: false when it
// cannot be read.
func (s *spawnStatusTool) lastTurnDeclined(rctx *rctx.ToolContext, agentID string) bool {
	children, err := s.tree.ListSpawnChildren(rctx.Context, rctx.Thread)
	if err != nil {
		return false
	}
	for _, child := range latestSpawnPerAgent(children) {
		if child.ChildThreadID != nil && *child.ChildThreadID == agentID {
			return declinedLastTurn(child)
		}
	}
	inherited := findInheritedSpawnChild(rctx, s.tree, rctx.Thread, agentID)
	return inherited != nil && declinedLastTurn(&inherited.SpawnChild)
}

// verifyIsOwnChild confirms agentID names a spawn child of callerThreadID —
// tool_calls.thread_id is always the parent's, so a match here is proof of
// ownership, not just a plausible id.
func verifyIsOwnChild(rctx *rctx.ToolContext, repo spawnChildLister, callerThreadID, agentID string) error {
	if agentID == "" {
		return fmt.Errorf("agent_id is required")
	}
	children, err := repo.ListSpawnChildren(rctx.Context, callerThreadID)
	if err != nil {
		return fmt.Errorf("failed to verify agent ownership: %w", err)
	}
	for _, child := range children {
		if child.ChildThreadID != nil && *child.ChildThreadID == agentID {
			return nil
		}
	}
	return fmt.Errorf("agent_id %q is not a sub-agent spawned from this thread; use spawn_status (omit agent_id) to see your sub-agents", agentID)
}

// spawnInputPresetAndTitle extracts the preset and title the LLM originally
// requested from the spawn tool call's raw JSON input. Best-effort: malformed
// or absent input yields empty strings rather than an error, since a listing
// tool should degrade rather than fail on one bad row.
func spawnInputPresetAndTitle(raw []byte) (preset, title string) {
	if len(raw) == 0 {
		return "", ""
	}
	var input struct {
		Preset string `json:"preset"`
		Title  string `json:"title"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", ""
	}
	return input.Preset, input.Title
}

// toolCallStatusLabel renders core.ToolCallStatus for display.
func toolCallStatusLabel(status int32) string {
	switch status {
	case 1:
		return "pending"
	case 2:
		return "executing"
	case 3:
		return "completed"
	case 4:
		return "failed"
	case 5:
		return "cancelled"
	case 6:
		return "backgrounded"
	default:
		return "unknown"
	}
}

// The local workflowStatusIsLive/workflowStatusLabel helpers that used to live
// here are gone: db.WorkflowStatus.Live() and .Label() answer both questions,
// and a second copy of "which statuses count as still working" is exactly the
// kind of drift the shared predicate exists to prevent.

// usageWaitSentence tells a parent that a child is waiting out a provider's
// usage limit and will carry on by itself.
func usageWaitSentence(provider, until string, probing bool) string {
	who := "its provider's"
	if provider != "" {
		who = provider + "'s"
	}
	if probing {
		return fmt.Sprintf("held by %s usage limit (no reset time given; retries at %s). It is not failed and continues by itself.", who, until)
	}
	return fmt.Sprintf("held by %s usage limit until %s. It is not failed and continues by itself.", who, until)
}
