// Copyright (c) 2025 Reliant Labs
package machinepool

import (
	"strings"
	"testing"

	"github.com/reliant-labs/reliant/internal/db/core"
)

func TestNormalizeSpecReservation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                      string
		maxRuns, reserved, minPri int
		wantErr                   string // substring; "" for valid
	}{
		{"none reserved", 0, 0, 0, ""},
		{"none reserved, priority set ahead", 4, 0, 10, ""},
		{"reserved", 10, 2, 10, ""},
		{"one slot left for everyone", 3, 2, 1, ""},
		{"negative", 4, -1, 1, "cannot be negative"},
		{"no run limit", 0, 1, 10, "needs max_runs_per_member"},
		{"every slot reserved", 2, 2, 10, "must be below max_runs_per_member (2)"},
		{"no priority can use them", 4, 1, 0, "reserved_min_priority of at least 1"},
		{"priority out of int32", 4, 1, 1 << 40, "reserved_min_priority must be between"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &core.MachinePool{Name: "pipeline", MaxRunsPerMember: tc.maxRuns, ReservedSlots: tc.reserved, ReservedMinPriority: tc.minPri}
			err := NormalizeSpec(p)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("NormalizeSpec = %v, want valid", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("NormalizeSpec = %v, want an error containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestNormalizeSpecMemberLimits(t *testing.T) {
	t.Parallel()
	n := func(i int) *int { return &i }
	for _, tc := range []struct {
		name    string
		pool    core.MachinePool
		id      string
		limit   core.MachinePoolMemberLimit
		wantErr string // substring; "" for valid
	}{
		{"smaller", core.MachinePool{MaxRunsPerMember: 8}, "d", core.MachinePoolMemberLimit{MaxRuns: 2}, ""},
		{"larger", core.MachinePool{MaxRunsPerMember: 2}, "d", core.MachinePoolMemberLimit{MaxRuns: 8}, ""},
		{"own reservation", core.MachinePool{MaxRunsPerMember: 8, ReservedSlots: 2, ReservedMinPriority: 10}, "d", core.MachinePoolMemberLimit{MaxRuns: 2, ReservedSlots: n(0)}, ""},
		{"pool has no run limit", core.MachinePool{}, "d", core.MachinePoolMemberLimit{MaxRuns: 2}, "needs max_runs_per_member"},
		{"no runs", core.MachinePool{MaxRunsPerMember: 8}, "d", core.MachinePoolMemberLimit{}, "max_runs must be at least 1"},
		{"negative reservation", core.MachinePool{MaxRunsPerMember: 8}, "d", core.MachinePoolMemberLimit{MaxRuns: 2, ReservedSlots: n(-1)}, "cannot be negative"},
		{"no machine", core.MachinePool{MaxRunsPerMember: 8}, "", core.MachinePoolMemberLimit{MaxRuns: 2}, "machine id is empty"},
		{"pool's reservation takes every slot", core.MachinePool{MaxRunsPerMember: 8, ReservedSlots: 2, ReservedMinPriority: 10}, "d", core.MachinePoolMemberLimit{MaxRuns: 2}, "must be below its max_runs (2)"},
		{"no priority can use its slots", core.MachinePool{MaxRunsPerMember: 8}, "d", core.MachinePoolMemberLimit{MaxRuns: 2, ReservedSlots: n(1)}, "reserved_min_priority of at least 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := tc.pool
			p.Name, p.MemberLimits = "pipeline", map[string]core.MachinePoolMemberLimit{tc.id: tc.limit}
			err := NormalizeSpec(&p)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("NormalizeSpec = %v, want valid", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("NormalizeSpec = %v, want an error containing %q", err, tc.wantErr)
			}
		})
	}
}
