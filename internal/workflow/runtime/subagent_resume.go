// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/db/core"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// A sub-agent that stopped on a failure — its step's retries exhausted, a
// provider error, a usage limit — is stopped, not finished. Failing alone
// (subagent_failure.go) keeps one agent's trouble from pausing the whole run;
// it must not also make that trouble permanent. On 2026-10-13 (workflow
// 9fbaace8) a sub-agent hit Anthropic's 7-day usage limit, ended "failed", and
// every message to it afterwards was refused: a transient condition had
// killed the thread for good.
//
// So a message sent to a stopped sub-agent resumes it. Both senders — the
// user's SendAgentMessage and the parent's spawn_send — queue the message and
// ring the agent's doorbell (ThreadWakeSignalName). The run answers the
// doorbell of a stopped agent by relaunching it exactly as it relaunches a
// spawn carried across a continue-as-new: same tool call, same thread, same
// child workflow row, no new thread and no seed message; the thread's history
// is where it left off. Its first CallLLM drains the message. Its new outcome
// reaches its parent as any spawn's does, through the parent's mailbox.
//
// Truly finished agents stay finished: one that completed, and one the user
// stopped, are never recorded as stopped and never resumed.
//
// "Stopped" is a durable fact, not only this execution's memory. The record
// kept here (ChildWorkflowTracker.stoppedSpawns) lives as long as the
// execution that saw the agent stop, and a chat's execution rarely outlives
// the turn: the root's loop ends once its agent has answered, and the run
// completes. Without a durable answer every stopped agent was stranded the
// moment its parent's turn ended — the common case, since the parent's next
// turn is usually the one that reads the failure and replies — and so was
// every agent that stopped before the in-memory record existed (9fbaace8
// itself), and every one a fresh restart of a dead run forgot. So:
//
//   - A doorbell for a thread this execution has no record of asks the
//     database (LookupStoppedSubAgent → store.GetStoppedSpawnAgent): the
//     agent's thread and its latest spawn run both recorded failed. If so it
//     is resumed exactly as a remembered one is.
//   - A run that is ending does not start an agent nobody would wait on. A
//     doorbell rung for a stopped agent once the run is ending leaves it
//     stopped with the message unread, and the end-of-run check continues as
//     a successor that resumes it (stoppedAgentsAwaitingResume).
//   - A message to a stopped agent whose chat has no run at all starts one
//     (ChatService.SendAgentMessage): a successor of the chat's run that
//     resumes the agent before anything else (ResumeInput.ResumeStopped) and
//     whose root waits on it first, so the root's next turn is the one that
//     reads the agent's new outcome.

// resumeStoppedSubAgentChangeID versions every place a message now resumes,
// or retries, a sub-agent that would otherwise have ended (workflow.GetVersion):
// the wake that relaunches a stopped agent, the in-place retry of a failing
// step a message is waiting on, and the refusal to start a second loop on an
// agent that is already running. Histories recorded before it did none of
// these and must replay the same.
const resumeStoppedSubAgentChangeID = "message-resumes-stopped-subagent"

// resumeStoppingSubAgentChangeID versions resuming a sub-agent that was told to
// stop and has not stopped yet (awaitStoppingAgent). Histories recorded before
// it refused the resumption as "already running", let it past the concurrency
// caps, and ran a stopped agent's cancelled step again.
const resumeStoppingSubAgentChangeID = "resume-stopping-subagent"

// stoppingAgentWait is how long a resumption waits for the agent's stop to
// land. Its step is cancelled first, so what is left is its report and status.
const stoppingAgentWait = 30 * time.Second

// durableStoppedSubAgentChangeID versions what reads a stopped agent from
// durable state rather than this execution's memory: the database lookup a
// doorbell for an unknown thread now makes, leaving a stopped agent stopped
// while the run is ending, and the end-of-run continuation that resumes it.
// Histories recorded before it did none of these.
const durableStoppedSubAgentChangeID = "durable-stopped-subagent"

// LookupStoppedSubAgentActivityName reads whether a thread is a sub-agent that
// stopped on a failure (handlers.LookupStoppedSubAgentActivity).
const LookupStoppedSubAgentActivityName = "LookupStoppedSubAgent"

