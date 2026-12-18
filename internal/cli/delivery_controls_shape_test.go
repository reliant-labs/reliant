package cli

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// The promotion controls, end to end: KCL -> render contract -> shape field,
// with each rule's default left out of the encoding.
func TestDeliveryControlsReachTheShape(t *testing.T) {
	e := renderDeliveryPolicy(t, `forge.DeliveryPolicy {
        health_gate = forge.HealthGate {after = ["staging"], min_soak = "2h", require = "ran"}
        approvals = forge.Approvals {mode = "enforce", required = 2, approver_roles = ["admin"], requester_counts = False, expires = "48h", exempt_rollback = True}
        freeze = forge.Freeze {override = "approval", windows = [
            forge.FreezeWindow {name = "weekend", weekly_start = "Fri 15:00", weekly_end = "Mon 09:00", timezone = "Europe/Berlin", reason = "no weekend deploys"}
            forge.FreezeWindow {name = "holidays", start = "2026-12-20", end = "2027-01-03", reason = "year-end freeze"}
        ]}
    }`)
	got := shapeDeliveryPolicyOf(e)
	if got == nil {
		t.Fatal("a non-default policy was not recorded")
	}
	if want := (release.ShapeHealthGate{Mode: release.DeliveryEnforce, After: []string{"staging"}, MinSoak: "2h", Require: release.HealthGateRequireRan}); !reflect.DeepEqual(*got.HealthGate, want) {
		t.Errorf("health gate:\n got %+v\nwant %+v", *got.HealthGate, want)
	}
	no := false
	if want := (release.ShapeApprovals{Mode: release.DeliveryEnforce, Required: 2, Approvers: []string{}, ApproverRoles: []string{"admin"}, RequesterCounts: &no, Expires: "48h", ExemptRollback: true}); !reflect.DeepEqual(got.Approvals, want) {
		t.Errorf("approvals:\n got %+v\nwant %+v", got.Approvals, want)
	}
	want := &release.ShapeFreeze{Mode: release.DeliveryEnforce, AllowRollback: true, Override: release.FreezeOverrideApproval, Windows: []release.ShapeFreezeWindow{
		{Name: "holidays", Reason: "year-end freeze", Timezone: "UTC", Start: "2026-12-20", End: "2027-01-03"},
		{Name: "weekend", Reason: "no weekend deploys", Timezone: "Europe/Berlin", WeeklyStart: "Fri 15:00", WeeklyEnd: "Mon 09:00"},
	}}
	if !reflect.DeepEqual(got.Freeze, want) {
		t.Errorf("freeze:\n got %+v\nwant %+v", got.Freeze, want)
	}
	if err := (release.Shape{DeliveryPolicy: got}).Validate(); err != nil {
		t.Errorf("the rendered policy does not validate: %v", err)
	}
}

// What KCL cannot check — that a zone exists, how long a window is — is
// refused when the render is read, not at the env's first cut.
func TestDeliveryControlsRefusedAtRender(t *testing.T) {
	for name, tc := range map[string]struct{ policy, want string }{
		"a zone that does not exist": {`forge.DeliveryPolicy {freeze = forge.Freeze {windows = [
            forge.FreezeWindow {name = "weekend", weekly_start = "Fri 15:00", weekly_end = "Mon 09:00", timezone = "Mars/Olympus", reason = "r"}]}}`, "not a known IANA time zone"},
		"a window over 31 days": {`forge.DeliveryPolicy {freeze = forge.Freeze {windows = [
            forge.FreezeWindow {name = "q4", start = "2026-10-01", end = "2026-12-31", reason = "r"}]}}`, "more than 31 days"},
		"a soak over 720h": {`forge.DeliveryPolicy {health_gate = forge.HealthGate {after = ["staging"], min_soak = "1000h"}}`, "longer than 720h"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := renderDeliveryPolicyResult(t, tc.policy, true)
			if err == nil || !errors.Is(err, release.ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("render = %v, want a refusal naming %q", err, tc.want)
			}
		})
	}
}

// DORA's definition and a workload's test lanes, end to end: KCL -> render
// contract -> shape, sorted, and the defaults left out of the encoding.
func TestDoraPolicyAndTestLanesReachTheShape(t *testing.T) {
	e := renderDeliveryPolicy(t, `forge.DeliveryPolicy {dora = forge.DoraPolicy {
        count_as_failure = ["rollback", "obs_check_regressed", "alert:CheckoutErrors"]
        failure_window = "48h"
    }}`)
	got := shapeDeliveryPolicyOf(e)
	if got == nil || got.Dora == nil {
		t.Fatalf("a declared DORA policy was not recorded: %+v", got)
	}
	want := release.ShapeDoraPolicy{
		CountAsFailure: []string{"alert:CheckoutErrors", "obs_check_regressed", "rollback"}, FailureWindow: "48h",
		RestoreSources: []string{"alert:DeployFailed", "release_ledger"},
	}
	if !reflect.DeepEqual(got.DoraResolved(), want) {
		t.Errorf("dora:\n got %+v\nwant %+v", got.DoraResolved(), want)
	}
	if err := (release.Shape{DeliveryPolicy: got}).Validate(); err != nil {
		t.Errorf("the rendered policy does not validate: %v", err)
	}
	// Declared at its defaults, it is today's definition, and not recorded.
	if p := shapeDeliveryPolicyOf(renderDeliveryPolicy(t, `forge.DeliveryPolicy {dora = forge.DoraPolicy {}}`)); p != nil {
		t.Errorf("a default DORA policy was recorded: %+v", p)
	}

	lanes, err := renderKCLWorkloadsForTest(t, `fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}, test_lanes = [forge.TestLane {name = "unit", required = True}, forge.TestLane {name = "e2e"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	ws := shapeWorkloadsOf(lanes)
	if len(ws) != 1 || !reflect.DeepEqual(ws[0].TestLanes, []release.ShapeTestLane{{Name: "e2e"}, {Name: "unit", Required: true}}) {
		t.Fatalf("shape workloads = %+v, want api with its lanes sorted", ws)
	}
}
