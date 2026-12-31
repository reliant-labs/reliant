// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/ptr"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/core"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/structpb"
)

// InlineLoopExecutor manages inline loop execution within the parent workflow.
// Instead of spawning child workflows for each iteration, it:
// - Loads the sub-workflow definition once
// - Executes sub-workflow nodes inline per iteration
// - Tracks iteration state for CEL evaluation (iter.*)
// - Shares the parent's thread path for message continuity
type InlineLoopExecutor struct {
	ctx            workflow.Context
	workflowID     string
	chatID         string
	workflowName   string
	workflowInputs map[string]interface{}
	nodeOutputs    map[string]interface{}
	childTracker   *ChildWorkflowTracker
	logger         log.Logger

	// Loop-specific state
	loopID               string
	loopStep             *core.TriggeredNode // The loop node with config to evaluate
	iteration            int
	subWorkflow          *reliantv1.Workflow
	subWorkflowSemantics *RuntimeSemantics         // Core semantics for nested nodes in subWorkflow
	invocationContract   *core.SubWorkflowContract // Core contract for this loop invocation

	// pendingToolBatch is the execute_tools batch a relaunched spawn parked
	// inside (a blocking ask_user wait); its first iteration re-enters it
	// rather than calling the LLM (ask_user_handoff.go).
	pendingToolBatch *PendingToolBatch

	// iterationOwnedKeys are the input keys the loop's args set for an inline
	// body in this iteration (syncIterationInputs leaves them alone).
	iterationOwnedKeys map[string]bool

	// prevIterOutputs holds the outputs from the previous loop iteration,
	// made available as outputs.* in CEL expressions for inner nodes.
	prevIterOutputs map[string]interface{}

	// heartbeatRestarts bounds how many fresh retry ladders each step may be
	// granted after losing one to heartbeat RPC failures. See
	// heartbeat_ladder.go.
	heartbeatRestarts ladderRestarts

	// resolvedItems holds the pre-evaluated items list for sequential loops
	// that specify an items expression. When set, iter.item is populated per iteration.
	resolvedItems []interface{}
	resolvedKeys  []string

	// threadTracker tracks threads for runtime thread mapping
	threadTracker *ThreadTracker

	// execContext is the unified execution context (thread, message, loop, parent).
	execContext *ExecutionContext

	// projectPath for loading presets in spawned workflows
	projectPath string

	// activityIDPrefix is prepended to all activity IDs to ensure uniqueness
	// when multiple inline workflows run in parallel. Set by parent executor.
	activityIDPrefix string

	// nodePathPrefix is the fully-qualified dotted path of the scope CONTAINING
	// this loop node, empty at the top level. The loop's own path is that
	// prefix plus loopID, and its body nodes hang off that — which is what
	// makes a node two levels down report "outer.inner_loop.node" rather than
	// only the outermost loop id.
	nodePathPrefix string

	// pauseCtrl bundles pause-checking and cancellable-context callbacks.
	pauseCtrl *PauseController

	// makeThreadPauseCtrl creates per-thread PauseControllers for pause-aware execution.
	// Propagated from the root workflow to support nested spawn tool calls.
	makeThreadPauseCtrl func(string) *PauseController

	// threadInterrupt observes interrupts for this loop's thread.
	threadInterrupt *ThreadInterrupt

	// makeThreadInterrupt creates per-thread interrupt handles for spawned/nested threads.
	makeThreadInterrupt func(string) *ThreadInterrupt

	// iterationCheckpoint, when set, is invoked at the start of each sequential
	// iteration with the iteration index. Set only for TOP-LEVEL loops by
	// DynamicWorkflow to persist the position checkpoint {loopID, iteration}
	// (resume-at-position support). Nested loops leave it nil.
	iterationCheckpoint func(iteration int)

	// startIteration, when > 0, makes the sequential loop begin at that
	// iteration instead of 0. Used in resume mode to re-enter an interrupted
	// loop at the checkpointed iteration so max-iteration guards keep counting
	// from where they were. Ignored by parallel loops.
	startIteration int

	// continueAsNewCheck, when set, is consulted at the top of each sequential
	// iteration (immediately after the position checkpoint, so the persisted
	// position and the continuation's resume target are the same {loopID,
	// iteration} pair). A non-nil return aborts the loop with that error,
	// which the caller recognizes as a ContinueAsNew request rather than a
	// failure. Set only by DynamicWorkflow, and only for top-level loops:
	// continuing as new ends the whole execution, so a nested loop must never
	// be able to trigger it.
	continueAsNewCheck func(iteration int) error

	// continueAsNewAwaitCheck is continueAsNewCheck for the moment the loop
	// is PARKED in awaitLiveDetachedSpawns: a thread waiting on its spawns
	// takes no iteration boundary, so without this the handoff could never
	// fire while it waits (chat 0e15fdba: no check ran for the whole wait).
	// Set alongside continueAsNewCheck, top-level loops only.
	continueAsNewAwaitCheck func(iteration int) error

	// awaitSpawnsFirst makes the first pass of a resumed loop wait on the
	// thread's (relaunched) background spawns before taking a turn: the
	// predecessor was parked there, not about to call the LLM.
	awaitSpawnsFirst bool

	// turnBaseline is the thread's detached-spawn counters as they stood
	// just before the current iteration ran — before its call_llm read the
	// mailbox. The loop-exit gate measures progress from here, not from the
	// moment it is reached; see awaitLiveDetachedSpawnsOrHandoff. Nil until
	// the first iteration, and consumed by the gate.
	turnBaseline *detachedSpawnBaseline

	// budget is the loop's own budget while it runs under one; budgetReached
	// and budgetMessage say which cap ended the loop (loop_budget.go).
	budget        *budgetMeter
	budgetReached string
	budgetMessage string
}

// detachedSpawnBaseline is a snapshot of a thread's monotonic "something for
// you to react to" counters (ChildWorkflowTracker's detachedCompletions,
// threadWakes and detachedReports).
type detachedSpawnBaseline struct {
	completions int
	wakes       int
	reports     int
}

// gateMeasuresFromTurnStartChangeID gates the loop-exit gate measuring child
// progress from the start of the turn rather than from the gate
// (workflow.GetVersion): histories recorded before the fix must replay the
// exit they took.
const gateMeasuresFromTurnStartChangeID = "detached-spawn-gate-turn-baseline"

// gateCountsReportsChangeID gates the loop-exit gate declining a turn for a
// spawn that finished during the last one when that spawn's report was
// already in the mailbox before the turn began (workflow.GetVersion):
// histories recorded before it re-entered, and must replay that turn.
const gateCountsReportsChangeID = "detached-spawn-gate-counts-reports"

// threadForError is the thread this loop's failures belong to, or "" when the
// loop has no execution context to read one from.
//
// "" is a real answer, not a placeholder: an error carrying no thread is
// chat-scoped and renders in every thread, so the caller must be able to tell
// "unknown" apart from a known thread and must not substitute the chat id.
func (e *InlineLoopExecutor) threadForError() string {
	if e.execContext == nil {
		return ""
	}
	return e.execContext.Thread
}

// NewInlineLoopExecutor creates a new executor for inline loop execution.
func NewInlineLoopExecutor(
	ctx workflow.Context,
	workflowID string,
	chatID string,
	workflowName string,
	workflowInputs map[string]interface{},
	nodeOutputs map[string]interface{},
	childTracker *ChildWorkflowTracker,
	loopStep *core.TriggeredNode,
) (*InlineLoopExecutor, error) {
	node := loopStep.Node
	nid := node.GetId()
	if node.GetType() != model.NodeTypeLoop {
		return nil, fmt.Errorf("expected loop node, got type %s for step %s", node.GetType(), nid)
	}

	// Validate that loop has either external workflow reference OR inline definition
	la := model.GetLoopArgs(node)
	hasRef := model.CelStringRaw(la.GetRef()) != ""
	hasInline := la.GetInline() != nil && len(la.GetInline().GetNodes()) > 0
	if !hasRef && !hasInline {
		return nil, fmt.Errorf("loop step %s must specify either 'ref' or 'inline'", nid)
	}
	isParallel := model.CelBoolValue(la.GetParallel())
	if !isParallel && model.DirectCelExpr(la.GetWhile()) == "" {
		return nil, fmt.Errorf("loop step %s must specify 'while' condition", nid)
	}
	if isParallel && !model.CelStringIsSet(la.GetItems()) {
		return nil, fmt.Errorf("parallel loop step %s must specify 'items'", nid)
	}

	logger := workflow.GetLogger(ctx)

	return &InlineLoopExecutor{
		ctx:            ctx,
		workflowID:     workflowID,
		chatID:         chatID,
		workflowName:   workflowName,
		workflowInputs: workflowInputs,
		nodeOutputs:    nodeOutputs,
		childTracker:   childTracker,
		logger:         logger,
		loopID:         loopStep.Node.GetId(),
		loopStep:       loopStep,
		iteration:      0,
	}, nil
}

// WithThreadTracker sets the thread tracker for recording thread resolutions.
func (e *InlineLoopExecutor) WithThreadTracker(tracker *ThreadTracker) *InlineLoopExecutor {
	e.threadTracker = tracker
	return e
}

// WithExecContext sets the unified execution context.
func (e *InlineLoopExecutor) WithExecContext(ctx *ExecutionContext) *InlineLoopExecutor {
	e.execContext = e.childTracker.ambientMemoryContext(ctx, e.loopStep.Node)
	return e
}

// WithProjectPath sets the project path for loading presets in spawned workflows.
func (e *InlineLoopExecutor) WithProjectPath(projectPath string) *InlineLoopExecutor {
	e.projectPath = projectPath
	return e
}

// WithActivityIDPrefix sets a prefix for all activity IDs generated by this executor.
// This is critical for parallel execution - ensures uniqueness when multiple
// inline workflows run concurrently with the same loop structure.
func (e *InlineLoopExecutor) WithActivityIDPrefix(prefix string) *InlineLoopExecutor {
	e.activityIDPrefix = prefix
	return e
}

// WithNodePathPrefix sets the dotted graph path of the scope containing this
// loop node. Unset at the top level, where the loop's path is just its id.
func (e *InlineLoopExecutor) WithNodePathPrefix(prefix string) *InlineLoopExecutor {
	e.nodePathPrefix = prefix
	return e
}

// toleratedScope is where the body node nodeID of iteration sits, scoped as
// the iteration's steps are, for the failed attempt a tolerated failure
// records (tolerate_failure.go).
func (e *InlineLoopExecutor) toleratedScope(nodeID string, iteration int) toleratedScope {
	return toleratedScope{
		WorkflowID:    e.workflowID,
		StepID:        nodeID,
		NodePath:      joinNodePath(e.nodePath(), nodeID),
		LoopNodeID:    e.loopID,
		LoopIteration: iteration,
	}
}

// nodePath is this loop node's own fully-qualified path, and the prefix its
// body nodes compose against.
func (e *InlineLoopExecutor) nodePath() string {
	return joinNodePath(e.nodePathPrefix, e.loopID)
}

// WithPauseController sets the PauseController for pause-aware execution.
func (e *InlineLoopExecutor) WithPauseController(pc *PauseController) *InlineLoopExecutor {
	e.pauseCtrl = pc
	return e
}

// WithMakeThreadPauseCtrl sets the per-thread PauseController factory for spawn support.
func (e *InlineLoopExecutor) WithMakeThreadPauseCtrl(fn func(string) *PauseController) *InlineLoopExecutor {
	e.makeThreadPauseCtrl = fn
	return e
}

// WithThreadInterrupts sets the interrupt handle for this loop's thread.
func (e *InlineLoopExecutor) WithThreadInterrupts(interrupt *ThreadInterrupt) *InlineLoopExecutor {
	e.threadInterrupt = interrupt
	return e
}

// WithMakeThreadInterrupt sets the per-thread interrupt handle factory for spawn support.
func (e *InlineLoopExecutor) WithMakeThreadInterrupt(fn func(string) *ThreadInterrupt) *InlineLoopExecutor {
	e.makeThreadInterrupt = fn
	return e
}

// WithIterationCheckpoint sets the per-iteration position-checkpoint callback.
// Only DynamicWorkflow sets this, and only for top-level loops.
func (e *InlineLoopExecutor) WithIterationCheckpoint(fn func(iteration int)) *InlineLoopExecutor {
	e.iterationCheckpoint = fn
	return e
}

