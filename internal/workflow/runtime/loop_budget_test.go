// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	tlog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/core"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// budgetE2EYAML is an agent whose caller sets its budget. A spawned sub-agent
// runs it too, with no budget of its own.
const budgetE2EYAML = `
name: agent
inputs:
  max_cost_usd: {type: number, default: 0}
  max_minutes: {type: integer, default: 0}
  max_tool_calls: {type: integer, default: 0}
outputs:
  reached: "{{ nodes.agent_loop._budget_reached }}"
  message: "{{ nodes.agent_loop._budget_message }}"
  turns: "{{ nodes.agent_loop._iterations }}"
entry: [agent_loop]
nodes:
  - id: agent_loop
    type: loop
    while: (outputs.tool_calls != null && size(outputs.tool_calls) > 0)
    budget:
      max_cost_usd: "{{ inputs.max_cost_usd }}"
      max_minutes: "{{ inputs.max_minutes }}"
      max_tool_calls: "{{ inputs.max_tool_calls }}"
    inline:
      outputs:
        tool_calls: "{{nodes.call_llm.tool_calls}}"
      entry: [call_llm]
      nodes:
        - id: call_llm
          type: call_llm
        - id: execute_tools
          type: execute_tools
          args:
            tool_calls: "{{nodes.call_llm.tool_calls}}"
      edges:
        - from: call_llm
          cases:
            - to: execute_tools
              condition: nodes.call_llm.tool_calls != null && size(nodes.call_llm.tool_calls) > 0
`

func newBudgetEnv(t *testing.T, env *testsuite.TestWorkflowEnvironment) *canSpawnEnv {
	t.Helper()
	e := newCANSpawnEnv(t, env)
	wf, err := wfyaml.ParseWorkflow([]byte(budgetE2EYAML))
	require.NoError(t, err)
	e.wfJSON, err = protojson.Marshal(wf)
	require.NoError(t, err)
	e.settleTools = true
	return e
}

func costs(usd float64) func(string) map[string]interface{} {
	return func(string) map[string]interface{} { return map[string]interface{}{"cost": usd} }
}

func budgetInput(chatID string, inputs map[string]interface{}) WorkflowInput {
	in := spawnE2EWorkflowInput(chatID)
	in.Inputs = inputs
	return in
}

func budgetOutputs(t *testing.T, env *testsuite.TestWorkflowEnvironment) map[string]interface{} {
	t.Helper()
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var result WorkflowResult
	require.NoError(t, env.GetWorkflowResult(&result))
	return result.Outputs
}

func TestLoopBudget_EachCapEndsTheAgent(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		inputs    map[string]interface{}
		cost      float64
		turnTakes time.Duration
		work      int // turns the agent has work for
		reached   string
		message   string
		turns     int
	}{
		"spend": {
			inputs: map[string]interface{}{"max_cost_usd": 1.0}, cost: 0.4, work: 8,
			reached: "cost", message: "the agent has spent $1.20 of its $1.00 budget", turns: 3,
		},
		"tool calls": {
			inputs: map[string]interface{}{"max_tool_calls": 2}, work: 8,
			reached: "tool_calls", message: "the agent has made 2 tool calls and may make 2", turns: 2,
		},
		"time": {
			inputs: map[string]interface{}{"max_minutes": 5}, turnTakes: 2 * time.Minute, work: 8,
			reached: "minutes", message: "the agent has run for 6 minutes and may run for 5", turns: 3,
		},
		"0 is no cap, and a call with no cost is no matter": {
			inputs: map[string]interface{}{"max_cost_usd": 0, "max_minutes": 0, "max_tool_calls": 0}, work: 4, turns: 5,
		},
		"an agent that finished on its last allowed call finished": {
			inputs: map[string]interface{}{"max_cost_usd": 0.5}, cost: 0.5, work: 0, turns: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			e := newBudgetEnv(t, env)
			chatID := "chat-budget-cap"
			e.scripts["thread-"+chatID] = repeatTurns("p", tc.work)
			e.turnOutput = costs(tc.cost)
			if tc.turnTakes > 0 {
				env.OnActivity("CallLLM", mock.Anything, mock.Anything).Return(func(_ context.Context, in types.ActivityInput) (map[string]interface{}, error) {
					return e.callLLM(in)
				}).After(tc.turnTakes)
			}
			env.ExecuteWorkflow(DynamicWorkflow, budgetInput(chatID, tc.inputs))

			out := budgetOutputs(t, env)
			assert.Equal(t, tc.reached, out["reached"])
			assert.Equal(t, tc.message, out["message"])
			assert.EqualValues(t, tc.turns, out["turns"])
		})
	}
}

