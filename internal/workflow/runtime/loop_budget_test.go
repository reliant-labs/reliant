// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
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
	env.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{}, nil // none an earlier run left
	}, activity.RegisterOptions{Name: LookupStoppedSubAgentActivityName})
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
// the call it names and acted on that, and that call until every key that names
// it is in flight, so that a test sets which calls are running when a budget is
// used up.
func holdCalls(t *testing.T, e *canSpawnEnv, after map[modelCall]modelCall) {
	t.Helper()
	var mu sync.Mutex
	waiting := map[modelCall]int{}
	running, charged := map[modelCall]chan struct{}{}, map[modelCall]chan struct{}{}
	for _, call := range after {
		waiting[call]++
		running[call], charged[call] = make(chan struct{}), make(chan struct{})
	}
	over := make(chan struct{})
	t.Cleanup(func() { close(over) })
	wait := func(ch chan struct{}) {
		select {
		case <-ch:
		case <-over:
		}
	}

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
		this := modelCall{thread, n}
		if call, held := after[this]; held {
			mu.Lock()
			if waiting[call]--; waiting[call] == 0 {
				close(running[call])
			}
			mu.Unlock()
			wait(charged[call])
		}
		if ch, ok := running[this]; ok {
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

// totalCalls is every model call made.
func (e *canSpawnEnv) totalCalls() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	total := 0
	for _, n := range e.llmCalls {
		total += n
	}
	return total
}

// A sub-agent's calls count towards the budget of the agent that started it,
// and all stop once it is used up. Nothing is interrupted, so each agent running
// then finishes its turn, and no sub-agent is started.
func TestLoopBudget_CountsSubAgents(t *testing.T) {
	t.Parallel()
	const chatID = "chat-budget-spawn"
	parent, child := "thread-"+chatID, canChildThread("tc-spawn")

	// As many sub-agents as one agent may run, all in their first call when the
	// parent's second uses the budget up.
	var many []string
	manyScripts, manyAfter, manyCalls := map[string][]scriptedToolCallsResponse{}, map[modelCall]modelCall{}, map[string]int{parent: 2}
	for i := range types.DefaultMaxConcurrentSubAgents {
		id := fmt.Sprintf("tc-%d", i)
		many = append(many, id)
		manyScripts[canChildThread(id)] = repeatTurns("m", 10)
		manyAfter[modelCall{canChildThread(id), 1}] = modelCall{parent, 2}
		manyCalls[canChildThread(id)] = 1
	}
	manyScripts[parent] = spawnTurnOf(many...)

	for name, tc := range map[string]struct {
		inputs  map[string]interface{} // a call costs 0.10
		scripts map[string][]scriptedToolCallsResponse
		after   map[modelCall]modelCall
		calls   map[string]int
		reached string
	}{
		"no other call running when it is used up": {
			inputs:  map[string]interface{}{"max_cost_usd": 0.5},
			scripts: map[string][]scriptedToolCallsResponse{parent: spawnTurnOf("tc-spawn"), child: repeatTurns("c", 10)},
			after:   map[modelCall]modelCall{{child, 1}: {parent, 2}},
			calls:   map[string]int{parent: 2, child: 3},
		},
		"the parent's call running when it is used up": {
			inputs:  map[string]interface{}{"max_cost_usd": 0.5},
			scripts: map[string][]scriptedToolCallsResponse{parent: spawnTurnOf("tc-spawn"), child: repeatTurns("c", 10)},
			after:   map[modelCall]modelCall{{parent, 2}: {child, 4}},
			calls:   map[string]int{parent: 2, child: 4},
		},
		"as many sub-agents as may run are running when it is used up": {
			inputs:  map[string]interface{}{"max_cost_usd": 0.2},
			scripts: manyScripts,
			after:   manyAfter,
			calls:   manyCalls,
		},
		"used up by the turn that asks for sub-agents": {
			inputs:  map[string]interface{}{"max_cost_usd": 0.1},
			scripts: map[string][]scriptedToolCallsResponse{parent: spawnTurnOf(append(many, "tc-8", "tc-9")...)},
			calls:   map[string]int{parent: 1},
		},
		// A turn's tool calls are counted when it ends, its spawns included.
		"the tool calls are used up by the turn that starts a sub-agent": {
			inputs:  map[string]interface{}{"max_tool_calls": 1},
			scripts: map[string][]scriptedToolCallsResponse{parent: spawnTurnOf("tc-spawn"), child: append(spawnTurnOf("tc-a", "tc-b"), repeatTurns("c", 10)...)},
			calls:   map[string]int{parent: 1, child: 1},
			reached: budgetReachedToolCalls,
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

			env.ExecuteWorkflow(DynamicWorkflow, budgetInput(chatID, tc.inputs))

			out := budgetOutputs(t, env)
			assert.Equal(t, tc.calls, e.llmCalls)
			assert.Len(t, e.enqueued, len(tc.calls)-1, "each sub-agent reported to its parent")
			if tc.reached != "" {
				assert.Equal(t, tc.reached, out["reached"])
				return
			}
			assert.Equal(t, budgetReachedCost, out["reached"])
			assert.Equal(t, fmt.Sprintf("the agent has spent $%.2f of its $%.2f budget", float64(e.totalCalls())*0.1, tc.inputs["max_cost_usd"]),
				out["message"], "what every call cost, the sub-agents' last ones included")
		})
	}
}

// What an agent is told when it asks for a sub-agent on a used-up budget: it
// must not try again, whatever else would have refused it.
func TestLoopBudget_RefusedSpawnIsFinal(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		state LoopBudgetState
		names string
	}{
		"spend":      {LoopBudgetState{MaxCostNanos: 1e9, CostNanos: 1e9}, "the max_cost_usd budget is used up (the agent has spent $1.00 of its $1.00 budget)"},
		"tool calls": {LoopBudgetState{MaxToolCalls: 2, ToolCalls: 3}, "the max_tool_calls budget is used up (the agent has made 3 tool calls and may make 2)"},
		"time":       {LoopBudgetState{MaxMinutes: 5, StartedAtMs: 1}, "the max_minutes budget is used up"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.RegisterWorkflowWithOptions(func(ctx workflow.Context) ([]interface{}, error) {
				ctx = withBudgetScope(ctx, &budgetScope{meter: &budgetMeter{LoopBudgetState: tc.state}})
				tracker := &ChildWorkflowTracker{spawnLimits: types.SpawnLimits{PerAgent: 1, Total: 1}}
				admitted, refused := tracker.admitSpawns(ctx, "p", []*spawnChildWorkflowConfig{{toolCallID: "a"}, {toolCallID: "b"}})
				if len(admitted) > 0 {
					return nil, errors.New("a sub-agent was admitted")
				}
				return refused, nil
			}, workflow.RegisterOptions{Name: "refused-spawn"})
			env.ExecuteWorkflow("refused-spawn")
			require.NoError(t, env.GetWorkflowError())
			var refused []map[string]interface{}
			require.NoError(t, env.GetWorkflowResult(&refused))
			require.Len(t, refused, 2)
			for i, id := range []string{"a", "b"} {
				assert.Equal(t, id, refused[i]["tool_call_id"])
				assert.Equal(t, true, refused[i]["is_error"])
				assert.Contains(t, refused[i]["content"], "No sub-agent was started: "+tc.names)
				assert.Contains(t, refused[i]["content"], "do not try again")
			}
		})
	}
}

// beforeRestartsHeld runs env as a history recorded before
// budgetHoldsForRestartsChangeID. Called last: nothing registers after a mock.
func beforeRestartsHeld(env *testsuite.TestWorkflowEnvironment) {
	env.OnGetVersion(budgetHoldsForRestartsChangeID, workflow.DefaultVersion, workflow.Version(1)).Return(workflow.DefaultVersion)
}

// A message that reaches a sub-agent after its last turn does not run it again
// on a used-up budget when one of the run's own agents sent it.
func TestLoopBudget_LateMessageToASubAgent(t *testing.T) {
	t.Parallel()
	const chatID = "chat-budget-late-message"
	parent, child := "thread-"+chatID, canChildThread("tc-spawn")
	helper := DeterministicWorkflowID(child, "tc-h0")
	own := ThreadWakeSignal{Thread: child, KeepsRunIdentity: true, FromOwnAgent: true}
	for name, tc := range map[string]struct {
		sig   ThreadWakeSignal
		old   bool
		calls map[string]int
	}{
		"from its helper": {sig: own, calls: map[string]int{parent: 2, child: 2, helper: 1}},
		// One turn, whose own spawn is refused.
		"from a person": {sig: ThreadWakeSignal{Thread: child, FromUser: true}, calls: map[string]int{parent: 2, child: 3, helper: 1}},
		"from its helper, recorded before this was so": {sig: own, old: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			const rounds = 30
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			e := newBudgetEnv(t, env)
			e.scripts[parent] = spawnTurnOf("tc-spawn")
			for i := range rounds {
				e.scripts[child] = append(e.scripts[child], spawnTurnOf(fmt.Sprintf("tc-h%d", i))...)
			}
			e.turnOutput = costs(0.1)
			// The helper's call uses the budget up and writes to the sub-agent
			// while the sub-agent is in the turn after.
			holdCalls(t, e, map[modelCall]modelCall{{child, 2}: {helper, 1}, {parent, 2}: {helper, 1}})
			hold := e.onLLM
			e.onLLM = func(thread string, n int) {
				hold(thread, n)
				if thread != parent && thread != child {
					env.SignalWorkflow(ThreadWakeSignalName, tc.sig)
				}
			}

			if tc.old {
				beforeRestartsHeld(env)
			}
			env.ExecuteWorkflow(DynamicWorkflow, budgetInput(chatID, map[string]interface{}{"max_cost_usd": 0.3}))

			out := budgetOutputs(t, env)
			assert.Equal(t, budgetReachedCost, out["reached"])
			if tc.old {
				assert.Greater(t, e.totalCalls(), rounds)
				return
			}
			assert.Equal(t, tc.calls, e.llmCalls)
			assert.Equal(t, 1, e.enqueuedFor("tc-spawn"), "the sub-agent reported to its parent, once")
			assert.Contains(t, e.toolStatusesFor("tc-spawn"), "completed")
			assert.Equal(t, fmt.Sprintf("the agent has spent $%.2f of its $0.30 budget", float64(e.totalCalls())*0.1), out["message"])
		})
	}
}

