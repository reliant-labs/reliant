// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// reportCall is one attempt of the ReportNodeExecution activity: its input
// and Temporal's attempt number for it.
type reportCall struct {
	in       types.ReportNodeExecutionInput
	activity int32
}

type reportRecorder struct {
	mu    sync.Mutex
	calls []reportCall
	// failFirst fails the first attempt of every report.
	failFirst bool
}

func (r *reportRecorder) register(env *testsuite.TestWorkflowEnvironment) {
	env.RegisterActivityWithOptions(func(ctx context.Context, in types.ReportNodeExecutionInput) (types.ReportNodeExecutionOutput, error) {
		attempt := activity.GetInfo(ctx).Attempt
		r.mu.Lock()
		r.calls = append(r.calls, reportCall{in: in, activity: attempt})
		r.mu.Unlock()
		if r.failFirst && attempt == 1 {
			return types.ReportNodeExecutionOutput{}, errors.New("control plane unavailable")
		}
		return types.ReportNodeExecutionOutput{Outcome: "CHARGED"}, nil
	}, activity.RegisterOptions{Name: reportNodeExecutionActivityName})
}

func (r *reportRecorder) snapshot() []reportCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]reportCall(nil), r.calls...)
}

// A Temporal retry of a report sends the very key the first attempt sent:
// the key is the workflow's (run, node, ordinal), never the activity's
// attempt, so control-plane charges the execution once however often the
// report is retried.
func TestNodeMetering_ARetrySendsTheSameKey(t *testing.T) {
	t.Parallel()
	env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	rec := &reportRecorder{failFirst: true}
	rec.register(env)
	dispatch := watchDispatch(env, reportNodeExecutionActivityName)

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		root := &ExecutionContext{WorkflowID: workflow.GetInfo(ctx).WorkflowExecution.ID}
		ctx = startRunAttribution(ctx, &LoadedWorkflow{OrgID: "org-1", EngineMetered: true, EndUserID: "eu-1", EngineAppID: "app-1"}, root)
		reportNodeExecution(ctx, root, "review", model.NodeTypeCallLLM)
		defer drainNodeExecutionReports(ctx)
		return nil
	})
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	calls := rec.snapshot()
	require.Len(t, calls, 2, "the failed attempt and its retry")
	assert.Equal(t, int32(1), calls[0].activity)
	assert.Equal(t, int32(2), calls[1].activity)
	assert.Equal(t, calls[0].in, calls[1].in, "a retry must carry the same (run, node, attempt), or it charges twice")
	assert.Equal(t, 1, calls[0].in.Attempt, "the workflow's ordinal, not Temporal's attempt")
	assert.Equal(t, "org-1", calls[0].in.OrgID)
	assert.Equal(t, "default-test-workflow-id", calls[0].in.RunID)
	assert.Equal(t, "review", calls[0].in.NodeID)
	assert.Equal(t, "eu-1", calls[0].in.EndUserID)
	assert.Equal(t, "app-1", calls[0].in.EngineAppID)
	assert.Zero(t, dispatch.regular, "a report is a local activity: one marker, not six history events")
	assert.Equal(t, 2, dispatch.local, "both attempts ran locally")
}