// A spend cap whose calls report no cost must never read as kept.
func TestLoopBudget_UnknownCostFailsTheRun(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		costs []float64
		turns int
	}{
		"the first call":                {[]float64{0}, 1},
		"one call among priced ones":    {[]float64{0.1, 0.1, 0}, 3},
		"the last call of a done agent": {[]float64{0.1, 0.1, 0.1, 0.1, 0}, 5},
	} {
		t.Run(name, func(t *testing.T) {
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			e := newBudgetEnv(t, env)
			chatID := "chat-budget-unknown"
			parent := "thread-" + chatID
			e.scripts[parent] = repeatTurns("p", 4)
			e.turnOutput = func(string) map[string]interface{} {
				e.mu.Lock()
				defer e.mu.Unlock()
				return map[string]interface{}{"cost": tc.costs[e.llmCalls[parent]-1]}
			}
			env.ExecuteWorkflow(DynamicWorkflow, budgetInput(chatID, map[string]interface{}{"max_cost_usd": 100}))

			require.True(t, env.IsWorkflowCompleted())
			require.ErrorContains(t, env.GetWorkflowError(), "a model call reported no cost, so max_cost_usd cannot be kept")
			require.ErrorContains(t, env.GetWorkflowError(), "Use max_minutes or max_tool_calls instead")
			assert.Equal(t, tc.turns, e.llmCalls[parent])
		})
	}
}

// The refusal call_llm makes before asking such a provider ends an attended
// run too: resumed, it would resolve the same provider.
func TestLoopBudget_RefusedCallEndsTheRun(t *testing.T) {
	t.Parallel()
	pc := &PauseController{}
	err := pc.endsRunInsteadOfPausing("call_llm", classifyError(types.BudgetUnmeasurable("Claude subscription does not report what a call costs")))
	require.ErrorContains(t, err, "Claude subscription")
	var appErr *temporal.ApplicationError
	require.True(t, errors.As(err, &appErr))
	assert.True(t, appErr.NonRetryable())
}

// A turn that never asked the provider, and one whose stream was cut, say
// nothing about whether the provider reports costs.
func TestLoopBudget_NoCallIsNotAnUnknownCost(t *testing.T) {
	t.Parallel()
	m := &budgetMeter{LoopBudgetState: LoopBudgetState{MaxCostNanos: 1}}
	chargeCost([]*budgetMeter{m}, 0, true, "done")
	chargeCost([]*budgetMeter{m}, 0, false, "interrupted")
	assert.False(t, m.Unmeasured)
	chargeCost([]*budgetMeter{m}, 0, false, "done")
	assert.True(t, m.Unmeasured)
}

// modelCall is the nth model call on a thread.
type modelCall struct {
	thread string
	n      int
}

// holdCalls holds each key of after in flight until the workflow has charged
// the call it names and acted on that, and that call until the key is in
// flight, so that a test sets which calls are running when a budget is used up.
func holdCalls(t *testing.T, e *canSpawnEnv, after map[modelCall]modelCall) {
	t.Helper()
	running, charged := map[modelCall]chan struct{}{}, map[modelCall]chan struct{}{}
	for held, call := range after {
		running[call], charged[call] = make(chan struct{}), make(chan struct{})
		require.NotContains(t, after, call, "%v would wait for a call that is held itself", held)
	}
	over := make(chan struct{})
	t.Cleanup(func() { close(over) })
	wait := func(ch chan struct{}) {
		select {
		case <-ch:
		case <-over:
		}
	}

	var mu sync.Mutex
	threads, done := map[string]string{}, map[string]int{}
	e.env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, args converter.EncodedValues) {
		var input types.ActivityInput
		if info.ActivityType.Name == callLLMActivityName && args.Get(&input) == nil {
			mu.Lock()
			defer mu.Unlock()
			threads[info.ActivityID] = input.Runtime.Thread
		}
	})
	// Runs before the workflow task the result starts, which ends before any
	// later result is delivered.
	e.env.SetOnActivityCompletedListener(func(info *activity.Info, _ converter.EncodedValue, _ error) {
		mu.Lock()
		defer mu.Unlock()
		if thread, ok := threads[info.ActivityID]; ok {
			done[thread]++
			if ch, ok := charged[modelCall{thread, done[thread]}]; ok {
				close(ch)
			}
		}
	})
	e.onLLM = func(thread string, n int) {
		if call, held := after[modelCall{thread, n}]; held {
			close(running[call])
			wait(charged[call])
		} else if ch, ok := running[modelCall{thread, n}]; ok {
			wait(ch)
		}
	}
}

