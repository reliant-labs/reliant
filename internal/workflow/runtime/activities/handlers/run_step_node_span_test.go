// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/worker"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/reliant-labs/reliant/internal/observability/temporalobs"
	"github.com/reliant-labs/reliant/internal/telemetry"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

const runNodeSpanYAML = `
name: checks
entry: [start]
nodes:
  - id: start
    type: run
    command: echo start
  - id: gate
    type: loop
    while: iter.iteration < 2
    inline:
      entry: [check]
      nodes:
        - id: check
          type: run
          command: echo check
edges:
  - from: start
    default: gate
`

// Every run step's command says which node it is, and in a loop which
// iteration: its run.exec span is "run.exec <node>" under that node's
// "workflow.node <node>". The input is the one the workflow itself
// dispatches, decoded into ExecuteRunStepInput and read by the worker's own
// interceptor, so a key the struct does not declare is lost here as it is in
// production (node_type was: 4,058 run.exec spans in a day named no node).
// The test swaps the global tracer provider, so it does not run in parallel.
func TestRunExecSpan_NamesTheNodeOfADispatchedRunStep(t *testing.T) {
	act, chatID := newRunStepOn(t, &mockRunExecutor{responses: []mockRunResponse{{stdout: "ok"}}})
	parsed, err := wfyaml.ParseWorkflow([]byte(runNodeSpanYAML))
	require.NoError(t, err)
	workflowJSON, err := protojson.Marshal(parsed)
	require.NoError(t, err)

	rec := recordHandlerSpans(t)
	env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.SetWorkerOptions(temporaltest.WorkerOptions(worker.Options{
		Interceptors: []interceptor.WorkerInterceptor{temporalobs.NewRunScopeWorkerInterceptor(nil)},
	}))
	env.RegisterActivityWithOptions(act.Execute, activity.RegisterOptions{Name: "ExecuteRunStep"})
	env.RegisterActivityWithOptions(func(context.Context, activitytypes.LoadWorkflowInput) (runtime.LoadedWorkflow, error) {
		return runtime.LoadedWorkflow{WorkflowJSON: workflowJSON}, nil
	}, activity.RegisterOptions{Name: "ActivityLoadWorkflow"})
	for name, out := range map[string]map[string]any{
		"WorkflowStatus": {}, "WorkflowCheckpoint": {"success": true}, "Cleanup": {},
		"PreflightDaemonCheck": {"daemon_available": true},
	} {
		env.RegisterActivityWithOptions(func(context.Context, map[string]any) (map[string]any, error) { return out, nil },
			activity.RegisterOptions{Name: name})
	}

	env.ExecuteWorkflow(runtime.DynamicWorkflow, runtime.WorkflowInput{
		ChatID: chatID, WorkflowName: "checks", Inputs: map[string]any{},
		ExecContext: &runtime.ExecutionContext{
			WorkflowID: "wf-1", ChatID: chatID, Thread: "thread-1", ThreadMode: model.ThreadModeNew, WorkflowName: "checks",
		},
	})
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	nodes := map[string]sdktrace.ReadOnlySpan{}
	for _, s := range rec.Ended() {
		nodes[s.SpanContext().SpanID().String()] = s
	}
	var got []string
	for _, s := range rec.Ended() {
		attrs := attrsOf(s)
		if attrs[telemetry.AttrRunOutcome] == "" {
			continue
		}
		got = append(got, s.Name()+" #"+attrs[telemetry.AttrAINodeIteration])
		assert.Equal(t, "run", attrs[telemetry.AttrAINodeType])
		parent := nodes[s.Parent().SpanID().String()]
		if assert.NotNil(t, parent, "%s is under its node's span", s.Name()) {
			assert.Equal(t, "workflow.node "+attrs[telemetry.AttrAINodeID], parent.Name())
		}
	}
	assert.Equal(t, []string{"run.exec start #0", "run.exec check #0", "run.exec check #1"}, got)
}
