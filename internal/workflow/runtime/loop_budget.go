// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/reliant-labs/reliant/internal/workflow/stopreason"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// A LOOP'S BUDGET (LoopArgs.budget) COUNTS EVERYTHING ITS BODY RUNS.
//
// The loop attaches a meter to its workflow context. Every nested body and
// every sub-agent runs on a context derived from that one, so each completed
// step charges the meters of all the budgets it runs under. Nothing is
// interrupted: a loop looks at the budgets it runs under when an iteration
// ends and it would go on, and ends instead when one is used up. The turn's
// tool calls have then settled, so the thread is left as any finished turn
// leaves it. A sub-agent's loop stops at its own boundary the same way.
//
// A loop always takes a turn before it looks, one resumed after a
// continue-as-new included: its outputs are its last turn's, and the successor
// holds none. So nothing starts or restarts a sub-agent's loop on a used-up
// budget, except the input of someone other than the run's own agents, which
// buys one turn.
//
// Within a run, a sub-agent's own budget lasts until it has finished: when its
// loop runs again, for a message, after a passing error or because it is resumed
// after a failure, it goes on with what is left of it. One that has stopped takes
// it along when the run continues as one that resumes stopped agents.
//
// An agent that is started again is a new one on the same thread, with a budget
// of its own or none. From then on, what the sub-agents it started before use
// counts towards what is above them now (budgetAbove).

// loopBudgetChangeID gates enforcing a loop's budget (workflow.GetVersion),
// asked once when a loop that sets one starts: a run recorded by a worker that
// did not know the field ran on past it.
const loopBudgetChangeID = "loop-budget"

// budgetHoldsForRestartsChangeID gates what keeps a sub-agent from taking turns
// on a used-up budget (workflow.GetVersion), asked only where it changes what
// the run does: a history recorded before it replays as it was.
const budgetHoldsForRestartsChangeID = "budget-holds-for-restarts"

// stoppedAgentKeepsBudgetChangeID gates a run taking over the budgets its
// predecessor's stopped sub-agents set themselves (workflow.GetVersion), asked
// only where there are any (SpawnHandoff.OwnBudgets, and from then on
// LoopBudgetState.ParentThread). A worker that predates the fields ignores them,
// and the history it records replays as it was.
const stoppedAgentKeepsBudgetChangeID = "stopped-agent-keeps-own-budget"