// WithStartIteration makes the sequential loop begin at the given iteration
// (resume-at-position). No-op for iteration <= 0 and for parallel loops.
func (e *InlineLoopExecutor) WithStartIteration(iteration int) *InlineLoopExecutor {
	if iteration > 0 {
		e.startIteration = iteration
	}
	return e
}

// WithContinueAsNewCheck sets the per-iteration ContinueAsNew check.
// Only DynamicWorkflow sets this, and only for top-level loops.
func (e *InlineLoopExecutor) WithContinueAsNewCheck(fn func(iteration int) error) *InlineLoopExecutor {
	e.continueAsNewCheck = fn
	return e
}

// WithContinueAsNewAwaitCheck sets the handoff check evaluated while the loop
// is parked in awaitLiveDetachedSpawns. Only DynamicWorkflow sets this.
func (e *InlineLoopExecutor) WithContinueAsNewAwaitCheck(fn func(iteration int) error) *InlineLoopExecutor {
	e.continueAsNewAwaitCheck = fn
	return e
}

// WithAwaitSpawnsFirst makes the loop wait on its thread's background spawns
// before its first iteration (resume of a predecessor that was parked there).
func (e *InlineLoopExecutor) WithAwaitSpawnsFirst(await bool) *InlineLoopExecutor {
	e.awaitSpawnsFirst = await
	return e
}

// spawnHandoffRecord is the live background spawn whose OWN agent loop this
// is, or nil. A spawn runs builtin://agent under a node named
// spawnNodeID(toolCallID) (runSpawnInlineChild), so its agent loop is exactly
// the loop whose path prefix is that node and whose thread is the spawn's
// child thread. Loops nested inside its body have a longer prefix and are not
// park points: the spawn parks at its own loop's boundary, like the top-level
// loop does.
func (e *InlineLoopExecutor) spawnHandoffRecord() *detachedSpawnRecord {
	rec := e.childTracker.liveSpawnFor(e.GetThread())
	if rec == nil || e.nodePathPrefix != spawnNodeID(rec.ToolCallID) {
		return nil
	}
	return rec
}

// WithInvocationContract sets the core semantic contract for this loop invocation.
func (e *InlineLoopExecutor) WithInvocationContract(contract core.SubWorkflowContract) *InlineLoopExecutor {
	e.invocationContract = &contract
	// Only override when the identity is a resolved literal, not a template.
	// See InlineWorkflowExecutor.WithInvocationContract for rationale.
	if contract.WorkflowIdentity != "" && !strings.Contains(contract.WorkflowIdentity, "{{") {
		e.workflowName = contract.WorkflowIdentity
	}
	return e
}

// GetThread returns the current thread from execContext.
func (e *InlineLoopExecutor) GetThread() string {
	if e.execContext != nil {
		return e.execContext.Thread
	}
	return ""
}

// awaitLiveDetachedSpawns is spec §6.1's loop-lifetime rule, implemented as a
// direct workflow.Await rather than the spec's proposed CEL `wait` node
// (§6.3) — see the task brief for why: Await is already this codebase's
// proven blocking primitive (pause_coordinator.go), and a generic
// CEL-evaluated wait condition would be the first mutable CEL context in the
// runtime.
//
// Called only when the loop is ABOUT to exit for lack of tool calls (the
// `!shouldContinue` branch) — never on every iteration, so a normal turn with
// no background spawns costs nothing extra.
//
// Returns true if the loop should re-enter (at least one detached spawn for
// THIS thread finished since the turn that just ended began — while it ran
// or while this waits — so its mailbox result may now be there to react to)
// or false if there is nothing left to wait on (no live detached spawns for
// this thread, and none that finished during the turn).
//
// The wait is UNBOUNDED by design. It previously carried a 4-minute ceiling
// borrowed from shell_wait, on the theory that a wedged child must not park the
// run forever. That ceiling fired on the HEALTHY path instead: a background
// agent doing real work routinely runs longer than four minutes, so the parent
// gave up on live children, exited, and cascaded them all to COMPLETED — which
// made the chat read IDLE while six agents were still working (observed on
// chat 126ad800-036c-4a9f-983c-d75bdaf9f1d1, where the ceiling elapsed 112ms
// before the parent's completed_at). A background agent is not a shell
// command: its duration is unbounded in the normal case, so no fixed number is
// both long enough to be correct and short enough to be a useful wedge alarm.
//
// Nothing is lost by waiting: a child that ends for ANY reason — success,
// failure, panic (contained in dispatchSpawnBackground), cancellation — calls
// completeDetachedSpawn and wakes this Await. Cancellation of the parent
// resolves it through the error path below. The reconciler independently
// repairs spawn rows that were stranded by a hard terminate.
//
// Deliberately blocks WITHOUT dispatching call_llm again: workflow.Await
// parks the goroutine on Temporal's internal command loop, not on this
// package's step machinery, so re-checking the predicate costs a timer/
// signal wake, never a new activity. This is the "MUST NOT SPIN" requirement
// — asserted directly in the loop-lifetime test (see spawn_test.go).
func (e *InlineLoopExecutor) awaitLiveDetachedSpawns() bool {
	resume, _ := e.awaitLiveDetachedSpawnsOrHandoff()
	return resume
}