// The one turn a person's message gets on a used-up budget. A step whose worker
// went away is run again within it; the turn itself is not, and the report says
// why.
func TestLoopBudget_TurnForAPersonIsNotTriedAgain(t *testing.T) {
	t.Parallel()
	const chatID = "chat-budget-person-turn"
	parent, child := "thread-"+chatID, canChildThread("tc-spawn")
	helper := DeterministicWorkflowID(child, "tc-h")
	for name, tc := range map[string]struct {
		workerStops bool
		calls       int // of the sub-agent, attempts included
		status      string
		report      string
	}{
		"its worker stops during the model call": {workerStops: true, calls: 4, status: "completed", report: "child result"},
		"the turn fails outside a step":          {calls: 3, status: "failed", report: "not tried again, its budget is used up: the agent has spent $0."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			e := newBudgetEnv(t, env)
			yaml := strings.Replace(budgetE2EYAML, "while: (outputs", "while: >-\n      outputs.text == 'broken' ? int(outputs.text) > 0 : (outputs", 1)
			yaml = strings.Replace(yaml, "        tool_calls: \"{{nodes.call_llm.tool_calls}}\"\n      entry", "        tool_calls: \"{{nodes.call_llm.tool_calls}}\"\n        text: \"{{nodes.call_llm.response_text}}\"\n      entry", 1)
			wf, err := wfyaml.ParseWorkflow([]byte(yaml))
			require.NoError(t, err)
			e.wfJSON, err = protojson.Marshal(wf)
			require.NoError(t, err)
			e.scripts[parent] = spawnTurnOf("tc-spawn")
			e.scripts[child] = append(spawnTurnOf("tc-h"), spawnTurnOf("tc-refused")...)
			holdCalls(t, e, map[modelCall]modelCall{{child, 2}: {helper, 1}, {parent, 2}: {helper, 1}})
			hold := e.onLLM
			e.onLLM = func(thread string, n int) {
				hold(thread, n)
				if thread == helper {
					env.SignalWorkflow(ThreadWakeSignalName, ThreadWakeSignal{Thread: child, FromUser: true})
				}
			}
			env.RegisterActivityWithOptions(func(_ context.Context, in types.ActivityInput) (map[string]interface{}, error) {
				out, err := e.callLLM(in)
				e.mu.Lock()
				defer e.mu.Unlock()
				out["cost"] = 0.1
				if in.Runtime.Thread == child && e.llmCalls[child] == 3 {
					if tc.workerStops {
						return nil, workerShutdownError(callLLMActivityName, context.Canceled)
					}
					out["response_text"] = "broken"
				}
				return out, err
			}, activity.RegisterOptions{Name: "CallLLM"})

			env.ExecuteWorkflow(DynamicWorkflow, budgetInput(chatID, map[string]interface{}{"max_cost_usd": 0.3}))

			budgetOutputs(t, env)
			assert.Equal(t, tc.calls, e.llmCalls[child])
			assert.Contains(t, e.toolStatusesFor("tc-spawn"), tc.status)
			require.Equal(t, 1, e.enqueuedFor("tc-spawn"))
			for _, m := range e.enqueued {
				if m["tool_call_id"] == "tc-spawn" {
					assert.Contains(t, m["body"], tc.report)
				}
			}
		})
	}
}

// failCall makes the model calls fail as ones whose retries are used up.
func failCall(env *testsuite.TestWorkflowEnvironment, e *canSpawnEnv, calls ...modelCall) {
	env.RegisterActivityWithOptions(func(_ context.Context, in types.ActivityInput) (map[string]interface{}, error) {
		out, err := e.callLLM(in)
		e.mu.Lock()
		n := e.llmCalls[in.Runtime.Thread]
		e.mu.Unlock()
		if slices.Contains(calls, modelCall{in.Runtime.Thread, n}) {
			return nil, temporal.NewNonRetryableApplicationError("the provider failed", "ProviderError", nil)
		}
		for k, v := range e.turnOutput(in.Runtime.Thread) {
			out[k] = v
		}
		return out, err
	}, activity.RegisterOptions{Name: "CallLLM"})
}

// A sub-agent that stopped on a failure is not resumed on a used-up budget for a
// message of the run's own agents, nor does the run go on as a new one to resume
// it.
func TestLoopBudget_MessageToAStoppedSubAgent(t *testing.T) {
	t.Parallel()
	const chatID = "chat-budget-stopped"
	parent, stopped, other := "thread-"+chatID, canChildThread("tc-stops"), canChildThread("tc-other")
	own := ThreadWakeSignal{Thread: stopped, KeepsRunIdentity: true, FromOwnAgent: true}
	person := ThreadWakeSignal{Thread: stopped, FromUser: true}
	toTheOther := ThreadWakeSignal{Thread: other, FromUser: true}
	for name, tc := range map[string]struct {
		sig       ThreadWakeSignal
		atTheEnd  bool // else while the other sub-agent is running
		old       bool
		turns     int // of the sub-agent that stopped
		others    int // of the other, 0 for its one
		continues bool
	}{
		"its own agent's, while the run goes on":               {sig: own, turns: 1},
		"its own agent's, as the run ends":                     {sig: own, atTheEnd: true, turns: 1},
		"a person's, while the run goes on":                    {sig: person, turns: 2},
		"a person's to the other sub-agent":                    {sig: toTheOther, turns: 1, others: 2},
		"a person's, as the run ends":                          {sig: person, atTheEnd: true, turns: 1, continues: true},
		"its own agent's, while it goes on, recorded before":   {sig: own, old: true, turns: 2},
		"its own agent's, as the run ends, recorded before it": {sig: own, atTheEnd: true, old: true, turns: 1, continues: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			e := newBudgetEnv(t, env)
			e.scripts[parent] = append(spawnTurnOf("tc-stops", "tc-other"), repeatTurns("p", 5)...)
			e.turnOutput = costs(0.1)
			failCall(env, e, modelCall{stopped, 1})
			// The parent's second call uses the budget up once the one sub-agent
			// has stopped; the other is in its only turn.
			holdCalls(t, e, map[modelCall]modelCall{{parent, 2}: {stopped, 1}, {other, 1}: {parent, 2}})
			hold := e.onLLM
			e.onLLM = func(thread string, n int) {
				hold(thread, n)
				if thread == other && n == 1 && !tc.atTheEnd {
					env.SignalWorkflow(ThreadWakeSignalName, tc.sig)
				}
			}
			env.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
				if in["thread"] == parent && in["status"] == "completed" && tc.atTheEnd {
					env.SignalWorkflow(ThreadWakeSignalName, tc.sig)
				}
				return map[string]interface{}{"success": true}, nil
			}, activity.RegisterOptions{Name: "WorkflowStatus"})

			if tc.old {
				beforeRestartsHeld(env)
			}
			env.ExecuteWorkflow(DynamicWorkflow, budgetInput(chatID, map[string]interface{}{"max_cost_usd": 0.2}))

			require.True(t, env.IsWorkflowCompleted())
			var contErr *workflow.ContinueAsNewError
			assert.Equal(t, tc.continues, errors.As(env.GetWorkflowError(), &contErr), "%v", env.GetWorkflowError())
			assert.Equal(t, map[string]int{parent: 2, stopped: tc.turns, other: max(tc.others, 1)}, e.llmCalls)
		})
	}
}

// Completion bookkeeping can receive a wake before resumeStoppedSpawn checks
// budgets. An uncapped root must not hand off a stopped, exhausted sub-agent.
func TestLoopBudget_StoppedSubAgentsOwnBudgetAtTheEnd(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		sig       ThreadWakeSignal
		continues bool
	}{
		"its own agent": {sig: ThreadWakeSignal{KeepsRunIdentity: true, FromOwnAgent: true}},
		"a person":      {sig: ThreadWakeSignal{FromUser: true}, continues: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			const chatID = "chat-budget-own-late"
			parent, child := "thread-"+chatID, canChildThread("tc-spawn")
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			e := newBudgetEnv(t, env)
			// The child fails after a successful call has used up its own cap.
			yaml := strings.Replace(budgetE2EYAML, "while: (outputs", "while: 'inputs.max_cost_usd > 0.0 ? int(outputs.text) > 0 : (outputs", 1)
			yaml = strings.Replace(yaml, "size(outputs.tool_calls) > 0)\n", "size(outputs.tool_calls) > 0)'\n", 1)
			yaml = strings.Replace(yaml, "        tool_calls: \"{{nodes.call_llm.tool_calls}}\"\n      entry", "        tool_calls: \"{{nodes.call_llm.tool_calls}}\"\n        text: \"{{nodes.call_llm.response_text}}\"\n      entry", 1)
			wf, err := wfyaml.ParseWorkflow([]byte(yaml))
			require.NoError(t, err)
			e.wfJSON, err = protojson.Marshal(wf)
			require.NoError(t, err)
			env.RegisterActivityWithOptions(func(context.Context, types.LoadPresetParamsInput) (map[string]interface{}, error) {
				return map[string]interface{}{"max_cost_usd": 0.1}, nil
			}, activity.RegisterOptions{Name: "LoadPresetParams"})
			e.scripts[parent] = spawnTurnOf("tc-spawn")
			e.turnOutput = costs(0.1)
			env.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
				if in["thread"] == parent && in["status"] == "completed" {
					sig := tc.sig
					sig.Thread = child
					env.SignalWorkflow(ThreadWakeSignalName, sig)
				}
				return map[string]interface{}{"success": true}, nil
			}, activity.RegisterOptions{Name: "WorkflowStatus"})

			env.ExecuteWorkflow(DynamicWorkflow, budgetInput(chatID, nil))

			require.True(t, env.IsWorkflowCompleted())
			var contErr *workflow.ContinueAsNewError
			assert.Equal(t, tc.continues, errors.As(env.GetWorkflowError(), &contErr), "%v", env.GetWorkflowError())
			if !tc.continues {
				require.NoError(t, env.GetWorkflowError())
			}
			assert.Equal(t, 1, e.llmCalls[child], "the exhausted sub-agent stays stopped")
			assert.Contains(t, e.toolStatusesFor("tc-spawn"), "failed")
		})
	}
}