func stoppedAgentKeepsBudget(ctx workflow.Context) bool {
	return workflow.GetVersion(ctx, stoppedAgentKeepsBudgetChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion
}

// subAgentsFollowAgentChangeID gates counting what a sub-agent uses towards the
// budgets above it as they are now (workflow.GetVersion), asked only where those
// are not the ones it was started under: a history recorded before it replays as
// it was.
const subAgentsFollowAgentChangeID = "sub-agents-follow-agent-budget"

func budgetHoldsForRestarts(ctx workflow.Context) bool {
	return workflow.GetVersion(ctx, budgetHoldsForRestartsChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion
}

const (
	budgetReachedCost      = "cost"
	budgetReachedMinutes   = "minutes"
	budgetReachedToolCalls = "tool_calls"
)

const nanosPerUSD = 1e9

// LoopBudgetState is one loop's budget and what it has used, as a
// continue-as-new carries it.
type LoopBudgetState struct {
	// Key names the loop: its thread and node path.
	Key    string `json:"key"`
	Thread string `json:"thread,omitempty"`
	// Parent is the Key of the budget this loop itself runs under.
	Parent       string `json:"parent,omitempty"`
	MaxCostNanos int64  `json:"max_cost_nanos,omitempty"`
	MaxMinutes   int64  `json:"max_minutes,omitempty"`
	MaxToolCalls int64  `json:"max_tool_calls,omitempty"`
	CostNanos    int64  `json:"cost_nanos,omitempty"`
	ToolCalls    int64  `json:"tool_calls,omitempty"`
	StartedAtMs  int64  `json:"started_at_ms,omitempty"`
	// Unmeasured: a model call reported no cost, so CostNanos is not what was
	// spent.
	Unmeasured bool `json:"unmeasured,omitempty"`
	// Spawn is the tool call of the sub-agent whose loop this is, "" for a loop
	// of the run itself.
	Spawn string `json:"spawn,omitempty"`
	// ParentThread is the thread of the agent that started that sub-agent, for
	// a budget that one took along when it was stopped. What this loop runs
	// under is looked up from there where Parent names none of this run.
	ParentThread string `json:"parent_thread,omitempty"`
}

// budgetMeter is one running loop's budget.
type budgetMeter struct {
	LoopBudgetState
	parent *budgetScope
	// open: a loop is running on it. A carried one is not until its loop
	// re-enters.
	open bool
	// ended: a sub-agent's loop is over, but the sub-agent is not.
	ended bool
}

// budgetScope is the innermost budget a context runs under.
type budgetScope struct {
	meter *budgetMeter
	// find looks the meter up when it is needed: a carried sub-agent is
	// relaunched before the loop whose budget it runs under starts.
	find func() *budgetMeter
	// under is the scope a sub-agent was started in, in place of meter.
	under *budgetScope
	// now is the budget above a sub-agent as the agents above it run now, given
	// the one it was started under. Nil for a loop's own scope.
	now func(ctx workflow.Context, started *budgetMeter) *budgetMeter
	// looking: now is running. A malformed chain of parents must not loop.
	looking bool
}

type budgetScopeKey struct{}

type budgetSpawnKey struct{}

// withBudgetSpawn marks ctx as the sub-agent's that toolCallID started.
func withBudgetSpawn(ctx workflow.Context, toolCallID string) workflow.Context {
	return workflow.WithValue(ctx, budgetSpawnKey{}, toolCallID)
}

func withBudgetScope(ctx workflow.Context, scope *budgetScope) workflow.Context {
	return workflow.WithValue(ctx, budgetScopeKey{}, scope)
}

func budgetScopeFrom(ctx workflow.Context) *budgetScope {
	scope, _ := ctx.Value(budgetScopeKey{}).(*budgetScope)
	return scope
}

func (s *budgetScope) current(ctx workflow.Context) *budgetMeter {
	return s.lookUp(ctx, true)
}

// lookUp is the scope's meter. keep settles one found here for good, which only
// the scope's own sub-agent does.
func (s *budgetScope) lookUp(ctx workflow.Context, keep bool) *budgetMeter {
	if s == nil {
		return nil
	}
	started := s.meter
	switch {
	case s.under != nil:
		started = s.under.lookUp(ctx, keep)
	case started == nil && s.find != nil:
		started = s.find()
		if keep {
			s.meter = started
		}
	}
	if s.now == nil || s.looking {
		return started
	}
	s.looking = true
	now := s.now(ctx, started)
	s.looking = false
	if now == started || workflow.GetVersion(ctx, subAgentsFollowAgentChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return started
	}
	return now
}

// budgetsOf is every budget ctx runs under, innermost first.
func budgetsOf(ctx workflow.Context) []*budgetMeter {
	var out []*budgetMeter
	for m := budgetScopeFrom(ctx).current(ctx); m != nil && !slices.Contains(out, m); m = m.parent.current(ctx) {
		out = append(out, m)
	}
	return out
}

// costCapped reports whether a model call made on ctx must report its cost.
func costCapped(ctx workflow.Context) bool {
	for _, m := range budgetsOf(ctx) {
		if m.MaxCostNanos > 0 {
			return true
		}
	}
	return false
}

// chargeBudgets counts a completed step against every budget it ran under.
func chargeBudgets(ctx workflow.Context, activityName string, output map[string]interface{}) {
	meters := budgetsOf(ctx)
	if len(meters) == 0 {
		return
	}
	switch activityName {
	case executeToolsActivityName:
		results, _ := output["tool_results"].([]interface{})
		for _, m := range meters {
			m.ToolCalls += int64(len(results))
		}
	case callLLMActivityName, compactActivityName:
		noCall, _ := output["no_provider_call"].(bool)
		stopReason, _ := output["stop_reason"].(string)
		chargeCost(meters, toFloat64(output["cost"]), noCall, stopReason)
	}
}

// chargeCost adds a model call's cost. 0 is a call whose provider reported
// none, which leaves the budget unmeasured, except when the provider was never
// asked, or the stream was cut before the provider could say.
func chargeCost(meters []*budgetMeter, costUSD float64, noProviderCall bool, stopReason string) {
	nanos := math.Round(costUSD * nanosPerUSD)
	known := nanos > 0 && nanos < math.MaxInt64
	for _, m := range meters {
		switch {
		case known:
			m.CostNanos += int64(nanos)
		case noProviderCall || stopReason == stopreason.Interrupted:
		default:
			m.Unmeasured = true
		}
	}
}

// reached is the cap m has used up, or "".
func (m *budgetMeter) reached(now time.Time) string {
	switch {
	case m.MaxCostNanos > 0 && (m.Unmeasured || m.CostNanos >= m.MaxCostNanos):
		return budgetReachedCost
	case m.MaxToolCalls > 0 && m.ToolCalls >= m.MaxToolCalls:
		return budgetReachedToolCalls
	case m.MaxMinutes > 0 && m.elapsed(now) >= time.Duration(m.MaxMinutes)*time.Minute:
		return budgetReachedMinutes
	}
	return ""
}

func (m *budgetMeter) elapsed(now time.Time) time.Duration {
	return now.Sub(time.UnixMilli(m.StartedAtMs))
}

// used says how much of the cap kind m has used.
func (m *budgetMeter) used(kind string, now time.Time) string {
	switch {
	case kind == budgetReachedToolCalls:
		return fmt.Sprintf("the agent has made %d tool calls and may make %d", m.ToolCalls, m.MaxToolCalls)
	case kind == budgetReachedMinutes:
		return fmt.Sprintf("the agent has run for %d minutes and may run for %d", int64(m.elapsed(now).Minutes()), m.MaxMinutes)
	case m.Unmeasured:
		return unmeasuredBudgetMessage
	}
	return fmt.Sprintf("the agent has spent %s of its %s budget", formatUSD(m.CostNanos), formatUSD(m.MaxCostNanos))
}

// firstUsedUp is the first of meters that is used up, and its cap.
func firstUsedUp(meters []*budgetMeter, now time.Time) (*budgetMeter, string) {
	for _, m := range meters {
		if kind := m.reached(now); kind != "" {
			return m, kind
		}
	}
	return nil, ""
}

const unmeasuredBudgetMessage = "a model call reported no cost, so max_cost_usd cannot be kept. " + types.UnmeasurableBudgetAdvice

func formatUSD(nanos int64) string {
	usd := float64(nanos) / nanosPerUSD
	if usd < 0.01 {
		return "$" + strconv.FormatFloat(usd, 'f', -1, 64)
	}
	return fmt.Sprintf("$%.2f", usd)
}

// noteUsedUpBudget records why the loop, which would go on, ends instead.
func (e *InlineLoopExecutor) noteUsedUpBudget() {
	e.budgetUsedUp, e.budgetReached = firstUsedUp(budgetsOf(e.ctx), workflow.Now(e.ctx))
	e.budgetMessage = ""
	if e.budgetReached != "" {
		e.budgetMessage = e.usedUpMessage()
		if e.childTracker != nil && e.GetThread() == e.childTracker.rootThread {
			e.childTracker.rootBudgetUsedUp = true
		}
		e.logger.Info("[InlineLoop] Budget used up, ending the loop",
			"loopID", e.loopID, "thread", e.GetThread(), "iteration", e.iteration,
			"cap", e.budgetReached, "message", e.budgetMessage)
	}
}

// awaitSpawnsBeforeExit is awaitLiveDetachedSpawnsOrHandoff for a loop that
// ends: one whose budget is used up waits for its sub-agents, which end at
// their own next boundary, and takes no further turn for them.
func (e *InlineLoopExecutor) awaitSpawnsBeforeExit() (bool, error) {
	for {
		resume, handoffErr := e.awaitLiveDetachedSpawnsOrHandoff()
		if handoffErr != nil {
			e.logger.Info("[InlineLoop] Handing off while parked on background spawns",
				"loopID", e.loopID,
				"iteration", e.iteration,
			)
			return false, handoffErr
		}
		if err := e.unmeasuredBudgetError(); err != nil {
			return false, err
		}
		if resume && e.budgetReached == "" {
			e.noteUsedUpBudget()
		}
		if !resume || e.budgetReached == "" {
			return resume, nil
		}
		if e.owesTurnOnUsedUpBudget() {
			e.budgetReached, e.budgetMessage = "", ""
			return true, nil
		}
	}
}

// owesTurnOnUsedUpBudget reports whether someone other than the run's own agents
// wrote to this sub-agent during its last turn. The message is read here or not
// at all: the end of the loop marks it undelivered. The root's starts a run.
func (e *InlineLoopExecutor) owesTurnOnUsedUpBudget() bool {
	return e.spawnHandoffRecord() != nil && !e.childTracker.wokenOnlyByOwnAgents(e.GetThread()) && budgetHoldsForRestarts(e.ctx)
}

// usedUpMessage says what the budget this loop ends for has used by now: its
// own or one it runs under.
func (e *InlineLoopExecutor) usedUpMessage() string {
	message := e.budgetUsedUp.used(e.budgetReached, workflow.Now(e.ctx))
	if e.budgetUsedUp != e.budget && !e.budgetUsedUp.Unmeasured {
		message += " (the budget it runs under, sub-agents included)"
	}
	return message
}

// updateBudgetMessage counts what the sub-agents used while the loop waited for
// them to end.
func (e *InlineLoopExecutor) updateBudgetMessage() {
	if e.budgetReached == "" {
		return
	}
	if message := e.usedUpMessage(); message != e.budgetMessage && budgetHoldsForRestarts(e.ctx) {
		e.budgetMessage = message
	}
}

// unmeasuredBudgetError fails the loop whose own spend cap can no longer be
// kept, rather than let it end as if the cap had held.
func (e *InlineLoopExecutor) unmeasuredBudgetError() error {
	if e.budget == nil || e.budget.MaxCostNanos == 0 || !e.budget.Unmeasured {
		return nil
	}
	return reportExpectedStop(e.logger,
		types.BudgetUnmeasurable("%s stopped: %s", e.loopID, unmeasuredBudgetMessage),
		"[InlineLoop] A model call reported no cost under a spend cap; ending the loop",
		"loopID", e.loopID, "thread", e.GetThread())
}

// enterBudget puts the loop under its budget, when it sets one, and returns
// what to call with the loop's error when it ends. A loop re-entered after a
// continue-as-new or a cancelled wait goes on with the budget it had.
func (e *InlineLoopExecutor) enterBudget() (func(error), error) {
	leave := func(error) {}
	la := model.GetLoopArgs(e.loopStep.Node)
	b := la.GetBudget()
	if b == nil || e.childTracker == nil {
		return leave, nil
	}
	if model.CelBoolValue(la.GetParallel()) {
		// Refused by validation; never run one as if it were capped.
		return nil, fmt.Errorf("parallel loop %s cannot use 'budget'", e.loopID)
	}
	key := e.GetThread() + "/" + e.nodePath()
	meter := e.childTracker.closedBudget(key)
	if meter == nil {
		state := LoopBudgetState{Key: key, Thread: e.GetThread(), StartedAtMs: workflow.Now(e.ctx).UnixMilli()}
		cost, err := e.budgetCap("max_cost_usd", model.CelDoubleExpr(b.GetMaxCostUsd()), model.CelDoubleValue(b.GetMaxCostUsd()))
		if err != nil {
			return nil, err
		}
		minutes, err := e.budgetCap("max_minutes", model.CelIntExpr(b.GetMaxMinutes()), float64(model.CelIntValue(b.GetMaxMinutes())))
		if err != nil {
			return nil, err
		}
		calls, err := e.budgetCap("max_tool_calls", model.CelIntExpr(b.GetMaxToolCalls()), float64(model.CelIntValue(b.GetMaxToolCalls())))
		if err != nil {
			return nil, err
		}
		// Rounded up: a cap below the unit is still a cap, never none.
		state.MaxCostNanos = int64(math.Ceil(cost * nanosPerUSD))
		state.MaxMinutes, state.MaxToolCalls = int64(math.Ceil(minutes)), int64(math.Ceil(calls))
		if state.MaxCostNanos == 0 && state.MaxMinutes == 0 && state.MaxToolCalls == 0 {
			return leave, nil
		}
		if workflow.GetVersion(e.ctx, loopBudgetChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
			return leave, nil
		}
		meter = &budgetMeter{LoopBudgetState: state, parent: budgetScopeFrom(e.ctx)}
		if parent := meter.parent.current(e.ctx); parent != nil {
			meter.Parent = parent.Key
		}
		e.childTracker.dropEndedBudget(key)
		e.childTracker.budgets = append(e.childTracker.budgets, meter)
	}
	meter.open = true
	meter.Spawn, _ = e.ctx.Value(budgetSpawnKey{}).(string)
	e.budget = meter
	e.ctx = withBudgetScope(e.ctx, &budgetScope{meter: meter})
	return func(err error) {
		meter.open = false
		// Kept only for a loop that goes on: handed to a successor, parked
		// for one, or re-entered after a cancelled wait. A sub-agent's is kept
		// until the sub-agent is done (keepSpawnBudgets).
		if isContinueAsNew(err) || errors.Is(err, errSpawnHandoff) || temporal.IsCanceledError(err) {
			return
		}
		if meter.Spawn == "" {
			if m, _ := firstUsedUp(budgetsOf(e.ctx), workflow.Now(e.ctx)); m != nil {
				e.childTracker.markBudgetUsedUp(key)
			}
			e.childTracker.dropBudget(meter)
			return
		}
		meter.ended = true
	}, nil
}

// unknownCapArgChangeID gates refusing a cap the workflow does not take
// (workflow.GetVersion), asked only where one would be refused: a history
// recorded before it ran on uncapped.
const unknownCapArgChangeID = "budget-unknown-cap-arg"

// refuseUnknownCaps refuses an arg that is a budget cap, or a likely
// misspelling of one, when child does not take it: ignored, it would leave the
// agent uncapped. Only for a ref that is a template: validation reads the
// workflow a fixed one names, and refuses every arg it does not take. A loop's
// ref is never one: it is loaded as written.
func refuseUnknownCaps(ctx workflow.Context, nodeID, ref string, args map[string]*structpb.Value, child *reliantv1.Workflow) error {
	if !wfcel.ContainsTemplate(ref) {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(args)) {
		within := slices.Collect(maps.Keys(args[name].GetStructValue().GetFields()))
		holdsCaps := model.LooksLikeBudget(name, within) && slices.ContainsFunc(within, model.LooksLikeBudgetCap)
		if !model.LooksLikeBudgetCap(name) && !holdsCaps {
			continue
		}
		if _, declared := child.GetInputs()[name]; declared || wfyaml.ReadsInput(child, name) {
			continue
		}
		if workflow.GetVersion(ctx, unknownCapArgChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
			return nil
		}
		return fmt.Errorf("node %s: workflow %q has no input %q, so it would limit nothing (the agents' caps are %s)",
			nodeID, child.GetName(), name, strings.Join(model.BudgetCaps, ", "))
	}
	return nil
}

// maxBudgetCap keeps a cap's nanos within an int64.
const maxBudgetCap = 1e9

// budgetCap is one cap's value, evaluated in the scope the loop node sits in,
// as its items are.
func (e *InlineLoopExecutor) budgetCap(name, expr string, literal float64) (float64, error) {
	value := literal
	if expr != "" {
		raw, err := wfcel.EvaluateTemplate(expr, &wfcel.EdgeEvalContext{
			Nodes:    e.nodeOutputs,
			Inputs:   e.workflowInputs,
			Workflow: e.celWorkflow(),
			Iter:     e.enclosingIter(),
		})
		if err != nil {
			return 0, fmt.Errorf("failed to evaluate budget.%s %q: %w", name, expr, err)
		}
		switch v := raw.(type) {
		case nil:
			value = 0
		case string:
			if value, err = strconv.ParseFloat(strings.TrimSpace(v), 64); err != nil {
				return 0, fmt.Errorf("budget.%s must be a number (0 for no cap), got %q from %s", name, v, expr)
			}
		case int, int64, float64:
			value = toFloat64(v)
		default:
			return 0, fmt.Errorf("budget.%s must be a number, got %T", name, raw)
		}
	}
	if math.IsNaN(value) || value < 0 || value > maxBudgetCap {
		return 0, fmt.Errorf("budget.%s must be between 0 (no cap) and %d, got %v", name, int64(maxBudgetCap), value)
	}
	return value, nil
}

// closedBudget is the budget of the loop named key that no loop is running on:
// one carried from a predecessor, or left by a cancelled wait.
func (t *ChildWorkflowTracker) closedBudget(key string) *budgetMeter {
	for _, m := range t.budgets {
		if m.Key == key && !m.open && !m.ended {
			return m
		}
	}
	return nil
}

func (t *ChildWorkflowTracker) dropBudget(meter *budgetMeter) {
	for i, m := range t.budgets {
		if m == meter {
			t.budgets = append(t.budgets[:i:i], t.budgets[i+1:]...)
			return
		}
	}
}

// dropEndedBudget drops what an earlier run of the loop named key left.
func (t *ChildWorkflowTracker) dropEndedBudget(key string) {
	t.budgets = slices.DeleteFunc(t.budgets, func(m *budgetMeter) bool { return m.Key == key && m.ended })
}

// dropSpawnBudgets drops the budgets of the sub-agent that toolCallID started.
func (t *ChildWorkflowTracker) dropSpawnBudgets(toolCallID string) {
	t.budgets = slices.DeleteFunc(t.budgets, func(m *budgetMeter) bool { return m.Spawn == toolCallID && !m.open })
}

// keepSpawnBudgets keeps the budgets of the sub-agent that toolCallID started,
// whose loops have ended, until it runs again or is done.
func (t *ChildWorkflowTracker) keepSpawnBudgets(toolCallID string) {
	for _, m := range t.spawnBudgets(toolCallID) {
		m.ended = false
	}
}

// spawnBudgets is the budgets the sub-agent that toolCallID started set itself.
func (t *ChildWorkflowTracker) spawnBudgets(toolCallID string) []*budgetMeter {
	var out []*budgetMeter
	for _, m := range t.budgets {
		if m.Spawn == toolCallID && !m.open {
			out = append(out, m)
		}
	}
	return out
}

// reuseSpawnBudgets has the sub-agent that toolCallID started, which is about to
// run again, go on with what is left of its own budgets.
func (t *ChildWorkflowTracker) reuseSpawnBudgets(ctx workflow.Context, toolCallID string) {
	if len(t.spawnBudgets(toolCallID)) > 0 && !budgetHoldsForRestarts(ctx) {
		t.dropSpawnBudgets(toolCallID)
	}
}

// usedUpForSpawn is why the sub-agent on ctx that toolCallID started, whose loop
// has ended, may not run again: a budget it runs under, or its own, is used up.
func (t *ChildWorkflowTracker) usedUpForSpawn(ctx workflow.Context, toolCallID string) string {
	now := workflow.Now(ctx)
	m, kind := firstUsedUp(append(budgetsOf(ctx), t.spawnBudgets(toolCallID)...), now)
	if m == nil || !budgetHoldsForRestarts(ctx) {
		return ""
	}
	return m.used(kind, now)
}

// wokenOnlyByOwnAgents reports whether nobody but the run's own agents wrote to
// thread since its last turn, which buys no turn on a used-up budget.
func (t *ChildWorkflowTracker) wokenOnlyByOwnAgents(thread string) bool {
	return !t.wakeSinceLastTurn(thread) || t.unreadWakesFromOwnAgents(thread)
}

// budgetRefusesResume reports whether the stopped sub-agent h stays stopped
// because a budget it would run under is used up.
func (t *ChildWorkflowTracker) budgetRefusesResume(ctx workflow.Context, h SpawnHandoff) bool {
	if !t.wokenOnlyByOwnAgents(h.ChildThread) {
		return false
	}
	scoped := withBudgetScope(ctx, t.spawnBudgetScope(h))
	if t.usedUpForSpawn(scoped, h.ToolCallID) == "" {
		return false
	}
	if t.budgetRefusedResumes == nil {
		t.budgetRefusedResumes = map[string]bool{}
	}
	t.budgetRefusedResumes[h.ChildThread] = true
	workflow.GetLogger(ctx).Info("[SpawnResume] Not resuming a stopped sub-agent: the budget it runs under is used up",
		"childThread", h.ChildThread, "toolCallID", h.ToolCallID)
	return true
}

// markBudgetUsedUp records that the loop named key ended with its budget, or one
// it ran under, used up.
func (t *ChildWorkflowTracker) markBudgetUsedUp(key string) {
	if t.usedUpBudgets == nil {
		t.usedUpBudgets = map[string]bool{}
	}
	t.usedUpBudgets[key] = true
}

// endsStoppedOnBudget reports whether the run may end with a message waiting for
// the stopped sub-agent h: the run's own agents sent it, and the budget h ran
// under is used up.
func (t *ChildWorkflowTracker) endsStoppedOnBudget(ctx workflow.Context, h SpawnHandoff) bool {
	usedUp := t.rootBudgetUsedUp || t.usedUpBudgets[h.Budget] || t.budgetRefusedResumes[h.ChildThread]
	if !usedUp {
		// A wake during completion bypasses resumeStoppedSpawn's budget check.
		// Inspect retained own and ancestor budgets even without a prior refusal.
		scoped := withBudgetScope(ctx, t.spawnBudgetScope(h))
		usedUp = t.usedUpForSpawn(scoped, h.ToolCallID) != ""
	}
	return usedUp && t.wokenOnlyByOwnAgents(h.ChildThread) && budgetHoldsForRestarts(ctx)
}

var budgetCapNames = map[string]string{
	budgetReachedCost:      "max_cost_usd",
	budgetReachedMinutes:   "max_minutes",
	budgetReachedToolCalls: "max_tool_calls",
}

// refuseSpawnOnUsedUpBudget refuses to start a sub-agent, or to resume one, on
// a used-up budget, or returns nil.
func refuseSpawnOnUsedUpBudget(ctx workflow.Context, config *spawnChildWorkflowConfig) *spawnInlineResult {
	now := workflow.Now(ctx)
	m, kind := firstUsedUp(budgetsOf(ctx), now)
	if m == nil || !budgetHoldsForRestarts(ctx) {
		return nil
	}
	return &spawnInlineResult{
		ToolCallID: config.toolCallID,
		IsError:    true,
		Content: fmt.Sprintf("No sub-agent was started: the %s budget is used up (%s). This is final, so do not try again: "+
			"every further spawn is refused too. Finish with what you have.", budgetCapNames[kind], m.used(kind, now)),
	}
}

// budgetHandoff is every budget a successor execution goes on with.
func (t *ChildWorkflowTracker) budgetHandoff() []LoopBudgetState {
	var out []LoopBudgetState
	for _, m := range t.budgets {
		if !m.ended {
			out = append(out, m.LoopBudgetState)
		}
	}
	return out
}

func (t *ChildWorkflowTracker) seedBudgets(ctx workflow.Context, states []LoopBudgetState) {
	for _, state := range states {
		m := &budgetMeter{LoopBudgetState: state}
		switch {
		case state.ParentThread != "" && stoppedAgentKeepsBudget(ctx):
			m.parent = t.budgetScopeOfStopped(state)
		case state.Parent != "" || state.Spawn != "":
			m.parent = &budgetScope{find: func() *budgetMeter { return t.budgetNamed(state.Parent) }}
		}
		t.followAgent(m)
		t.budgets = append(t.budgets, m)
	}
}

// withOwnBudgets is handoffs, each with the budgets that stopped sub-agent set
// itself. A run's own record of its agents stays as it is.
func (t *ChildWorkflowTracker) withOwnBudgets(handoffs []SpawnHandoff) []SpawnHandoff {
	out := slices.Clone(handoffs)
	for i := range out {
		for _, m := range t.spawnBudgets(out[i].ToolCallID) {
			out[i].OwnBudgets = append(out[i].OwnBudgets, m.LoopBudgetState)
		}
	}
	return out
}

// seedOwnBudgets restores the budgets the stopped sub-agent h set itself. What
// it uses also counts where this run has it run.
func (t *ChildWorkflowTracker) seedOwnBudgets(ctx workflow.Context, h SpawnHandoff) {
	if len(h.OwnBudgets) == 0 || !stoppedAgentKeepsBudget(ctx) {
		return
	}
	for _, state := range h.OwnBudgets {
		state.ParentThread = h.ParentThread
		m := &budgetMeter{LoopBudgetState: state, parent: t.budgetScopeOfStopped(state)}
		t.followAgent(m)
		t.budgets = append(t.budgets, m)
	}
}

// budgetScopeOfStopped is what a budget that a stopped sub-agent took along runs
// under: the one it did before, else what is above its parent now. That is
// looked up when the sub-agent runs again, and its parent is running then.
func (t *ChildWorkflowTracker) budgetScopeOfStopped(state LoopBudgetState) *budgetScope {
	return t.spawnBudgetScope(SpawnHandoff{Budget: state.Parent, ParentThread: state.ParentThread})
}

func (t *ChildWorkflowTracker) budgetNamed(key string) *budgetMeter {
	for _, m := range t.budgets {
		if m.Key == key {
			return m
		}
	}
	return nil
}

// spawnBudgetScope is the budget a relaunched or resumed sub-agent runs under:
// the one it was started under, else (a restart from durable state, which
// records none) that of the thread that started it.
func (t *ChildWorkflowTracker) spawnBudgetScope(h SpawnHandoff) *budgetScope {
	return &budgetScope{now: t.budgetAbove(h), find: func() *budgetMeter {
		if m := t.budgetNamed(h.Budget); m != nil {
			return m
		}
		seen := map[string]bool{}
		for thread := h.ParentThread; thread != "" && !seen[thread]; {
			seen[thread] = true
			for i := len(t.budgets) - 1; i >= 0; i-- {
				if t.budgets[i].Thread == thread {
					return t.budgets[i]
				}
			}
			parent := t.liveSpawnFor(thread)
			if parent == nil {
				break
			}
			thread = parent.ParentThread
		}
		return nil
	}}
}

// startedBudgetScope is the budget the sub-agent h runs under, which the agent on
// ctx starts now.
func (t *ChildWorkflowTracker) startedBudgetScope(ctx workflow.Context, h SpawnHandoff) *budgetScope {
	return &budgetScope{under: budgetScopeFrom(ctx), now: t.budgetAbove(h)}
}

// budgetAbove is the budget above the sub-agent h as its parent runs now. One that
// was started again is a new agent on the same thread: it has a budget of its
// own, or runs under another.
func (t *ChildWorkflowTracker) budgetAbove(h SpawnHandoff) func(workflow.Context, *budgetMeter) *budgetMeter {
	return func(ctx workflow.Context, started *budgetMeter) *budgetMeter {
		parent := t.liveSpawnFor(h.ParentThread)
		if parent == nil || started != nil && started.Spawn == parent.ToolCallID {
			return started
		}
		// A budget the agent that started h sets for a later loop is not above h.
		if h.ParentWorkflowID != parent.handoff.ChildWorkflowID {
			for i := len(t.budgets) - 1; i >= 0; i-- {
				if t.budgets[i].Spawn == parent.ToolCallID {
					return t.budgets[i]
				}
			}
		}
		if parent.budget == nil {
			return started
		}
		return parent.budget.lookUp(ctx, false)
	}
}

// followAgent has the carried budget m of a sub-agent's loop count, while the
// sub-agent runs, towards what is above the sub-agent then. A budget of another
// loop around it, in the sub-agent itself, stays above it.
func (t *ChildWorkflowTracker) followAgent(m *budgetMeter) {
	if m.Spawn == "" {
		return
	}
	m.parent.now = func(ctx workflow.Context, started *budgetMeter) *budgetMeter {
		rec := t.liveDetachedSpawns[m.Spawn]
		if rec == nil || rec.budget == nil || started != nil && started.Spawn == m.Spawn {
			return started
		}
		return rec.budget.lookUp(ctx, false)
	}
}
