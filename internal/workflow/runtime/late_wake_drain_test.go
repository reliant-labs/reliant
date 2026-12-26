// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// A run ending with a question's answer still queued moves it into the
// transcript before it continues (continueAsNewForLateWake). When that fails,
// its successor owes it.

const owedDrainWorkflowYAML = `name: owed-drain
apiVersion: "0.0.5"

entry: [work]

nodes:
  - id: work
    type: run
    command: "echo acting on the answer"
`

// fakeDrain is the DrainAgentMessages activity, failing its first failures
// calls.
type fakeDrain struct {
	mu       sync.Mutex
	failures int
	calls    int
}

func (d *fakeDrain) run(context.Context, types.DrainAgentMessagesInput) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls++
	if d.calls <= d.failures {
		return errors.New("the database is away")
	}
	return nil
}

type successorRun struct {
	err error
	// order is the drains, workflow loads and run steps made, in order.
	order []string
	calls int
}

// runSuccessor runs the successor of a run whose drain failed, with the input
// that run handed it, its own drain failing failures times.
func runSuccessor(t *testing.T, input WorkflowInput, failures int) successorRun {
	t.Helper()
	wf, err := wfyaml.ParseWorkflow([]byte(owedDrainWorkflowYAML))
	require.NoError(t, err)
	wfJSON, err := protojson.Marshal(wf)
	require.NoError(t, err)

	var s temporaltest.WorkflowTestSuite
	env := s.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(DynamicWorkflow)
	var out successorRun
	var mu sync.Mutex
	record := func(name string) {
		mu.Lock()
		defer mu.Unlock()
		out.order = append(out.order, name)
	}
	drain := &fakeDrain{failures: failures}
	env.RegisterActivityWithOptions(func(ctx context.Context, in types.DrainAgentMessagesInput) error {
		record("drain")
		return drain.run(ctx, in)
	}, activity.RegisterOptions{Name: "DrainAgentMessages"})
	env.RegisterActivityWithOptions(func(context.Context, types.LoadWorkflowInput) (LoadedWorkflow, error) {
		record("load")
		return LoadedWorkflow{WorkflowJSON: wfJSON}, nil
	}, activity.RegisterOptions{Name: "ActivityLoadWorkflow"})
	ok := func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{}, nil
	}
	env.RegisterActivityWithOptions(func(ctx context.Context, in map[string]interface{}) (map[string]interface{}, error) {
		record("step")
		return ok(ctx, in)
	}, activity.RegisterOptions{Name: "ExecuteRunStep"})
	for _, name := range []string{"WorkflowStatus", "WorkflowError", "Cleanup", "SaveMessage", "PreflightDaemonCheck", "LookupStoppedSubAgent"} {
		env.RegisterActivityWithOptions(ok, activity.RegisterOptions{Name: name})
	}
	env.RegisterActivityWithOptions(func(context.Context, types.WorkflowCheckpointInput) (map[string]interface{}, error) {
		return map[string]interface{}{}, nil
	}, activity.RegisterOptions{Name: "WorkflowCheckpoint"})

	env.ExecuteWorkflow(DynamicWorkflow, input)
	require.True(t, env.IsWorkflowCompleted())
	out.err = env.GetWorkflowError()
	out.calls = drain.calls
	return out
}

// The finishing run hands the answer it could not drain to its successor, and
// the successor delivers it before it does anything else.
func TestLateWakeCheck_ASuccessorDeliversAnAnswerTheDrainLost(t *testing.T) {
	t.Parallel()

	failed := &fakeDrain{failures: 1 << 10}
	finishing := runAnswerWakeCheck(t, func(ctx workflow.Context, _ *ChildWorkflowTracker) {
		deliverAnswerWake(ctx, "t")
	}, func(env *testsuite.TestWorkflowEnvironment) {
		env.OnActivity("DrainAgentMessages", mock.Anything, mock.Anything).Return(failed.run)
	})
	require.Equal(t, int(infrastructureActivityMaxAttempts), failed.calls, "the finishing run tries, briefly")
	require.True(t, finishing.ContinuedAsNew)
	require.NotNil(t, finishing.Successor.Resume)
	require.True(t, finishing.Successor.Resume.RootMailboxOwed)

	input := finishing.Successor
	input.Inputs = map[string]interface{}{}
	input.ExecContext.WorkflowID, input.ExecContext.ChatID, input.ExecContext.WorkflowName = "c", "c", "owed-drain"
	input.WorkflowName = "owed-drain"
	got := runSuccessor(t, input, 4)

	require.NoError(t, got.err)
	require.Equal(t, 5, got.calls, "it keeps trying past the finishing run's attempts")
	require.Equal(t, []string{"drain", "drain", "drain", "drain", "drain", "load", "step"}, got.order)
}

// A drain that never succeeds ends the run: it neither acts without the answer
// nor hands the debt on for ever.
func TestLateWakeCheck_AnAnswerThatCannotBeDeliveredFailsTheSuccessor(t *testing.T) {
	t.Parallel()

	input := WorkflowInput{ChatID: "c", WorkflowName: "owed-drain",
		Inputs:      map[string]interface{}{},
		Resume:      &ResumeInput{RecoveryOnly: true, RootMailboxOwed: true},
		ExecContext: &ExecutionContext{WorkflowID: "c", ChatID: "c", WorkflowName: "owed-drain", Thread: "t"}}

	got := runSuccessor(t, input, 1<<10)

	require.ErrorContains(t, got.err, "deliver the queued answer")
	var again *workflow.ContinueAsNewError
	require.False(t, errors.As(got.err, &again))
	require.Equal(t, int(owedDrainRetry.MaximumAttempts), got.calls)
	require.NotContains(t, got.order, "step")
}

// The history of a successor run by a worker that predates the debt has no
// drain: it replays without one.
func TestLateWakeCheck_ASuccessorWithoutTheDrainMarkerDoesNotDrain(t *testing.T) {
	t.Parallel()

	wf := func(ctx workflow.Context) error {
		return drainOwedRootMailbox(ctx, WorkflowInput{ChatID: "c", Resume: &ResumeInput{RootMailboxOwed: true}}, "t")
	}
	var s temporaltest.WorkflowTestSuite
	env := s.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(wf)
	drain := &fakeDrain{}
	env.RegisterActivityWithOptions(drain.run, activity.RegisterOptions{Name: "DrainAgentMessages"})
	env.OnGetVersion(owedMailboxDrainChangeID, workflow.DefaultVersion, workflow.Version(1)).Return(workflow.DefaultVersion)
	env.ExecuteWorkflow(wf)

	require.NoError(t, env.GetWorkflowError())
	require.Zero(t, drain.calls)
}
