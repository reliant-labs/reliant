// Copyright (c) 2026 Reliant Labs
package runner

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/workflow/scenario"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// `description` is resolved when the run starts, over its inputs alone.
const startTemplatesYAML = `
name: start-templates
description: "{{ inputs.m.region }}"
inputs:
  m: {type: object, default: {}}
entry: [only]
nodes:
  - id: only
    type: run
    command: echo ok
`

// A template the run resolves before its first node is resolved in a scenario
// too, over the scenario's inputs: what fails every run at its start fails the
// scenario, and an input the scenario gives is one the template sees.
func TestScenario_ResolvesTheDefinitionAtTheStartAsARunDoes(t *testing.T) {
	t.Parallel()
	wf, err := wfyaml.ParseWorkflow([]byte(startTemplatesYAML))
	require.NoError(t, err)
	sc := func(inputs map[string]interface{}) *scenario.Scenario {
		return &scenario.Scenario{Name: "start", Inputs: inputs, Events: []scenario.SimulatedEvent{
			{Node: "only", Output: map[string]interface{}{"stdout": "ok", "exit_code": 0}},
		}}
	}

	got := NewRunner(wf).Run(sc(nil))
	require.Equal(t, "error", got.Execution.Outcome)
	assert.Contains(t, got.Execution.Error.Message, "failed to resolve workflow templates")
	assert.Empty(t, got.Execution.NodesReached)

	got = NewRunner(wf).Run(sc(map[string]interface{}{"m": map[string]interface{}{"region": "eu"}}))
	require.Equal(t, "completed", got.Execution.Outcome, "%+v", got.Execution.Error)
}
