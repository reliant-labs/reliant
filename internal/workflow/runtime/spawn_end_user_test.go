// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// An end user's run has no worktrees: a spawn naming one, or a project, is
// refused as the call's own result, and nothing is started.
func TestExecuteToolsWithSpawnSupport_AnEndUsersSpawnNamesNoWorktree(t *testing.T) {
	t.Parallel()

	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	new(SpawnTestSuite).registerActivityStubs(env)

	env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
		node := &reliantv1.Node{
			Id: "step1", Type: "execute_tools",
			Args: &reliantv1.Node_ExecuteTools{ExecuteTools: &reliantv1.ExecuteToolsArgs{
				ResolvedToolCalls: []*reliantv1.ToolCallMsg{
					{Name: "spawn", Id: "tc1", Input: `{"preset":"researcher","prompt":"look","worktree":"other"}`},
					{Name: "spawn", Id: "tc2", Input: `{"preset":"researcher","prompt":"look","project":"other"}`},
				},
			}},
		}
		activityCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: 30 * time.Second})
		rtx := types.RuntimeContext{ChatID: "chat", WorkflowID: "wf", StepID: "step1", Thread: "main", EndUserRun: true}
		future := executeToolsWithSpawnSupport(ctx, activityCtx, rtx, node,
			map[string]interface{}{InputKeyWrittenInputs: writtenAll},
			&ChildWorkflowTracker{children: make(map[string]bool)},
			func(string) *PauseController { return nil })
		var result map[string]interface{}
		if err := future.Get(ctx, &result); err != nil {
			return "", err
		}
		return fmt.Sprint(result["tool_results"]), nil
	})

	require.NoError(t, env.GetWorkflowError())
	var results string
	require.NoError(t, env.GetWorkflowResult(&results))
	for _, want := range []string{"tc1", "tc2", "not available in an end user's run"} {
		assert.Contains(t, results, want)
	}
}
