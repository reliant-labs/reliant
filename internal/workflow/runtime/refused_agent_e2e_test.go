// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	tlog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/reliant-labs/reliant/internal/workflow/stopreason"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// refusedAgentEnv is a run whose agent tc1 ends its first turn for reason, and
// whose parent is told so (an error report). Its sibling keeps the run open.
func refusedAgentEnv(t *testing.T, env *testsuite.TestWorkflowEnvironment, reason string) (e *subAgentResumeEnv, stopReasons *[]interface{}) {
	t.Helper()
	e = newSubAgentResumeEnv(t, env, true)
	e.failingAgentWaitsFor[1] = milestoneParentTurnDelivered(2)
	e.bystanderWaitsFor = milestoneParentTurnDelivered(4)
	stopReasons = &[]interface{}{}
	env.RegisterActivityWithOptions(func(ctx context.Context, input types.ActivityInput) (map[string]interface{}, error) {
		out, err := e.callLLM(ctx, input)
		if err == nil && reason != "" && input.Runtime.Thread == e.agentThread("tc1") {
			out["stop_reason"] = reason
		}
		return out, err
	}, activity.RegisterOptions{Name: "CallLLM"})
	env.RegisterActivityWithOptions(func(_ context.Context, input map[string]interface{}) (map[string]interface{}, error) {
		agent := input["thread"] == e.agentThread("tc1")
		if agent {
			e.mu.Lock()
			*stopReasons = append(*stopReasons, input["stop_reason"])
			e.mu.Unlock()
		}
		return map[string]interface{}{"content": "how it ended", "is_error": agent}, nil
	}, activity.RegisterOptions{Name: "FetchThreadResult"})
	return e, stopReasons
}

// An agent the provider refused is not run again by a message in the chat: not
// by one to the chat, which resumes every agent that stopped on a failure, nor
// by one to the agent. A person's message and another run's (send_to_run) ring
// the same doorbell. Nor by Resume on the whole chat. An agent that ended for
// another reason still resumes.
func TestARefusedAgentIsNotResumedByAMessage(t *testing.T) {
	t.Parallel()
	toChat := func(e *subAgentResumeEnv, _ string) {
		e.env.SignalWorkflow(ThreadWakeSignalName, ThreadWakeSignal{Thread: e.parentThread, Reason: threadwake.ReasonMailbox, FromUser: true})
	}
	toAgent := func(e *subAgentResumeEnv, agent string) { e.messageAgent(agent, "carry on") }
	resumeChat := func(e *subAgentResumeEnv, _ string) {
		e.env.SignalWorkflow(CapacityWakeSignalName, CapacityWakeSignal{AllStopped: true})
	}
	for name, tc := range map[string]struct {
		reason  string
		message func(*subAgentResumeEnv, string)
		turns   int
	}{
		"refused, a message to the chat":  {stopreason.Refused, toChat, 1},
		"refused, a message to the agent": {stopreason.Refused, toAgent, 1},
		"refused, Resume on the chat":     {stopreason.Refused, resumeChat, 1},
		"error, a message to the chat":    {stopreason.Error, toChat, 2},
		"error, a message to the agent":   {stopreason.Error, toAgent, 2},
		"error, Resume on the chat":       {stopreason.Error, resumeChat, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			e, stopReasons := refusedAgentEnv(t, env, tc.reason)
			e.onParentTurn[3] = func(agent string) { tc.message(e, agent) }
			e.execute("chat-refused-agent")
			require.True(t, env.IsWorkflowCompleted())
			require.NoError(t, env.GetWorkflowError())

			assert.Equal(t, tc.turns, e.agentTurns("tc1"))
			require.NotEmpty(t, *stopReasons)
			assert.Equal(t, tc.reason, (*stopReasons)[0])
			require.NotEmpty(t, e.reportsFrom("tc1"))
			assert.Equal(t, "4@tc1", e.reportsFrom("tc1")[0], "its parent is told it did not finish")
			assert.Contains(t, e.childStatuses("tc1"), "completed", "stored as finished, so spawn_send to it fails and queues nothing")
			for _, end := range e.ends("tc1") {
				if tc.reason == stopreason.Refused {
					assert.Equal(t, model.OutcomeFailure, end["outcome"], "it did not do its work")
				} else {
					assert.NotContains(t, end, "outcome", "only a refused agent has a verdict")
				}
			}
			for _, end := range e.ends("") {
				assert.NotContains(t, end, "outcome", "the run that spawned it has none")
			}
		})
	}
}