// awaitLiveDetachedSpawnsOrHandoff is awaitLiveDetachedSpawns plus the two
// continue-as-new exits a parked thread must still be able to take:
//
//   - a top-level loop (continueAsNewAwaitCheck set) returns the ContinueAsNew
//     error once every live spawn has parked for the handoff;
//   - a background spawn's own agent loop returns errSpawnHandoff as soon as
//     a handoff is requested — it is parked on ITS children, which is a
//     boundary, so it parks immediately (spec step 5).
//
// Both are evaluated inside the Await predicate because that is the only
// thing Temporal re-evaluates while the goroutine is parked.
func (e *InlineLoopExecutor) awaitLiveDetachedSpawnsOrHandoff() (bool, error) {
	if e.childTracker == nil {
		return false, nil
	}
	thread := e.GetThread()
	if thread == "" {
		return false, nil
	}
	start := e.gateBaseline(thread)
	startCompletions, startWakes := start.completions, start.wakes

	if !e.childTracker.hasLiveDetachedSpawns(thread) {
		// Nothing left to wait on — but a spawn that finished DURING the turn
		// that just ended still earns one more. Its report may have been
		// enqueued after that turn read its mailbox, and then nothing has
		// delivered it: exiting here would end the run with the agent's result
		// unread. That window is real, not theoretical: the child's tail is
		// several activities long (report, child status, tool-call status), and
		// the parent's own post-turn bookkeeping gives it room to finish before
		// the parent arrives. Measuring from the gate — the old behavior — saw
		// no progress, because the completion had already happened, and exited.
		// See TestBackground_SpawnFinishingMidTurnStillGetsATurn.
		//
		// What earns the turn is the REPORT, not the completion: see
		// spawnReportMayBeUnread. If the report made it into that turn after
		// all, the extra turn drains nothing and call_llm yields without
		// calling the provider.
		//
		// Cancellation still wins: re-entering would only reach the boundary
		// check that stops the thread.
		if e.pauseCtrl.IsCancelled() {
			return false, nil
		}
		if e.childTracker.detachedCompletionCount(thread) > startCompletions &&
			e.spawnReportMayBeUnread(thread, start) {
			return true, nil
		}
		// The same goes for a wake. A user message (SendMessage or
		// SendAgentMessage: a mailbox row, then the doorbell) that landed after
		// the turn's pending_inbox probe was seen by nothing — the probe is the
		// turn's last look. The doorbell is the one record of it, and this
		// branch used to return before reading it, so the run ended with the
		// message unanswered. A wake for input the turn did see costs one turn
		// that drains nothing and yields without calling the provider.
		// Versioned: a history that exited here must replay the exit. See
		// TestLateUserMessageE2E.
		if e.childTracker.threadWakeCount(thread) > startWakes &&
			workflow.GetVersion(e.ctx, lateUserWakeChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion {
			return true, nil
		}
		return false, nil
	}

	// A cancel that arrives while this thread is parked must be observed
	// HERE, not at the step boundary below.
	//
	// The boundary check at the top of the loop only runs for a goroutine
	// that is still going around the loop. A thread that has fanned work out
	// to background spawns is not: it is parked on the Await below, whose
	// other three disjuncts all describe a CHILD making progress. A user
	// cancelling the parent changes none of them, so the flag was set and
	// nothing read it — the check that would have stopped the thread sat on
	// the far side of a wait the cancel itself could not end. The wait is
	// unbounded by design (see above), so "eventually" meant "when some child
	// happened to finish," which for a parent whose children were the thing
	// being cancelled was never.
	//
	// Returning early rather than exiting the loop here keeps ONE place that
	// decides what cancellation means: this releases the park, and the
	// boundary check at the top of the loop — now reachable — returns
	// ErrThreadCancelled. runSpawnInlineChild maps that to a cancelled tool
	// call and a tool result, which is the invariant that keeps the provider
	// from deadlocking on an unanswered tool call.
	if e.pauseCtrl.IsCancelled() {
		e.logger.Info("[InlineLoop] Thread cancelled while parked on background spawns; releasing wait",
			"loopID", e.loopID,
			"thread", thread,
		)
		return false, nil
	}

	spawnRec := e.spawnHandoffRecord()
	var handoffErr error
	handoffNow := func() bool {
		if handoffErr != nil {
			return true
		}
		if spawnRec != nil {
			e.childTracker.refreshHandoffRequest(e.ctx)
			if e.childTracker.handoffRequested {
				handoffErr = e.parkSpawn(spawnRec, e.iteration, true)
				return true
			}
			return false
		}
		if e.continueAsNewAwaitCheck != nil {
			handoffErr = e.continueAsNewAwaitCheck(e.iteration)
		}
		return handoffErr != nil
	}

	threadInterrupt := resolveThreadInterrupt(e.makeThreadInterrupt, e.threadInterrupt, thread)
	startInterruptEpoch := threadInterrupt.Epoch()
	if err := workflow.Await(e.ctx, func() bool {
		// Cancellation is a first-class reason to stop waiting, alongside the
		// child-progress and same-thread interrupt conditions. It is checked
		// inside the predicate because that is the only thing Temporal
		// re-evaluates while the goroutine is parked.
		return e.pauseCtrl.IsCancelled() ||
			handoffNow() ||
			threadInterrupt.InterruptedSince(startInterruptEpoch) ||
			e.childTracker.detachedCompletionCount(thread) > startCompletions ||
			e.childTracker.threadWakeCount(thread) > startWakes ||
			!e.childTracker.hasLiveDetachedSpawns(thread)
	}); err != nil {
		// Workflow cancellation while waiting — let the normal cancellation
		// path (checked at the top of the next iteration, or the caller
		// unwinding) handle it; there is nothing more to wait for here.
		return false, nil
	}
	if handoffErr != nil && !e.pauseCtrl.IsCancelled() {
		return false, handoffErr
	}
	// Distinguish "something finished" from "nothing left to wait on" (spec
	// §6.3's `completed > 0` vs `pending == 0` split): waking only because
	// the last live spawn was reaped with nothing new delivered must NOT
	// re-enter the loop, or a run with zero remaining work spins forever.
	//
	// A wake notification is the other reason re-entering is right: the turn
	// the loop then takes drains the mailbox at its top AND re-reads history,
	// so returning true here is what turns the doorbell into an actual
	// delivery — for a queued mailbox row and for a user message alike.
	// Without this disjunct the input waits until a child finishes: 28
	// minutes on the chat that motivated the mailbox sender, and forever on
	// the root thread of chat 7da3935c, whose only live spawn was the thing
	// the user was writing in about.
	//
	// This cannot spin. Both counters are monotonic and are compared against
	// the value snapshotted before the Await, so each notification satisfies
	// the predicate exactly once; a re-entered loop that finds an empty
	// mailbox (the drain already ran, or the row was cancelled) takes a
	// normal turn and comes back with a fresh snapshot.
	//
	// Cancellation wins over any child progress that raced with it: a cancel
	// arriving in the same moment a child completed must still not ask the
	// loop to re-enter and deliver that result. The boundary check stops the
	// thread either way, but saying so here keeps the answer unambiguous.
	if e.pauseCtrl.IsCancelled() {
		return false, nil
	}
	return threadInterrupt.InterruptedSince(startInterruptEpoch) ||
		e.childTracker.detachedCompletionCount(thread) > startCompletions ||
		e.childTracker.threadWakeCount(thread) > startWakes, nil
}

// gateBaseline returns the completion and wake counts the loop-exit gate
// measures progress from, consuming the turn's snapshot.
//
// That is the counts as they stood when the turn that just ended began, not
// when the gate is reached. The turn read the mailbox and history near its
// start, so a child that finished, or a wake (mailbox row, user message) that
// arrived, after that point is something the turn could not have seen — and
// it must count as a reason to take another turn whether it landed before
// the gate or after. Only the "after" half used to count: a completion that
// beat the parent to the gate was lost (the run exited with the report
// unread), and a wake that did was missed until some child finished.
//
// With no turn behind it — the resume-time wait before the first iteration,
// or a caller outside the loop — the baseline is simply "now".
func (e *InlineLoopExecutor) gateBaseline(thread string) detachedSpawnBaseline {
	now := detachedSpawnBaseline{
		completions: e.childTracker.detachedCompletionCount(thread),
		wakes:       e.childTracker.threadWakeCount(thread),
		reports:     e.childTracker.detachedReportCount(thread),
	}
	turn := e.turnBaseline
	e.turnBaseline = nil
	if turn == nil || (turn.completions == now.completions && turn.wakes == now.wakes) {
		return now
	}
	if workflow.GetVersion(e.ctx, gateMeasuresFromTurnStartChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return now
	}
	return *turn
}

// spawnReportMayBeUnread reports whether a background spawn of thread that
// finished during the turn that just ended may have left its report unread
// by that turn — which is the only reason its completion earns another one.
//
// A report that landed after the turn began may have missed both looks the
// turn's call_llm takes at the mailbox, so it does. One that landed BEFORE
// cannot have: the turn's call_llm was scheduled after EnqueueAgentMessage
// had returned, so the row was committed before the drain that opens the
// turn ran. Its spawn still completes during the turn — the terminal child
// and tool-call statuses come after the report — and counting that
// completion alone re-entered the loop for a report the turn had just
// delivered. The extra turn found history ending with the assistant and
// yielded. Chat 9fbaace8 (Sentry ELECTRON-CM): the parent's spawn_status
// wait returned in the same workflow task as the child's report, its next
// turn drained the report and answered, and the child's tool-call status
// landed 230ms into that turn.
//
// A spawn that finished with no report at all (its enqueue failed, or it
// panicked) leaves nothing in the mailbox to deliver; the stranded-spawn
// reconciler owns it either way.
func (e *InlineLoopExecutor) spawnReportMayBeUnread(thread string, start detachedSpawnBaseline) bool {
	if e.childTracker.detachedReportCount(thread) > start.reports {
		return true
	}
	return workflow.GetVersion(e.ctx, gateCountsReportsChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion
}

// parkSpawn records a background spawn as parked at iteration for the
// continue-as-new handoff and returns errSpawnHandoff. awaitingChildren marks
// a spawn parked on its OWN background spawns, whose relaunched loop must wait
// on them again before taking a turn.
func (e *InlineLoopExecutor) parkSpawn(rec *detachedSpawnRecord, iteration int, awaitingChildren bool) error {
	rec.parked = true
	rec.handoff.LoopIteration = iteration
	rec.handoff.AwaitSpawnsFirst = awaitingChildren
	e.logger.Info("[InlineLoop] Background spawn parked for continue-as-new handoff",
		"loopID", e.loopID,
		"thread", e.GetThread(),
		"toolCallID", rec.ToolCallID,
		"iteration", iteration,
		"awaitingChildren", awaitingChildren,
	)
	return errSpawnHandoff
}

func (e *InlineLoopExecutor) inputPolicy() core.InputPolicy {
	if e.invocationContract == nil {
		return core.InputPolicyRefPresetsArgsDefaults
	}
	return e.invocationContract.InputPolicy
}

func (e *InlineLoopExecutor) loadStrategy() core.LoadStrategy {
	if e.invocationContract == nil {
		return core.LoadStrategyLoadByWorkflowRef
	}
	return e.invocationContract.LoadStrategy
}

func (e *InlineLoopExecutor) workflowIdentity() string {
	if e.invocationContract != nil && e.invocationContract.WorkflowIdentity != "" {
		return e.invocationContract.WorkflowIdentity
	}
	return e.workflowName
}

// subWorkflowProjectPath resolves the working directory a sub-workflow node
// runs in: its own `project.path` when it declares one, otherwise the path
// inherited from the enclosing scope.
//
// This is the rule workflow.go already applies to every top-level sub-workflow
// node. Neither loop executor applied it, so a `project.path` on a node inside
// a loop body was read, evaluated, and then thrown away — the node ran against
// the parent's directory, and when the parent had none (the normal case for a
// loop that creates its own worktrees) preset loading failed outright with
// "project path not set". builtin/parallel-compete.yaml is the shape that
// breaks: each candidate's `impl` node points at the worktree its own iteration
// created, which is precisely the override being dropped.
//
// childExecCtx is updated in place when the node overrides, because tools and
// any nested children read the directory from the context rather than from the
// executor.
func subWorkflowProjectPath(inherited string, evaluatedNode *reliantv1.Node, childExecCtx *ExecutionContext) string {
	nodePath := model.NodeProjectPath(evaluatedNode)
	if nodePath == "" {
		return inherited
	}
	if childExecCtx != nil {
		childExecCtx.ProjectPath = nodePath
	}
	return nodePath
}

// loadAndMergePresets loads presets specified on the loop node and merges their params into iterInputs.
// Presets are merged as a base layer - explicit args will override these values later.
//
// The presets map can target:
// - "default": params are applied directly to top-level inputs
// - "GroupName": params are applied as "GroupName.param" keys
//
// Preset names may be CEL templates (e.g. `{{inputs.preset_name}}`). The
// provided evalCtx is used to resolve them per-iteration. If evalCtx is nil,
// preset names are treated as literals.
func (e *InlineLoopExecutor) loadAndMergePresets(ctx workflow.Context, iterInputs map[string]interface{}, evalCtx wfcel.CELEvalContext) error {
	presets := model.GetLoopArgs(e.loopStep.Node).GetPresets()
	// Check for work before demanding the input that work would need — see the
	// matching guard in InlineWorkflowExecutor.loadAndMergePresets.
	if len(presets) == 0 {
		return nil
	}

	// See the matching gate in InlineWorkflowExecutor.loadAndMergePresets: an
	// empty path no longer blocks preset loading (presetsNeedNoPathChangeID).
	if presetsRefuseUnsetPath(ctx, e.projectPath) {
		return &TerminalError{Message: "project path not set, cannot load presets"}
	}

	e.logger.Debug("[InlineLoop] Loading presets for loop iteration",
		"loopID", e.loopID,
		"iteration", e.iteration,
		"presets", presets,
	)

	// Sort preset group names for deterministic activity scheduling order.
	groupNames := make([]string, 0, len(presets))
	for groupName := range presets {
		groupNames = append(groupNames, groupName)
	}
	sort.Strings(groupNames)

	// Load each preset via activity and merge params
	for _, groupName := range groupNames {
		rawName := presets[groupName]
		if rawName == "" {
			continue
		}

		presetName, err := ResolvePresetName(rawName, evalCtx)
		if err != nil {
			return fmt.Errorf("resolve preset template %q for group %q: %w", rawName, groupName, err)
		}
		if presetName != rawName {
			e.logger.Debug("[InlineLoop] Resolved preset template",
				"loopID", e.loopID,
				"iteration", e.iteration,
				"group", groupName,
				"template", rawName,
				"resolved", presetName,
			)
		}
		if presetName == "" {
			continue
		}

		// A preset the caller named must load. Skipping it silently ran the
		// iteration under the workflow's defaults instead.
		params, err := e.loadPresetParams(ctx, presetName)
		if err != nil {
			return fmt.Errorf("load preset %q for group %q: %w", presetName, groupName, err)
		}

		// Merge params into iterInputs (nested: group params under iterInputs[groupName])
		mergePresetParams(iterInputs, groupName, params)

		e.logger.Debug("[InlineLoop] Applied preset params",
			"loopID", e.loopID,
			"preset", presetName,
			"group", groupName,
			"paramCount", len(params),
		)
	}

	return nil
}

// loadPresetParams loads a preset by name and returns its params.
// Uses the V2_LoadPresetParams activity to avoid import cycles.
func (e *InlineLoopExecutor) loadPresetParams(ctx workflow.Context, presetName string) (map[string]interface{}, error) {
	activityOpts := workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    10 * time.Second,
			MaximumAttempts:    3,
		},
	}

	var params map[string]interface{}
	// chat_id scopes a project preset to the run's project and machine,
	// the catalog the run was admitted against (LoadPresetParamsActivity).
	err := executeBookkeeping(ctx, activityOpts, "LoadPresetParams", types.LoadPresetParamsInput{
		ProjectPath: e.projectPath,
		ChatID:      e.chatID,
		PresetName:  presetName,
		CatalogPin:  catalogPinFrom(ctx),
	}).Get(ctx, &params)

	if err != nil {
		return nil, err
	}

	return params, nil
}

// Execute runs the loop inline and returns the loop output.
// This is the main entry point - it handles the full loop lifecycle:
// 1. Load sub-workflow definition
// 2. Execute iterations inline with execContext
// 3. Evaluate while condition after each iteration
// 4. Return aggregated output
// Note: save_message (if configured) is executed by the parent workflow after loop completion,
// consistent with how all other node types handle save_message.
// Execute runs this loop node and returns its published output.
//
// It is the single shared exit for BOTH loop strategies — the sequential body
// below and the parallel path in ExecuteParallel, which is reached only through
// here — which is what makes it the one honest place to report a loop's
// completion. Reporting from either strategy's own return would let the report
// and the decision drift apart the moment a third strategy is added.
//
// The report is an observation of a value already computed: it converts the
// LoopOutput this call is about to return through the SAME
// model.ProtoLoopOutputToMap every caller uses to store it, so the observer
// cannot show a per-node view that differs from what the node-output store
// holds. It is a no-op unless an observer is attached (see loop_observer.go),
// and it runs only on success — a loop that failed did not complete, and saying
// otherwise would fabricate execution.
func (e *InlineLoopExecutor) Execute() (*reliantv1.LoopOutput, error) {
	// A `daemon: {pool:}` on the loop places every iteration's body on one
	// member (run_placement.go): the loop runs no step of its own, so
	// StepExecutor.Start never sees it. Here, not at a dispatch site, so
	// every loop — top level, nested, parallel or sequential — is placed.
	placed, err := placeStructuralDaemon(e.ctx, e.chatID, e.workflowID, e.nodePath(), e.loopStep.Node, e.daemonScope, e.execContext)
	if err != nil {
		return nil, err
	}
	// A node that sets preflight checks the machine its body runs on first,
	// and moves off one that fails (node_preflight.go).
	placed, err = preflightStructural(e.ctx, e.chatID, e.workflowID, e.nodePath(), e.loopStep.Node, resolveNodeDaemonSelector(e.loopStep.Node, e.daemonScope), placed)
	if err != nil {
		return nil, err
	}
	e.execContext = placed

	leaveBudget, err := e.enterBudget()
	if err != nil {
		return nil, err
	}
	out, err := e.execute()
	leaveBudget(err)
	if err != nil {
		return nil, err
	}
	recordStructuralCompleted(e.ctx, e.nodePath(), model.ProtoLoopOutputToMap(out))
	return out, nil
}