// The same as the run ends, when nothing was refused before: the budgets looked
// at are the stopped sub-agent's own and those above it.
func TestLoopBudget_StoppedSubAgentAsTheRunEnds(t *testing.T) {
	t.Parallel()
	const chatID = "chat-budget-stopped-end"
	parent, mid := "thread-"+chatID, canChildThread("tc-mid")
	leaf := DeterministicWorkflowID(mid, "tc-leaf")
	own := func(thread string) ThreadWakeSignal {
		return ThreadWakeSignal{Thread: thread, KeepsRunIdentity: true, FromOwnAgent: true}
	}
	person := func(thread string) ThreadWakeSignal { return ThreadWakeSignal{Thread: thread, FromUser: true} }
	for name, tc := range map[string]struct {
		rootCap, subAgentCap float64 // a call costs 0.10; every sub-agent has the one cap of its own
		leaf                 bool    // the sub-agent started one that stopped first
		wakes                []ThreadWakeSignal
		old                  bool
		resumed              []string // by the run it continues as, none if it ends
	}{
		"its own budget is used up":                        {subAgentCap: 0.1, wakes: []ThreadWakeSignal{own(mid)}},
		"its own budget is used up, a person's message":    {subAgentCap: 0.1, wakes: []ThreadWakeSignal{person(mid)}, resumed: []string{mid}},
		"its own budget is used up, recorded before":       {subAgentCap: 0.1, wakes: []ThreadWakeSignal{own(mid)}, old: true, resumed: []string{mid}},
		"its own budget has room":                          {subAgentCap: 1, wakes: []ThreadWakeSignal{own(mid)}, resumed: []string{mid}},
		"the run's is used up, its own has room":           {rootCap: 0.3, subAgentCap: 1, wakes: []ThreadWakeSignal{own(mid)}},
		"the one between is used up, its own has room":     {subAgentCap: 0.4, leaf: true, wakes: []ThreadWakeSignal{own(mid), own(leaf)}},
		"the same, and a person writes to the one between": {subAgentCap: 0.4, leaf: true, wakes: []ThreadWakeSignal{person(mid), own(leaf)}, resumed: []string{mid}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			e := newBudgetEnv(t, env)
			env.RegisterActivityWithOptions(func(context.Context, types.LoadPresetParamsInput) (map[string]interface{}, error) {
				return map[string]interface{}{"max_cost_usd": tc.subAgentCap}, nil
			}, activity.RegisterOptions{Name: "LoadPresetParams"})
			e.turnOutput = costs(0.1)
			e.scripts[parent] = spawnTurnOf("tc-mid")
			e.scripts[mid] = repeatTurns("m", 1)
			calls := map[string]int{mid: 1}
			if tc.leaf {
				// It waits for the other, and uses its budget up on the turn after.
				e.scripts[mid] = append(append(spawnTurnOf("tc-leaf"), scriptedToolCallsResponse{}), repeatTurns("m", 1)...)
				e.scripts[leaf] = repeatTurns("l", 1)
				holdCalls(t, e, map[modelCall]modelCall{{mid, 2}: {leaf, 1}})
				calls = map[string]int{mid: 3, leaf: 1}
			}
			// A sub-agent stops on an error after its call was counted.
			env.RegisterActivityWithOptions(func(context.Context, types.ActivityInput) (map[string]interface{}, error) {
				return nil, temporal.NewNonRetryableApplicationError("the tools failed", "ToolsError", nil)
			}, activity.RegisterOptions{Name: executeToolsActivityName})
			env.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
				if in["thread"] == parent && in["status"] == "completed" {
					for _, sig := range tc.wakes {
						env.SignalWorkflow(ThreadWakeSignalName, sig)
					}
				}
				return map[string]interface{}{"success": true}, nil
			}, activity.RegisterOptions{Name: "WorkflowStatus"})

			if tc.old {
				beforeRestartsHeld(env)
			}
			env.ExecuteWorkflow(DynamicWorkflow, budgetInput(chatID, map[string]interface{}{"max_cost_usd": tc.rootCap}))

			require.True(t, env.IsWorkflowCompleted())
			delete(e.llmCalls, parent)
			assert.Equal(t, calls, e.llmCalls)
			if len(tc.resumed) == 0 {
				require.NoError(t, env.GetWorkflowError(), "the run ends")
				return
			}
			var resumed []string
			for _, h := range carriedInput(t, env).Resume.ResumeStopped {
				resumed = append(resumed, h.ChildThread)
			}
			assert.Equal(t, tc.resumed, resumed)
		})
	}
}

// A sub-agent's own budget lasts through the retries after an error that may
// pass.
func TestLoopBudget_RetriesKeepTheSubAgentsBudget(t *testing.T) {
	t.Parallel()
	const chatID = "chat-budget-retries"
	parent, child := "thread-"+chatID, canChildThread("tc-spawn")
	for name, tc := range map[string]struct {
		old   bool
		calls int
	}{
		"its budget ends them":     {calls: 3},
		"a history from before it": {old: true, calls: 40},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			e := newBudgetEnv(t, env)
			yaml := strings.Replace(budgetE2EYAML, "while: (outputs", "while: 'inputs.max_cost_usd > 0.0 ? int(outputs.text) > 0 : (outputs", 1)
			yaml = strings.Replace(yaml, "size(outputs.tool_calls) > 0)\n", "size(outputs.tool_calls) > 0)'\n", 1)
			yaml = strings.Replace(yaml, "        tool_calls: \"{{nodes.call_llm.tool_calls}}\"\n      entry", "        tool_calls: \"{{nodes.call_llm.tool_calls}}\"\n        text: \"{{nodes.call_llm.response_text}}\"\n      entry", 1)
			wf, err := wfyaml.ParseWorkflow([]byte(yaml))
			require.NoError(t, err)
			e.wfJSON, err = protojson.Marshal(wf)
			require.NoError(t, err)
			// Only the sub-agent's preset sets a budget.
			env.RegisterActivityWithOptions(func(context.Context, types.LoadPresetParamsInput) (map[string]interface{}, error) {
				return map[string]interface{}{"max_cost_usd": 0.3}, nil
			}, activity.RegisterOptions{Name: "LoadPresetParams"})
			e.scripts[parent] = spawnTurnOf("tc-spawn")
			e.turnOutput = func(thread string) map[string]interface{} {
				e.mu.Lock()
				defer e.mu.Unlock()
				out := map[string]interface{}{"cost": 0.1}
				if thread == child && e.llmCalls[child] >= 40 {
					out["response_text"] = "0" // the error has passed
				}
				return out
			}

			if tc.old {
				beforeRestartsHeld(env)
			}
			env.ExecuteWorkflow(DynamicWorkflow, budgetInput(chatID, nil))

			budgetOutputs(t, env)
			assert.Equal(t, tc.calls, e.llmCalls[child])
			require.Equal(t, 1, e.enqueuedFor("tc-spawn"))
			if !tc.old {
				assert.Contains(t, e.enqueued[0]["body"], "not tried again, its budget is used up: the agent has spent $0.30 of its $0.30 budget")
			}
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

// Two sub-agents that stop on an error in a run that continues as one that
// resumes stopped agents. Each may make three calls of its own: one has made
// them all, the other one.
const stoppedBudgetChatID = "chat-budget-stopped-handover"

var (
	stoppedBudgetParent = "thread-" + stoppedBudgetChatID
	spentAgent          = canChildThread("tc-spent")
	roomyAgent          = canChildThread("tc-roomy")
)

func newStoppedBudgetEnv(t *testing.T) (*testsuite.TestWorkflowEnvironment, *canSpawnEnv) {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	e := newBudgetEnv(t, env)
	env.RegisterActivityWithOptions(func(context.Context, types.LoadPresetParamsInput) (map[string]interface{}, error) {
		return map[string]interface{}{"max_cost_usd": 0.3}, nil
	}, activity.RegisterOptions{Name: "LoadPresetParams"})
	e.turnOutput = costs(0.1)
	e.scripts[spentAgent] = repeatTurns("s", 10)
	e.scripts[roomyAgent] = repeatTurns("r", 10)
	return env, e
}

// handOverStoppedAgents is the input such a run continues with when a person
// writes to the sub-agent on thread as it ends.
func handOverStoppedAgents(t *testing.T, rootCap float64, thread string) WorkflowInput {
	t.Helper()
	env, e := newStoppedBudgetEnv(t)
	e.scripts[stoppedBudgetParent] = spawnTurnOf("tc-spent", "tc-roomy")
	failCall(env, e, modelCall{roomyAgent, 2})
	env.RegisterActivityWithOptions(func(_ context.Context, in types.ActivityInput) (map[string]interface{}, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if in.Runtime.Thread == spentAgent && e.llmCalls[spentAgent] == 3 {
			return nil, temporal.NewNonRetryableApplicationError("the tools failed", "ToolsError", nil)
		}
		return map[string]interface{}{"tool_results": []interface{}{}}, nil
	}, activity.RegisterOptions{Name: executeToolsActivityName})
	env.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
		if in["thread"] == stoppedBudgetParent && in["status"] == "completed" {
			env.SignalWorkflow(ThreadWakeSignalName, ThreadWakeSignal{Thread: thread, FromUser: true})
		}
		return map[string]interface{}{"success": true}, nil
	}, activity.RegisterOptions{Name: "WorkflowStatus"})
	env.ExecuteWorkflow(DynamicWorkflow, budgetInput(stoppedBudgetChatID, map[string]interface{}{"max_cost_usd": rootCap}))

	carried := carriedInput(t, env)
	assert.Empty(t, carried.Resume.Budgets, "only the stopped agents' own cross")
	used := map[string]int64{}
	for _, h := range append(append([]SpawnHandoff{}, carried.Resume.ResumeStopped...), carried.Resume.StoppedSpawns...) {
		require.Len(t, h.OwnBudgets, 1, h.ChildThread)
		used[h.ChildThread] = h.OwnBudgets[0].CostNanos
	}
	require.Equal(t, map[string]int64{spentAgent: 3e8, roomyAgent: 1e8}, used)
	require.Len(t, carried.Resume.ResumeStopped, 1)
	require.Equal(t, thread, carried.Resume.ResumeStopped[0].ChildThread)
	return carried
}

