// Copyright (c) 2025 Reliant Labs
package wfyaml

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func loopWithBudget(budget string) []byte {
	return []byte("name: capped\ninputs:\n  minutes: {type: integer, default: 10}\nentry: [work]\nnodes:\n- id: work\n  type: loop\n  while: iter.iteration < 3\n  budget: " + budget +
		"\n  inline:\n    entry: [a]\n    nodes:\n    - {id: a, type: run, command: 'true'}\n")
}

func TestLoopBudgetRoundTrips(t *testing.T) {
	t.Parallel()
	wf, err := ParseWorkflow(loopWithBudget(`{max_cost_usd: 2.5, max_minutes: "{{ inputs.minutes }}", max_tool_calls: 40}`))
	require.NoError(t, err)
	b := wf.GetNodes()[0].GetLoop().GetBudget()
	assert.InDelta(t, 2.5, b.GetMaxCostUsd().GetLiteral(), 1e-9)
	assert.Equal(t, "{{ inputs.minutes }}", b.GetMaxMinutes().GetExpr())
	assert.EqualValues(t, 40, b.GetMaxToolCalls().GetLiteral())

	data, err := MarshalWorkflow(wf)
	require.NoError(t, err)
	again, err := ParseWorkflow(data)
	require.NoError(t, err)
	assert.True(t, proto.Equal(b, again.GetNodes()[0].GetLoop().GetBudget()), "%s", data)
}

// A misspelt cap is refused: read as nothing, it would leave the loop uncapped.
func TestLoopBudgetRefusesAnUnknownCap(t *testing.T) {
	t.Parallel()
	_, err := ParseWorkflow(loopWithBudget("{max_cost: 5}"))
	assert.ErrorContains(t, err, `unknown key "max_cost"`)
}
