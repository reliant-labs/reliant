// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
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