func spawnTurnOf(toolCallIDs ...string) []scriptedToolCallsResponse {
	var turn scriptedToolCallsResponse
	for _, id := range toolCallIDs {
		turn.toolCalls = append(turn.toolCalls, spawnToolCall(id, "research"))
	}
	return []scriptedToolCallsResponse{turn}
}

// A sub-agent's calls count towards the budget of the agent that started it,
// and all stop once it is used up. Nothing is interrupted and a loop takes a
// turn before it looks, so each agent running then, or started by a turn that
// was, still takes or finishes one turn.
func TestLoopBudget_CountsSubAgents(t *testing.T) {
	t.Parallel()
	const chatID = "chat-budget-spawn"
	parent, child := "thread-"+chatID, canChildThread("tc-spawn")
	nested := func(id string) string { return DeterministicWorkflowID(child, id) }

	// More sub-agents than one agent may run: the last two are refused.
	var many []string
	manyScripts, manyCalls := map[string][]scriptedToolCallsResponse{}, map[string]int{parent: 1}
	for i := range types.DefaultMaxConcurrentSubAgents + 2 {
		id := fmt.Sprintf("tc-%d", i)
		many = append(many, id)
		manyScripts[canChildThread(id)] = repeatTurns("m", 10)
		if i < types.DefaultMaxConcurrentSubAgents {
			manyCalls[canChildThread(id)] = 1
		}
	}
	manyScripts[parent] = spawnTurnOf(many...)

	for name, tc := range map[string]struct {
		budget  float64 // a call costs 0.10
		scripts map[string][]scriptedToolCallsResponse
		after   map[modelCall]modelCall
		calls   map[string]int
	}{
		"no other call running when it is used up": {
			budget:  0.5,
			scripts: map[string][]scriptedToolCallsResponse{parent: spawnTurnOf("tc-spawn"), child: repeatTurns("c", 10)},
			after:   map[modelCall]modelCall{{child, 1}: {parent, 2}},
			calls:   map[string]int{parent: 2, child: 3},
		},
		"the parent's call running when it is used up": {
			budget:  0.5,
			scripts: map[string][]scriptedToolCallsResponse{parent: spawnTurnOf("tc-spawn"), child: repeatTurns("c", 10)},
			after:   map[modelCall]modelCall{{parent, 2}: {child, 4}},
			calls:   map[string]int{parent: 2, child: 4},
		},
		"used up by the turn that starts as many as may run": {
			budget:  0.1,
			scripts: manyScripts,
			calls:   manyCalls,
		},
		"a sub-agent started by that turn starts its own": {
			budget: 0.1,
			scripts: map[string][]scriptedToolCallsResponse{
				parent: spawnTurnOf("tc-spawn"), child: append(spawnTurnOf("tc-a", "tc-b"), repeatTurns("c", 10)...),
				nested("tc-a"): repeatTurns("a", 10), nested("tc-b"): repeatTurns("b", 10),
			},
			calls: map[string]int{parent: 1, child: 1, nested("tc-a"): 1, nested("tc-b"): 1},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			e := newBudgetEnv(t, env)
			e.scripts = tc.scripts
			e.turnOutput = costs(0.1)
			holdCalls(t, e, tc.after)

			env.ExecuteWorkflow(DynamicWorkflow, budgetInput(chatID, map[string]interface{}{"max_cost_usd": tc.budget}))

			assert.Equal(t, budgetReachedCost, budgetOutputs(t, env)["reached"])
			assert.Equal(t, tc.calls, e.llmCalls)
			assert.Len(t, e.enqueued, len(tc.calls)-1, "each sub-agent reported to its parent")
		})
	}
}

