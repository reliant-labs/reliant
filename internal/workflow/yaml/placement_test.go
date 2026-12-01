// Copyright (c) 2025 Reliant Labs
package wfyaml

import (
	"bytes"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// placedWorkflow is a minimal workflow declaring placement.
func placedWorkflow(placement string) []byte {
	return []byte("name: placed\nplacement: " + placement + "\nentry: [a]\nnodes: [{id: a, type: compact}]\n")
}

func TestWorkflowPlacementRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		placement string
		priority  string
		emitted   string // how MarshalWorkflow writes it back
	}{
		{"{priority: 10}", "10", "priority: 10\n"},
		{"{priority: -3}", "-3", "priority: -3\n"},
		{"{priority: 0}", "0", "priority: 0\n"},
		{"{priority: \"'main-red:fix' in trigger.payload.labels ? 10 : 0\"}", "'main-red:fix' in trigger.payload.labels ? 10 : 0",
			"priority: '''main-red:fix'' in trigger.payload.labels ? 10 : 0'\n"},
		// A quoted integer is the same priority as the literal, and is written back as one.
		{"{priority: '7'}", "7", "priority: 7\n"},
	} {
		t.Run(tc.placement, func(t *testing.T) {
			wf, err := ParseWorkflow(placedWorkflow(tc.placement))
			require.NoError(t, err)
			require.Equal(t, tc.priority, wf.GetPlacement().GetPriority())
			encoded, err := MarshalWorkflow(wf)
			require.NoError(t, err)
			require.Contains(t, string(encoded), "placement:\n    "+tc.emitted)
			again, err := ParseWorkflow(encoded)
			require.NoError(t, err)
			require.Equal(t, wf, again)
			// Marshalling is a pure function of the workflow.
			for range 5 {
				next, err := MarshalWorkflow(again)
				require.NoError(t, err)
				require.True(t, bytes.Equal(encoded, next), "MarshalWorkflow is not deterministic:\n%s\n---\n%s", encoded, next)
			}
		})
	}
}

func TestWorkflowPlacementRejectsInvalid(t *testing.T) {
	for _, placement := range []string{
		"{}",
		"10",
		"{priority: ''}",
		"{priority: 1.5}",
		"{priority: true}",
		"{priority: [1]}",
		"{priority: 2147483648}",
		"{priority: -2147483649}",
		"{priority: 0x10}",
		"{priority: 1, priority: 2}",
	} {
		t.Run(placement, func(t *testing.T) {
			_, err := ParseWorkflow(placedWorkflow(placement))
			require.Error(t, err)
		})
	}
}

func TestWorkflowPlacementUnknownFieldIsUnknownFieldError(t *testing.T) {
	_, err := ParseWorkflow(placedWorkflow("{priority: 1, pool: ci}"))
	var unknown *UnknownFieldError
	require.True(t, errors.As(err, &unknown), "got %v", err)
	require.Equal(t, "pool", unknown.Field)
}

func TestWorkflowPlacementAbsentRemainsAbsent(t *testing.T) {
	wf, err := ParseWorkflow([]byte("name: plain\nentry: [a]\nnodes: [{id: a, type: compact}]\n"))
	require.NoError(t, err)
	require.Nil(t, wf.GetPlacement())
	encoded, err := MarshalWorkflow(wf)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "placement")
}