// Closure is requested after the failed attempt, while the report is waiting
// for retry. No workflow timer keeps the execution artificially alive.
func TestNodeMetering_DrainsRetryAtClosure(t *testing.T) {
	for _, boundary := range []string{"complete", "cancel", "continue-as-new"} {
		t.Run(boundary, func(t *testing.T) {
			env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			var mu sync.Mutex
			var calls []types.ReportNodeExecutionInput
			closing := false
			delivered := false
			env.RegisterActivityWithOptions(func(ctx context.Context, in types.ReportNodeExecutionInput) (types.ReportNodeExecutionOutput, error) {
				mu.Lock()
				defer mu.Unlock()
				calls = append(calls, in)
				if activity.GetInfo(ctx).Attempt == 1 {
					env.SignalWorkflow("report-failed", true)
					return types.ReportNodeExecutionOutput{}, errors.New("transient outage")
				}
				assert.True(t, closing, "retry must cross the requested closure boundary")
				delivered = true
				return types.ReportNodeExecutionOutput{Outcome: "CHARGED"}, nil
			}, activity.RegisterOptions{Name: reportNodeExecutionActivityName})

			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				ctx, cancel := workflow.WithCancel(ctx)
				root := &ExecutionContext{WorkflowID: workflow.GetInfo(ctx).WorkflowExecution.ID}
				ctx = startRunAttribution(ctx, &LoadedWorkflow{OrgID: "org-1", EngineMetered: true}, root)
				defer drainNodeExecutionReports(ctx)
				reportNodeExecution(ctx, root, "work", model.NodeTypeRun)
				var failed bool
				workflow.GetSignalChannel(ctx, "report-failed").Receive(ctx, &failed)
				mu.Lock()
				closing = true
				mu.Unlock()
				switch boundary {
				case "cancel":
					cancel()
					return ctx.Err()
				case "continue-as-new":
					return workflow.NewContinueAsNewError(ctx, DynamicWorkflow, WorkflowInput{ExecContext: root})
				default:
					return nil
				}
			})
			require.True(t, env.IsWorkflowCompleted())
			switch boundary {
			case "cancel":
				require.True(t, temporal.IsCanceledError(env.GetWorkflowError()))
			case "continue-as-new":
				var can *workflow.ContinueAsNewError
				require.ErrorAs(t, env.GetWorkflowError(), &can)
			default:
				require.NoError(t, env.GetWorkflowError())
			}
			mu.Lock()
			defer mu.Unlock()
			require.True(t, delivered, "execution closed before delivery")
			require.Len(t, calls, 2)
			assert.Equal(t, calls[0], calls[1], "retry retains the completed node's identity")
		})
	}
}

// A node executed again at the same position — a loop's next turn, a router
// or goto re-run — is the next ordinal; a sub-agent's node is a position of
// its own, and the loop iteration is part of the node id.
func TestNodeMetering_ReexecutionIsTheNextAttempt(t *testing.T) {
	t.Parallel()
	env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	rec := &reportRecorder{}
	rec.register(env)

	var counts map[string]int
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		root := &ExecutionContext{WorkflowID: workflow.GetInfo(ctx).WorkflowExecution.ID}
		ctx = startRunAttribution(ctx, &LoadedWorkflow{OrgID: "org-1", EngineMetered: true}, root)
		reportNodeExecution(ctx, root, "fix", model.NodeTypeRun)
		reportNodeExecution(ctx, root, "fix", model.NodeTypeRun) // a router sends the run back to fix
		iter := root.ForIteration(1, true).WithLoop("rounds", 1)
		reportNodeExecution(ctx, iter, "rounds.review", model.NodeTypeCallLLM)
		agent := &ExecutionContext{WorkflowID: "spawn-1"}
		reportNodeExecution(ctx, agent, "fix", model.NodeTypeRun)
		counts = root.NodeExecutions
		return workflow.Sleep(ctx, time.Second)
	})
	require.NoError(t, env.GetWorkflowError())

	calls := rec.snapshot()
	require.Len(t, calls, 4)
	sort.Slice(calls, func(i, j int) bool {
		if calls[i].in.NodeID != calls[j].in.NodeID {
			return calls[i].in.NodeID < calls[j].in.NodeID
		}
		return calls[i].in.Attempt < calls[j].in.Attempt
	})
	got := make([]string, len(calls))
	for i, c := range calls {
		got[i] = fmt.Sprintf("%s#%d", c.in.NodeID, c.in.Attempt)
	}
	assert.Equal(t, []string{"fix#1", "fix#2", "rounds.review@rounds#1#1", "spawn-1/fix#1"}, got)
	assert.Equal(t, map[string]int{"fix": 2, "rounds.review": 1, "spawn-1/fix": 1}, counts,
		"the ordinals ride the root's context (across continue-as-new), keyed without the iteration")
}