// beforeStoppedAgentsKeptBudgets runs env as a history recorded before
// stoppedAgentKeepsBudgetChangeID. Called last: nothing registers after a mock.
func beforeStoppedAgentsKeptBudgets(env *testsuite.TestWorkflowEnvironment) {
	env.OnGetVersion(stoppedAgentKeepsBudgetChangeID, workflow.DefaultVersion, workflow.Version(1)).Return(workflow.DefaultVersion)
}

// A stopped sub-agent takes its own budget along when the run continues as one
// that resumes stopped agents: what is left of it holds there as it did before.
func TestLoopBudget_StoppedSubAgentTakesItsBudgetAlong(t *testing.T) {
	t.Parallel()
	wake := func(sig ThreadWakeSignal) func(*testsuite.TestWorkflowEnvironment) {
		return func(env *testsuite.TestWorkflowEnvironment) { env.SignalWorkflow(ThreadWakeSignalName, sig) }
	}
	own := func(thread string) func(*testsuite.TestWorkflowEnvironment) {
		return wake(ThreadWakeSignal{Thread: thread, KeepsRunIdentity: true, FromOwnAgent: true})
	}
	resume := func(env *testsuite.TestWorkflowEnvironment) {
		env.SignalWorkflow(CapacityWakeSignalName, CapacityWakeSignal{AllStopped: true})
	}
	for name, tc := range map[string]struct {
		resumed      string                                   // by the run it continues as, when it starts
		then         func(*testsuite.TestWorkflowEnvironment) // while that one is in its first call
		again        bool                                     // its parent then resumes the one with none left
		old, unknown bool                                     // recorded before; the input names no own budgets
		spent, roomy int                                      // calls there
	}{
		"one with room goes on with what is left":        {resumed: roomyAgent, roomy: 2},
		"one with none left gets one turn for a person":  {resumed: spentAgent, spent: 1},
		"a person writes to the one with none left":      {resumed: roomyAgent, then: wake(ThreadWakeSignal{Thread: spentAgent, FromUser: true}), spent: 1, roomy: 2},
		"a person resumes the chat":                      {resumed: roomyAgent, then: resume, spent: 1, roomy: 2},
		"a person writes to another agent":               {resumed: roomyAgent, then: wake(ThreadWakeSignal{Thread: stoppedBudgetParent, FromUser: true}), roomy: 2},
		"a person writes to another, one with room left": {resumed: spentAgent, then: wake(ThreadWakeSignal{Thread: stoppedBudgetParent, FromUser: true}), spent: 1, roomy: 2},
		"an own agent writes to the one with none left":  {resumed: roomyAgent, then: own(spentAgent), roomy: 2},
		"an own agent writes to the one with room":       {resumed: spentAgent, then: own(roomyAgent), spent: 1, roomy: 2},
		"its parent starts it again":                     {resumed: roomyAgent, again: true, spent: 3, roomy: 2},
		"no own budgets in the input":                    {resumed: spentAgent, unknown: true, spent: 3},
		"recorded before, one with room":                 {resumed: roomyAgent, old: true, roomy: 3},
		"recorded before, one with none left":            {resumed: spentAgent, old: true, spent: 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			carried := handOverStoppedAgents(t, 0, tc.resumed)
			if tc.unknown {
				for _, hs := range [][]SpawnHandoff{carried.Resume.ResumeStopped, carried.Resume.StoppedSpawns} {
					for i := range hs {
						hs[i].OwnBudgets = nil
					}
				}
			}
			env, e := newStoppedBudgetEnv(t)
			if tc.again {
				e.scripts[stoppedBudgetParent] = []scriptedToolCallsResponse{{toolCalls: []map[string]interface{}{{
					"id": "tc-again", "name": "spawn", "input": fmt.Sprintf(`{"agent_id": %q, "prompt": "go on", "preset": "general"}`, spentAgent),
				}}}}
			}
			e.onLLM = func(thread string, n int) {
				if thread == tc.resumed && n == 1 && tc.then != nil {
					tc.then(env)
				}
			}
			if tc.old {
				beforeStoppedAgentsKeptBudgets(env)
			}
			env.ExecuteWorkflow(DynamicWorkflow, carried)

			budgetOutputs(t, env)
			assert.Equal(t, tc.spent, e.llmCalls[spentAgent], "the one with none left")
			assert.Equal(t, tc.roomy, e.llmCalls[roomyAgent], "the one with room")
		})
	}
}

// What it uses there still counts where that run has it run, also when nothing
// above it set a budget before.
func TestLoopBudget_StoppedSubAgentCountsInTheNextRun(t *testing.T) {
	t.Parallel()
	for name, rootCap := range map[string]float64{"the run had a budget": 5, "the run had none": 0} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			carried := handOverStoppedAgents(t, rootCap, roomyAgent)
			carried.Inputs["max_cost_usd"] = 0.2
			env, e := newStoppedBudgetEnv(t)
			e.scripts[stoppedBudgetParent] = repeatTurns("p", 5)
			env.ExecuteWorkflow(DynamicWorkflow, carried)

			out := budgetOutputs(t, env)
			assert.Equal(t, map[string]int{roomyAgent: 2, stoppedBudgetParent: 1}, e.llmCalls)
			assert.Equal(t, "the agent has spent $0.30 of its $0.20 budget", out["message"])
		})
	}
}

// A continue-as-new after that one carries each budget once, and it holds.
func TestLoopBudget_StoppedSubAgentsBudgetCrossesTwice(t *testing.T) {
	// Not parallel: the pressure is set for the chat.
	first := handOverStoppedAgents(t, 0, roomyAgent)
	pressure := newPressureDial(historyPressureNone)
	forcePressure(t, stoppedBudgetChatID, pressure.get)
	env2, e2 := newStoppedBudgetEnv(t)
	e2.onLLM = func(thread string, n int) {
		if thread == roomyAgent {
			pressure.set(historyPressureSoft)
		}
	}
	env2.ExecuteWorkflow(DynamicWorkflow, first)
	second := carriedInput(t, env2)
	require.Equal(t, 1, e2.llmCalls[roomyAgent])

	used := map[string]int64{}
	for _, b := range second.Resume.Budgets {
		used[b.Thread] += b.CostNanos
	}
	assert.Equal(t, map[string]int64{spentAgent: 3e8, roomyAgent: 2e8}, used)
	require.Len(t, second.Resume.StoppedSpawns, 1)
	assert.Empty(t, second.Resume.StoppedSpawns[0].OwnBudgets)

	pressure.set(historyPressureNone)
	env3, e3 := newStoppedBudgetEnv(t)
	e3.onLLM = func(thread string, n int) {
		if thread == roomyAgent && n == 1 {
			env3.SignalWorkflow(ThreadWakeSignalName, ThreadWakeSignal{Thread: spentAgent, KeepsRunIdentity: true, FromOwnAgent: true})
		}
	}
	env3.ExecuteWorkflow(DynamicWorkflow, second)
	budgetOutputs(t, env3)
	assert.Equal(t, 1, e3.llmCalls[roomyAgent])
	assert.Zero(t, e3.llmCalls[spentAgent])
}