// resumeStoppedSubAgent resumes the sub-agent on thread if it stopped on a
// failure, and reports whether it did so synchronously. Called when its
// doorbell rings.
//
// An agent this execution saw stop is resumed at once. One it has no record
// of is looked up in the database off the caller's coroutine, and resumed when
// the lookup finds it stopped; that is reported as false, since nothing has
// been resumed yet.
func resumeStoppedSubAgent(ctx workflow.Context, thread string, deps stoppedSpawnResumeDeps) bool {
	if deps.childTracker.stoppedSpawnFor(thread) != nil {
		return resumeStoppedSpawn(ctx, thread, deps)
	}
	resumeStoppedSpawnFromDurableState(ctx, thread, deps)
	return false
}

// resumeStoppedSpawnFromDurableState looks thread up in durable state, off the
// caller's coroutine, and resumes it if it is a sub-agent that stopped on a
// failure. Nothing to do for the run's own thread, an agent that is running,
// one already being looked up, or one already found not to be stopped.
func resumeStoppedSpawnFromDurableState(ctx workflow.Context, thread string, deps stoppedSpawnResumeDeps) {
	tracker := deps.childTracker
	if !tracker.needsStoppedLookup(thread, deps.rootThread) {
		return
	}
	if workflow.GetVersion(ctx, durableStoppedSubAgentChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return
	}
	tracker.beginStoppedLookup(thread)
	workflow.Go(ctx, func(gCtx workflow.Context) {
		defer tracker.endStoppedLookup(thread)
		if !tracker.adoptStoppedSpawn(gCtx, lookupStoppedSpawn(gCtx, deps.chatID, thread)) {
			return
		}
		resumeStoppedSpawn(gCtx, thread, deps)
	})
}

// lookupStoppedSpawn reads thread's stopped sub-agent from durable state
// (LookupStoppedSubAgentActivityName) as its relaunch record. A record with no
// ToolCallID when thread is not one; nil when the read failed — the message
// stays queued, and the next doorbell asks again.
func lookupStoppedSpawn(ctx workflow.Context, chatID, thread string) *SpawnHandoff {
	lookupCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    10 * time.Second,
			MaximumAttempts:    3,
		},
	})
	var out struct {
		Agent *core.StoppedSpawnAgent `json:"agent,omitempty"`
	}
	err := workflow.ExecuteActivity(lookupCtx, LookupStoppedSubAgentActivityName, map[string]interface{}{
		"chat_id": chatID,
		"thread":  thread,
	}).Get(ctx, &out)
	if err != nil {
		workflow.GetLogger(ctx).Warn("[SpawnResume] Could not read whether a messaged thread is a stopped sub-agent; leaving its message queued",
			"thread", thread, "error", err)
		return nil
	}
	if out.Agent == nil || out.Agent.ToolCallID == "" || out.Agent.ParentThreadID == "" {
		return &SpawnHandoff{ChildThread: thread} // looked up: not a stopped sub-agent
	}
	h := stoppedSpawnHandoff(out.Agent)
	h.ChildThread = thread
	return &h
}

// needsStoppedLookup reports whether a doorbell for thread should ask the
// database whether it is a stopped sub-agent: this execution knows nothing of
// it — not the run's own thread, not running, not remembered as stopped, not
// already being looked up or found not to be one.
func (t *ChildWorkflowTracker) needsStoppedLookup(thread, rootThread string) bool {
	if t == nil || thread == "" || thread == rootThread {
		return false
	}
	return t.liveSpawnFor(thread) == nil && t.stoppedSpawnFor(thread) == nil &&
		!t.stoppedLookups[thread] && !t.notStopped[thread]
}

func (t *ChildWorkflowTracker) beginStoppedLookup(thread string) {
	if t.stoppedLookups == nil {
		t.stoppedLookups = make(map[string]bool)
	}
	t.stoppedLookups[thread] = true
}

func (t *ChildWorkflowTracker) endStoppedLookup(thread string) {
	delete(t.stoppedLookups, thread)
}

// stoppedLookupsInFlight reports whether any lookup has not answered yet.
func (t *ChildWorkflowTracker) stoppedLookupsInFlight() bool {
	return len(t.stoppedLookups) > 0
}