// The ordinals cross continue-as-new in the root's execution context: a
// successor (a late wake's included, whose context is cloned) carries on
// counting where its predecessor stopped, so it never re-sends a key the
// predecessor already reported.
func TestNodeMetering_OrdinalsSurviveContinueAsNew(t *testing.T) {
	t.Parallel()
	predecessor := &ExecutionContext{WorkflowID: "default-test-workflow-id", CatalogPin: "pin-1"}
	predecessor.NodeExecutions = map[string]int{"fix": 2}
	successor := lateWakeSuccessorInput(WorkflowInput{ExecContext: predecessor, Inputs: map[string]interface{}{}})
	require.Equal(t, map[string]int{"fix": 2}, successor.ExecContext.NodeExecutions, "a late wake's clone keeps the counts")

	env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	rec := &reportRecorder{}
	rec.register(env)
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		root := successor.ExecContext
		ctx = startRunAttribution(ctx, &LoadedWorkflow{OrgID: "org-1", EngineMetered: true}, root)
		reportNodeExecution(ctx, root, "fix", model.NodeTypeRun)
		return workflow.Sleep(ctx, time.Second)
	})
	require.NoError(t, env.GetWorkflowError())
	calls := rec.snapshot()
	require.Len(t, calls, 1)
	assert.Equal(t, 3, calls[0].in.Attempt, "the predecessor reported fix twice")
}

// A run whose org does not have Engine on asks nothing and schedules
// nothing: no version marker, no local activity. Its history is the one it
// had before metering existed.
func TestNodeMetering_AnUnmeteredRunSchedulesNothing(t *testing.T) {
	t.Parallel()
	for name, loaded := range map[string]*LoadedWorkflow{
		"engine off":        {OrgID: "org-1"},
		"no org":            {EngineMetered: true},
		"predates the load": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			rec := &reportRecorder{}
			rec.register(env)
			dispatch := watchDispatch(env, reportNodeExecutionActivityName)
			versions := 0
			env.OnGetVersion(nodeMeteringChangeID, workflow.DefaultVersion, 1).Run(func(mock.Arguments) { versions++ }).Return(workflow.Version(1)).Maybe()

			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				root := &ExecutionContext{WorkflowID: workflow.GetInfo(ctx).WorkflowExecution.ID}
				ctx = startRunAttribution(ctx, loaded, root)
				reportNodeExecution(ctx, root, "fix", model.NodeTypeRun)
				if root.NodeExecutions != nil {
					return errors.New("an unmetered run keeps no node ledger")
				}
				return workflow.Sleep(ctx, time.Second)
			})
			require.NoError(t, env.GetWorkflowError())
			assert.Zero(t, versions, "no version marker")
			assert.Zero(t, dispatch.local+dispatch.regular, "no report")
			assert.Empty(t, rec.snapshot())
		})
	}
}

// A metered run replaying a history recorded before metering (the version
// marker absent) schedules no report, exactly as that history did.
func TestNodeMetering_AHistoryBeforeMeteringReportsNothing(t *testing.T) {
	t.Parallel()
	env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	rec := &reportRecorder{}
	rec.register(env)
	env.OnGetVersion(nodeMeteringChangeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		root := &ExecutionContext{WorkflowID: workflow.GetInfo(ctx).WorkflowExecution.ID}
		ctx = startRunAttribution(ctx, &LoadedWorkflow{OrgID: "org-1", EngineMetered: true}, root)
		reportNodeExecution(ctx, root, "fix", model.NodeTypeRun)
		return workflow.Sleep(ctx, time.Second)
	})
	require.NoError(t, env.GetWorkflowError())
	assert.Empty(t, rec.snapshot())
}

const meteredRunYAML = `
name: metered
entry: [confirm]
nodes:
  - id: confirm
    type: approval
    args:
      title: Deploy?
      timeout: 1h
  - id: agent_loop
    type: loop
    while: iter.iteration < 2
    inline:
      entry: [work]
      nodes:
        - id: work
          type: call_llm
edges:
  - from: confirm
    default: agent_loop
`