// ends is the terminal statuses written for toolCallID's agent, "" for the root.
func (e *subAgentResumeEnv) ends(toolCallID string) []map[string]interface{} {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []map[string]interface{}
	for _, input := range e.statuses {
		tc, _ := input["spawned_by_tool_call_id"].(string)
		if tc == toolCallID && input["status"] != "started" {
			out = append(out, input)
		}
	}
	return out
}

// refusedAgentProbe is what a run does when a refused agent ends and a message
// comes: resume it, a timer here, unless it counts as refused. Before the
// change every such agent was resumed.
func refusedAgentProbe(before bool) func(workflow.Context) (bool, error) {
	return func(ctx workflow.Context) (bool, error) {
		refused := false
		if !before {
			refused = (&ChildWorkflowTracker{}).agentEnded(ctx, map[string]interface{}{"stop_reason": stopreason.Refused}).refused
		}
		if refused {
			return true, nil
		}
		return false, workflow.Sleep(ctx, time.Millisecond)
	}
}

// A run open across the change resumed its refused agents; replayed, it does
// again. A new run does not.
func TestARefusedAgentReplaysAsItRan(t *testing.T) {
	s := startCANProbeServer(t)
	history := func(name string, before bool) bool {
		w := worker.New(s.client, name, temporaltest.WorkerOptions(worker.Options{}))
		w.RegisterWorkflowWithOptions(refusedAgentProbe(before), workflow.RegisterOptions{Name: "refused-agent-probe"})
		require.NoError(t, w.Start())
		defer w.Stop()
		run, err := s.client.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
			ID: name, TaskQueue: name, WorkflowExecutionTimeout: time.Minute,
		}, "refused-agent-probe")
		require.NoError(t, err)
		var refused bool
		require.NoError(t, run.Get(context.Background(), &refused))

		r := worker.NewWorkflowReplayer()
		r.RegisterWorkflowWithOptions(refusedAgentProbe(false), workflow.RegisterOptions{Name: "refused-agent-probe"})
		require.NoError(t, r.ReplayWorkflowHistory(tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), s.history(run.GetID(), run.GetRunID())))
		return refused
	}
	assert.False(t, history("before", true))
	assert.True(t, history("after", false))
}

// A workflow that does not say why it ended is reported as before.
func TestAgentEndedWithoutAStopReason(t *testing.T) {
	t.Parallel()
	for name, outputs := range map[string]map[string]interface{}{"no outputs": nil, "none named": {"message": "done"}, "not a string": {"stop_reason": 3}} {
		t.Run(name, func(t *testing.T) {
			env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			var input map[string]interface{}
			env.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
				input = in
				return map[string]interface{}{"content": "the answer", "is_error": false}, nil
			}, activity.RegisterOptions{Name: "FetchThreadResult"})
			env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
				r := fetchSpawnResult(ctx, "chat", "agent", "tc1", (&ChildWorkflowTracker{}).agentEnded(ctx, outputs))
				return r.Content, nil
			})
			var content string
			require.NoError(t, env.GetWorkflowResult(&content))
			assert.Equal(t, "<system>Use agent_id: agent for future resumption</system>\n\nthe answer", content)
			assert.NotContains(t, input, "stop_reason")
		})
	}
}
