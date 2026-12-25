// Copyright (c) 2025 Reliant Labs
package validation

import (
	"strings"
	"testing"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/stretchr/testify/require"
)

func TestWorkflowPlacementPriorityForProtoCallers(t *testing.T) {
	for _, tc := range []struct {
		name     string
		priority string
		ok       bool
	}{
		{"literal", "10", true},
		{"negative literal", "-3", true},
		{"int32 max", "2147483647", true},
		{"out of int32 range", "2147483648", false},
		{"expression", "'main-red:fix' in trigger.payload.labels ? 10 : 0", true},
		{"not numeric", "'high'", false},
		{"does not compile", "trigger.payload.", false},
		{"template", "{{ 1 }}", false},
		{"empty", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := StaticAnalysis(&reliantv1.Workflow{Name: "placed", Placement: &reliantv1.WorkflowPlacement{Priority: tc.priority}}, nil)
			found := false
			for _, issue := range result.Errors() {
				if issue.Field == "placement.priority" {
					found = true
				}
			}
			require.Equal(t, !tc.ok, found, "errors: %v", result.Errors())
		})
	}
}

// cpu_weight is checked against the kernel's cpu.weight range, and is enough
// on its own to make placement valid.
func TestWorkflowPlacementCPUWeightForProtoCallers(t *testing.T) {
	for _, tc := range []struct {
		name      string
		placement *reliantv1.WorkflowPlacement
		field     string // the field an error names; "" for none
	}{
		{"weight alone", &reliantv1.WorkflowPlacement{CpuWeight: 600}, ""},
		{"weight and priority", &reliantv1.WorkflowPlacement{Priority: "10", CpuWeight: 600}, ""},
		{"above the kernel's range", &reliantv1.WorkflowPlacement{CpuWeight: 10001}, "placement.cpu_weight"},
		{"negative", &reliantv1.WorkflowPlacement{CpuWeight: -1}, "placement.cpu_weight"},
		{"neither", &reliantv1.WorkflowPlacement{}, "placement.priority"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := StaticAnalysis(&reliantv1.Workflow{Name: "placed", Placement: tc.placement}, nil)
			var fields []string
			for _, issue := range result.Errors() {
				if strings.HasPrefix(issue.Field, "placement") {
					fields = append(fields, issue.Field)
				}
			}
			if tc.field == "" {
				require.Empty(t, fields)
			} else {
				require.Equal(t, []string{tc.field}, fields)
			}
		})
	}
}

// tier is checked as a CPU tier name, is enough on its own to make placement
// valid, and one that is not well known is a warning: a machine runs it in
// its default tier unless its cpu_tiers lists it.
func TestWorkflowPlacementTierForProtoCallers(t *testing.T) {
	for _, tc := range []struct {
		name     string
		tier     string
		errField string
		warns    bool
	}{
		{"well-known tier alone", "gate", "", false},
		{"custom tier", "nightly-bench", "", true},
		{"invalid name", "Gate!", "placement.tier", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := StaticAnalysis(&reliantv1.Workflow{Name: "placed", Placement: &reliantv1.WorkflowPlacement{Tier: tc.tier}}, nil)
			var errs, warns []string
			for _, issue := range result.Errors() {
				if strings.HasPrefix(issue.Field, "placement") {
					errs = append(errs, issue.Field)
				}
			}
			for _, issue := range result.Warnings() {
				if issue.Field == "placement.tier" {
					warns = append(warns, issue.Message)
				}
			}
			if tc.errField == "" {
				require.Empty(t, errs)
			} else {
				require.Equal(t, []string{tc.errField}, errs)
			}
			require.Equal(t, tc.warns, len(warns) > 0, "warnings: %v", warns)
		})
	}
}

// The disk sizes are checked as triggerspec reads them, and either is enough
// on its own to make placement valid. disk_per_run takes no expression.
func TestWorkflowPlacementDiskForProtoCallers(t *testing.T) {
	for _, tc := range []struct {
		name      string
		placement *reliantv1.WorkflowPlacement
		field     string // the field an error names; "" for none
	}{
		{"size alone", &reliantv1.WorkflowPlacement{MinFreeDisk: "100GiB"}, ""},
		{"per run alone", &reliantv1.WorkflowPlacement{DiskPerRun: "10GiB"}, ""},
		{"expression", &reliantv1.WorkflowPlacement{MinFreeDisk: "'urgent' in trigger.payload.labels ? '30GiB' : '100GiB'"}, ""},
		{"no unit", &reliantv1.WorkflowPlacement{MinFreeDisk: "100"}, "placement.min_free_disk"},
		{"zero", &reliantv1.WorkflowPlacement{MinFreeDisk: "0GiB"}, "placement.min_free_disk"},
		{"no size", &reliantv1.WorkflowPlacement{MinFreeDisk: "'plenty'"}, "placement.min_free_disk"},
		{"per run is no size", &reliantv1.WorkflowPlacement{DiskPerRun: "-1GiB"}, "placement.disk_per_run"},
		{"per run is an expression", &reliantv1.WorkflowPlacement{DiskPerRun: "true ? '1GiB' : '2GiB'"}, "placement.disk_per_run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := StaticAnalysis(&reliantv1.Workflow{Name: "placed", Placement: tc.placement}, nil)
			var fields []string
			for _, issue := range result.Errors() {
				if strings.HasPrefix(issue.Field, "placement") {
					fields = append(fields, issue.Field)
				}
			}
			if tc.field == "" {
				require.Empty(t, fields)
			} else {
				require.Equal(t, []string{tc.field}, fields)
			}
		})
	}
}