func (e *InlineLoopExecutor) execute() (*reliantv1.LoopOutput, error) {
	la := model.GetLoopArgs(e.loopStep.Node)

	// Branch to parallel execution if parallel is set
	if model.CelBoolValue(la.GetParallel()) {
		return e.ExecuteParallel()
	}

	e.logger.Info("[InlineLoop] Starting inline loop execution",
		"loopID", e.loopID,
		"while", model.DirectCelExpr(la.GetWhile()),
		"workflowIdentity", e.workflowIdentity(),
		"loadStrategy", e.loadStrategy(),
		"hasSaveMessage", e.loopStep.Node.GetSaveMessage() != nil,
		"hasExecContext", e.execContext != nil,
	)

	// Load sub-workflow definition
	if err := e.loadSubWorkflow(); err != nil {
		return nil, fmt.Errorf("failed to load loop sub-workflow: %w", err)
	}
	// Listed as a thread an agent reads while this loop runs, so a message
	// to the run can find it (agent_loop_threads.go).
	if release := e.registerAgentLoop(); release != nil {
		defer release()
	}

	// If the sequential loop has an items expression, resolve it upfront
	// so iter.item is available on each iteration.
	if model.CelStringIsSet(la.GetItems()) {
		items, err := e.evaluateItems()
		if err != nil {
			return nil, fmt.Errorf("failed to evaluate loop items: %w", err)
		}
		keyExpr := la.GetKey()
		keys, err := e.resolveIterationKeys(items, keyExpr)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve loop iteration keys: %w", err)
		}
		e.resolvedItems = items
		e.resolvedKeys = keys
		e.logger.Debug("[InlineLoop] Resolved items for sequential loop",
			"loopID", e.loopID,
			"itemCount", len(items),
		)
	}

	// Track outputs from the last iteration
	var lastIterationOutputs map[string]interface{}

	// reenteredOnHint is set when the loop-exit gate sends the loop round
	// again, and recorded for the turn that follows (setSpeculativeTurn).
	reenteredOnHint := false

	// A background spawn relaunched by a successor execution resumes its
	// agent loop at the boundary it was carried from. Consumed once, so a
	// transient-error retry of the spawn starts over like any spawn retry.
	spawnRec := e.spawnHandoffRecord()
	if spawnRec != nil && spawnRec.resumeArmed {
		spawnRec.resumeArmed = false
		e.startIteration = spawnRec.handoff.LoopIteration
		e.awaitSpawnsFirst = spawnRec.handoff.AwaitSpawnsFirst
		// Parked inside a blocking ask_user: the first iteration re-enters
		// its execute_tools batch instead of calling the LLM again
		// (ask_user_handoff.go).
		e.pendingToolBatch = spawnRec.handoff.PendingToolBatch
	}

	// Resume-at-position: begin at the checkpointed iteration instead of 0.
	// Guarded on e.iteration == 0 so a re-Execute() of the same executor never
	// rewinds real progress. Pause no longer causes such a re-Execute (it is
	// handled in place, below), but a re-entry through any other path must
	// still not reset an iteration counter that has advanced.
	if e.startIteration > 0 && e.iteration == 0 {
		e.iteration = e.startIteration
		e.logger.Info("[InlineLoop] Resuming loop at checkpointed iteration",
			"loopID", e.loopID,
			"startIteration", e.startIteration,
		)
	}

	e.logger.Debug("[InlineLoop] About to enter main loop",
		"loopID", e.loopID,
		"iteration", e.iteration,
		"subWorkflowNodes", len(e.subWorkflow.GetNodes()),
		"subWorkflowEdges", len(e.subWorkflow.GetEdges()),
	)

	// A resumed loop whose predecessor was parked waiting on its spawns
	// waits on the relaunched ones before taking a turn. If nothing is live
	// (they all finished, or none relaunched) it simply proceeds.
	if e.awaitSpawnsFirst {
		e.awaitSpawnsFirst = false
		if _, err := e.awaitLiveDetachedSpawnsOrHandoff(); err != nil {
			return nil, err
		}
	}

	// Main loop - continues while 'while' condition is true
	for {
		// Yield to the Temporal scheduler to prevent deadlock detection during replay.
		_ = workflow.Sleep(e.ctx, 0)

		// Check for workflow cancellation at the start of each iteration
		// This ensures we respond to CancelWorkflow requests promptly
		if e.ctx.Err() != nil {
			e.logger.Info("[InlineLoop] Workflow cancelled, exiting loop",
				"loopID", e.loopID,
				"iteration", e.iteration,
			)
			return nil, e.ctx.Err()
		}

		// Check for pause signal at iteration boundary
		e.pauseCtrl.DoCheckPause(e.ctx)

		// A spawned thread runs INLINE in the parent's Temporal execution, so
		// cancelling one is not something Temporal can do for us — it is this
		// check. InlineWorkflowExecutor has the same check at its own step
		// boundary, but a spawn runs `builtin://agent`, whose body is a LOOP:
		// this executor is what drives the spawned turns, so without a check
		// here clicking cancel on an async spawn set the flag and nothing ever
		// observed it. Stopping at the top of an iteration means no activity is
		// in flight and the thread's history stays consistent.
		if e.pauseCtrl.IsCancelled() {
			e.logger.Info("[InlineLoop] Thread cancelled by user; stopping",
				"loopID", e.loopID,
				"iteration", e.iteration,
			)
			return nil, ErrThreadCancelled
		}

		// Auto-stop when items-based sequential loop exhausts its items
		if e.resolvedItems != nil && e.iteration >= len(e.resolvedItems) {
			e.logger.Info("[InlineLoop] All items processed, exiting loop",
				"loopID", e.loopID,
				"iteration", e.iteration,
				"itemCount", len(e.resolvedItems),
			)
			break
		}

		e.logger.Debug("[InlineLoop] Starting iteration",
			"loopID", e.loopID,
			"iteration", e.iteration,
		)

		// Position checkpoint: record the iteration in flight so an
		// interrupted run resumes this loop at this iteration.
		if e.iterationCheckpoint != nil {
			e.iterationCheckpoint(e.iteration)
		}

		// ContinueAsNew boundary. This sits immediately AFTER the checkpoint
		// write and BEFORE any work for the iteration, which is what makes
		// the handoff exact: the position just persisted is the position the
		// continuation resumes at, so the new run re-enters here having done
		// nothing twice and skipped nothing.
		//
		// Returning the error unwinds the loop and DynamicWorkflow returns it
		// verbatim; the SDK reads it as a CONTINUE_AS_NEW command rather than
		// a failure. Nothing is in flight at this point — the previous
		// iteration's activities have all settled and spawns block their turn
		// — so there is no work to abandon.
		if e.continueAsNewCheck != nil {
			if err := e.continueAsNewCheck(e.iteration); err != nil {
				e.logger.Info("[InlineLoop] Continuing as new at iteration boundary",
					"loopID", e.loopID,
					"iteration", e.iteration,
				)
				return nil, err
			}
		}

		// A background spawn's agent loop parks here — the same boundary,
		// after the same checkpoint-equivalent bookkeeping and before any
		// work — when a handoff has been requested. Otherwise it records
		// this boundary, which is where the hard backstop carries it from
		// if it has not parked by then.
		if spawnRec != nil {
			spawnRec.handoff.LoopIteration = e.iteration
			spawnRec.handoff.AwaitSpawnsFirst = false
			// A pending batch not yet re-entered stays with the spawn if it
			// parks again here; any other is stale.
			spawnRec.handoff.PendingToolBatch = e.pendingToolBatch
			e.childTracker.refreshHandoffRequest(e.ctx)
			if e.childTracker.handoffRequested {
				return nil, e.parkSpawn(spawnRec, e.iteration, false)
			}
		}

		// What this turn is about to be able to see. A spawn that finishes
		// after this point may report after the turn has read its mailbox;
		// the loop-exit gate uses this to give such a report a turn.
		if e.childTracker != nil {
			thread := e.GetThread()
			e.turnBaseline = &detachedSpawnBaseline{
				completions: e.childTracker.detachedCompletionCount(thread),
				wakes:       e.childTracker.threadWakeCount(thread),
				reports:     e.childTracker.detachedReportCount(thread),
			}
			e.childTracker.recordTurnStart(thread)
			e.childTracker.setSpeculativeTurn(thread, reenteredOnHint)
		}
		reenteredOnHint = false

		// Execute this iteration, re-entering a pending tool batch once.
		var askUserHandoff *toolBatchHandoff
		if spawnRec != nil {
			askUserHandoff = &toolBatchHandoff{tracker: e.childTracker, rec: spawnRec, iteration: e.iteration}
		}
		pending := e.pendingToolBatch
		e.pendingToolBatch = nil
		if spawnRec != nil {
			spawnRec.handoff.PendingToolBatch = nil
		}
		iterOutputs, err := e.executeIteration(askUserHandoff, pending)
		if err != nil {
			logFailure(e.logger, err, "[InlineLoop] Iteration failed, exiting loop",
				"loopID", e.loopID,
				"iteration", e.iteration,
				"error", err,
				"isTerminal", isTerminalError(err),
			)
			// Propagate all activity errors - let Temporal handle retries.
			// If an activity exhausted its retry attempts, the loop should fail.
			// Soft/expected errors (like tool validation) should be in outputs, not thrown.
			return nil, err
		}

		lastIterationOutputs = iterOutputs
		e.prevIterOutputs = iterOutputs
		e.iteration++

		// Check while condition (required - always present)
		// Loop continues while condition is true, exits when false
		shouldContinue, err := e.evaluateWhileCondition(iterOutputs)
		if err != nil {
			e.logger.Error("[InlineLoop] While condition evaluation failed",
				"loopID", e.loopID,
				"iteration", e.iteration-1,
				"while", model.DirectCelExpr(model.GetLoopArgs(e.loopStep.Node).GetWhile()),
				"error", err,
			)
			// Fail fast - while condition errors indicate a bug in the workflow definition
			return nil, fmt.Errorf("while condition evaluation failed at iteration %d: %w", e.iteration-1, err)
		}

		// A budget is checked only where the loop would go on: one that
		// finished on its last cent finished (loop_budget.go).
		if err := e.unmeasuredBudgetError(); err != nil {
			return nil, err
		}
		if shouldContinue {
			e.noteUsedUpBudget()
		}

		if !shouldContinue || e.budgetReached != "" {
			// Spec §6.1: the LLM emitting no tool calls must not abandon a
			// background spawn still in flight — see
			// awaitLiveDetachedSpawns for why this blocks instead of adding
			// a third `while` disjunct.
			resume, exitErr := e.awaitSpawnsBeforeExit()
			if exitErr != nil {
				return nil, exitErr
			}
			if resume {
				e.logger.Info("[InlineLoop] Detached spawn(s) completed, re-entering loop",
					"loopID", e.loopID,
					"iteration", e.iteration-1,
				)
				// The gate re-enters on counters, never on a row it has
				// seen: what it counted may be something the turn that just
				// ended already read. The next turn is call_llm's to settle.
				reenteredOnHint = true
				continue
			}
			e.logger.Debug("[InlineLoop] While condition no longer satisfied or budget used up, exiting",
				"loopID", e.loopID,
				"iteration", e.iteration-1,
				"while", model.DirectCelExpr(model.GetLoopArgs(e.loopStep.Node).GetWhile()),
			)
			break
		}
	}

	e.logger.Info("[InlineLoop] Loop completed",
		"loopID", e.loopID,
		"iterations", e.iteration,
	)

	loopOutputs := lastIterationOutputs
	if loopOutputs == nil {
		loopOutputs = map[string]interface{}{}
	}
	protoOutputs, err := structpb.NewStruct(loopOutputs)
	if err != nil {
		return nil, fmt.Errorf("failed to build loop outputs struct: %w", err)
	}

	return &reliantv1.LoopOutput{
		Outputs:       protoOutputs,
		Iterations:    int32(e.iteration),
		BudgetReached: e.budgetReached,
		BudgetMessage: e.budgetMessage,
	}, nil
}

// loadSubWorkflow loads the sub-workflow definition from the registry or constructs it from inline config.
func backfillNodeOutputsFromEvents(events []*core.WorkflowEvent, nodeOutputs map[string]interface{}) {
	for _, event := range events {
		if event == nil || event.StepID == "" || event.Data == nil {
			continue
		}
		nodeOutputs[event.StepID] = event.Data
	}
}

