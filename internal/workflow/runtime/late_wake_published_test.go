package runtime

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/db"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
)

// A late wake's fresh run pins the definitions anew, except a run of a
// published workflow version: the version is its definition, and no
// machine's catalog holds it to pin anew.
func TestLateWakeSuccessorKeepsAPublishedVersion(t *testing.T) {
	pin := db.PublishedCatalogPin("ver-1")
	fresh := lateWakeSuccessorInput(WorkflowInput{ExecContext: &ExecutionContext{CatalogPin: pin}})
	assert.Equal(t, pin, fresh.ExecContext.CatalogPin)

	snapshot := lateWakeSuccessorInput(WorkflowInput{ExecContext: &ExecutionContext{CatalogPin: "a-snapshot"}})
	assert.Empty(t, snapshot.ExecContext.CatalogPin)
}

// A person's late reply starts a fresh run: it sees an empty `previous` and
// saves nothing, so the launch run's carry snapshot does not cross. A
// continuation of the same logical run (stopped agents resumed) keeps it.
func TestLateWakeSuccessorDropsTheActivationCarry(t *testing.T) {
	input := WorkflowInput{Inputs: map[string]interface{}{
		"topic":                "gtm",
		wfcel.PreviousInputKey: map[string]interface{}{"carry": map[string]interface{}{"count": 3}},
		CarryReadInputKey:      map[string]interface{}{"revision": int64(3)},
	}}
	fresh := lateWakeSuccessorInput(input)
	assert.NotContains(t, fresh.Inputs, wfcel.PreviousInputKey)
	assert.NotContains(t, fresh.Inputs, CarryReadInputKey)
	assert.Equal(t, "gtm", fresh.Inputs["topic"])
	assert.Contains(t, input.Inputs, wfcel.PreviousInputKey, "the predecessor's inputs are untouched")

	resumed := stoppedAgentsSuccessorInput(input, nil, &ChildWorkflowTracker{}, true)
	assert.Equal(t, input.Inputs[wfcel.PreviousInputKey], resumed.Inputs[wfcel.PreviousInputKey])
	assert.Equal(t, input.Inputs[CarryReadInputKey], resumed.Inputs[CarryReadInputKey])
}