// adoptStoppedSpawn records what a lookup found, and reports whether the
// thread is now a stopped sub-agent this execution remembers. A lookup that
// failed (nil) records nothing, so the next doorbell asks again; one that found
// no stopped agent is remembered as such for this execution. What the
// execution learned of the thread while the lookup ran wins over it: an agent
// running again, or one it saw stop itself.
func (t *ChildWorkflowTracker) adoptStoppedSpawn(ctx workflow.Context, h *SpawnHandoff) bool {
	if h == nil {
		return false
	}
	thread := h.ChildThread
	if t.liveSpawnFor(thread) != nil {
		return false
	}
	if t.stoppedSpawnFor(thread) != nil {
		return true
	}
	if h.ToolCallID == "" {
		if t.notStopped == nil {
			t.notStopped = make(map[string]bool)
		}
		t.notStopped[thread] = true
		return false
	}
	t.seedStoppedSpawns(ctx, []SpawnHandoff{*h})
	return t.stoppedSpawnFor(thread) != nil
}

// stoppedAgentsAwaitingResume is the end-of-run half of "a message resumes a
// stopped agent": the stopped sub-agents a message is waiting for that this
// run will not resume, because it is ending. Called by the end-of-run check
// once the run's bookkeeping is done; a non-empty result continues the run as
// a successor that resumes them (stoppedAgentsSuccessorInput).
//
// Those are the threads woken since their last turn that are not the root's
// and not running: an agent left stopped because its doorbell rang while the
// run was ending (resumeStoppedSpawn), and any whose doorbell was only
// counted — absorbed at the very end, or rung while the agent was not yet
// known — which are looked up here. Sorted parents before children, so a
// successor resumes an issuing agent before the agents it issued.
func stoppedAgentsAwaitingResume(ctx workflow.Context, chatID, rootThread string, tracker *ChildWorkflowTracker) []SpawnHandoff {
	if tracker == nil {
		return nil
	}
	var candidates []string
	for thread := range tracker.threadWakes {
		if thread != rootThread && tracker.wakeSinceLastTurn(thread) && tracker.liveSpawnFor(thread) == nil {
			candidates = append(candidates, thread)
		}
	}
	if len(candidates) == 0 && !tracker.stoppedLookupsInFlight() {
		return nil
	}
	if workflow.GetVersion(ctx, durableStoppedSubAgentChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return nil
	}
	sort.Strings(candidates)
	// A lookup still in flight adopts what it finds; the run is ending, so
	// it does not resume it.
	_ = workflow.Await(ctx, func() bool { return !tracker.stoppedLookupsInFlight() })
	tracker.lateCandidateChecks++
	if tracker.providerVersion(ctx, "late-stopped-candidates", tracker.lateCandidateChecks) {
		// A whole-chat lookup may have discovered sibling wakes during the
		// await. Rebuild, rather than lose them when this run is ending.
		candidates = nil
		for thread := range tracker.threadWakes {
			if thread != rootThread && tracker.wakeSinceLastTurn(thread) && tracker.liveSpawnFor(thread) == nil {
				candidates = append(candidates, thread)
			}
		}
		sort.Strings(candidates)
	}

	var stopped []SpawnHandoff
	for _, thread := range candidates {
		if tracker.needsStoppedLookup(thread, rootThread) {
			tracker.adoptStoppedSpawn(ctx, lookupStoppedSpawn(ctx, chatID, thread))
		}
		if rec := tracker.stoppedSpawnFor(thread); rec != nil && !tracker.endsStoppedOnBudget(ctx, rec.handoff) {
			stopped = append(stopped, rec.handoff)
		}
	}
	sort.SliceStable(stopped, func(i, j int) bool { return stopped[i].SpawnDepth < stopped[j].SpawnDepth })

	// Only agents the successor can resume: it runs the root and what it
	// resumes, nothing else, so an agent whose parent is neither would be
	// refused there too (resumeStoppedSpawn) — a successor started for
	// nothing.
	resumable := map[string]bool{rootThread: true}
	var awaiting []SpawnHandoff
	for _, h := range stopped {
		if resumable[h.ParentThread] {
			resumable[h.ChildThread] = true
			awaiting = append(awaiting, h)
		}
	}
	return awaiting
}