// What they use still counts where the run has them run after further
// continue-as-news too, when nothing above them set a budget before: for the one
// that was running then, and for the one that was stopped all along.
func TestLoopBudget_StoppedSubAgentsCountAfterContinueAsNew(t *testing.T) {
	// Not parallel: the pressure is set for the chat.
	for name, tc := range map[string]struct {
		continued int  // times, each in the running one's only call there
		writes    bool // a person then writes to the one still stopped
		rootCap   float64
	}{
		"the one that was running":                             {continued: 1, rootCap: 0.3},
		"the one that was still stopped":                       {continued: 1, writes: true, rootCap: 0.4},
		"the one that was still stopped, continued repeatedly": {continued: 3, writes: true, rootCap: 0.6},
	} {
		t.Run(name, func(t *testing.T) {
			carried := handOverStoppedAgents(t, 0, roomyAgent)
			carried.Inputs["max_cost_usd"] = tc.rootCap
			carried.Resume.ResumeStopped[0].OwnBudgets[0].MaxCostNanos = 1e9
			pressure := newPressureDial(historyPressureNone)
			forcePressure(t, stoppedBudgetChatID, pressure.get)
			for range tc.continued {
				pressure.set(historyPressureNone)
				env, e := newStoppedBudgetEnv(t)
				e.onLLM = func(string, int) { pressure.set(historyPressureSoft) }
				env.ExecuteWorkflow(DynamicWorkflow, carried)
				carried = carriedInput(t, env)
				require.Equal(t, map[string]int{roomyAgent: 1}, e.llmCalls)
			}

			pressure.set(historyPressureNone)
			env, e := newStoppedBudgetEnv(t)
			e.scripts[stoppedBudgetParent] = repeatTurns("p", 5)
			e.scripts[roomyAgent] = nil
			calls := map[string]int{roomyAgent: 1, stoppedBudgetParent: 1}
			if tc.writes {
				calls[spentAgent] = 1
				holdCalls(t, e, map[modelCall]modelCall{{roomyAgent, 1}: {spentAgent, 1}})
				hold := e.onLLM
				e.onLLM = func(thread string, n int) {
					if thread == roomyAgent {
						env.SignalWorkflow(ThreadWakeSignalName, ThreadWakeSignal{Thread: spentAgent, FromUser: true})
					}
					hold(thread, n)
				}
			}
			env.ExecuteWorkflow(DynamicWorkflow, carried)

			out := budgetOutputs(t, env)
			assert.Equal(t, calls, e.llmCalls, "the run's own turn uses up what the agents left of its budget")
			assert.Equal(t, fmt.Sprintf("the agent has spent $%.2f of its $%.2f budget", tc.rootCap, tc.rootCap), out["message"])
		})
	}
}

// What a stopped sub-agent's own budget is under is settled when it runs again,
// whatever became of the agent that started it until then: that one's budget, if
// it has one, and the run's.
func TestLoopBudget_StoppedSubAgentRunsUnderWhatIsAboveItThen(t *testing.T) {
	t.Parallel()
	all, both, run := []string{"inner", "middle", "root"}, []string{"inner", "middle"}, []string{"inner", "root"}
	anew := []string{"again", "inner", "root"}
	for name, tc := range map[string]struct {
		middle, run bool   // has a budget
		under       string // the budget it was started under, else middle's
		then        string // to middle, which is running in the end, and the run
		counts      []string
	}{
		"both have one":                           {middle: true, run: true, then: "resumed", counts: all},
		"both, continued":                         {middle: true, run: true, then: "continued, resumed", counts: all},
		"both, continued later":                   {middle: true, run: true, then: "resumed, continued, continued", counts: all},
		"only middle":                             {middle: true, then: "continued, resumed, continued", counts: both},
		"only the run":                            {run: true, then: "resumed", counts: run},
		"only the run, continued":                 {run: true, then: "continued, continued, resumed", counts: run},
		"only the run, known when it was started": {run: true, under: "root", then: "continued, resumed", counts: run},
		"none": {then: "continued, resumed, continued", counts: []string{"inner"}},
		"middle is over, and starts with a new one": {middle: true, run: true, then: "over, new one", counts: anew},
		"the same, continued between":               {middle: true, run: true, then: "over, continued, new one", counts: anew},
		"the same, continued twice between":         {middle: true, run: true, then: "over, continued, continued, new one", counts: anew},
		"the same, after it ran":                    {middle: true, run: true, then: "resumed, used, over, continued, new one", counts: anew},
		"the same, continued twice after it ran":    {middle: true, run: true, then: "resumed, used, over, continued, continued, new one", counts: anew},
		"middle is over, and starts without one":    {middle: true, run: true, then: "over, again", counts: run},
		"without one, continued between":            {middle: true, run: true, then: "over, continued, again", counts: run},
		"without one, continued twice between":      {middle: true, run: true, then: "over, continued, continued, again", counts: run},
		"without one, after it ran":                 {middle: true, run: true, then: "resumed, used, over, continued, again", counts: run},
		"without one, as before":                    {run: true, then: "over, continued, again", counts: run},
		"without one, known when it was started":    {run: true, under: "root", then: "over, continued, again", counts: run},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			own := func(thread, parent string) LoopBudgetState {
				return LoopBudgetState{Key: thread, Thread: thread, Parent: parent, Spawn: "tc-" + thread, MaxToolCalls: 9}
			}
			middle := SpawnHandoff{ToolCallID: "tc-middle", ChildThread: "middle", ParentThread: "root"}
			inner := SpawnHandoff{ToolCallID: "tc-inner", ChildThread: "inner", ParentThread: "middle", Budget: tc.under}
			if tc.middle {
				middle.OwnBudgets = []LoopBudgetState{own("middle", "")}
				inner.Budget = "middle"
			}
			inner.OwnBudgets = []LoopBudgetState{own("inner", inner.Budget)}

			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.ExecuteWorkflow(func(ctx workflow.Context) ([]string, error) {
				tracker := &ChildWorkflowTracker{}
				tracker.seedStoppedSpawns(ctx, []SpawnHandoff{inner, middle})
				if tc.run {
					tracker.seedBudgets(ctx, []LoopBudgetState{{Key: "root", Thread: "root", MaxToolCalls: 9}})
				}
				start := func(h SpawnHandoff) {
					tracker.registerDetachedSpawn(&detachedSpawnRecord{ToolCallID: h.ToolCallID, ParentThread: h.ParentThread, ChildThread: h.ChildThread, handoff: h})
				}
				uses := func() {
					chargeBudgets(withBudgetScope(ctx, &budgetScope{meter: tracker.closedBudget("inner")}), executeToolsActivityName,
						map[string]interface{}{"tool_results": []interface{}{"one"}})
				}
				for _, then := range strings.Split(tc.then, ", ") {
					switch then {
					case "resumed":
						tracker.forgetStoppedSpawn("middle")
						start(middle)
					case "used":
						uses()
					case "over":
						tracker.dropSpawnBudgets("tc-middle")
						tracker.forgetStoppedSpawn("middle")
						tracker.completeDetachedSpawn("tc-middle", "root")
					case "again", "new one":
						start(SpawnHandoff{ToolCallID: "tc-again", ChildThread: "middle", ParentThread: "root"})
						if then == "new one" {
							// The key of a loop names the tool call that started it.
							state := own("middle", "root")
							state.Key, state.Spawn = "again", "tc-again"
							tracker.seedBudgets(ctx, []LoopBudgetState{state})
						}
					case "continued":
						before := tracker
						tracker = &ChildWorkflowTracker{}
						tracker.seedStoppedSpawns(ctx, before.stoppedSpawnHandoffs())
						tracker.seedBudgets(ctx, before.budgetHandoff())
						for _, h := range before.spawnHandoffs() {
							start(h)
						}
					}
				}
				before := map[string]int64{}
				for _, b := range tracker.budgetHandoff() {
					before[b.Key] = b.ToolCalls
				}
				uses()
				var counts []string
				for _, b := range tracker.budgetHandoff() {
					if b.ToolCalls > before[b.Key] {
						counts = append(counts, b.Key)
					}
				}
				slices.Sort(counts)
				return counts, nil
			})
			require.NoError(t, env.GetWorkflowError())
			var counts []string
			require.NoError(t, env.GetWorkflowResult(&counts))
			assert.Equal(t, tc.counts, counts)
		})
	}
}

