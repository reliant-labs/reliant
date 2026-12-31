// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	tlog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// observeCall feeds b one batch of a single successful call.
func observeCall(b *RepeatedToolErrorBreaker, tool, input, result string, took time.Duration) error {
	return b.ObserveCalls("agent", executeToolsActivityName, &StepEvent{Data: map[string]interface{}{"tool_results": []interface{}{
		map[string]interface{}{"tool_call_id": "tc", "name": tool, "is_error": false, "content": result},
	}}}, map[string]string{"tc": input}, took)
}

func TestRepeatedToolCall_SameCallSameResultTrips(t *testing.T) {
	t.Parallel()
	b := NewRepeatedToolErrorBreaker(RepeatedToolErrorLimit)
	for i := 1; i < RepeatedToolCallLimit; i++ {
		require.NoError(t, observeCall(b, "view", `{"path":"x"}`, "same", 0), "call %d", i)
	}
	err := observeCall(b, "view", `{"path":"x"}`, "same", 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "10 times in a row with the same input and got the same result")
	assert.Contains(t, err.Error(), `view {"path":"x"}`)
	assert.NoError(t, observeCall(b, "view", `{"path":"x"}`, "same", 0), "an agent resumed after the stop counts afresh")
}

func TestRepeatedToolCall_NotALoop(t *testing.T) {
	t.Parallel()
	for name, call := range map[string]func(b *RepeatedToolErrorBreaker, i int) error{
		"the result changes": func(b *RepeatedToolErrorBreaker, i int) error {
			return observeCall(b, "view", `{"path":"x"}`, fmt.Sprint("line ", i), 0)
		},
		"the input changes": func(b *RepeatedToolErrorBreaker, i int) error {
			return observeCall(b, "view", fmt.Sprintf(`{"offset":%d}`, i), "same", 0)
		},
		"one other call in between": func(b *RepeatedToolErrorBreaker, i int) error {
			if i%RepeatedToolCallLimit == RepeatedToolCallLimit-1 {
				return observeCall(b, "edit", `{}`, "ok", 0)
			}
			return observeCall(b, "view", `{"path":"x"}`, "same", 0)
		},
		"the call waits (sleep 30 && gh pr checks)": func(b *RepeatedToolErrorBreaker, _ int) error {
			return observeCall(b, "shell", `{"command":"sleep 30 && gh pr checks"}`, "pending", 30*time.Second)
		},
		"shell_wait": func(b *RepeatedToolErrorBreaker, _ int) error {
			return observeCall(b, "shell_wait", `{}`, "running", 0)
		},
		"shell_output": func(b *RepeatedToolErrorBreaker, _ int) error { return observeCall(b, "shell_output", `{}`, "", 0) },
		"spawn_status": func(b *RepeatedToolErrorBreaker, _ int) error {
			return observeCall(b, "spawn_status", `{}`, "running", 0)
		},
		"wait_for": func(b *RepeatedToolErrorBreaker, _ int) error { return observeCall(b, "wait_for", `{}`, "waiting", 0) },
		"get_run":  func(b *RepeatedToolErrorBreaker, _ int) error { return observeCall(b, "get_run", `{}`, "running", 0) },
	} {
		t.Run(name, func(t *testing.T) {
			b := NewRepeatedToolErrorBreaker(RepeatedToolErrorLimit)
			for i := 0; i < 3*RepeatedToolCallLimit; i++ {
				require.NoError(t, call(b, i), "call %d", i)
			}
		})
	}
}

// A long run hands off to a successor every few hundred turns; the count goes
// with it, through the JSON the continuation input is.
func TestRepeatedToolCall_CountCrossesContinueAsNew(t *testing.T) {
	t.Parallel()
	b := NewRepeatedToolErrorBreaker(RepeatedToolErrorLimit)
	for i := 1; i < RepeatedToolCallLimit; i++ {
		require.NoError(t, observeCall(b, "view", `{"path":"x"}`, "same", 0))
	}

	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return newContinueAsNewError(ctx, WorkflowInput{ChatID: "c", ExecContext: &ExecutionContext{Thread: "agent"}},
			"agent_loop", 9, &ChildWorkflowTracker{repeatedToolErrors: b}, false)
	})
	carried := carriedInput(t, env)

	successor := NewRepeatedToolErrorBreaker(RepeatedToolErrorLimit)
	successor.seedCalls(carried.Resume.RepeatedToolCalls)
	require.Error(t, observeCall(successor, "view", `{"path":"x"}`, "same", 0), "the tenth identical call, in the successor")
}