// stoppedAgentsSuccessorInput is the run an ending run continues as for the
// stopped agents a message is waiting to resume: the same workflow, resumed
// rather than at graph entry, which resumes those agents before it enters its
// loop. Its root waits on them before its first turn — the turn that reads
// what they report — unless the root itself was woken too, in which case
// that wake gets its turn first. The other stopped agents, the load_tool
// grants and the per-thread params cross as a continue-as-new carries them, and
// with each stopped agent the budgets it set itself.
func stoppedAgentsSuccessorInput(input WorkflowInput, awaiting []SpawnHandoff, tracker *ChildWorkflowTracker, rootWoken bool) WorkflowInput {
	successor := lateWakeSuccessorInput(input)
	// It continues the same logical run, so the activation carry it read
	// crosses (a fresh late-wake run drops it).
	for _, k := range []string{wfcel.PreviousInputKey, CarryReadInputKey} {
		if v, ok := input.Inputs[k]; ok {
			successor.Inputs[k] = v
		}
	}
	if tracker.allUnreadWakesKeepIdentity() {
		// As in continueAsNewForLateWake: no person asked for this run.
		propagateActingIdentity(input.Inputs, successor.Inputs)
	}
	// ownerPresent says the owner is there for what the successor reads first:
	// the root's input, or a message to an agent it resumes.
	ownerPresent := input.ExecContext != nil && tracker.unreadOwnerWake(input.ExecContext.Thread)
	resuming := make(map[string]bool, len(awaiting))
	for _, h := range awaiting {
		resuming[h.ChildThread] = true
		ownerPresent = ownerPresent || tracker.unreadOwnerWake(h.ChildThread)
	}
	var remembered []SpawnHandoff
	for _, h := range tracker.stoppedSpawnHandoffs() {
		if !resuming[h.ChildThread] {
			remembered = append(remembered, h)
		}
	}
	if ownerPresent && IsUnattended(input.Inputs) {
		delete(successor.Inputs, InputKeyUnattended)
		awaiting, remembered = attendedHandoffs(awaiting), attendedHandoffs(remembered)
	}
	successor.Resume = &ResumeInput{
		AwaitSpawnsFirst:      !rootWoken,
		ResumeStopped:         tracker.withOwnBudgets(awaiting),
		StoppedSpawns:         tracker.withOwnBudgets(remembered),
		ToolGrants:            tracker.toolGrantsHandoff(),
		AmbientMemoryExcluded: tracker.ambientMemoryHandoff(),
		ThreadInputs:          tracker.threadInputOverridesHandoff(),
		RunStartedAtMs:        tracker.startedAtMs(),
		// Unlike a late wake's fresh run, this continues the interrupted
		// tree: it resumes the stopped agents and the parent's loop against
		// the catalog they started with, not one pushed while they were
		// stopped (rootCatalogPin).
		CatalogPin: rootCatalogPin(input),
	}
	return successor
}

// attendedHandoffs is handoffs without the unattended mark each agent got from
// the run that started it. The run that resumes them is attended, and a child
// that brings the mark keeps it (propagateUnattended).
func attendedHandoffs(handoffs []SpawnHandoff) []SpawnHandoff {
	attended := slices.Clone(handoffs)
	for i, h := range attended {
		if _, marked := h.ChildInputs[InputKeyUnattended]; marked {
			attended[i].ChildInputs = maps.Clone(h.ChildInputs)
			delete(attended[i].ChildInputs, InputKeyUnattended)
		}
	}
	return attended
}

// recordStoppedSpawn remembers the live spawn toolCallID as stopped on a
// failure. Called while it is still registered live, so its handoff — the
// relaunch recipe — is still there to keep. capacityStop says the failure is
// one capacity can fix, so a capacity wake resumes it (capacity_wake.go).
// lastFailure is the digest of the failure report its parent now has from it
// (SpawnHandoff.LastFailure), "" when none reached it.
func (t *ChildWorkflowTracker) recordStoppedSpawn(toolCallID string, capacityStop bool, lastFailure string) {
	rec := t.liveDetachedSpawns[toolCallID]
	if rec == nil || rec.ChildThread == "" {
		return
	}
	if t.stoppedSpawns == nil {
		t.stoppedSpawns = make(map[string]*detachedSpawnRecord)
	}
	stopped := *rec
	stopped.parked = false
	stopped.resumeArmed = false
	stopped.handoff.CapacityStop = capacityStop
	stopped.handoff.LastFailure = lastFailure
	t.stoppedSpawns[rec.ChildThread] = &stopped
}