// A stopped sub-agent is resumed only while the agent that started it runs.
// When that one has finished and is started again, in a run after another
// continue-as-new, what the sub-agent uses still counts towards the run's budget.
func TestLoopBudget_StoppedSubAgentOfAFinishedOneCounts(t *testing.T) {
	// Not parallel: the pressure is set for the chat.
	const chatID = "chat-budget-finished-between"
	parent, mid := "thread-"+chatID, canChildThread("tc-mid")
	leaf := DeterministicWorkflowID(mid, "tc-leaf")
	spawn := func(id, preset, agent string) []scriptedToolCallsResponse {
		input := fmt.Sprintf(`{"preset": %q, "prompt": "go on"}`, preset)
		if agent != "" {
			input = fmt.Sprintf(`{"preset": %q, "prompt": "go on", "agent_id": %q}`, preset, agent)
		}
		return []scriptedToolCallsResponse{{toolCalls: []map[string]interface{}{{"id": id, "name": "spawn", "input": input}}}}
	}
	waits := scriptedToolCallsResponse{}
	for name, tc := range map[string]struct {
		caps      map[string]float64 // by preset: a call costs 0.10
		continued int                // times, before it is started again
	}{
		"the one between never had a budget":             {caps: map[string]float64{"leaf": 0.5}, continued: 1},
		"it had one, and gets a new one":                 {caps: map[string]float64{"leaf": 0.5, "mid": 0.9, "again": 0.3}, continued: 1},
		"it gets a new one after a further continuation": {caps: map[string]float64{"leaf": 0.5, "mid": 0.9, "again": 0.3}, continued: 2},
		"it had one, and gets none":                      {caps: map[string]float64{"leaf": 0.5, "mid": 0.9}, continued: 1},
	} {
		t.Run(name, func(t *testing.T) {
			pressure := newPressureDial(historyPressureNone)
			forcePressure(t, chatID, pressure.get)
			newEnv := func() (*testsuite.TestWorkflowEnvironment, *canSpawnEnv) {
				var suite temporaltest.WorkflowTestSuite
				env := suite.NewTestWorkflowEnvironment()
				e := newBudgetEnv(t, env)
				env.RegisterActivityWithOptions(func(_ context.Context, in types.LoadPresetParamsInput) (map[string]interface{}, error) {
					return map[string]interface{}{"max_cost_usd": tc.caps[in.PresetName]}, nil
				}, activity.RegisterOptions{Name: "LoadPresetParams"})
				e.turnOutput = costs(0.1)
				return env, e
			}

			// Both stop on an error, and a person writes to the one between as
			// the run ends.
			env1, e1 := newEnv()
			e1.scripts[parent] = spawn("tc-mid", "mid", "")
			e1.scripts[mid] = append(append(spawn("tc-leaf", "leaf", ""), waits), repeatTurns("m", 1)...)
			e1.scripts[leaf] = repeatTurns("l", 1)
			holdCalls(t, e1, map[modelCall]modelCall{{mid, 2}: {leaf, 1}})
			env1.RegisterActivityWithOptions(func(context.Context, types.ActivityInput) (map[string]interface{}, error) {
				return nil, temporal.NewNonRetryableApplicationError("the tools failed", "ToolsError", nil)
			}, activity.RegisterOptions{Name: executeToolsActivityName})
			env1.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
				if in["thread"] == parent && in["status"] == "completed" {
					env1.SignalWorkflow(ThreadWakeSignalName, ThreadWakeSignal{Thread: mid, FromUser: true})
				}
				return map[string]interface{}{"success": true}, nil
			}, activity.RegisterOptions{Name: "WorkflowStatus"})
			env1.ExecuteWorkflow(DynamicWorkflow, budgetInput(chatID, map[string]interface{}{}))
			first := carriedInput(t, env1)
			require.Len(t, first.Resume.ResumeStopped, 1)
			require.Len(t, first.Resume.StoppedSpawns, 1)

			// The next run has a budget. The one between finishes there.
			carried, total := first, 0
			carried.Inputs["max_cost_usd"] = 1.0
			for i := range tc.continued {
				pressure.set(historyPressureNone)
				env, e := newEnv()
				e.scripts[parent] = repeatTurns("p", 5)
				e.onLLM = func(thread string, _ int) {
					if thread == parent {
						env.SignalWorkflow(ThreadWakeSignalName, ThreadWakeSignal{Thread: leaf, FromUser: true})
						pressure.set(historyPressureSoft)
					}
				}
				env.ExecuteWorkflow(DynamicWorkflow, carried)
				carried = carriedInput(t, env)
				calls := map[string]int{parent: 1}
				if i == 0 {
					calls[mid] = 1
				}
				require.Equal(t, calls, e.llmCalls, "the other is not resumed without it")
				total += e.totalCalls()
			}

			pressure.set(historyPressureNone)
			env, e := newEnv()
			e.scripts[parent] = append(append(spawn("tc-again", "again", mid), waits), repeatTurns("p", 20)...)
			if tc.caps["again"] > 0 {
				e.scripts[mid] = repeatTurns("m", 10)
			}
			holdCalls(t, e, map[modelCall]modelCall{{mid, 1}: {leaf, 1}})
			hold := e.onLLM
			e.onLLM = func(thread string, n int) {
				if thread == mid && n == 1 {
					env.SignalWorkflow(ThreadWakeSignalName, ThreadWakeSignal{Thread: leaf, FromUser: true})
				}
				hold(thread, n)
			}
			env.ExecuteWorkflow(DynamicWorkflow, carried)
			budgetOutputs(t, env)
			assert.Equal(t, 1, e.llmCalls[leaf])
			if tc.caps["again"] > 0 {
				assert.Equal(t, 2, e.llmCalls[mid], "0.30 is three calls, the other's among them")
			}
			assert.Equal(t, 10, total+e.totalCalls(), "1.00 is ten calls across these runs")
		})
	}
}

// An agent that is started again counts what the sub-agents it started before use
// from then on, towards the budget it sets itself this time.
func TestLoopBudget_StartedAgainCountsItsEarlierSubAgents(t *testing.T) {
	t.Parallel()
	const chatID = "chat-budget-started-again"
	parent, mid := "thread-"+chatID, canChildThread("tc-mid")
	leaf := DeterministicWorkflowID(mid, "tc-leaf")
	spawn := func(id, preset, agent string) scriptedToolCallsResponse {
		input := map[string]interface{}{"preset": preset, "prompt": "go on"}
		if agent != "" {
			input["agent_id"] = agent
		}
		raw, err := json.Marshal(input)
		require.NoError(t, err)
		return scriptedToolCallsResponse{toolCalls: []map[string]interface{}{{"id": id, "name": "spawn", "input": string(raw)}}}
	}
	waits := scriptedToolCallsResponse{}
	for name, tc := range map[string]struct {
		before    float64 // the agent's budget the first time: a call costs 0.10
		running   bool    // the sub-agent is running then, else it is stopped
		early     bool    // it is resumed before the agent sets its budget
		mid, leaf int     // calls in all
	}{
		"the sub-agent was running all along":                  {before: 0.9, running: true, mid: 4, leaf: 1},
		"it is resumed later":                                  {before: 0.9, mid: 4, leaf: 2},
		"it is resumed later, and the agent had none before":   {mid: 4, leaf: 2},
		"it is resumed before the agent sets its budget":       {before: 0.9, early: true, mid: 4, leaf: 3},
		"it is resumed before that, and the agent had none":    {early: true, mid: 4, leaf: 3},
		"it was running all along, and the agent had none yet": {running: true, mid: 4, leaf: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			if tc.early {
				// A step the run can be signalled during, before the loop.
				env.OnGetVersion(bookkeepingLocalGate, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
			}
			e := newBudgetEnv(t, env)
			e.turnOutput = costs(0.1)
			resume := func() {
				env.SignalWorkflow(ThreadWakeSignalName, ThreadWakeSignal{Thread: leaf, FromUser: true})
			}
			// The agent makes two calls, and two more once it is started again:
			// 0.30 is three, and one of the sub-agent's is among them.
			e.scripts[parent] = append([]scriptedToolCallsResponse{spawn("tc-mid", "first", ""), waits, spawn("tc-again", "again", mid), waits}, repeatTurns("p", 2)...)
			e.scripts[mid] = append([]scriptedToolCallsResponse{spawn("tc-leaf", "leaf", ""), waits}, repeatTurns("m", 10)...)
			// Its second call fails, and stops it.
			fails, held := []modelCall{{mid, 2}}, map[modelCall]modelCall{{mid, 3}: {leaf, 1}}
			if !tc.running {
				fails = append(fails, modelCall{leaf, 1})
				held = map[modelCall]modelCall{{mid, 2}: {leaf, 1}, {mid, 3}: {leaf, tc.leaf}}
			}
			if tc.early {
				e.scripts[leaf] = append([]scriptedToolCallsResponse{waits}, repeatTurns("l", 1)...)
			}
			failCall(env, e, fails...)
			holdCalls(t, e, held)
			hold, resumed := e.onLLM, make(chan struct{})
			e.onLLM = func(thread string, n int) {
				this := modelCall{thread, n}
				if this == (modelCall{mid, 3}) && !tc.running && !tc.early {
					resume()
				}
				if this == (modelCall{leaf, 3}) && tc.early { // its second has been counted
					close(resumed)
				}
				hold(thread, n)
			}
			env.RegisterActivityWithOptions(func(_ context.Context, in types.LoadPresetParamsInput) (map[string]interface{}, error) {
				switch in.PresetName {
				case "first":
					return map[string]interface{}{"max_cost_usd": tc.before}, nil
				case "again":
					if tc.early {
						resume()
						<-resumed
					}
					return map[string]interface{}{"max_cost_usd": 0.3}, nil
				}
				return map[string]interface{}{}, nil
			}, activity.RegisterOptions{Name: "LoadPresetParams"})

			env.ExecuteWorkflow(DynamicWorkflow, budgetInput(chatID, map[string]interface{}{"max_cost_usd": 5.0}))

			budgetOutputs(t, env)
			assert.Equal(t, tc.leaf, e.llmCalls[leaf], "the sub-agent")
			assert.Equal(t, tc.mid, e.llmCalls[mid], "the agent")
		})
	}
}