// The shipped agent loop, driven whole: an unattended agent that keeps making
// one successful call is ended at the limit, an attended one is left alone.
func TestAutopilotAgentLoop_RepeatedIdenticalCalls(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		unattended bool
		wantTurns  int32
		wantStatus string
	}{
		"unattended": {true, RepeatedToolCallLimit, "failed"},
		"attended":   {false, 15, "completed"},
	} {
		t.Run(name, func(t *testing.T) {
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			stubs := registerAgentLoopStubs(t, env, loadShippedAgentLoop(t), map[string]interface{}{
				"tool_results": []interface{}{map[string]interface{}{
					"tool_call_id": "tc", "name": "submit_review", "is_error": false, "content": "same answer",
				}},
				"response_data": map[string]interface{}{"submit_review": nil},
			})
			in := agentLoopInput("chat-repeated-calls-"+name, tc.unattended)
			in.Inputs["max_turns"] = int64(15)

			env.ExecuteWorkflow(DynamicWorkflow, in)

			require.True(t, env.IsWorkflowCompleted())
			assert.Equal(t, tc.wantTurns, stubs.executeTools.Load())
			assert.Equal(t, tc.wantStatus, stubs.lastStatus(t)["status"])
			if tc.unattended {
				assert.ErrorContains(t, env.GetWorkflowError(), "same tool call")
			}
		})
	}
}

const repeatedCallProbeName = "repeated-call-probe"

// repeatedCallProbe drives the real step completion over more identical
// batches than the limit. breaker false is the code before the breaker
// counted them: it ran them all.
func repeatedCallProbe(breaker bool) func(workflow.Context) (int, error) {
	return func(ctx workflow.Context) (int, error) {
		pc := &PauseController{}
		if breaker {
			pc.RepeatedToolErrors = NewRepeatedToolErrorBreaker(RepeatedToolErrorLimit)
		}
		node := &reliantv1.Node{Id: "execute_tools", Type: model.NodeTypeExecuteTools, Args: &reliantv1.Node_ExecuteTools{ExecuteTools: &reliantv1.ExecuteToolsArgs{
			ResolvedToolCalls: []*reliantv1.ToolCallMsg{{Id: "tc", Name: "view", Input: `{"path":"x"}`}},
		}}}
		exec := NewStepExecutor(ctx, "wf", "chat", "probe", map[string]interface{}{InputKeyUnattended: true}, map[string]interface{}{}, &ChildWorkflowTracker{}).
			WithExecContext(NewExecutionContext("wf", "chat", "probe", "agent")).
			WithPauseController(pc)
		actCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		for i := 0; i < RepeatedToolCallLimit+3; i++ {
			ev := exec.HandleCompletion(&RunningStep{
				StepID: node.GetId(), ActivityName: executeToolsActivityName, Node: node, EvalResult: node,
				Future: workflow.ExecuteActivity(actCtx, executeToolsActivityName), StartedAt: workflow.Now(ctx),
			})
			if ev.Error != nil {
				return i + 1, nil
			}
		}
		return RepeatedToolCallLimit + 3, nil
	}
}

func TestRepeatedToolCallReplay(t *testing.T) {
	s := startCANProbeServer(t)
	for name, tc := range map[string]struct {
		recordedWithBreaker bool
		want                int
	}{
		"a history from before the breaker runs on": {false, RepeatedToolCallLimit + 3},
		"a new run trips and replays":               {true, RepeatedToolCallLimit},
	} {
		t.Run(name, func(t *testing.T) {
			queue := fmt.Sprintf("%s-%v", repeatedCallProbeName, tc.recordedWithBreaker)
			w := worker.New(s.client, queue, temporaltest.WorkerOptions(worker.Options{}))
			w.RegisterWorkflowWithOptions(repeatedCallProbe(tc.recordedWithBreaker), workflow.RegisterOptions{Name: repeatedCallProbeName})
			w.RegisterActivityWithOptions(func(context.Context) (map[string]interface{}, error) {
				return map[string]interface{}{"tool_results": []interface{}{map[string]interface{}{
					"tool_call_id": "tc", "name": "view", "content": "same", "is_error": false,
				}}}, nil
			}, activity.RegisterOptions{Name: executeToolsActivityName})
			require.NoError(t, w.Start())
			defer w.Stop()
			run, err := s.client.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
				ID: queue, TaskQueue: queue, WorkflowExecutionTimeout: time.Minute,
			}, repeatedCallProbeName)
			require.NoError(t, err)
			var got int
			require.NoError(t, run.Get(context.Background(), &got))
			require.Equal(t, tc.want, got)

			r := worker.NewWorkflowReplayer()
			r.RegisterWorkflowWithOptions(repeatedCallProbe(true), workflow.RegisterOptions{Name: repeatedCallProbeName})
			require.NoError(t, r.ReplayWorkflowHistory(tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), s.history(run.GetID(), run.GetRunID())))
		})
	}
}