func (e *InlineLoopExecutor) loadSubWorkflow() error {
	if e.loadStrategy() == core.LoadStrategyInlineEmbedded {
		wf := model.GetLoopArgs(e.loopStep.Node).GetInline()
		if wf == nil || len(wf.GetNodes()) == 0 {
			return fmt.Errorf("failed to convert inline loop config to workflow")
		}
		if wf.GetName() == "" {
			wf.Name = e.workflowIdentity()
		}
		e.subWorkflow = wf
		e.logger.Debug("[InlineLoop] Using inline sub-workflow",
			"loopID", e.loopID,
			"workflowIdentity", e.workflowIdentity(),
			"nodeCount", len(wf.GetNodes()),
			"edgeCount", len(wf.GetEdges()),
		)
		return e.compileSubWorkflowSemantics()
	}

	// Use an activity to load the workflow (same as main workflow loading)
	activityOpts := workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    30 * time.Second,
			MaximumAttempts:    3,
		},
	}

	workflowRef := e.workflowIdentity()
	if e.invocationContract != nil && e.invocationContract.WorkflowRef != "" && !strings.Contains(e.invocationContract.WorkflowRef, "{{") {
		workflowRef = e.invocationContract.WorkflowRef
	}

	// Pass ChatID to allow the activity to resolve project-relative workflow paths
	loadInput := types.LoadWorkflowInput{
		ChatID:       e.chatID,
		WorkflowName: workflowRef,
		CatalogPin:   catalogPinFrom(e.ctx),
		WorkflowID:   e.workflowID,
	}
	// LoadedWorkflow matches the output of ActivityLoadWorkflow (LoadWorkflowOutput in handlers)
	var loadedWf LoadedWorkflow
	if err := executeBookkeeping(e.ctx, activityOpts, "ActivityLoadWorkflow", loadInput).Get(e.ctx, &loadedWf); err != nil {
		return fmt.Errorf("activity load failed: %w", err)
	}

	wf, err := LoadWorkflow(loadedWf.WorkflowJSON)
	if err != nil {
		return fmt.Errorf("parse workflow: %w", err)
	}

	e.subWorkflow = wf
	e.logger.Debug("[InlineLoop] Loaded external sub-workflow",
		"loopID", e.loopID,
		"workflowIdentity", e.workflowIdentity(),
		"workflowRef", workflowRef,
		"nodeCount", len(wf.GetNodes()),
		"edgeCount", len(wf.GetEdges()),
	)

	return e.compileSubWorkflowSemantics()
}

func (e *InlineLoopExecutor) compileSubWorkflowSemantics() error {
	if e.subWorkflow == nil {
		return fmt.Errorf("sub-workflow not loaded for loop %s", e.loopID)
	}
	semantics, err := CompileRuntimeSemantics(e.subWorkflow, e.workflowIdentity())
	if err != nil {
		return err
	}
	e.subWorkflowSemantics = semantics
	return nil
}

// buildIterCtx returns the iter context map for the current iteration.
// When the loop has resolved items, includes item and key; otherwise just iteration/index.
func (e *InlineLoopExecutor) buildIterCtx() map[string]interface{} {
	if e.resolvedItems != nil && e.iteration < len(e.resolvedItems) {
		item := e.resolveIterItem(e.resolvedItems[e.iteration])
		key := e.resolvedKeys[e.iteration]
		return model.BuildParallelIterContext(e.iteration, item, key)
	}
	return model.BuildIterContext(e.iteration)
}

// bodyScope is the loop namespaces of the CURRENT iteration's body: this
// loop's iter and its previous iteration's outputs. Node conditions and edge
// case conditions in the body both read it.
func (e *InlineLoopExecutor) bodyScope() *LoopScope {
	return loopBodyScope(e.buildIterContextModel(), e.prevIterOutputs)
}

// celWorkflow is the `workflow` namespace for this loop's own expressions
// (items, key, while, presets).
func (e *InlineLoopExecutor) celWorkflow() *model.WorkflowContext {
	return workflowContextToTyped(buildWorkflowContext(e.workflowID, e.workflowIdentity(), e.chatID, e.workflowInputs, e.execContext))
}

// daemonScope is the CEL scope the loop's own `daemon:` expression resolves
// in: the scope ENCLOSING the loop, as its `items` expression sees it.
func (e *InlineLoopExecutor) daemonScope() *wfcel.NodeResolutionContext {
	return &wfcel.NodeResolutionContext{
		Inputs:   e.workflowInputs,
		Nodes:    e.nodeOutputs,
		Workflow: e.celWorkflow(),
		Iter:     e.enclosingIter(),
	}
}

// enclosingIter is the `iter` of the loop ENCLOSING this one — the scope this
// loop's `items` expression belongs to — or nil at the top level. The
// enclosing loop publishes it into the inputs it hands this executor.
func (e *InlineLoopExecutor) enclosingIter() *model.IterContext {
	iterMap, _ := e.workflowInputs["iter"].(map[string]interface{})
	return iterContextFromMap(iterMap)
}

// buildIterContextModel returns the IterContext struct for CEL eval contexts.
func (e *InlineLoopExecutor) buildIterContextModel() *model.IterContext {
	ic := &model.IterContext{Iteration: e.iteration, Index: e.iteration}
	if e.resolvedItems != nil && e.iteration < len(e.resolvedItems) {
		ic.Item = e.resolveIterItem(e.resolvedItems[e.iteration])
		ic.Key = e.resolvedKeys[e.iteration]
	}
	return ic
}

// childInputSources is how this loop's iteration inputs are put together.
func (e *InlineLoopExecutor) childInputSources(evalResult *reliantv1.Node, fromPresets map[string]bool) childInputSources {
	args := model.GetLoopArgs(e.loopStep.Node)
	return childInputSources{
		ref:         model.CelStringRaw(args.GetRef()),
		args:        args.GetArgs(),
		passthrough: model.NodePassthrough(evalResult),
		fromPresets: fromPresets,
		declared:    e.subWorkflow.GetInputs(),
	}
}

func (e *InlineLoopExecutor) buildIterationInputs() (map[string]interface{}, error) {
	if e.inputPolicy() == core.InputPolicyInlineInheritParentInputs {
		iterInputs, ownedKeys, err := e.inlineLoopBodyInputs(e.ctx, e.buildIterCtx(), e.prevIterOutputs)
		if err != nil {
			return nil, fmt.Errorf("failed to evaluate loop args: %w", err)
		}
		e.iterationOwnedKeys = ownedKeys
		iterInputs["loop"] = map[string]interface{}{"iteration": e.iteration}
		iterInputs["iter"] = e.buildIterCtx()
		return iterInputs, nil
	}

	iterCtx := e.buildIterCtx()
	evalResult, err := EvaluateNodeConfig(
		e.loopStep.Node,
		e.nodeOutputs,
		e.workflowID,
		e.workflowIdentity(),
		e.workflowInputs,
		iterCtx,
		// The loop's own per-iteration config (args, thread.inject) sees this
		// loop's iteration and its previous iteration's outputs, like its body.
		loopBodyOutputs(e.prevIterOutputs),
		e.execContext,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to evaluate loop config: %w", err)
	}

	loopArgs := model.GetLoopArgs(e.loopStep.Node)
	if err := refuseUnknownCaps(e.ctx, e.loopID, model.CelStringRaw(loopArgs.GetRef()), loopArgs.GetArgs(), e.subWorkflow); err != nil {
		return nil, err
	}

	iterInputs := make(map[string]interface{})
	if len(model.GetLoopArgs(e.loopStep.Node).GetPresets()) > 0 {
		presetEvalCtx := &wfcel.EdgeEvalContext{
			Nodes:    e.nodeOutputs,
			Inputs:   e.workflowInputs,
			Workflow: e.celWorkflow(),
			Iter:     e.buildIterContextModel(),
			Outputs:  loopBodyOutputs(e.prevIterOutputs),
		}
		// No fallback: continuing without the preset runs the iteration under
		// the workflow's defaults — a different model and tool set than the
		// caller asked for — while reporting success.
		if err := e.loadAndMergePresets(e.ctx, iterInputs, presetEvalCtx); err != nil {
			return nil, fmt.Errorf("load presets for loop %s: %w", e.loopID, err)
		}
	}

	// What the presets set, before passthrough and args replace any of it.
	fromPresets := map[string]bool{}
	for key := range iterInputs {
		fromPresets[key] = true
	}

	// Passthrough: forward specified parent inputs to the loop body.
	if passthrough := model.NodePassthrough(evalResult); len(passthrough) > 0 {
		for _, name := range passthrough {
			if val, ok := e.workflowInputs[name]; ok {
				iterInputs[name] = val
			}
		}
	}

	rememberPresetModel(iterInputs)
	for key, value := range model.NodeMergedSubWorkflowInputs(evalResult) {
		if key == "loop" {
			continue
		}
		iterInputs[key] = value
	}
	if len(e.subWorkflow.GetInputs()) > 0 {
		iterInputs = ApplyDefaultsForRuntime(iterInputs, e.subWorkflow.GetInputs())
	}
	// An unattended run stays unattended in the loop body. See unattended.go.
	propagateUnattended(e.workflowInputs, iterInputs)
	propagateActingIdentity(e.workflowInputs, iterInputs)
	propagateTrigger(e.workflowInputs, iterInputs)
	propagateFailure(e.workflowInputs, iterInputs)
	propagateProviderPreference(e.workflowInputs, iterInputs)
	propagateMemoryPolicy(e.workflowInputs, iterInputs, e.subWorkflow.GetMemory())
	setChildWrittenInputs(e.workflowInputs, iterInputs, e.childInputSources(evalResult, fromPresets))
	iterInputs["loop"] = map[string]interface{}{"iteration": e.iteration}
	iterInputs["iter"] = e.buildIterCtx()
	return iterInputs, nil
}

// syncIterationInputs re-applies the parent's live inputs to this iteration's
// inputs map before a step is re-dispatched in place after a pause. It writes
// IN PLACE: the iteration's step executor holds the same map, so the
// re-dispatched step evaluates its args (`model: "{{inputs.model}}"`) against
// the update.
//
// Signaled updates (update_workflow_state: the composer's model, mode, tools)
// land on the parent's map. buildIterationInputs COPIES that map when the
// iteration starts, so without this the re-dispatched step runs with the
// inputs the iteration began with. That is how chat dfd85515 stayed pinned to
// a disconnected Codex: the user switched to Claude and sent a message, the
// update landed, and the resumed step still asked for gpt-5.6-sol@codex.
//
//   - Inline body (inherit parent inputs): every parent key except the
//     iteration's own loop/iter context and the keys the loop's args set.
//   - Ref'd body (presets, args, defaults): only keys the body already has —
//     the body's own inputs are not the parent's.
//
// Replay: a history recorded before this replays the re-dispatch with a
// different INPUT than it recorded, which Temporal does not check — the
// command (ScheduleActivityTask, same id and type) matches, and its recorded
// result drives what follows. It is deliberately not behind workflow.GetVersion:
// a version is fixed once per run, so a chat paused today would never pass the
// gate and could not recover on its next message.
func (e *InlineLoopExecutor) syncIterationInputs(iterInputs map[string]interface{}) {
	inherit := e.inputPolicy() == core.InputPolicyInlineInheritParentInputs
	for key, parentValue := range e.workflowInputs {
		if key == "loop" || key == "iter" || key == InputKeyWrittenInputs || e.iterationOwnedKeys[key] {
			continue
		}
		current, exists := iterInputs[key]
		if !exists && !inherit {
			continue
		}
		if !exists || !reflect.DeepEqual(current, parentValue) {
			iterInputs[key] = parentValue
		}
	}
}

// syncRefdIterationInputs copies onto a ref'd body's inputs what the parent has
// for the same names. Not which of them are written: that is said for the
// body's own values (setChildWrittenInputs), and the parent's would count an
// arg made from a node's output.
func syncRefdIterationInputs(parent, iterInputs map[string]interface{}) {
	for key, parentValue := range parent {
		if key == InputKeyWrittenInputs {
			continue
		}
		if current, exists := iterInputs[key]; exists && !reflect.DeepEqual(current, parentValue) {
			iterInputs[key] = parentValue
		}
	}
}

// waitReleaseDue says when the tool batches of this loop's iterations must end
// their waits: only for a loop whose iteration boundary can park (spawn is set
// on a background spawn's own loop) or hand off (a top-level loop). Nil for
// every other loop (wait_release.go).
func (e *InlineLoopExecutor) waitReleaseDue(spawn *toolBatchHandoff) func() bool {
	switch {
	case e.childTracker == nil:
		return nil
	case spawn != nil:
		return e.childTracker.spawnWaitsDue
	case e.continueAsNewCheck != nil:
		return e.childTracker.rootWaitsDue
	}
	return nil
}