// As TestLoopBudget_StartedAgainCountsItsEarlierSubAgents, across
// continue-as-news: what a sub-agent uses counts towards what is above it then.
func TestLoopBudget_SubAgentsCountWhereTheirAgentRunsNow(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		before, run bool // the agent had a budget the first time; the run has one
		then        string
		old         bool // recorded before
		counts      []string
	}{
		"it goes on":                            {before: true, run: true, counts: []string{"first", "root"}},
		"it starts again with a new one":        {before: true, run: true, then: "over, again, sets", counts: []string{"again", "root"}},
		"it had none before":                    {run: true, then: "over, again, sets", counts: []string{"again", "root"}},
		"nobody had one":                        {then: "over, again, sets", counts: []string{"again"}},
		"it has not set its new one yet":        {before: true, run: true, then: "over, again", counts: []string{"root"}},
		"it has set it since":                   {before: true, run: true, then: "over, again, used, sets", counts: []string{"again", "root"}},
		"it had none before, and has set it":    {run: true, then: "over, again, used, sets", counts: []string{"again", "root"}},
		"another agent starts it again":         {before: true, run: true, then: "over, by another, sets", counts: []string{"again", "other", "root"}},
		"it sets one for a later loop":          {run: true, then: "sets another", counts: []string{"root"}},
		"it starts again, recorded before":      {before: true, run: true, then: "over, again, sets", old: true, counts: []string{"root"}},
		"it had none before, recorded before":   {run: true, then: "over, again, sets", old: true, counts: []string{"root"}},
		"it has set it since, recorded before":  {run: true, then: "over, again, used, sets", old: true, counts: []string{"root"}},
		"it goes on, continued":                 {before: true, run: true, then: "continued", counts: []string{"first", "root"}},
		"starts again, continued after":         {before: true, run: true, then: "over, again, sets, continued", counts: []string{"again", "root"}},
		"starts again, continued between":       {before: true, run: true, then: "over, again, continued, sets", counts: []string{"again", "root"}},
		"had none before, continued after":      {run: true, then: "over, again, sets, continued, continued", counts: []string{"again", "root"}},
		"nobody had one, continued after":       {then: "over, again, sets, continued", counts: []string{"again"}},
		"has not set it yet, continued":         {before: true, run: true, then: "over, again, continued", counts: []string{"root"}},
		"has set it since, continued between":   {before: true, run: true, then: "over, again, continued, used, sets", counts: []string{"again", "root"}},
		"another agent, continued after":        {before: true, run: true, then: "over, by another, sets, continued", counts: []string{"again", "other", "root"}},
		"starts again after one, and continued": {before: true, run: true, then: "continued, over, again, used, sets, continued", counts: []string{"again", "root"}},
	} {
		for _, own := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/own=%t", name, own), func(t *testing.T) {
				t.Parallel()
				var suite temporaltest.WorkflowTestSuite
				env := suite.NewTestWorkflowEnvironment()
				if tc.old {
					env.OnGetVersion(subAgentsFollowAgentChangeID, workflow.DefaultVersion, workflow.Version(1)).Return(workflow.DefaultVersion)
				}
				env.ExecuteWorkflow(func(ctx workflow.Context) ([]string, error) {
					tracker := &ChildWorkflowTracker{}
					var states []LoopBudgetState
					if tc.run {
						states = append(states, LoopBudgetState{Key: "root", Thread: "root", MaxToolCalls: 9})
					}
					tracker.seedBudgets(ctx, states)
					// The scope the loop on thread runs in: its own budget, or the one above.
					scopeOf := func(thread string) *budgetScope {
						rec := tracker.liveSpawnFor(thread)
						if rec == nil {
							return &budgetScope{meter: tracker.budgetNamed(thread)}
						}
						for _, m := range tracker.budgets {
							if m.Spawn == rec.ToolCallID {
								return &budgetScope{meter: m}
							}
						}
						return rec.budget
					}
					start := func(id, thread, parent string) {
						h := SpawnHandoff{ToolCallID: id, ChildThread: thread, ParentThread: parent, ChildWorkflowID: "wf-" + id, ParentWorkflowID: "wf-root"}
						if rec := tracker.liveSpawnFor(parent); rec != nil {
							h.ParentWorkflowID = rec.handoff.ChildWorkflowID
						}
						in := withBudgetScope(ctx, scopeOf(parent))
						if m := budgetScopeFrom(in).current(in); m != nil {
							h.Budget = m.Key
						}
						tracker.registerDetachedSpawn(&detachedSpawnRecord{ToolCallID: id, ParentThread: parent, ChildThread: thread, handoff: h, budget: tracker.startedBudgetScope(in, h)})
					}
					sets := func(key, thread string) {
						rec := tracker.liveSpawnFor(thread)
						m := &budgetMeter{LoopBudgetState: LoopBudgetState{Key: key, Thread: thread, Spawn: rec.ToolCallID, MaxToolCalls: 9}, parent: rec.budget}
						if above := m.parent.current(ctx); above != nil {
							m.Parent = above.Key
						}
						tracker.budgets = append(tracker.budgets, m)
					}
					uses := func() {
						chargeBudgets(withBudgetScope(ctx, scopeOf("below")), executeToolsActivityName,
							map[string]interface{}{"tool_results": []interface{}{"one"}})
					}

					start("tc-first", "agent", "root")
					if tc.before {
						sets("first", "agent")
					}
					start("tc-below", "below", "agent")
					if own {
						sets("below", "below")
					}
					uses()
					for _, then := range strings.Split(tc.then, ", ") {
						switch then {
						case "over":
							tracker.dropSpawnBudgets("tc-first")
							tracker.completeDetachedSpawn("tc-first", "root")
						case "again":
							start("tc-again", "agent", "root")
						case "by another":
							start("tc-other", "other", "root")
							sets("other", "other")
							start("tc-again", "agent", "other")
						case "sets":
							sets("again", "agent")
						case "sets another":
							sets("later", "agent")
						case "used":
							uses()
						case "continued":
							before := tracker
							tracker = &ChildWorkflowTracker{}
							tracker.seedBudgets(ctx, before.budgetHandoff())
							for _, h := range before.spawnHandoffs() {
								tracker.registerDetachedSpawn(&detachedSpawnRecord{ToolCallID: h.ToolCallID, ParentThread: h.ParentThread, ChildThread: h.ChildThread, handoff: h, budget: tracker.spawnBudgetScope(h)})
							}
						}
					}
					before := map[string]int64{}
					for _, b := range tracker.budgetHandoff() {
						before[b.Key] = b.ToolCalls
					}
					uses()
					var counts []string
					for _, b := range tracker.budgetHandoff() {
						if b.ToolCalls > before[b.Key] {
							counts = append(counts, b.Key)
						}
					}
					slices.Sort(counts)
					return counts, nil
				})
				require.NoError(t, env.GetWorkflowError())
				var counts []string
				require.NoError(t, env.GetWorkflowResult(&counts))
				want := slices.Clone(tc.counts)
				if own {
					want = append(want, "below")
				}
				slices.Sort(want)
				assert.Equal(t, want, counts)
			})
		}
	}
}

// Where two runs of an agent are live on its thread, what its sub-agent uses
// counts in the same one each time it is looked up, as a replay needs.
func TestLoopBudget_TwoLiveRunsOfAnAgentCountInOne(t *testing.T) {
	t.Parallel()
	const uses = 50
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) (map[string]int64, error) {
		tracker := &ChildWorkflowTracker{}
		tracker.seedBudgets(ctx, []LoopBudgetState{
			{Key: "a", Thread: "agent", Spawn: "tc-a", MaxToolCalls: 2 * uses}, {Key: "b", Thread: "agent", Spawn: "tc-b", MaxToolCalls: 2 * uses},
		})
		for _, h := range []SpawnHandoff{
			{ToolCallID: "tc-b", ChildThread: "agent", ParentThread: "root", ChildWorkflowID: "wf-b"},
			{ToolCallID: "tc-a", ChildThread: "agent", ParentThread: "root", ChildWorkflowID: "wf-a"},
			{ToolCallID: "tc-below", ChildThread: "below", ParentThread: "agent", ParentWorkflowID: "wf-before"},
		} {
			tracker.registerDetachedSpawn(&detachedSpawnRecord{ToolCallID: h.ToolCallID, ParentThread: h.ParentThread, ChildThread: h.ChildThread, handoff: h, budget: tracker.spawnBudgetScope(h)})
		}
		below := withBudgetScope(ctx, tracker.liveDetachedSpawns["tc-below"].budget)
		for range uses {
			chargeBudgets(below, executeToolsActivityName, map[string]interface{}{"tool_results": []interface{}{"one"}})
		}
		return map[string]int64{"a": tracker.budgetNamed("a").ToolCalls, "b": tracker.budgetNamed("b").ToolCalls}, nil
	})
	require.NoError(t, env.GetWorkflowError())
	var counts map[string]int64
	require.NoError(t, env.GetWorkflowResult(&counts))
	assert.Equal(t, map[string]int64{"a": uses, "b": 0}, counts)
}

// Parents that name each other are no budgets without end.
func TestLoopBudget_MalformedParentsEnd(t *testing.T) {
	t.Parallel()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) (int, error) {
		tracker := &ChildWorkflowTracker{}
		tracker.seedBudgets(ctx, []LoopBudgetState{{Key: "a", Thread: "a", Spawn: "tc-a", MaxToolCalls: 9}, {Key: "b", Thread: "b", Spawn: "tc-b", MaxToolCalls: 9}})
		for _, h := range []SpawnHandoff{{ToolCallID: "tc-a", ChildThread: "a", ParentThread: "b"}, {ToolCallID: "tc-b", ChildThread: "b", ParentThread: "a"}} {
			h.ChildWorkflowID, h.ParentWorkflowID = "wf-"+h.ToolCallID, "wf-before"
			tracker.registerDetachedSpawn(&detachedSpawnRecord{ToolCallID: h.ToolCallID, ParentThread: h.ParentThread, ChildThread: h.ChildThread, handoff: h, budget: tracker.spawnBudgetScope(h)})
		}
		return len(budgetsOf(withBudgetScope(ctx, tracker.liveDetachedSpawns["tc-a"].budget))), nil
	})
	require.NoError(t, env.GetWorkflowError())
	var n int
	require.NoError(t, env.GetWorkflowResult(&n))
	assert.Equal(t, 2, n)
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
		return runBudgetProbeLoop(ctx, &ChildWorkflowTracker{}, "probe", budgeted)
	}
}

func runBudgetProbeLoop(ctx workflow.Context, tracker *ChildWorkflowTracker, thread string, budgeted bool) (int, error) {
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
	exec, err := NewInlineLoopExecutor(ctx, "wf", "chat", thread, map[string]interface{}{}, map[string]interface{}{}, tracker,
		&core.TriggeredNode{Node: &reliantv1.Node{Id: "loop", Type: model.NodeTypeLoop, Args: &reliantv1.Node_Loop{Loop: loop}}})
	if err != nil {
		return 0, err
	}
	out, err := exec.WithExecContext(NewExecutionContext("wf", "chat", thread, "agent")).
		WithInvocationContract(core.SubWorkflowContract{LoadStrategy: core.LoadStrategyInlineEmbedded, WorkflowIdentity: "body", InputPolicy: core.InputPolicyInlineInheritParentInputs}).
		WithPauseController(&PauseController{}).Execute()
	if err != nil {
		return 0, err
	}
	return int(out.GetIterations()), nil
}

