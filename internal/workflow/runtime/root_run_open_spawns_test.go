// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
)

// A work claim (internal/work) is held by the chat's root run, sub-agents
// included, and is released once that run's workflows row is terminal. The row
// must therefore stay open for as long as a background sub-agent works.

// rootEnds records, for each terminal status the root run reports, how many
// turns child had taken by then.
func rootEnds(e *canSpawnEnv, child string) *[]int {
	ends := &[]int{}
	e.env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, args converter.EncodedValues) {
		if info.ActivityType.Name != "WorkflowStatus" {
			return
		}
		var in map[string]interface{}
		if err := args.Get(&in); err != nil {
			e.t.Errorf("decode WorkflowStatus input: %v", err)
			return
		}
		status, _ := in["status"].(string)
		parent, _ := in["parent_workflow_id"].(string)
		spawnedBy, _ := in["spawned_by_tool_call_id"].(string)
		if parent != "" || spawnedBy != "" || !slices.Contains([]string{"completed", "failed", "cancelled"}, status) {
			return
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		*ends = append(*ends, e.llmCalls[child])
	})
	return ends
}

// The parent has said all it has to say while its sub-agent is still working:
// its run does not end until the sub-agent has.
func TestRootRunStaysOpenWhileASpawnWorks(t *testing.T) {
	t.Parallel()
	const chatID = "chat-root-open"
	child, parent := canChildThread("tc-spawn"), "thread-"+chatID

	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	e := newCANSpawnEnv(t, env)
	e.scripts[parent] = []scriptedToolCallsResponse{{toolCalls: []map[string]interface{}{spawnToolCall("tc-spawn", "long work")}}}
	e.scripts[child] = repeatTurns("c", 3)
	parentDone := make(chan struct{})
	e.onLLM = func(thread string, n int) {
		switch {
		case thread == parent && n == 2:
			close(parentDone)
		case thread == child && n == 1:
			select {
			case <-parentDone:
			case <-time.After(30 * time.Second):
				t.Error("the parent never took its second turn")
			}
		}
	}
	ends := rootEnds(e, child)

	env.ExecuteWorkflow(DynamicWorkflow, spawnE2EWorkflowInput(chatID))
	require.NoError(t, env.GetWorkflowError())
	assert.Equal(t, []int{4}, *ends, "one end, after the sub-agent's last turn")
}

// Continuing as new hands the run to a successor under the same id, so the
// predecessor reports no end.
func TestRootRunStaysOpenAcrossContinueAsNew(t *testing.T) {
	t.Parallel()
	const chatID = "chat-root-open-can"
	child, parent := canChildThread("tc-spawn"), "thread-"+chatID

	var first temporaltest.WorkflowTestSuite
	env := first.NewTestWorkflowEnvironment()
	e := newCANSpawnEnv(t, env)
	e.scripts[parent] = append([]scriptedToolCallsResponse{
		{toolCalls: []map[string]interface{}{spawnToolCall("tc-spawn", "long work")}},
	}, repeatTurns("p", 10)...)
	e.scripts[child] = repeatTurns("c", 10)
	pressure := newPressureDial(historyPressureNone)
	forcePressure(t, chatID, pressure.get)
	e.onLLM = func(thread string, n int) {
		if thread == child && n == 2 {
			pressure.set(historyPressureSoft)
		}
	}
	ends := rootEnds(e, child)

	env.ExecuteWorkflow(DynamicWorkflow, spawnE2EWorkflowInput(chatID))
	carried := carriedInput(t, env)
	assert.Empty(t, *ends, "handing off is not an end")

	pressure.set(historyPressureNone)
	var second temporaltest.WorkflowTestSuite
	env = second.NewTestWorkflowEnvironment()
	e = newCANSpawnEnv(t, env)
	e.scripts[child] = repeatTurns("r", 2)
	ends = rootEnds(e, child)

	env.ExecuteWorkflow(DynamicWorkflow, carried)
	require.NoError(t, env.GetWorkflowError())
	assert.Equal(t, []int{3}, *ends, "one end, after the sub-agent's last turn")
}
