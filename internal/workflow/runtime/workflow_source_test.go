// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// A run's root load is marked as the root, and the workflow source it
// describes rides on the run's "started" status, which records it on the
// run's row (#1829 stage 1c). No other status carries it.
func TestDynamicWorkflow_StartedStatusCarriesTheRootLoadsWorkflowSource(t *testing.T) {
	t.Parallel()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	rec := setupResumeEnv(t, env, terminalOutcomeYAML)

	wf, err := wfyaml.ParseWorkflow([]byte(terminalOutcomeYAML))
	require.NoError(t, err)
	wfJSON, err := protojson.Marshal(wf)
	require.NoError(t, err)
	source := json.RawMessage(`{"kind":"machine","catalog_pin":"pin-1","daemon_id":"cicd","root":{"ref":"resume-test","source":"project"}}`)
	var rootLoads []types.LoadWorkflowInput
	env.OnActivity("ActivityLoadWorkflow", mock.Anything, mock.Anything).Return(func(_ context.Context, in types.LoadWorkflowInput) (LoadedWorkflow, error) {
		rootLoads = append(rootLoads, in)
		return LoadedWorkflow{WorkflowJSON: wfJSON, CatalogPin: "pin-1", WorkflowSource: source}, nil
	})

	env.ExecuteWorkflow(DynamicWorkflow, resumeWorkflowInput("chat-workflow-source", nil))
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	require.NotEmpty(t, rootLoads)
	require.True(t, rootLoads[0].Root, "the run's first load is its root load")
	var carried []any
	for _, status := range rec.statuses {
		if src, ok := status["workflow_source"]; ok {
			require.Equal(t, "started", status["status"], "only \"started\" records the source")
			carried = append(carried, src)
		}
	}
	require.Len(t, carried, 1)
	var want any
	require.NoError(t, json.Unmarshal(source, &want))
	require.Equal(t, want, carried[0])
}

// The status activity refuses to let a run start over a closure digest it
// could not replace or clear (types.WorkflowSourceStaleErrType): the run ends
// before any node runs. Every other failure of the "started" status keeps
// what it always did, and the run goes on.
func TestDynamicWorkflow_StartedStatusThatLeavesAStaleDigestEndsTheRun(t *testing.T) {
	t.Parallel()
	source := json.RawMessage(`{"kind":"machine","catalog_pin":"pin-1","root":{"ref":"resume-test","source":"user","closure_digest":"wfc1:new"}}`)

	run := func(t *testing.T, failure error) (*resumeEnvRecorder, error) {
		var suite temporaltest.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()
		rec := setupResumeEnv(t, env, terminalOutcomeYAML)
		wf, err := wfyaml.ParseWorkflow([]byte(terminalOutcomeYAML))
		require.NoError(t, err)
		wfJSON, err := protojson.Marshal(wf)
		require.NoError(t, err)
		env.OnActivity("ActivityLoadWorkflow", mock.Anything, mock.Anything).Return(func(_ context.Context, _ types.LoadWorkflowInput) (LoadedWorkflow, error) {
			return LoadedWorkflow{WorkflowJSON: wfJSON, CatalogPin: "pin-1", WorkflowSource: source}, nil
		})
		env.OnActivity("WorkflowStatus", mock.Anything, mock.Anything).Return(func(_ context.Context, in map[string]interface{}) (interface{}, error) {
			if in["status"] == "started" && in["workflow_source"] != nil {
				return nil, failure
			}
			return nil, nil
		})
		env.ExecuteWorkflow(DynamicWorkflow, resumeWorkflowInput("chat-stale-digest", nil))
		require.True(t, env.IsWorkflowCompleted())
		return rec, env.GetWorkflowError()
	}

	t.Run("a stale digest ends the run before any node runs", func(t *testing.T) {
		t.Parallel()
		stale := temporal.NewNonRetryableApplicationError("could not record the workflow's definition digest", types.WorkflowSourceStaleErrType, nil)
		rec, err := run(t, stale)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "definition digest")
		assert.Empty(t, rec.executedNodes, "no node ran over the stale digest")
	})

	t.Run("any other failure of started keeps today's behaviour", func(t *testing.T) {
		t.Parallel()
		rec, err := run(t, temporal.NewNonRetryableApplicationError("chat update down", "Whatever", nil))
		require.NoError(t, err)
		assert.NotEmpty(t, rec.executedNodes, "an ordinary status failure never stopped a run")
	})
}