// What was used, and which budget a live sub-agent runs under, cross a
// continue-as-new.
func TestLoopBudget_CrossesContinueAsNew(t *testing.T) {
	t.Parallel()
	const chatID = "chat-budget-can"
	parent, child := "thread-"+chatID, canChildThread("tc-spawn")
	pressure := newPressureDial(historyPressureNone)
	forcePressure(t, chatID, pressure.get)

	var suite1 temporaltest.WorkflowTestSuite
	env1 := suite1.NewTestWorkflowEnvironment()
	e1 := newBudgetEnv(t, env1)
	e1.scripts[parent] = []scriptedToolCallsResponse{{toolCalls: []map[string]interface{}{spawnToolCall("tc-spawn", "research")}}}
	e1.scripts[child] = repeatTurns("c", 10)
	e1.turnOutput = costs(0.1)
	// The parent has taken its last turn when the handoff is requested, so its
	// successor waits for the sub-agent before it takes one.
	holdCalls(t, e1, map[modelCall]modelCall{{child, 1}: {parent, 2}})
	hold := e1.onLLM
	e1.onLLM = func(thread string, n int) {
		hold(thread, n)
		if thread == child && n == 2 {
			pressure.set(historyPressureSoft)
		}
	}
	env1.ExecuteWorkflow(DynamicWorkflow, budgetInput(chatID, map[string]interface{}{"max_cost_usd": 1.0}))
	carried := carriedInput(t, env1)
	require.Len(t, carried.Resume.Budgets, 1)
	used := e1.llmCalls[parent] + e1.llmCalls[child]
	require.EqualValues(t, used*1e8, carried.Resume.Budgets[0].CostNanos)
	require.Equal(t, carried.Resume.Budgets[0].Key, carried.Resume.Spawns[0].Budget)

	pressure.set(historyPressureNone)
	var suite2 temporaltest.WorkflowTestSuite
	env2 := suite2.NewTestWorkflowEnvironment()
	e2 := newBudgetEnv(t, env2)
	e2.scripts[child] = repeatTurns("r", 20)
	e2.turnOutput = costs(0.1)
	env2.ExecuteWorkflow(DynamicWorkflow, carried)
	budgetOutputs(t, env2)
	assert.Equal(t, 10, used+e2.llmCalls[child], "1.00 is ten calls across both executions")
	assert.Equal(t, 1, e2.llmCalls[parent], "the successor holds no turn's outputs, so its loop takes one turn before it ends")
}

// A message from one of the run's own agents does not buy a run whose budget is
// used up another one. Anyone else's does, as a message sent after it ended.
func TestLoopBudget_OwnAgentsCannotRestartIt(t *testing.T) {
	t.Parallel()
	agents := ThreadWakeSignal{Thread: "t", KeepsRunIdentity: true, FromOwnAgent: true}
	anotherRuns := ThreadWakeSignal{Thread: "t", KeepsRunIdentity: true}
	persons := ThreadWakeSignal{Thread: "t", FromUser: true}
	for name, tc := range map[string]struct {
		read, unread []ThreadWakeSignal
		withinBudget bool
		continues    bool
	}{
		"its own agent's message":                   {unread: []ThreadWakeSignal{agents, agents}},
		"a person's message was read before it":     {read: []ThreadWakeSignal{persons}, unread: []ThreadWakeSignal{agents}},
		"a person's message":                        {unread: []ThreadWakeSignal{persons}, continues: true},
		"a person's message beside its own agent's": {unread: []ThreadWakeSignal{agents, persons}, continues: true},
		"another run's message":                     {unread: []ThreadWakeSignal{anotherRuns}, continues: true},
		"its own agent's, with budget left":         {unread: []ThreadWakeSignal{agents}, withinBudget: true, continues: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := runLateWakeCheck(t, func(_ workflow.Context, tracker *ChildWorkflowTracker) {
				ranAgentLoopOnRoot(tracker, "t")
				for _, sig := range tc.read {
					tracker.recordThreadWake(sig)
				}
				tracker.recordTurnStart("t")
				tracker.rootBudgetUsedUp = !tc.withinBudget
				for _, sig := range tc.unread {
					tracker.recordThreadWake(sig)
				}
			})
			assert.Equal(t, tc.continues, d.ContinuedAsNew)
		})
	}
}

