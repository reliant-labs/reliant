// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// A run started from an end user's run keeps the limit in the sub-agent it
// spawns, as that sub-agent's model is asked.
func TestSpawnedSubAgentOfARunStartedFromAnEndUsersRunIsLimited(t *testing.T) {
	t.Parallel()
	for name, loaded := range map[string]LoadedWorkflow{
		"started from an end user's run": {EndUserInputs: types.EndUserInputsFromElsewhere},
		"ordinary":                       {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			e := newSpawnE2EEnv(t, env, []scriptedToolCallsResponse{
				{toolCalls: []map[string]interface{}{spawnToolCall("tc1", "research something")}},
				{toolCalls: nil},
			})
			e.loaded = loaded
			e.childTurnWaitsFor = milestoneParentTurnDelivered(2)
			e.execute("chat-limit-" + map[bool]string{true: "marked", false: "ordinary"}[loaded.EndUserInputs != ""])

			require.True(t, env.IsWorkflowCompleted())
			require.NoError(t, env.GetWorkflowError())
			e.mu.Lock()
			defer e.mu.Unlock()
			require.Greater(t, len(e.callLLMByThread), 1, "the sub-agent took a turn")
			for _, rtx := range e.callLLMRuntimes {
				assert.Equal(t, loaded.EndUserInputs != "", rtx.EndUserRun, "thread %s", rtx.Thread)
			}
		})
	}
}

const limitedSubWorkflowYAML = `
name: outer
entry: [body]
nodes:
  - id: body
    type: workflow
    inline:
      entry: [work]
      nodes:
        - id: work
          type: call_llm
`

// The limit reaches the steps of a sub-workflow.
func TestSubWorkflowOfARunStartedFromAnEndUsersRunIsLimited(t *testing.T) {
	t.Parallel()
	wf, err := wfyaml.ParseWorkflow([]byte(limitedSubWorkflowYAML))
	require.NoError(t, err)
	wfJSON, err := protojson.Marshal(wf)
	require.NoError(t, err)

	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	var mu sync.Mutex
	var turns []types.RuntimeContext
	reg := func(name string, fn interface{}) {
		env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	reg("ActivityLoadWorkflow", func(context.Context, types.LoadWorkflowInput) (LoadedWorkflow, error) {
		return LoadedWorkflow{WorkflowJSON: wfJSON, OrgID: "org-1", EndUserInputs: types.EndUserInputsFromElsewhere}, nil
	})
	for _, name := range []string{"WorkflowStatus", "Cleanup", "WorkflowError"} {
		reg(name, func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
			return map[string]interface{}{}, nil
		})
	}
	reg("WorkflowCheckpoint", func(context.Context, types.WorkflowCheckpointInput) (map[string]interface{}, error) {
		return map[string]interface{}{"success": true}, nil
	})
	reg("EmitStreamFinalized", func(context.Context, types.EmitStreamFinalizedInput) (types.EmitStreamFinalizedOutput, error) {
		return types.EmitStreamFinalizedOutput{}, nil
	})
	reg("CallLLM", func(_ context.Context, in types.ActivityInput) (map[string]interface{}, error) {
		mu.Lock()
		turns = append(turns, in.Runtime)
		mu.Unlock()
		return map[string]interface{}{"response_text": "ok"}, nil
	})

	env.ExecuteWorkflow(DynamicWorkflow, WorkflowInput{
		ChatID: "chat-sub", WorkflowName: "outer", Inputs: map[string]interface{}{},
		ExecContext: &ExecutionContext{ChatID: "chat-sub", Thread: "thread-sub", ThreadMode: model.ThreadModeNew, WorkflowName: "outer"},
	})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	require.Len(t, turns, 1)
	assert.True(t, turns[0].EndUserRun)
}

// A sub-agent keeps the limit when a message resumes it: one that stopped in
// this execution, and one that stopped in an earlier one and is read back from
// durable state.
func TestResumedSubAgentOfARunStartedFromAnEndUsersRunIsLimited(t *testing.T) {
	t.Parallel()
	wf, err := wfyaml.ParseWorkflow([]byte(subAgentResumeYAML))
	require.NoError(t, err)
	wfJSON, err := protojson.Marshal(wf)
	require.NoError(t, err)

	for name, loaded := range map[string]LoadedWorkflow{
		"started from an end user's run": {WorkflowJSON: wfJSON, EndUserInputs: types.EndUserInputsFromElsewhere},
		"ordinary":                       {WorkflowJSON: wfJSON},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			e := newSubAgentResumeEnv(t, env, true)
			var mu sync.Mutex
			limited := map[string][]bool{}
			env.RegisterActivityWithOptions(func(context.Context, types.LoadWorkflowInput) (LoadedWorkflow, error) {
				return loaded, nil
			}, activity.RegisterOptions{Name: "ActivityLoadWorkflow"})
			env.RegisterActivityWithOptions(func(ctx context.Context, in types.ActivityInput) (map[string]interface{}, error) {
				mu.Lock()
				limited[in.Runtime.Thread] = append(limited[in.Runtime.Thread], in.Runtime.EndUserRun)
				mu.Unlock()
				return e.callLLM(ctx, in)
			}, activity.RegisterOptions{Name: "CallLLM"})

			const chatID, earlier = "chat-limit-resume", "agent-stopped-in-an-earlier-run"
			e.durableStopped[earlier] = stoppedBefore(chatID, earlier, "tc-old", 1)
			e.failingAgentWaitsFor[1] = milestoneParentTurnDelivered(2)
			e.failTurns[1] = classifyError(stoppingFailureErr())
			// The parent's turn that reacts to the failure messages both.
			e.onParentTurn[3] = func(agent string) {
				e.messageAgent(agent, "carry on")
				e.messageAgent(earlier, "carry on")
			}
			e.bystanderWaitsFor = milestoneResumedAgentSettled

			e.execute(chatID)

			require.True(t, env.IsWorkflowCompleted())
			require.NoError(t, env.GetWorkflowError())
			here := e.agentThread("tc1")
			mu.Lock()
			defer mu.Unlock()
			want := loaded.EndUserInputs != ""
			assert.Equal(t, []bool{want, want}, limited[here], "stopped in this execution: the failed turn and the resumed one")
			assert.Equal(t, []bool{want}, limited[earlier], "stopped in an earlier execution")
		})
	}
}