// stoppedSpawnFor returns the stopped sub-agent on thread, or nil.
func (t *ChildWorkflowTracker) stoppedSpawnFor(thread string) *detachedSpawnRecord {
	if t == nil {
		return nil
	}
	return t.stoppedSpawns[thread]
}

// forgetStoppedSpawn drops thread's stopped record: it was resumed.
func (t *ChildWorkflowTracker) forgetStoppedSpawn(thread string) {
	if t == nil {
		return
	}
	delete(t.stoppedSpawns, thread)
	t.forgetLastThreadInputs(thread)
}

// forgetLastThreadInputs drops the inputs kept for a spawn that finished, or
// that is running again and holds live ones.
func (t *ChildWorkflowTracker) forgetLastThreadInputs(thread string) {
	if t == nil {
		return
	}
	delete(t.lastThreadInputs, thread)
}

// stoppedSpawnHandoffs snapshots the stopped sub-agents for a continue-as-new,
// sorted by thread so the continuation input is identical on replay.
func (t *ChildWorkflowTracker) stoppedSpawnHandoffs() []SpawnHandoff {
	if len(t.stoppedSpawns) == 0 {
		return nil
	}
	threads := make([]string, 0, len(t.stoppedSpawns))
	for thread := range t.stoppedSpawns {
		threads = append(threads, thread)
	}
	sort.Strings(threads)
	out := make([]SpawnHandoff, 0, len(threads))
	for _, thread := range threads {
		out = append(out, t.stoppedSpawns[thread].handoff)
	}
	return out
}

// seedStoppedSpawns restores the stopped sub-agents a predecessor carried, and
// the budgets they set themselves.
func (t *ChildWorkflowTracker) seedStoppedSpawns(ctx workflow.Context, handoffs []SpawnHandoff) {
	for _, h := range handoffs {
		if h.ToolCallID == "" || h.ChildThread == "" || h.ParentThread == "" {
			continue
		}
		if t.stoppedSpawns == nil {
			t.stoppedSpawns = make(map[string]*detachedSpawnRecord)
		}
		t.seedOwnBudgets(ctx, h)
		// From here the tracker counts them, and hands them on.
		h.OwnBudgets = nil
		t.stoppedSpawns[h.ChildThread] = &detachedSpawnRecord{
			ToolCallID:   h.ToolCallID,
			ParentThread: h.ParentThread,
			ChildThread:  h.ChildThread,
			handoff:      h,
		}
	}
}

// recordThreadInputOverride remembers params the user set on thread alone.
// Later updates win key by key.
func (t *ChildWorkflowTracker) recordThreadInputOverride(thread string, update map[string]interface{}) {
	if thread == "" || len(update) == 0 {
		return
	}
	if t.threadInputOverrides == nil {
		t.threadInputOverrides = make(map[string]map[string]interface{})
	}
	if t.threadInputOverrides[thread] == nil {
		t.threadInputOverrides[thread] = make(map[string]interface{}, len(update))
	}
	maps.Copy(t.threadInputOverrides[thread], update)
}

// applyThreadInputOverrides writes what the user set on thread over inputs,
// and marks those keys as the thread's own so a global update does not undo
// them. This is syncIterationInputs' rule for a thread that is rebuilt rather
// than re-dispatched in place: the run that follows uses what the user chose
// while it was stopped, not what it started with.
func (t *ChildWorkflowTracker) applyThreadInputOverrides(thread string, inputs map[string]interface{}, ownedKeys map[string]bool) {
	if t == nil || inputs == nil {
		return
	}
	for key, value := range t.threadInputOverrides[thread] {
		inputs[key] = value
		if ownedKeys != nil {
			ownedKeys[key] = true
		}
	}
}

// threadInputOverridesHandoff snapshots the per-thread overrides for a
// continue-as-new.
func (t *ChildWorkflowTracker) threadInputOverridesHandoff() map[string]map[string]interface{} {
	if len(t.threadInputOverrides) == 0 {
		return nil
	}
	out := make(map[string]map[string]interface{}, len(t.threadInputOverrides))
	for thread, overrides := range t.threadInputOverrides {
		out[thread] = maps.Clone(overrides)
	}
	return out
}

