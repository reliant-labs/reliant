// Copyright (c) 2026 Reliant Labs
package runner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/scenario"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// A counter carried from run to run: each run reads the last count (absent
// on the first run) and saves it plus one, and remembers how the run ended
// and the gate's exit code. `boom` fails the run in `work`; the carry is
// saved anyway.
const carryYAML = `
name: carried
inputs:
  boom: {type: boolean, default: false}
concurrency: {max_running: 1}
carry:
  count: "{{ previous.?carry.?count.orValue(0) + 1 }}"
  last_status: "{{ run.status }}"
  gate: "{{ nodes.?gate.?exit_code.orValue(-1) }}"
  failed_at: "{{ failure.node_id }}"
entry: [gate]
nodes:
  - id: gate
    type: run
    args:
      command: "echo {{ previous.?carry.?count.orValue(0) }}"
  - id: work
    type: save_message
    condition: "inputs.boom"
    outcome: failure
    args:
      role: assistant
      content: "boom"
edges:
  - from: gate
    default: work
`

func runCarried(t *testing.T, inputs map[string]interface{}, previous map[string]interface{}, launched bool) *Result {
	t.Helper()
	wf, err := wfyaml.ParseWorkflow([]byte(carryYAML))
	require.NoError(t, err)
	r := NewRunner(wf)
	if launched {
		r.launchedBy = &runtime.TriggerInfo{Kind: "schedule", TriggerID: "t1", EventID: "e1"}
	}
	return r.Run(&scenario.Scenario{Name: "run", Inputs: inputs, Previous: previous, Events: []scenario.SimulatedEvent{
		{Node: "gate", Output: map[string]interface{}{"exit_code": 0, "stdout": "", "stderr": ""}},
	}})
}

// An activation's first run reads no previous and saves its carry.
func TestCarry_TheFirstRunSavesItsCarry(t *testing.T) {
	res := runCarried(t, nil, nil, true)
	require.Equal(t, "completed", res.Execution.Outcome, "%+v", res.Execution.Error)
	require.Empty(t, res.Execution.CarryError)
	assert.Equal(t, map[string]interface{}{"count": float64(1), "last_status": "completed", "gate": float64(0), "failed_at": ""}, res.Execution.Carry)
}

// A later run reads what the previous one saved, as `previous` in its
// nodes and its carry.
func TestCarry_ARunReadsThePreviousCarry(t *testing.T) {
	res := runCarried(t, nil, map[string]interface{}{"carry": map[string]interface{}{"count": 4}}, true)
	require.Equal(t, "completed", res.Execution.Outcome, "%+v", res.Execution.Error)
	assert.Equal(t, float64(5), res.Execution.Carry["count"])
}

// A failed run saves its carry too: that is what lets a run count attempts.
func TestCarry_AFailedRunSavesItsCarry(t *testing.T) {
	res := runCarried(t, map[string]interface{}{"boom": true}, map[string]interface{}{"carry": map[string]interface{}{"count": 1}}, true)
	assert.Equal(t, float64(2), res.Execution.Carry["count"])
	assert.Equal(t, "failed", res.Execution.Carry["last_status"])
	assert.Equal(t, "work", res.Execution.Carry["failed_at"])
}

// A run no activation launched sees an empty previous and saves nothing.
func TestCarry_AChatRunSavesNothing(t *testing.T) {
	res := runCarried(t, nil, map[string]interface{}{"carry": map[string]interface{}{"count": 4}}, false)
	require.Equal(t, "completed", res.Execution.Outcome, "%+v", res.Execution.Error)
	assert.Nil(t, res.Execution.Carry)
}