// registerBudgetProbeTools settles the probe's one tool call a turn.
func registerBudgetProbeTools(w worker.Worker) {
	w.RegisterActivityWithOptions(func(context.Context) (map[string]interface{}, error) {
		return map[string]interface{}{"tool_results": []interface{}{map[string]interface{}{
			"tool_call_id": "tc", "name": "view", "content": "ok", "is_error": false,
		}}}, nil
	}, activity.RegisterOptions{Name: executeToolsActivityName})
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
			registerBudgetProbeTools(w)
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

const stoppedBudgetProbeName = "stopped-agent-budget-probe"

// stoppedBudgetProbe runs the loop of a sub-agent its predecessor left stopped.
// known false is a worker that does not know SpawnHandoff.OwnBudgets: decoding
// the input dropped them.
func stoppedBudgetProbe(known bool) func(workflow.Context, SpawnHandoff) (int, error) {
	return func(ctx workflow.Context, h SpawnHandoff) (int, error) {
		if !known {
			h.OwnBudgets = nil
		}
		tracker := &ChildWorkflowTracker{}
		tracker.seedStoppedSpawns(ctx, []SpawnHandoff{h})
		return runBudgetProbeLoop(withBudgetSpawn(ctx, h.ToolCallID), tracker, h.ChildThread, true)
	}
}

// A history of a worker that did not know the field replays, whether or not its
// input holds it. The marker is recorded only where it does.
func TestStoppedAgentKeepsBudgetReplay(t *testing.T) {
	s := startCANProbeServer(t)
	for name, tc := range map[string]struct {
		known   bool
		with    bool // the input holds its own budget, one of two calls used
		want    int  // turns, a call each
		markers int
	}{
		"recorded before, without":  {want: 2},
		"recorded before, with one": {with: true, want: 2},
		"recorded now, without":     {known: true, want: 2},
		"recorded now, with one":    {known: true, with: true, want: 1, markers: 1},
	} {
		t.Run(name, func(t *testing.T) {
			h := SpawnHandoff{ToolCallID: "tc-agent", ChildThread: "agent", ParentThread: "root"}
			if tc.with {
				h.OwnBudgets = []LoopBudgetState{{Key: "agent/loop", Thread: "agent", MaxToolCalls: 2, ToolCalls: 1, Spawn: "tc-agent"}}
			}
			queue := "stopped-budget-" + strings.ReplaceAll(name, " ", "-")
			w := worker.New(s.client, queue, temporaltest.WorkerOptions(worker.Options{}))
			w.RegisterWorkflowWithOptions(stoppedBudgetProbe(tc.known), workflow.RegisterOptions{Name: stoppedBudgetProbeName})
			registerBudgetProbeTools(w)
			require.NoError(t, w.Start())
			defer w.Stop()
			run, err := s.client.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
				ID: queue, TaskQueue: queue, WorkflowExecutionTimeout: time.Minute,
			}, stoppedBudgetProbeName, h)
			require.NoError(t, err)
			var got int
			require.NoError(t, run.Get(context.Background(), &got))
			require.Equal(t, tc.want, got)

			history := s.history(run.GetID(), run.GetRunID())
			require.Equal(t, tc.markers, changeMarkers(history, stoppedAgentKeepsBudgetChangeID))
			r := worker.NewWorkflowReplayer()
			r.RegisterWorkflowWithOptions(stoppedBudgetProbe(true), workflow.RegisterOptions{Name: stoppedBudgetProbeName})
			require.NoError(t, r.ReplayWorkflowHistory(tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), history))
		})
	}
}

const carriedBudgetProbeName = "carried-agent-budget-probe"

// carriedBudgetProbe runs the loop of such a sub-agent in the run after that
// one, where its budget is a carried one. known false is a worker that does not
// know LoopBudgetState.ParentThread.
func carriedBudgetProbe(known bool) func(workflow.Context, []LoopBudgetState) (int, error) {
	return func(ctx workflow.Context, states []LoopBudgetState) (int, error) {
		for i := range states {
			if !known {
				states[i].ParentThread = ""
			}
		}
		tracker := &ChildWorkflowTracker{}
		tracker.seedBudgets(ctx, states)
		return runBudgetProbeLoop(withBudgetSpawn(ctx, "tc-agent"), tracker, "agent", true)
	}
}

// As TestStoppedAgentKeepsBudgetReplay, for what the run above it has left: one
// call of two, which counts only where the budget above is found.
func TestCarriedStoppedAgentBudgetReplay(t *testing.T) {
	s := startCANProbeServer(t)
	for name, tc := range map[string]struct {
		known   bool
		with    bool // the input names the parent's thread
		want    int  // turns, a call each
		markers int
	}{
		"recorded before, without":  {want: 3},
		"recorded before, with one": {with: true, want: 3},
		"recorded now, without":     {known: true, want: 3},
		"recorded now, with one":    {known: true, with: true, want: 1, markers: 1},
	} {
		t.Run(name, func(t *testing.T) {
			states := []LoopBudgetState{{Key: "root/loop", Thread: "root", MaxToolCalls: 2, ToolCalls: 1},
				{Key: "agent/loop", Thread: "agent", MaxToolCalls: 3, Spawn: "tc-agent"}}
			if tc.with {
				states[1].ParentThread = "root"
			}
			queue := "carried-budget-" + strings.ReplaceAll(name, " ", "-")
			w := worker.New(s.client, queue, temporaltest.WorkerOptions(worker.Options{}))
			w.RegisterWorkflowWithOptions(carriedBudgetProbe(tc.known), workflow.RegisterOptions{Name: carriedBudgetProbeName})
			registerBudgetProbeTools(w)
			require.NoError(t, w.Start())
			defer w.Stop()
			run, err := s.client.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
				ID: queue, TaskQueue: queue, WorkflowExecutionTimeout: time.Minute,
			}, carriedBudgetProbeName, states)
			require.NoError(t, err)
			var got int
			require.NoError(t, run.Get(context.Background(), &got))
			require.Equal(t, tc.want, got)

			history := s.history(run.GetID(), run.GetRunID())
			require.Equal(t, tc.markers, changeMarkers(history, stoppedAgentKeepsBudgetChangeID))
			r := worker.NewWorkflowReplayer()
			r.RegisterWorkflowWithOptions(carriedBudgetProbe(true), workflow.RegisterOptions{Name: carriedBudgetProbeName})
			require.NoError(t, r.ReplayWorkflowHistory(tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), history))
		})
	}
}

const startedAgainProbeName = "agent-started-again-probe"

// startedAgainProbe runs the loop of an agent that was started again, whose
// earlier sub-agent makes a call once the agent has set its budget of two. known
// false is a worker that counts it only where the sub-agent was started.
func startedAgainProbe(known bool) func(workflow.Context, bool, []LoopBudgetState) (int, error) {
	return func(ctx workflow.Context, again bool, states []LoopBudgetState) (int, error) {
		tracker := &ChildWorkflowTracker{}
		tracker.seedBudgets(ctx, states)
		id, started := "tc-agent", "wf-agent"
		if again {
			id, started = "tc-again", "wf-again"
		}
		for _, h := range []SpawnHandoff{
			{ToolCallID: id, ChildThread: "agent", ParentThread: "root", ChildWorkflowID: started, Budget: "root/loop"},
			{ToolCallID: "tc-below", ChildThread: "below", ParentThread: "agent", ParentWorkflowID: "wf-agent", Budget: "root/loop"},
		} {
			tracker.registerDetachedSpawn(&detachedSpawnRecord{ToolCallID: h.ToolCallID, ParentThread: h.ParentThread, ChildThread: h.ChildThread, handoff: h, budget: tracker.spawnBudgetScope(h)})
		}
		below := tracker.liveDetachedSpawns["tc-below"].budget
		if !known {
			below.now = nil
		}
		workflow.Go(ctx, func(gCtx workflow.Context) {
			// Runs when the agent's loop first yields: its budget is set.
			chargeBudgets(withBudgetScope(gCtx, below), executeToolsActivityName, map[string]interface{}{"tool_results": []interface{}{"one"}})
			tracker.completeDetachedSpawn("tc-below", "agent")
		})
		agentCtx := withBudgetScope(withBudgetSpawn(ctx, id), tracker.liveDetachedSpawns[id].budget)
		return runBudgetProbeLoop(agentCtx, tracker, "agent", true)
	}
}

// As TestStoppedAgentKeepsBudgetReplay, for an agent that was started again.
func TestStartedAgainBudgetReplay(t *testing.T) {
	s := startCANProbeServer(t)
	for name, tc := range map[string]struct {
		known, again bool
		want         int // turns, a call each
		markers      int
	}{
		"recorded before, not started again": {want: 2},
		"recorded before, started again":     {again: true, want: 2},
		"recorded now, not started again":    {known: true, want: 2},
		"recorded now, started again":        {known: true, again: true, want: 1, markers: 1},
	} {
		t.Run(name, func(t *testing.T) {
			queue := "started-again-" + strings.ReplaceAll(name, " ", "-")
			w := worker.New(s.client, queue, temporaltest.WorkerOptions(worker.Options{}))
			w.RegisterWorkflowWithOptions(startedAgainProbe(tc.known), workflow.RegisterOptions{Name: startedAgainProbeName})
			registerBudgetProbeTools(w)
			require.NoError(t, w.Start())
			defer w.Stop()
			run, err := s.client.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
				ID: queue, TaskQueue: queue, WorkflowExecutionTimeout: time.Minute,
			}, startedAgainProbeName, tc.again, []LoopBudgetState{{Key: "root/loop", Thread: "root", MaxToolCalls: 9}})
			require.NoError(t, err)
			var got int
			require.NoError(t, run.Get(context.Background(), &got))
			require.Equal(t, tc.want, got)

			history := s.history(run.GetID(), run.GetRunID())
			require.Equal(t, tc.markers, changeMarkers(history, subAgentsFollowAgentChangeID))
			r := worker.NewWorkflowReplayer()
			r.RegisterWorkflowWithOptions(startedAgainProbe(true), workflow.RegisterOptions{Name: startedAgainProbeName})
			require.NoError(t, r.ReplayWorkflowHistory(tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), history))
		})
	}
}