// seedThreadInputOverrides restores the per-thread overrides a predecessor
// carried.
func (t *ChildWorkflowTracker) seedThreadInputOverrides(overrides map[string]map[string]interface{}) {
	for thread, update := range overrides {
		t.recordThreadInputOverride(thread, update)
	}
}

// stoppedThreadInputs is what a stopped sub-agent will resume with: the inputs
// it stopped with, under what the user has changed since. Nil when thread is
// not a stopped sub-agent.
func (t *ChildWorkflowTracker) stoppedThreadInputs(thread string) map[string]interface{} {
	if t.stoppedSpawnFor(thread) == nil {
		return nil
	}
	inputs := maps.Clone(t.lastThreadInputs[thread])
	if inputs == nil {
		inputs = make(map[string]interface{})
	}
	t.applyThreadInputOverrides(thread, inputs, nil)
	return inputs
}

// stoppedSpawnResumeDeps is what resuming a stopped sub-agent needs from the
// execution that runs it.
type stoppedSpawnResumeDeps struct {
	// rootThread is the run's own thread: a parent that is always there to
	// read a report while the run is.
	rootThread          string
	chatID              string
	projectPath         string
	workflowInputs      map[string]interface{}
	childTracker        *ChildWorkflowTracker
	cancelledThreads    map[string]bool
	makeThreadPauseCtrl func(string) *PauseController
	makeThreadInterrupt func(string) *ThreadInterrupt
	// withinBudget leaves the agent stopped when its budget is used up, unless
	// someone other than the run's own agents wrote to it.
	withinBudget bool
}