// meteredRun runs meteredRunYAML through the real DynamicWorkflow, its org's
// Engine switch answering metered at the root load. It returns the reports
// (sorted by node id and ordinal), the RuntimeContext every CallLLM carried,
// and the run's start time.
func meteredRun(t *testing.T, metered bool, retry ...bool) (*reportRecorder, []types.RuntimeContext, *dispatchCounts, time.Time) {
	t.Helper()
	return runMetered(t, LoadedWorkflow{EngineMetered: metered, EndUserID: "eu-1"}, len(retry) > 0 && retry[0])
}

// runMetered is meteredRun from what its root load says.
func runMetered(t *testing.T, loaded LoadedWorkflow, failFirst bool) (*reportRecorder, []types.RuntimeContext, *dispatchCounts, time.Time) {
	t.Helper()
	env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	wf, err := wfyaml.ParseWorkflow([]byte(meteredRunYAML))
	require.NoError(t, err)
	wfJSON, err := protojson.Marshal(wf)
	require.NoError(t, err)

	rec := &reportRecorder{failFirst: failFirst}
	rec.register(env)
	dispatch := watchDispatch(env, reportNodeExecutionActivityName)
	var mu sync.Mutex
	var llm []types.RuntimeContext
	reg := func(name string, fn interface{}) {
		env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	reg("ActivityLoadWorkflow", func(_ context.Context, _ types.LoadWorkflowInput) (LoadedWorkflow, error) {
		loaded.WorkflowJSON, loaded.OrgID = wfJSON, "org-1"
		return loaded, nil
	})
	reg("ApprovalCreate", func(_ context.Context, _ map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"approval_id": "appr-1", "already_resolved": false}, nil
	})
	for _, name := range []string{"ApprovalResolve", "WorkflowStatus", "Cleanup", "WorkflowError"} {
		reg(name, func(_ context.Context, _ map[string]interface{}) (map[string]interface{}, error) {
			return map[string]interface{}{}, nil
		})
	}
	reg("WorkflowCheckpoint", func(_ context.Context, _ types.WorkflowCheckpointInput) (map[string]interface{}, error) {
		return map[string]interface{}{"success": true}, nil
	})
	reg("EmitStreamFinalized", func(_ context.Context, _ types.EmitStreamFinalizedInput) (types.EmitStreamFinalizedOutput, error) {
		return types.EmitStreamFinalizedOutput{}, nil
	})
	reg("CallLLM", func(_ context.Context, in types.ActivityInput) (map[string]interface{}, error) {
		mu.Lock()
		llm = append(llm, in.Runtime)
		mu.Unlock()
		return map[string]interface{}{"response_text": "ok"}, nil
	})

	start := env.Now()
	env.ExecuteWorkflow(DynamicWorkflow, WorkflowInput{
		ChatID:       "chat-metered",
		WorkflowName: "metered",
		Inputs:       map[string]interface{}{},
		ExecContext: &ExecutionContext{
			ChatID: "chat-metered", Thread: "thread-metered",
			ThreadMode: model.ThreadModeNew, WorkflowName: "metered",
		},
	})
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	return rec, llm, dispatch, start
}

