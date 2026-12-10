// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/workflow/scenario"
	"github.com/reliant-labs/reliant/internal/workflow/scenario/runner"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

func runCRMSync(t *testing.T, inputs map[string]any, events ...scenario.SimulatedEvent) *runner.Result {
	t.Helper()
	var seed gtm.DefaultWorkflowTemplate
	for _, d := range gtm.DefaultWorkflowTemplates() {
		if d.Key == "crm-sync" {
			seed = d
		}
	}
	wf, err := wfyaml.ParseWorkflow([]byte(seed.Definition))
	require.NoError(t, err)
	return runner.NewRunner(wf).Run(&scenario.Scenario{Name: "crm-sync", Inputs: inputs, Events: events})
}

// A v6 workflow whose crm_connection is empty never reaches the CRM: the
// setup step refuses ("no CRM connection chosen"), and the run ends at
// setup_failed with no http/request@1 node run. With a connection chosen the
// same step lets the run go on to its first CRM read, which proves the empty
// case stops for the input and not for something else.
func TestCRMSyncWithNoConnectionChosenEndsAtSetupFailed(t *testing.T) {
	refused := runCRMSync(t, map[string]any{"crm_connection": "", "owner_email": "owner@example.com"},
		scenario.SimulatedEvent{Node: "setup_check", Output: map[string]any{"is_error": true, "content": "no CRM connection chosen"}})
	require.NotNil(t, refused.Execution)
	assert.Equal(t, []string{"setup_check", "setup_failed"}, refused.Execution.NodesReached, "no http/request@1 node runs")
	assert.Equal(t, "failed", refused.Execution.Outcome)

	allowed := runCRMSync(t, map[string]any{"crm_connection": "conn-1", "owner_email": "owner@example.com"},
		scenario.SimulatedEvent{Node: "setup_check", Output: map[string]any{"is_error": false, "data": map[string]any{"needed": true, "statuses_path": "/s", "members_path": "/m"}}},
		scenario.SimulatedEvent{Node: "read_statuses", Output: map[string]any{"status_code": 200, "content": `{"data":[]}`}},
	)
	require.NotNil(t, allowed.Execution)
	assert.Contains(t, allowed.Execution.NodesReached, "read_statuses", "with a connection chosen the run reaches its first CRM read")
	assert.NotContains(t, allowed.Execution.NodesReached, "setup_failed")
}