// resumeStoppedSpawn resumes the sub-agent on thread if it stopped on a
// failure, and reports whether it did. Called when the agent's doorbell
// rings: something queued a message for it.
//
// It does not resume an agent whose parent has finished. The resumed agent's
// outcome is reported to that parent's mailbox and the parent's loop is what
// waits for it; with no parent left, the outcome would go nowhere and the
// agent would run unwatched.
//
// The resumed run reports under a fresh slot (SpawnHandoff.ReportID): its
// tool call's one terminal report slot already holds the failure it stopped
// with, and a second report there is dropped as a duplicate.
func resumeStoppedSpawn(ctx workflow.Context, thread string, deps stoppedSpawnResumeDeps) bool {
	tracker := deps.childTracker
	stopped := tracker.stoppedSpawnFor(thread)
	if stopped == nil || tracker.liveSpawnFor(thread) != nil || tracker.resumingThreads[thread] {
		return false
	}
	logger := workflow.GetLogger(ctx)
	h := stopped.handoff
	if h.ParentThread != deps.rootThread && tracker.liveSpawnFor(h.ParentThread) == nil {
		logger.Warn("[SpawnResume] Not resuming a stopped sub-agent: the parent it reports to has finished",
			"childThread", h.ChildThread,
			"parentThread", h.ParentThread,
			"toolCallID", h.ToolCallID,
		)
		return false
	}
	// Nothing waits on an agent started once the run is ending: its parent's
	// loop has exited, and the run would end with the agent mid-turn. It
	// stays stopped, its message unread, and the end-of-run check continues
	// as a successor that resumes it (stoppedAgentsAwaitingResume).
	if tracker.runEnding && workflow.GetVersion(ctx, durableStoppedSubAgentChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion {
		logger.Info("[SpawnResume] Run is ending; its successor resumes the stopped sub-agent this message is for",
			"childThread", h.ChildThread,
			"toolCallID", h.ToolCallID,
		)
		return false
	}
	if workflow.GetVersion(ctx, resumeStoppedSubAgentChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return false
	}
	if deps.withinBudget && tracker.budgetRefusesResume(ctx, h) {
		return false
	}

	tracker.reuseSpawnBudgets(ctx, h.ToolCallID)
	tracker.forgetStoppedSpawn(thread)
	delete(tracker.notStopped, thread)
	// The resumed run's first turn reads everything rung for it so far. Were
	// it to fail before taking that turn, those rings must not resume it
	// again — one message buys one resume.
	tracker.recordTurnStart(thread)
	// It stopped mid-work, so the assistant turn its history may end with was
	// cut off. With no new input (a capacity wake), its first turn continues
	// that turn instead of yielding it as the agent's answer.
	tracker.markResumeTurn(ctx, h.ChildThread)
	// A stop aimed at the run that failed does not carry over to the one a
	// message has just asked for. (A sub-agent the user stopped is cancelled,
	// not stopped on a failure, and is never resumed.)
	delete(deps.cancelledThreads, h.ChildThread)
	delete(deps.cancelledThreads, h.ToolCallID)

	h.Resumes++
	h.ReportID = fmt.Sprintf("%s#resume-%d", h.ToolCallID, h.Resumes)
	h.LoopIteration = 0
	h.AwaitSpawnsFirst = false
	h.Cancelled = false

	config := &spawnChildWorkflowConfig{
		toolCallID:      h.ToolCallID,
		childWorkflowID: h.ChildWorkflowID,
		childThread:     h.ChildThread,
		presetName:      h.Preset,
		title:           h.Title,
		isResumption:    true,
		reportID:        h.ReportID,
	}
	if config.childWorkflowID == "" {
		config.childWorkflowID = DeterministicWorkflowID(h.ParentWorkflowID, h.ToolCallID)
	}
	prep := prepareSpawnRelaunch(config, h, deps.chatID, deps.projectPath, deps.workflowInputs, deps.makeThreadPauseCtrl)
	prep.childExecContext.Telemetry = spawnRunTelemetry(ctx, config.childWorkflowID, h.ParentWorkflowID, prep.targetWorkflow, config.presetName)
	prep.childExecContext.CPUWeight = runCPUWeightFrom(ctx)
	prep.childExecContext.CPUTier = runCPUTierFrom(ctx)
	// Live from this moment, so a second doorbell finds it running, and its
	// parent's loop waits for its outcome.
	budget := tracker.spawnBudgetScope(h)
	tracker.registerDetachedSpawn(&detachedSpawnRecord{
		ToolCallID:   h.ToolCallID,
		ChatID:       deps.chatID,
		ParentThread: h.ParentThread,
		ChildThread:  h.ChildThread,
		handoff:      h,
		budget:       budget,
	})
	logger.Info("[SpawnResume] Resuming a sub-agent that stopped on a failure",
		"childThread", h.ChildThread,
		"parentThread", h.ParentThread,
		"toolCallID", h.ToolCallID,
		"reportID", h.ReportID,
	)

	// Off the caller's coroutine: the caller is the doorbell's receiver, and
	// every other thread's wakes queue behind it.
	workflow.Go(ctx, func(gCtx workflow.Context) {
		// The agent's own row and its thread go back to running — "started"
		// on a terminal thread revives it — and with the row, the agent's
		// spawn card, which reads it. The spawn TOOL CALL is not touched: it
		// ended, failed, and a call ends once (see notifySpawnTerminal).
		_ = notifyWorkflowStatus(gCtx, deps.chatID, config.childWorkflowID, prep.targetWorkflow, "started", h.ParentWorkflowID, h.ChildThread, &workflowStatusOpts{
			Title:               h.Preset,
			ThreadTitle:         prep.threadTitle,
			Origin:              model.ThreadOriginSpawn,
			SpawnedByToolCallID: h.ToolCallID,
		})
		startDetachedSpawn(withBudgetScope(gCtx, budget), config, deps.chatID, h.ParentWorkflowID, h.ParentThread, deps.projectPath, deps.workflowInputs,
			tracker, deps.makeThreadPauseCtrl, deps.makeThreadInterrupt, prep)
	})
	return true
}

// refuseResumingLiveAgent refuses spawn(agent_id=...) for an agent that is
// already running, or returns nil. One agent is one loop on one thread: a
// second loop would interleave two conversations in one history. A message
// can resume a stopped agent behind its parent's back, so a parent acting on
// the failure report it got earlier can ask for exactly that.
//
// An agent told to stop is not refused: its stop is made to land, and it is
// resumed (awaitStoppingAgent).
func refuseResumingLiveAgent(ctx workflow.Context, config *spawnChildWorkflowConfig, tracker *ChildWorkflowTracker, makeThreadInterrupt func(string) *ThreadInterrupt) *spawnInlineResult {
	if !config.isResumption {
		return nil
	}
	live := tracker.liveSpawnFor(config.childThread)
	if live == nil {
		return nil
	}
	if workflow.GetVersion(ctx, resumeStoppedSubAgentChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return nil
	}
	if tracker.toldToStop(live) && workflow.GetVersion(ctx, resumeStoppingSubAgentChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion {
		return awaitStoppingAgent(ctx, config, tracker, makeThreadInterrupt)
	}
	return &spawnInlineResult{
		ToolCallID: config.toolCallID,
		IsError:    true,
		Content: fmt.Sprintf(
			"Agent %q is already running (a message sent to it may have resumed it), so it cannot be resumed again. "+
				"Use spawn_send(agent_id=%q, ...) to give it new instructions, or spawn_status to check on it.",
			config.childThread, config.childThread),
	}
}

// awaitStoppingAgent makes the stop of config's agent land, so that it can be
// resumed: nil once its loop has ended, or a refusal when it has not in
// stoppingAgentWait.
//
// A stop is recorded at once, and spawn_status and spawn_send go by that
// record, but the loop observes it only at its next step boundary. An agent
// whose step hangs never gets there, so it was "already running" to spawn and
// "already finished" to spawn_send, and nothing could reach it. Its parent has
// asked for it to go on, so the step it is in is given up: cancelled as a
// message interrupt cancels it, and not run again (the executors' cancel
// handlers).
func awaitStoppingAgent(ctx workflow.Context, config *spawnChildWorkflowConfig, tracker *ChildWorkflowTracker, makeThreadInterrupt func(string) *ThreadInterrupt) *spawnInlineResult {
	resolveThreadInterrupt(makeThreadInterrupt, nil, config.childThread).Interrupt()
	stopped, err := workflow.AwaitWithTimeout(ctx, stoppingAgentWait, func() bool {
		return tracker.liveSpawnFor(config.childThread) == nil
	})
	if err == nil && stopped {
		return nil
	}
	return &spawnInlineResult{
		ToolCallID: config.toolCallID,
		IsError:    true,
		Content: fmt.Sprintf(
			"Agent %q was told to stop and has not stopped yet, so it cannot be resumed right now. Nothing was started. "+
				"Resume it again in a minute, or spawn a new agent for the rest of its work.",
			config.childThread),
	}
}

// stoppedMidStep reports whether a step that was just cancelled belongs to a
// thread that was told to stop: it ends the thread instead of being run again.
func stoppedMidStep(ctx workflow.Context, pauseCtrl *PauseController) bool {
	return pauseCtrl.IsCancelled() &&
		workflow.GetVersion(ctx, resumeStoppingSubAgentChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion
}

// retriesForUnreadMessage decides whether a sub-agent step that has just
// failed is re-dispatched in place instead of ending the agent: it is when a
// message reached the agent after its current turn began. No turn has read
// that message, and ending now would strand it behind a stopped agent — the
// sub-agent form of the rule late_wake.go applies to a run that is finishing.
// The retry is the turn the message is owed; when it fails too, the agent
// ends as it would have.
//
// It also shows the failure on the agent's thread, so the retry is not
// silent.
func retriesForUnreadMessage(ctx workflow.Context, tracker *ChildWorkflowTracker, exhaustion retryExhaustionError) bool {
	thread := exhaustion.Thread
	if tracker == nil || thread == "" || !tracker.wakeSinceLastTurn(thread) {
		return false
	}
	// On a used-up budget the run's own agents buy no further turn.
	if m, _ := firstUsedUp(budgetsOf(ctx), workflow.Now(ctx)); m != nil && tracker.unreadWakesFromOwnAgents(thread) && budgetHoldsForRestarts(ctx) {
		return false
	}
	if workflow.GetVersion(ctx, resumeStoppedSubAgentChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return false
	}
	// The retry reads everything rung so far; only a newer message earns
	// another.
	tracker.recordTurnStart(thread)

	exhaustion.Summary = oneLineError(exhaustion.Err) + ". Retrying to answer the message sent to this agent."
	errorCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 3,
		},
	})
	_ = workflow.ExecuteActivity(errorCtx, "WorkflowError", exhaustion.payload()).Get(ctx, nil)
	return true
}