// End to end: an Engine run reports the approval once, when it resolves —
// never for the wait — and each turn of its loop as the next attempt of the
// loop's node, under the root run's attribution; every model call carries
// that attribution.
func TestNodeMetering_AMeteredRunReportsEachCompletedNodeOnce(t *testing.T) {
	t.Parallel()
	rec, llm, dispatch, start := meteredRun(t, true)

	calls := rec.snapshot()
	require.Len(t, calls, 3, "the approval and two loop turns; nothing for the wait, the loop or the run")
	assert.Equal(t, 3, dispatch.local)
	assert.Zero(t, dispatch.regular)
	var approval types.ReportNodeExecutionInput
	var turns []types.ReportNodeExecutionInput
	for _, c := range calls {
		if c.in.NodeType == model.NodeTypeApproval {
			approval = c.in
		} else {
			turns = append(turns, c.in)
		}
	}
	runPrefix, _, ok := strings.Cut(approval.NodeID, "/")
	require.True(t, ok, "the node id starts with the root execution's run id: %q", approval.NodeID)
	assert.Equal(t, runPrefix+"/confirm", approval.NodeID)
	assert.Equal(t, model.NodeTypeApproval, approval.NodeType)
	assert.Equal(t, 1, approval.Attempt)
	assert.False(t, approval.ExecutedAt.Before(start.Add(time.Hour)), "reported when it resolved, after the wait")

	require.Len(t, turns, 2)
	sort.Slice(turns, func(i, j int) bool { return turns[i].Attempt < turns[j].Attempt })
	assert.Equal(t, runPrefix+"/agent_loop.work@agent_loop#0", turns[0].NodeID)
	assert.Equal(t, 1, turns[0].Attempt)
	assert.Equal(t, runPrefix+"/agent_loop.work@agent_loop#1", turns[1].NodeID)
	assert.Equal(t, 2, turns[1].Attempt, "the loop's second turn is the node's second execution")

	runID := approval.RunID
	for _, c := range calls {
		assert.Equal(t, "org-1", c.in.OrgID)
		assert.Equal(t, runID, c.in.RunID)
		assert.Equal(t, "eu-1", c.in.EndUserID)
	}
	require.Len(t, llm, 2)
	for _, rtx := range llm {
		require.NotNil(t, rtx.Attribution, "every model call carries the run's attribution")
		assert.Equal(t, types.RunAttribution{OrgID: "org-1", RunID: runID, EndUserID: "eu-1", EngineMetered: true}, *rtx.Attribution)
	}
}

// The limit the root load says reaches every step of the run, those of its loop
// included, and changes nothing of whom it is billed to.
func TestARunStartedFromAnEndUsersRunCarriesTheLimitToEveryStep(t *testing.T) {
	t.Parallel()
	for name, loaded := range map[string]LoadedWorkflow{
		"started from an end user's run": {EndUserInputs: types.EndUserInputsFromElsewhere},
		"ordinary":                       {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, llm, _, _ := runMetered(t, loaded, false)
			require.Len(t, llm, 2)
			for _, rtx := range llm {
				assert.Equal(t, loaded.EndUserInputs != "", rtx.EndUserRun)
				if rtx.Attribution != nil {
					assert.Empty(t, rtx.Attribution.EndUserID)
				}
			}
		})
	}
}

func TestNodeMetering_DynamicWorkflowDrainsReports(t *testing.T) {
	t.Parallel()
	rec, _, _, _ := meteredRun(t, true, true)
	calls := rec.snapshot()
	require.Len(t, calls, 6, "all three completed nodes must finish their retry before DynamicWorkflow returns")
	byNode := make(map[string][]reportCall)
	for _, call := range calls {
		byNode[call.in.NodeID] = append(byNode[call.in.NodeID], call)
	}
	require.Len(t, byNode, 3)
	for _, attempts := range byNode {
		require.Len(t, attempts, 2)
		assert.Equal(t, int32(2), attempts[1].activity)
		assert.Equal(t, attempts[0].in, attempts[1].in)
	}
}

// The same run with Engine off reports nothing, and its model calls still
// carry the run's attribution (the gateway stamps every run's charges).
func TestNodeMetering_AnUnmeteredRunReportsNothingEndToEnd(t *testing.T) {
	t.Parallel()
	rec, llm, dispatch, _ := meteredRun(t, false)

	assert.Empty(t, rec.snapshot())
	assert.Zero(t, dispatch.local+dispatch.regular)
	require.Len(t, llm, 2)
	for _, rtx := range llm {
		require.NotNil(t, rtx.Attribution)
		assert.Equal(t, "org-1", rtx.Attribution.OrgID)
		assert.False(t, rtx.Attribution.EngineMetered)
	}
}