// The same end to end: the sub-agent writes to its parent on the turn that uses
// the budget up.
func TestLoopBudget_SubAgentMessageAtTheEndDoesNotRestartIt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		sig       ThreadWakeSignal
		continues bool
	}{
		"the sub-agent": {ThreadWakeSignal{KeepsRunIdentity: true, FromOwnAgent: true}, false},
		"a person":      {ThreadWakeSignal{FromUser: true}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			e := newBudgetEnv(t, env)
			chatID := "chat-budget-late"
			parent := "thread-" + chatID
			e.scripts[parent] = repeatTurns("p", 8)
			e.turnOutput = costs(0.1)
			e.onLLM = func(thread string, n int) {
				if thread == parent && n == 3 {
					sig := tc.sig
					sig.Thread = parent
					env.SignalWorkflow(ThreadWakeSignalName, sig)
				}
			}
			env.ExecuteWorkflow(DynamicWorkflow, budgetInput(chatID, map[string]interface{}{"max_cost_usd": 0.3}))

			require.True(t, env.IsWorkflowCompleted())
			assert.Equal(t, 3, e.llmCalls[parent])
			var contErr *workflow.ContinueAsNewError
			assert.Equal(t, tc.continues, errors.As(env.GetWorkflowError(), &contErr), "%v", env.GetWorkflowError())
		})
	}
}

const budgetProbeName = "loop-budget-probe"

// budgetProbe runs a loop of five turns under a two-call budget. budgeted false
// is a worker that does not know the field: it ran all five.
func budgetProbe(budgeted bool) func(workflow.Context) (int, error) {
	return func(ctx workflow.Context) (int, error) {
		loop := &reliantv1.LoopArgs{
			While: &reliantv1.DirectCelBool{Expr: "iter.iteration < 5"},
			Inline: &reliantv1.Workflow{Name: "body", Entry: []string{"tools"}, Nodes: []*reliantv1.Node{{
				Id: "tools", Type: model.NodeTypeExecuteTools, Args: &reliantv1.Node_ExecuteTools{ExecuteTools: &reliantv1.ExecuteToolsArgs{
					ResolvedToolCalls: []*reliantv1.ToolCallMsg{{Id: "tc", Name: "view", Input: "{}"}},
				}},
			}}},
		}
		if budgeted {
			loop.Budget = &reliantv1.LoopBudget{MaxToolCalls: &reliantv1.CelInt{Value: &reliantv1.CelInt_Literal{Literal: 2}}}
		}
		exec, err := NewInlineLoopExecutor(ctx, "wf", "chat", "probe", map[string]interface{}{}, map[string]interface{}{}, &ChildWorkflowTracker{},
			&core.TriggeredNode{Node: &reliantv1.Node{Id: "loop", Type: model.NodeTypeLoop, Args: &reliantv1.Node_Loop{Loop: loop}}})
		if err != nil {
			return 0, err
		}
		out, err := exec.WithExecContext(NewExecutionContext("wf", "chat", "probe", "agent")).
			WithInvocationContract(core.SubWorkflowContract{LoadStrategy: core.LoadStrategyInlineEmbedded, WorkflowIdentity: "body", InputPolicy: core.InputPolicyInlineInheritParentInputs}).
			WithPauseController(&PauseController{}).Execute()
		if err != nil {
			return 0, err
		}
		return int(out.GetIterations()), nil
	}
}

func TestLoopBudgetReplay(t *testing.T) {
	s := startCANProbeServer(t)
	for name, tc := range map[string]struct {
		queue    string
		recorded bool
		want     int
	}{
		"a history from a worker without budgets runs on": {"loop-budget-old", false, 5},
		"a new run ends at its budget and replays":        {"loop-budget-new", true, 2},
	} {
		t.Run(name, func(t *testing.T) {
			w := worker.New(s.client, tc.queue, temporaltest.WorkerOptions(worker.Options{}))
			w.RegisterWorkflowWithOptions(budgetProbe(tc.recorded), workflow.RegisterOptions{Name: budgetProbeName})
			w.RegisterActivityWithOptions(func(context.Context) (map[string]interface{}, error) {
				return map[string]interface{}{"tool_results": []interface{}{map[string]interface{}{
					"tool_call_id": "tc", "name": "view", "content": "ok", "is_error": false,
				}}}, nil
			}, activity.RegisterOptions{Name: executeToolsActivityName})
			require.NoError(t, w.Start())
			defer w.Stop()
			run, err := s.client.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
				ID: tc.queue, TaskQueue: tc.queue, WorkflowExecutionTimeout: time.Minute,
			}, budgetProbeName)
			require.NoError(t, err)
			var got int
			require.NoError(t, run.Get(context.Background(), &got))
			require.Equal(t, tc.want, got)

			r := worker.NewWorkflowReplayer()
			r.RegisterWorkflowWithOptions(budgetProbe(true), workflow.RegisterOptions{Name: budgetProbeName})
			require.NoError(t, r.ReplayWorkflowHistory(tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), s.history(run.GetID(), run.GetRunID())))
		})
	}
}
