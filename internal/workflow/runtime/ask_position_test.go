// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
)

// Every execution of an ask_question node in a run has a position of its own,
// and a replay, which executes them again, gives each the same one. The order
// in which agents side by side reach the node does not matter.
func TestAskPosition(t *testing.T) {
	t.Parallel()
	at := func(thread, path, loop string, iteration int) askQuestionExecution {
		return askQuestionExecution{WorkflowID: "chat", ThreadID: thread, NodePath: path, LoopPath: loop, LoopNodeID: "loop", LoopIteration: iteration}
	}
	asks := []askQuestionExecution{
		at("a", "ask", "loop[0]", 0), at("b", "ask", "loop[0]", 0),
		at("a", "ask", "loop[1]", 1), at("a", "sub.ask", "loop[0]", 0),
		at("a", "ask", "outer[1]/loop[0]", 0),
	}
	run := func(asks ...askQuestionExecution) (positions []string) {
		env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
		env.ExecuteWorkflow(func(ctx workflow.Context) ([]string, error) {
			require.Empty(t, askPosition(ctx, asks[0]), "outside a run")
			ctx = withAskCounts(ctx)
			var out []string
			for _, ask := range asks {
				out = append(out, askPosition(ctx, ask))
			}
			return out, nil
		})
		require.NoError(t, env.GetWorkflowError())
		require.NoError(t, env.GetWorkflowResult(&positions))
		return positions
	}

	first := run(append(asks, asks[0])...)
	seen := map[string]bool{}
	for _, p := range first {
		require.False(t, seen[p], p)
		seen[p] = true
	}
	require.Equal(t, first, run(append(asks, asks[0])...))
	swapped := run(asks[1], asks[0])
	require.Equal(t, []string{first[1], first[0]}, swapped)
}