// executeIteration runs all nodes in the sub-workflow for a single iteration.
// Returns the evaluated workflow outputs when complete.
//
// askUserHandoff is set on a background spawn's own agent loop; pending is the
// tool batch a relaunched spawn parked inside, which this iteration re-enters
// at its execute_tools: seeded with the node outputs that batch started from,
// and triggered by the node that triggered it, so no call_llm runs.
func (e *InlineLoopExecutor) executeIteration(askUserHandoff *toolBatchHandoff, pending *PendingToolBatch) (map[string]interface{}, error) {
	// Create a fresh step outputs map for this iteration
	// This is scoped to the sub-workflow execution
	iterNodeOutputs := make(map[string]interface{})
	if pending != nil {
		for k, v := range pending.NodeOutputs {
			iterNodeOutputs[k] = v
		}
		if askUserHandoff != nil {
			progress := pending.Progress
			askUserHandoff.resume = &progress
		}
	}

	// Build iteration inputs from core semantic contract.
	iterInputs, err := e.buildIterationInputs()
	if err != nil {
		return nil, err
	}
	defer e.childTracker.holdArgKeys(iterInputs, e.iterationArgKeys(e.iterationOwnedKeys))()
	e.logger.Debug("[InlineLoop] Built iteration inputs",
		"loopID", e.loopID,
		"iteration", e.iteration,
		"inputPolicy", e.inputPolicy(),
		"inputKeys", getMapKeys(iterInputs),
	)

	// Create state machine for sub-workflow
	iterStateMachine := NewSimplifiedStateMachine(e.workflowID, e.subWorkflow).
		WithLoopScope(e.bodyScope).
		WithExecContext(e.execContext)

	// Create step executor for this iteration
	// Derive iteration-specific execution context
	// Loops are always passthrough — they inherit the parent's thread transparently.
	// Thread decisions belong on the child nodes (workflow/call_llm), not on the loop.
	var iterExecContext *ExecutionContext
	if e.execContext != nil {
		iterExecContext = e.execContext.ForIteration(e.iteration, true).
			WithLoop(e.loopID, e.iteration)
	}

	iterExecutor := NewStepExecutor(
		e.ctx,
		e.workflowID,
		e.chatID,
		e.workflowName,
		iterInputs,
		iterNodeOutputs,
		e.childTracker,
	).WithLoopContext(e.loopID, e.iteration).
		WithLoopBodyOutputs(e.prevIterOutputs).
		WithNodePathPrefix(e.nodePath()).
		WithExecContext(iterExecContext).
		WithProjectPath(e.projectPath).
		WithWorkflow(e.subWorkflow).
		WithPauseController(e.pauseCtrl).
		WithMakeThreadPauseCtrl(e.makeThreadPauseCtrl).
		WithThreadInterrupts(resolveThreadInterrupt(e.makeThreadInterrupt, e.threadInterrupt, e.GetThread())).
		WithMakeThreadInterrupt(e.makeThreadInterrupt).
		WithAskUserHandoff(askUserHandoff).
		WithWaitReleaseDue(e.waitReleaseDue(askUserHandoff))

	// Initialize with start event
	events := []*core.WorkflowEvent{{
		ID:           fmt.Sprintf("loop-%s-iter%d-start", e.loopID, e.iteration),
		WorkflowID:   e.workflowID,
		ChatID:       e.chatID,
		WorkflowName: e.workflowIdentity(),
		StepID:       "", // Empty = workflow started
		Data:         iterInputs,
	}}
	if pending != nil {
		// Re-enter the parked batch: replay only the completion that
		// triggered its execute_tools.
		triggerData, _ := pending.NodeOutputs[pending.TriggerStepID].(map[string]interface{})
		events = []*core.WorkflowEvent{{
			ID:           fmt.Sprintf("loop-%s-iter%d-resume-%s", e.loopID, e.iteration, pending.TriggerStepID),
			WorkflowID:   e.workflowID,
			ChatID:       e.chatID,
			WorkflowName: e.workflowIdentity(),
			StepID:       pending.TriggerStepID,
			Data:         triggerData,
		}}
	}
	// Track running steps for this iteration
	var runningSteps []*RunningStep

	// Initialize join state for the sub-workflow
	joinState := NewJoinState()
	joinState.InitializeJoins(e.subWorkflow)

	// The last verdict a node of this iteration's body declares
	// (loop_outcome.go).
	var verdict bodyVerdict

	// Main execution loop for this iteration
	for {
		// Yield to the Temporal scheduler to prevent deadlock detection during replay.
		_ = workflow.Sleep(e.ctx, 0)

		// Check for workflow cancellation at the start of each execution cycle
		if e.ctx.Err() != nil {
			e.logger.Info("[InlineLoop] Workflow cancelled during iteration execution",
				"loopID", e.loopID,
				"iteration", e.iteration,
			)
			return nil, e.ctx.Err()
		}

		// Check for pause signal at step boundary within iteration
		e.pauseCtrl.DoCheckPause(e.ctx)

		// Sync workflow params from parent inputs before edge evaluation.
		// This ensures signaled updates (e.g., mode changes) take effect immediately.
		// Only needed for ref'd workflows. Inline workflows inherit parent inputs
		// directly each iteration, so they're already in sync — except for a
		// step re-dispatched in place after a pause, which syncIterationInputs
		// covers at the re-dispatch.
		if e.inputPolicy() == core.InputPolicyRefPresetsArgsDefaults {
			syncRefdIterationInputs(e.workflowInputs, iterInputs)
		}

		// Process join events
		events = processJoinEvents(events, joinState, e.subWorkflow, e.workflowID, e.chatID, e.workflowIdentity(), iterNodeOutputs, e.logger, nil, func(joinID string) {
			recordJoinSatisfied(e.ctx, joinNodePath(e.nodePath(), joinID))
		}, workflow.Now(e.ctx))
		// Find triggered steps
		backfillNodeOutputsFromEvents(events, iterNodeOutputs)
		triggeredSteps, err := iterStateMachine.FindTriggeredNodes(events, iterNodeOutputs, iterInputs)
		if err != nil {
			return nil, fmt.Errorf("find triggered steps for loop %s iteration %d: %w", e.loopID, e.iteration, err)
		}
		triggeredIDs := make([]string, len(triggeredSteps))
		for i, ts := range triggeredSteps {
			triggeredIDs[i] = ts.Node.GetId()
		}
		e.logger.Debug("[InlineLoop] Found triggered steps",
			"loopID", e.loopID,
			"iteration", e.iteration,
			"triggeredCount", len(triggeredSteps),
			"triggeredIDs", triggeredIDs,
			"nodeOutputsKeys", getMapKeys(iterNodeOutputs),
		)
		events = nil

		// Execute triggered steps
		for _, step := range triggeredSteps {
			// Skip joins - handled above
			if step.Node.GetType() == model.NodeTypeJoin {
				continue
			}

			// Check node condition - if false, skip execution
			skipped, skipEvt, condErr := skipNodeIfConditionFalse(
				e.ctx, step.Node, iterNodeOutputs, iterInputs,
				e.workflowID, e.chatID, e.workflowIdentity(), e.execContext, e.logger,
				e.bodyScope(),
				e.nodePath(),
			)
			if condErr != nil {
				return nil, condErr
			}
			if skipped {
				events = append(events, skipEvt)
				continue
			}
			verdict.note(step.Node)

			// Handle nested loops inline (recursively)
			if step.Node.GetType() == model.NodeTypeLoop {
				e.logger.Debug("[InlineLoop] Executing nested loop",
					"loopID", e.loopID,
					"iteration", e.iteration,
					"nestedLoopID", step.Node.GetId(),
				)

				nestedContract, nestedContractErr := e.subWorkflowSemantics.RequireContractForNode(step.Node.GetId(), model.NodeTypeLoop)
				if nestedContractErr != nil {
					return nil, nestedContractErr
				}
				nestedExecutor, err := NewInlineLoopExecutor(
					e.ctx,
					e.workflowID,
					e.chatID,
					e.workflowIdentity(),
					iterInputs,
					iterNodeOutputs,
					e.childTracker,
					step,
				)
				if err != nil {
					return nil, fmt.Errorf("failed to create nested loop executor for %s: %w", step.Node.GetId(), err)
				}

				// Pass thread tracker, exec context, spawn config, and activity ID prefix to nested loop
				// Propagate our prefix to ensure nested loop activities are also unique
				if e.activityIDPrefix != "" {
					nestedExecutor = nestedExecutor.WithActivityIDPrefix(e.activityIDPrefix)
				}
				nestedExecutor = nestedExecutor.WithNodePathPrefix(e.nodePath())
				nestedExecutor = nestedExecutor.WithThreadTracker(e.threadTracker)
				if iterExecContext != nil {
					nestedExecutor = nestedExecutor.WithExecContext(iterExecContext)
				}
				if e.projectPath != "" {
					nestedExecutor = nestedExecutor.WithProjectPath(e.projectPath)
				}
				nestedExecutor = nestedExecutor.WithPauseController(e.pauseCtrl).
					WithMakeThreadPauseCtrl(e.makeThreadPauseCtrl).
					WithThreadInterrupts(resolveThreadInterrupt(e.makeThreadInterrupt, e.threadInterrupt, nestedExecutor.GetThread())).
					WithMakeThreadInterrupt(e.makeThreadInterrupt).
					WithInvocationContract(nestedContract)

				nestedOutput, err := nestedExecutor.Execute()
				var toleratedLoop map[string]interface{}
				if err != nil {
					out, ok := toleratedFailure(step.Node, err)
					if !ok {
						return nil, fmt.Errorf("nested loop %s failed: %w", step.Node.GetId(), err)
					}
					logToleratedFailure(e.logger, step.Node.GetId(), err)
					recordToleratedFailure(e.ctx, e.toleratedScope(step.Node.GetId(), e.iteration), err)
					toleratedLoop = out
				}

				nestedOutputMap := model.ProtoLoopOutputToMap(nestedOutput)
				if toleratedLoop != nil {
					nestedOutputMap = toleratedLoop
				}

				// Store nested loop output
				iterNodeOutputs[step.Node.GetId()] = nestedOutputMap

				// Create completion event
				// No timestamp - loopID + iteration + nodeID is deterministically unique
				events = append(events, &core.WorkflowEvent{
					ID:           fmt.Sprintf("nested-loop-complete-%s-iter%d-%s", e.loopID, e.iteration, step.Node.GetId()),
					WorkflowID:   e.workflowID,
					ChatID:       e.chatID,
					WorkflowName: e.workflowIdentity(),
					StepID:       step.Node.GetId(),
					Data:         nestedOutputMap,
				})
				continue
			}

			// Handle workflow nodes inline
			if step.Node.GetType() == model.NodeTypeWorkflow {
				e.logger.Debug("[InlineLoop] Executing inline workflow",
					"loopID", e.loopID,
					"iteration", e.iteration,
					"stepID", step.Node.GetId(),
					"stepType", step.Node.GetType(),
				)

				// Use helpers for consistent context building
				nestedIterCtx := e.buildIterCtx()

				// Evaluate node config
				evalResult, err := EvaluateNodeConfig(
					step.Node,
					iterNodeOutputs,
					e.workflowID,
					e.workflowIdentity(),
					iterInputs,
					nestedIterCtx,
					loopBodyOutputs(e.prevIterOutputs),
					e.execContext,
				)
				if err != nil {
					e.logger.Error("[InlineLoop] Failed to evaluate workflow step config",
						"stepID", step.Node.GetId(),
						"error", err,
					)
					// Fail fast - CEL evaluation errors should halt the workflow, not silently continue
					return nil, fmt.Errorf("step %s config evaluation failed: %w", step.Node.GetId(), err)
				}

				// Create inline workflow executor
				inlineExecutor, err := NewInlineWorkflowExecutor(
					e.ctx,
					e.workflowID,
					e.chatID,
					e.workflowIdentity(),
					iterInputs,
					iterNodeOutputs,
					e.childTracker,
					step.Node,
					evalResult,
					e.loopID,
					e.iteration,
				)
				if err != nil {
					e.logger.Error("[InlineLoop] Failed to create inline workflow executor",
						"stepID", step.Node.GetId(),
						"error", err,
					)
					// Fail fast - executor creation errors should halt the workflow
					return nil, fmt.Errorf("failed to create executor for step %s: %w", step.Node.GetId(), err)
				}

				contract, contractErr := e.subWorkflowSemantics.RequireContractForNode(step.Node.GetId(), model.NodeTypeWorkflow)
				if contractErr != nil {
					return nil, contractErr
				}
				if contract.WorkflowIdentity == "" {
					return nil, fmt.Errorf("missing workflow identity in core semantics contract for nested loop step %q", step.Node.GetId())
				}

				// Build child execution context for this inline workflow
				var childExecCtx *ExecutionContext
				if iterExecContext != nil {
					childExecCtx = workflowNodeContext(e.ctx, e.childTracker, iterExecContext, step.Node, joinNodePath(e.nodePath(), step.Node.GetId()), model.NodeThreadMode(evalResult), contract.WorkflowIdentity, model.NodeThreadMemo(evalResult))

					// Set thread title: use node ID, with ordinal for loop iterations
					childExecCtx.ThreadTitle = step.Node.GetId()
					if e.iteration >= 0 {
						childExecCtx.ThreadTitle = fmt.Sprintf("%s #%d", step.Node.GetId(), e.iteration+1)
					}

					// Create child thread and optionally save inject message
					// For non-inherit modes, this creates the thread with proper fork metadata
					if model.NodeThreadMode(evalResult) != model.ThreadModeInherit {
						injectMsg := buildInjectMessageConfig(model.NodeInjectConfig(evalResult), e.logger)

						parentWorkflowID := ""
						if iterExecContext.Parent != nil {
							parentWorkflowID = iterExecContext.Parent.WorkflowID
						}

						var loopIter *int64
						if e.iteration >= 0 {
							iter := int64(e.iteration)
							loopIter = &iter
						}

						if initErr := initChildWorkflow(ChildWorkflowInitOpts{
							Ctx:                  e.ctx,
							ChatID:               e.chatID,
							ParentWorkflowID:     parentWorkflowID,
							ChildWorkflowID:      e.workflowID, // Inline workflows use parent's workflow ID
							ChildThreadID:        childExecCtx.Thread,
							ExcludeAmbientMemory: childExecCtx.ExcludeAmbientMemory || model.NodeThreadConfig(evalResult).GetExcludeAmbientMemory(),
							WorkflowName:         contract.WorkflowIdentity,
							ThreadTitle:          ptr.StringIfNotEmpty(childExecCtx.ThreadTitle),
							ThreadMode:           model.NodeThreadMode(evalResult),
							ForkFromThread:       childExecCtx.ForkedFrom,
							ParentThread:         iterExecContext.Thread,
							SpawnedByNodeID:      step.Node.GetId(),
							LoopIteration:        loopIter,
							InjectMessage:        injectMsg,
							Logger:               e.logger,
						}); initErr != nil {
							e.logger.Error("[InlineLoop] Failed to initialize child workflow thread",
								"stepID", step.Node.GetId(),
								"error", initErr,
							)
							return nil, fmt.Errorf("failed to initialize child workflow thread for step %s: %w", step.Node.GetId(), initErr)
						}
					} else if flatInput := buildInjectSaveMessageInput(e.chatID, childExecCtx.Thread, e.workflowID, model.NodeInjectConfig(evalResult), e.logger); flatInput != nil {
						// For inherit mode, just save the inject message (thread already exists)
						activityCtx := workflow.WithActivityOptions(e.ctx, workflow.ActivityOptions{
							StartToCloseTimeout: 30 * time.Second,
							RetryPolicy: &temporal.RetryPolicy{
								InitialInterval:    time.Second,
								BackoffCoefficient: 2.0,
								MaximumInterval:    10 * time.Second,
								MaximumAttempts:    3,
							},
						})
						rtx := types.RuntimeContext{
							ChatID:      e.chatID,
							Thread:      childExecCtx.Thread,
							WorkflowID:  e.workflowID,
							Attribution: runAttributionFrom(e.ctx),
						}
						saveInput := types.ActivityInput{Runtime: rtx, Node: buildSaveMessageNode(flatInput)}
						_ = workflow.ExecuteActivity(activityCtx, "SaveMessage", saveInput).Get(e.ctx, nil)
						e.logger.Debug("[InlineLoop] Pre-saved inject message to inherited thread",
							"stepID", step.Node.GetId(),
							"thread", childExecCtx.Thread,
						)
					}

					inlineExecutor = inlineExecutor.WithExecContext(childExecCtx)
				}
				// A sub-workflow node's own project.path wins over the path
				// inherited from the loop, exactly as it does at the top level
				// (workflow.go). Without this the node's project block was
				// silently ignored inside a loop body.
				if childProjectPath := subWorkflowProjectPath(e.projectPath, evalResult, childExecCtx); childProjectPath != "" {
					inlineExecutor = inlineExecutor.WithProjectPath(childProjectPath)
				}
				inlineExecutor = inlineExecutor.WithPauseController(e.pauseCtrl).
					WithNodePathPrefix(e.nodePath()).
					WithMakeThreadPauseCtrl(e.makeThreadPauseCtrl).
					WithThreadInterrupts(resolveThreadInterrupt(e.makeThreadInterrupt, e.threadInterrupt, inlineExecutor.GetThread())).
					WithMakeThreadInterrupt(e.makeThreadInterrupt).
					WithInvocationContract(contract)

				// Execute workflow inline
				inlineOutput, err := inlineExecutor.Execute()
				tolerated := false
				if err != nil {
					out, ok := toleratedFailure(step.Node, err)
					if !ok {
						logFailure(e.logger, err, "[InlineLoop] Inline workflow execution failed",
							"stepID", step.Node.GetId(),
							"error", err,
						)
						// Propagate the error - let the loop handle retry/failure
						return nil, fmt.Errorf("inline workflow %s failed: %w", step.Node.GetId(), err)
					}
					logToleratedFailure(e.logger, step.Node.GetId(), err)
					recordToleratedFailure(e.ctx, e.toleratedScope(step.Node.GetId(), e.iteration), err)
					inlineOutput, tolerated = out, true
				}

				// Store output for edge routing
				if !tolerated {
					inlineOutput = publishWorkflowNodeOutputs(e.ctx, step.Node, inlineOutput)
					reportNodeExecution(e.ctx, iterExecContext, joinNodePath(e.nodePath(), step.Node.GetId()), model.NodeTypeWorkflow)
				}
				iterNodeOutputs[step.Node.GetId()] = inlineOutput

				// Execute save_message if configured on the inline workflow node
				// IMPORTANT: Use iterExecContext (the loop iteration's context), not childExecCtx,
				// so that save_message saves to the loop's thread, not the forked child's thread.
				// The save_message is declared on the node in the loop's inline workflow, so it
				// should act in the loop's context. Not for a tolerated failure.
				if step.Node.GetSaveMessage() != nil && !tolerated {
					_, err := ExecuteSaveMessageForNode(
						e.ctx,
						step.Node,
						inlineOutput,
						e.workflowID,
						e.workflowIdentity(),
						e.chatID,
						iterInputs,
						iterExecContext, // Use loop iteration's context so save_message saves to loop's thread
						e.loopID,
						e.iteration,
					)
					if err != nil {
						e.logger.Error("[InlineLoop] save_message failed for inline workflow",
							"loopID", e.loopID,
							"iteration", e.iteration,
							"stepID", step.Node.GetId(),
							"error", err,
						)
						// Same as the node's own failure above: let the loop handle it.
						return nil, fmt.Errorf("save_message for inline workflow %s: %w", step.Node.GetId(), err)
					}
				}

				e.logger.Debug("[InlineLoop] Stored workflow output",
					"loopID", e.loopID,
					"iteration", e.iteration,
					"stepID", step.Node.GetId(),
					"outputKeys", getMapKeys(inlineOutput),
				)

				// Create completion event
				events = append(events, &core.WorkflowEvent{
					ID:           fmt.Sprintf("workflow-complete-%s-%d", step.Node.GetId(), workflow.Now(e.ctx).UnixNano()),
					WorkflowID:   e.workflowID,
					ChatID:       e.chatID,
					WorkflowName: e.workflowIdentity(),
					StepID:       step.Node.GetId(),
					Data:         inlineOutput,
				})
				continue
			}

			// Handle approval nodes inline (signal-based), exactly as
			// InlineWorkflowExecutor does for a sub-workflow body. Without this
			// the node reaches StepExecutor, which fails it as a bug and pauses
			// the run after retry exhaustion.
			if step.Node.GetType() == model.NodeTypeApproval {
				exec, err := approvalExecutionFromNode(
					step.Node, iterNodeOutputs, iterInputs,
					e.workflowID, e.workflowIdentity(), e.buildIterCtx(),
					loopBodyOutputs(e.prevIterOutputs), iterExecContext, e.chatID,
					e.loopID, e.iteration,
					joinNodePath(e.nodePath(), step.Node.GetId()),
					e.logger,
				)
				if err != nil {
					return nil, fmt.Errorf("approval %s failed: %w", step.Node.GetId(), err)
				}
				approvalOutput, err := executeApprovalSignalFlow(e.ctx, exec)
				if err != nil {
					return nil, fmt.Errorf("approval %s failed: %w", step.Node.GetId(), err)
				}
				// Reported once resolved: the wait is never charged.
				reportNodeExecution(e.ctx, iterExecContext, exec.NodePath, model.NodeTypeApproval)
				iterNodeOutputs[step.Node.GetId()] = approvalOutput
				events = append(events, &core.WorkflowEvent{
					ID:           fmt.Sprintf("loop-%s-iter%d-approval-%s", e.loopID, e.iteration, step.Node.GetId()),
					WorkflowID:   e.workflowID,
					ChatID:       e.chatID,
					WorkflowName: e.workflowIdentity(),
					StepID:       step.Node.GetId(),
					Data:         approvalOutput,
				})
				continue
			}

			e.logger.Debug("[InlineLoop] Executing step",
				"loopID", e.loopID,
				"iteration", e.iteration,
				"stepID", step.Node.GetId(),
			)

			// Start step execution - StepID used as tracking key
			running := iterExecutor.Start(step)
			runningSteps = append(runningSteps, running)
		}

		// Check completion
		if len(runningSteps) == 0 && len(events) == 0 {
			// Keys only: node outputs carry LLM text and tool results, which
			// stay in the DB and never go to logs.
			e.logger.Debug("[InlineLoop] Iteration complete, evaluating outputs",
				"loopID", e.loopID,
				"iteration", e.iteration,
				"nodeOutputsKeys", getMapKeys(iterNodeOutputs),
			)

			// Build workflow context for output evaluation
			workflowContext := buildWorkflowContext(e.workflowID, e.workflowIdentity(), e.chatID, iterInputs, e.execContext)

			// Evaluate sub-workflow outputs
			outputs, err := EvaluateDeclaredOutputs(e.subWorkflow.GetOutputs(), iterNodeOutputs, workflowContext, e.subWorkflow, e.logger)
			if err != nil {
				e.logger.Error("[InlineLoop] Failed to evaluate outputs",
					"loopID", e.loopID,
					"iteration", e.iteration,
					"error", err,
				)
				return nil, fmt.Errorf("failed to evaluate sub-workflow outputs: %w", err)
			}

			e.logger.Debug("[InlineLoop] Outputs evaluated",
				"loopID", e.loopID,
				"iteration", e.iteration,
				"outputKeys", getMapKeys(outputs),
			)

			// An iteration that ended on a declared failure is recorded, or
			// fails when the loop propagates its outcome (loop_outcome.go).
			if err := e.settleIterationOutcome(e.ctx, verdict, e.iteration); err != nil {
				return nil, err
			}

			return outputs, nil
		}

		// Wait for step completions
		if len(runningSteps) > 0 && !routePendingFirst(e.ctx, len(events)) {
			completedSteps := waitForStepCompletions(e.ctx, runningSteps)

			for _, running := range completedSteps {
				stepEvent := iterExecutor.HandleCompletion(running)
				runningSteps = removeRunningStep(runningSteps, running)

				// Handle CanceledError - the activity was cancelled by the shared
				// activityCtx (i.e. the user paused). Block until resume HERE and
				// re-dispatch just this step, keeping the iteration's frame — and
				// its position — on the stack.
				//
				// See the matching comment in inline_workflow_executor.go: this
				// used to return the error, unwinding to the top-level retryLoop,
				// which re-entered the node and re-ran its on-entry side effects.
				if stepEvent.Error != nil {
					var canceledErr *temporal.CanceledError
					if errors.As(stepEvent.Error, &canceledErr) {
						e.logger.Info("[InlineLoop] Activity cancelled, blocking until resume then retrying in place",
							"stepID", running.StepID,
							"iteration", e.iteration,
							"cause", iterExecutor.cancelCause(running),
						)
						e.pauseCtrl.DoCheckPause(e.ctx)
						// A genuine CancelWorkflow (not a pause) must still unwind.
						if e.ctx.Err() != nil {
							return nil, e.ctx.Err()
						}
						if stoppedMidStep(e.ctx, e.pauseCtrl) {
							return nil, ErrThreadCancelled
						}
						// Yield so replay does not trip deadlock detection.
						_ = workflow.Sleep(e.ctx, 0)
						// The user may have changed the model (or mode, tools)
						// while paused — usually to recover from the failure
						// that paused it. Re-dispatch with that, not the
						// inputs this iteration started with.
						e.syncIterationInputs(iterInputs)
						// A call_llm the pause cut off continues its partial;
						// a tool batch an interrupt cancelled is settled
						// instead of run again (interrupt_settle.go).
						iterExecutor.noteCancelled(running)
						newRunning := iterExecutor.Start(&core.TriggeredNode{
							Node:  running.Node,
							Event: running.Event,
						})
						runningSteps = append(runningSteps, newRunning)
						continue
					}
				}

				// A ladder spent entirely on heartbeat RPC failures is not a
				// failed step — the activity was streaming normally and the SDK
				// killed it because a round trip to the Temporal server missed
				// its deadline. Pausing the chat for that shows the user an
				// error they cannot act on. Re-dispatch with a fresh ladder
				// instead, bounded so a server that is truly down still pauses.
				if stepEvent.RetryExhausted && heartbeatCancelExhausted(stepEvent.Error) &&
					e.heartbeatRestarts.grantRestart(running.StepID) {
					e.logger.Warn("[InlineLoop] Retry ladder consumed by heartbeat RPC failures; re-dispatching with a fresh ladder instead of pausing",
						"loopID", e.loopID,
						"iteration", e.iteration,
						"stepID", running.StepID,
						"restart", e.heartbeatRestarts[running.StepID],
						"maxRestarts", maxHeartbeatLadderRestarts,
						"error", stepEvent.Error,
					)
					_ = workflow.Sleep(e.ctx, 0)
					newRunning := iterExecutor.Start(&core.TriggeredNode{
						Node:  running.Node,
						Event: running.Event,
					})
					runningSteps = append(runningSteps, newRunning)
					continue
				}

				// Handle retry exhaustion - pause workflow and retry on resume.
				// This handles rate limits, transient errors, etc. that exhaust
				// Temporal's retry budget.
				if stepEvent.RetryExhausted {
					// An on_failure handler never parks: the run is already
					// failed and nothing will resume it.
					if e.pauseCtrl.failsFast() {
						recordFailedNode(e.ctx, joinNodePath(e.nodePath(), running.StepID), e.iteration+1)
						return nil, stepEvent.Error
					}
					// A provider usage limit holds the step, root or sub-agent,
					// until the limit resets; see usage_limit_wait.go.
					if waited := e.pauseCtrl.waitOutUsageLimit(e.ctx, e.threadForError(), running.StepID, stepEvent.Error); waited.Handled {
						if waited.Err != nil {
							return nil, waited.Err
						}
						e.syncIterationInputs(iterInputs)
						// A message that ended the wait is read by the retried
						// turn, so the loop-exit gate measures from here.
						if waited.MessageRead && e.turnBaseline != nil {
							thread := e.GetThread()
							e.turnBaseline = &detachedSpawnBaseline{
								completions: e.childTracker.detachedCompletionCount(thread),
								wakes:       e.childTracker.threadWakeCount(thread),
								reports:     e.childTracker.detachedReportCount(thread),
							}
						}
						newRunning := iterExecutor.Start(&core.TriggeredNode{
							Node:  running.Node,
							Event: running.Event,
						})
						runningSteps = append(runningSteps, newRunning)
						continue
					}
					// A sub-agent ends alone and reports to its parent; only
					// the root pauses the run. See failsAlone.
					if e.pauseCtrl.failsAlone(e.ctx) {
						exhaustion := retryExhaustionError{
							ChatID:       e.chatID,
							WorkflowID:   e.workflowID,
							WorkflowName: e.workflowName,
							Message:      stepEvent.Error.Error(),
							Thread:       e.threadForError(),
							Err:          stepEvent.Error,
						}
						// Unless a message reached it after this turn began:
						// then it takes the turn that message is owed, on
						// whatever the user has changed since (as a paused
						// main thread does on resume).
						if retriesForUnreadMessage(e.ctx, e.childTracker, exhaustion) {
							e.logger.Info("[InlineLoop] Sub-agent step failed with a message unread; retrying in place for it",
								"loopID", e.loopID,
								"iteration", e.iteration,
								"stepID", running.StepID,
								"thread", e.threadForError(),
								"error", stepEvent.Error,
							)
							e.syncIterationInputs(iterInputs)
							// The retry reads the mailbox and history afresh,
							// so it is what the loop-exit gate measures from:
							// a doorbell it answers must not buy another turn.
							if e.turnBaseline != nil {
								thread := e.GetThread()
								e.turnBaseline = &detachedSpawnBaseline{
									completions: e.childTracker.detachedCompletionCount(thread),
									wakes:       e.childTracker.threadWakeCount(thread),
									reports:     e.childTracker.detachedReportCount(thread),
								}
							}
							newRunning := iterExecutor.Start(&core.TriggeredNode{
								Node:  running.Node,
								Event: running.Event,
							})
							runningSteps = append(runningSteps, newRunning)
							continue
						}
						logSubAgentEnd(e.logger, stepEvent.Error, "[InlineLoop] Sub-agent step failed; ending this agent and reporting to its parent",
							"loopID", e.loopID,
							"iteration", e.iteration,
							"stepID", running.StepID,
							"thread", e.threadForError(),
							"error", stepEvent.Error,
						)
						return nil, endSubAgent(e.ctx, exhaustion, running.StepID)
					}

					// Unless pausing would only hold the run for nothing: see
					// endsRunInsteadOfPausing.
					if endErr := e.pauseCtrl.endsRunInsteadOfPausing(running.StepID, stepEvent.Error); endErr != nil {
						recordFailedNode(e.ctx, joinNodePath(e.nodePath(), running.StepID), e.iteration+1)
						return nil, endErr
					}

					e.logger.Warn("[InlineLoop] Activity exhausted retries; pausing until resume",
						"loopID", e.loopID,
						"iteration", e.iteration,
						"stepID", running.StepID,
						"error", stepEvent.Error,
					)

					// Emit error to UI so user knows what happened
					errorCtx := workflow.WithActivityOptions(e.ctx, workflow.ActivityOptions{
						StartToCloseTimeout: 30 * time.Second,
						RetryPolicy: &temporal.RetryPolicy{
							MaximumAttempts: 3,
						},
					})
					var errorResult map[string]interface{}
					errStr := stepEvent.Error.Error()
					exhaustion := retryExhaustionError{
						ChatID:       e.chatID,
						WorkflowID:   e.workflowID,
						WorkflowName: e.workflowName,
						Message:      errStr,
						Thread:       e.threadForError(),
						Err:          stepEvent.Error,
					}
					if summary := extractLLMErrorSummary(errStr); summary != "" {
						exhaustion.Summary = summary + ". Workflow paused — send a message to retry."
					}
					_ = workflow.ExecuteActivity(errorCtx, "WorkflowError", exhaustion.payload()).Get(e.ctx, &errorResult)

					// Update DB status to paused
					_ = notifyWorkflowStatus(e.ctx, e.chatID, e.workflowID, e.workflowName, "paused", "", "", nil)

					// Self-pause and block until resume
					e.pauseCtrl.DoRequestPauseFor(stepEvent.Error)
					e.pauseCtrl.DoCheckPause(e.ctx)
					// An unattended run whose pause outlived its self-resume
					// ladder ends here, with the cause (pause_coordinator.go).
					if gaveUp := e.pauseCtrl.gaveUp(); gaveUp != nil {
						recordFailedNode(e.ctx, joinNodePath(e.nodePath(), running.StepID), e.iteration+1)
						return nil, gaveUp
					}
					_ = workflow.Sleep(e.ctx, 0)

					// Resumed! Update DB status back to running
					_ = notifyWorkflowStatus(e.ctx, e.chatID, e.workflowID, e.workflowName, "started", "", "", &workflowStatusOpts{Resumed: true})

					e.logger.Info("[InlineLoop] Resumed after pause, retrying step",
						"loopID", e.loopID,
						"iteration", e.iteration,
						"stepID", running.StepID,
					)

					// Retry the step with whatever the user changed while it
					// was paused (see the cancelled branch above).
					e.syncIterationInputs(iterInputs)
					triggeredNode := &core.TriggeredNode{
						Node:  running.Node,
						Event: running.Event,
					}
					newRunning := iterExecutor.Start(triggeredNode)
					runningSteps = append(runningSteps, newRunning)
					continue
				}

				if routingErr := EnsureStepEventRoutable(stepEvent); routingErr != nil {
					recordFailedNode(e.ctx, joinNodePath(e.nodePath(), stepEvent.StepID), e.iteration+1)
					logFailure(e.logger, routingErr, "[InlineLoop] Step failed, aborting iteration",
						"loopID", e.loopID,
						"iteration", e.iteration,
						"stepID", stepEvent.StepID,
						"retryExhausted", stepEvent.RetryExhausted,
						"isTerminal", isTerminalError(routingErr),
						"error", routingErr,
					)
					return nil, routingErr
				}

				// The step got through, so forget any ladders it lost to an
				// earlier burst.
				e.heartbeatRestarts.clear(stepEvent.StepID)

				if stepEvent.StepID != "" && stepEvent.Data != nil {
					iterNodeOutputs[stepEvent.StepID] = stepEvent.Data
				}
				events = append(events, stepEvent.ToEvent())
			}
		}
	}
}

