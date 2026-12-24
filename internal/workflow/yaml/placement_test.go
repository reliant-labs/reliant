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

// placement.cpu_weight is an integer literal in the kernel's cpu.weight range,
// alone or beside priority, and round-trips as written.
func TestWorkflowPlacementCPUWeight(t *testing.T) {
	for _, tc := range []struct {
		placement string
		priority  string
		weight    int32
		emitted   string
	}{
		{"{cpu_weight: 600}", "", 600, "cpu_weight: 600\n"},
		{"{priority: 10, cpu_weight: 800}", "10", 800, "priority: 10\n    cpu_weight: 800\n"},
		{"{cpu_weight: 1}", "", 1, "cpu_weight: 1\n"},
		{"{cpu_weight: 10000}", "", 10000, "cpu_weight: 10000\n"},
	} {
		t.Run(tc.placement, func(t *testing.T) {
			wf, err := ParseWorkflow(placedWorkflow(tc.placement))
			require.NoError(t, err)
			require.Equal(t, tc.priority, wf.GetPlacement().GetPriority())
			require.Equal(t, tc.weight, wf.GetPlacement().GetCpuWeight())
			encoded, err := MarshalWorkflow(wf)
			require.NoError(t, err)
			require.Contains(t, string(encoded), "placement:\n    "+tc.emitted)
			again, err := ParseWorkflow(encoded)
			require.NoError(t, err)
			require.Equal(t, wf, again)
		})
	}
	for _, bad := range []string{"{cpu_weight: 0}", "{cpu_weight: 10001}", "{cpu_weight: -5}", "{cpu_weight: '600'}", "{cpu_weight: 1.5}", "{cpu_weight: high}"} {
		t.Run(bad, func(t *testing.T) {
			_, err := ParseWorkflow(placedWorkflow(bad))
			require.ErrorContains(t, err, "cpu_weight")
		})
	}
}

// placement.tier is a CPU tier's name, alone or beside the other fields, and
// round-trips as written.
func TestWorkflowPlacementTier(t *testing.T) {
	for _, tc := range []struct {
		placement string
		tier      string
		weight    int32
		emitted   string
	}{
		{"{tier: gate}", "gate", 0, "tier: gate\n"},
		{"{cpu_weight: 2500, tier: gate}", "gate", 2500, "cpu_weight: 2500\n    tier: gate\n"},
		{"{priority: 10, tier: nightly-bench}", "nightly-bench", 0, "priority: 10\n    tier: nightly-bench\n"},
	} {
		t.Run(tc.placement, func(t *testing.T) {
			wf, err := ParseWorkflow(placedWorkflow(tc.placement))
			require.NoError(t, err)
			require.Equal(t, tc.tier, wf.GetPlacement().GetTier())
			require.Equal(t, tc.weight, wf.GetPlacement().GetCpuWeight())
			encoded, err := MarshalWorkflow(wf)
			require.NoError(t, err)
			require.Contains(t, string(encoded), "placement:\n    "+tc.emitted)
			again, err := ParseWorkflow(encoded)
			require.NoError(t, err)
			require.Equal(t, wf, again)
		})
	}
	for _, bad := range []string{"{tier: ''}", "{tier: Gate}", "{tier: 5}", "{tier: [gate]}", "{tier: cmd-1-2}", "{tier: ../gate}"} {
		t.Run(bad, func(t *testing.T) {
			_, err := ParseWorkflow(placedWorkflow(bad))
			require.ErrorContains(t, err, "tier")
		})
	}
}

// placement.min_free_disk and disk_per_run are strings (a size, or an
// expression for the first), each enough alone, and round-trip as written.
func TestWorkflowPlacementDisk(t *testing.T) {
	const expr = "'urgent' in trigger.payload.labels ? '30GiB' : '100GiB'"
	for _, tc := range []struct{ placement, minFree, perRun string }{
		{"{min_free_disk: 100GiB}", "100GiB", ""},
		{"{disk_per_run: 10GiB}", "", "10GiB"},
		{"{priority: 10, min_free_disk: \"" + expr + "\", disk_per_run: 10GiB}", expr, "10GiB"},
	} {
		t.Run(tc.placement, func(t *testing.T) {
			wf, err := ParseWorkflow(placedWorkflow(tc.placement))
			require.NoError(t, err)
			require.Equal(t, tc.minFree, wf.GetPlacement().GetMinFreeDisk())
			require.Equal(t, tc.perRun, wf.GetPlacement().GetDiskPerRun())
			encoded, err := MarshalWorkflow(wf)
			require.NoError(t, err)
			again, err := ParseWorkflow(encoded)
			require.NoError(t, err)
			require.Equal(t, wf, again)
		})
	}
	for _, placement := range []string{
		"{min_free_disk: 100}", "{min_free_disk: ''}", "{min_free_disk: [1]}", "{min_free_disk: null}",
		"{disk_per_run: 10}", "{disk_per_run: true}",
	} {
		_, err := ParseWorkflow(placedWorkflow(placement))
		require.Error(t, err, placement)
	}
}