// evaluateWhileCondition evaluates the "while" CEL expression against iteration outputs.
// Returns true if the loop should continue, false if it should exit.
// EXPLICIT NAMESPACE MODEL:
//   - outputs.*: Sub-workflow outputs from the current iteration
//   - iter.*: Loop iteration context (iter.iteration)
//   - inputs.*: Workflow inputs (for iteration limits like inputs.max_turns)
//   - nodes.*: the PARENT scope's node outputs (the scope the loop node lives
//     in). Omitting it made every `while` that reads nodes.* fail "no such
//     key" after iteration 0.
//   - workflow.*: workflow metadata, available at every site.
func (e *InlineLoopExecutor) evaluateWhileCondition(outputs map[string]interface{}) (bool, error) {
	whileExpr := model.DirectCelExpr(model.GetLoopArgs(e.loopStep.Node).GetWhile())

	e.logger.Debug("[InlineLoop] Evaluating while condition",
		"loopID", e.loopID,
		"iteration", e.iteration-1,
		"while", whileExpr,
		"outputKeys", getMapKeys(outputs),
	)

	// outputs is declared to CEL iff the field is non-nil, and a while
	// condition always has it in scope — an iteration that produced no
	// outputs is an empty map (loopBodyOutputs), not an undeclared namespace.
	ctx := &wfcel.LoopEvalContext{
		Iter:     e.buildIterContextModel(),
		Outputs:  loopBodyOutputs(outputs),
		Inputs:   e.workflowInputs,
		Nodes:    e.nodeOutputs,
		Workflow: e.celWorkflow(),
	}
	result, err := wfcel.EvaluateBool(whileExpr, ctx)
	if err != nil {
		e.logger.Debug("[InlineLoop] While condition CEL error",
			"loopID", e.loopID,
			"while", whileExpr,
			"error", err,
		)
		return false, err
	}

	e.logger.Debug("[InlineLoop] While condition evaluated",
		"loopID", e.loopID,
		"while", whileExpr,
		"result", result,
	)

	return result, nil
}

// isTerminalError checks if an error should stop the loop entirely.
// Terminal errors are non-retryable and indicate a fundamental failure
// that won't be fixed by retrying (e.g., auth errors, validation errors).
func isTerminalError(err error) bool {
	if err == nil {
		return false
	}

	// Check for Temporal ApplicationError with TerminalError type
	// The error chain is: ActivityError -> ApplicationError (TerminalError)
	var appErr *temporal.ApplicationError
	if errors.As(err, &appErr) {
		// Check both Type() and NonRetryable() flag
		if appErr.Type() == "TerminalError" || appErr.NonRetryable() {
			return true
		}
	}

	return false
}
