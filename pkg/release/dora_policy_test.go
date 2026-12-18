package release

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// A DORA policy at its defaults is the absence of one: it encodes and hashes
// as a policy that declares none, and resolves to today's definition.
func TestDoraPolicyDefaultIsAbsent(t *testing.T) {
	for name, d := range map[string]*ShapeDoraPolicy{
		"declared defaults": {CountAsFailure: []string{"rollback"}, FailureWindow: "24h", RestoreSources: []string{"release_ledger", "alert:DeployFailed"}},
		"DefaultDoraPolicy": doraPtr(DefaultDoraPolicy()),
	} {
		t.Run(name, func(t *testing.T) {
			p := DefaultDeliveryPolicy()
			p.Dora = d
			if !p.IsDefault() {
				t.Fatalf("a default DORA policy makes the delivery policy non-default: %+v", p.canonical().Dora)
			}
			s := Shape{DeliveryPolicy: &p}
			if s.Canonical().DeliveryPolicy != nil {
				t.Error("a default DORA policy was recorded in the shape")
			}
		})
	}
	var none *ShapeDeliveryPolicy
	if got := none.DoraResolved(); !reflect.DeepEqual(got, DefaultDoraPolicy()) {
		t.Errorf("nil policy resolves to %+v, want the default", got)
	}
	def := DefaultDoraPolicy()
	if !def.CountsAsFailure(DoraFailureRollback) || def.CountsAsFailure(DoraFailureObsCheckRegressed) || def.FailureWindowDuration() != 24*time.Hour {
		t.Errorf("the default is not a rollback within 24h: %+v", def)
	}
}

// A declared policy is recorded sorted, so two spellings of one set hash
// the same, and round-trips through the shape's encoding.
func TestDoraPolicyRecordedCanonical(t *testing.T) {
	p := DefaultDeliveryPolicy()
	p.Dora = &ShapeDoraPolicy{CountAsFailure: []string{"rollback", "alert:CheckoutErrors", "obs_check_regressed"}, FailureWindow: "48h", RestoreSources: []string{"release_ledger"}, ExcludeFromDora: true}
	s := Shape{Kind: EnvPersistent, DeliveryPolicy: &p}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	raw, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var back Shape
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	want := ShapeDoraPolicy{CountAsFailure: []string{"alert:CheckoutErrors", "obs_check_regressed", "rollback"}, FailureWindow: "48h", RestoreSources: []string{"release_ledger"}, ExcludeFromDora: true}
	if back.DeliveryPolicy == nil || !reflect.DeepEqual(back.DeliveryPolicy.DoraResolved(), want) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", back.DeliveryPolicy, want)
	}
	if !back.DeliveryPolicy.DoraResolved().CountsAsFailure("alert:CheckoutErrors") || back.DeliveryPolicy.DoraResolved().FailureWindowDuration() != 48*time.Hour {
		t.Error("the resolved policy does not count what it declares")
	}
}

// What another producer writes is held to forge.DoraPolicy's checks.
func TestDoraPolicyValidate(t *testing.T) {
	ok := ShapeDoraPolicy{CountAsFailure: []string{"rollback"}, FailureWindow: "168h", RestoreSources: []string{"release_ledger"}}
	for name, tc := range map[string]struct {
		edit func(*ShapeDoraPolicy)
		want string
	}{
		"no signal":         {func(d *ShapeDoraPolicy) { d.CountAsFailure = nil }, "count_as_failure is empty"},
		"unknown signal":    {func(d *ShapeDoraPolicy) { d.CountAsFailure = []string{"deploy_failed"} }, `names "deploy_failed"`},
		"bad alert name":    {func(d *ShapeDoraPolicy) { d.CountAsFailure = []string{"alert:checkout-errors"} }, `names "alert:checkout-errors"`},
		"duplicate signal":  {func(d *ShapeDoraPolicy) { d.CountAsFailure = []string{"rollback", "rollback"} }, "twice"},
		"window too long":   {func(d *ShapeDoraPolicy) { d.FailureWindow = "169h" }, "longer than 168h"},
		"window in days":    {func(d *ShapeDoraPolicy) { d.FailureWindow = "2d" }, "not a duration"},
		"window zero":       {func(d *ShapeDoraPolicy) { d.FailureWindow = "0s" }, "not positive"},
		"no restore source": {func(d *ShapeDoraPolicy) { d.RestoreSources = []string{} }, "restore_sources is empty"},
		"unknown source":    {func(d *ShapeDoraPolicy) { d.RestoreSources = []string{"rollback"} }, `names "rollback"`},
		"duplicate source":  {func(d *ShapeDoraPolicy) { d.RestoreSources = []string{"release_ledger", "release_ledger"} }, "twice"},
	} {
		t.Run(name, func(t *testing.T) {
			d := ok
			tc.edit(&d)
			p := DefaultDeliveryPolicy()
			p.Dora = &d
			err := (Shape{DeliveryPolicy: &p}).Validate()
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate = %v, want a refusal naming %q", err, tc.want)
			}
		})
	}
	p := DefaultDeliveryPolicy()
	p.Dora = &ok
	if err := (Shape{DeliveryPolicy: &p}).Validate(); err != nil {
		t.Fatalf("a valid policy is refused: %v", err)
	}
}

// A workload's test lanes are recorded sorted, held to the lane-name rule,
// and never named twice.
func TestShapeWorkloadTestLanes(t *testing.T) {
	s := Shape{Workloads: []ShapeWorkload{{Name: "api", Runtime: "hosted", TestLanes: []ShapeTestLane{{Name: "unit", Required: true}, {Name: "e2e"}}}}}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := s.Canonical().Workloads[0].TestLanes; !reflect.DeepEqual(got, []ShapeTestLane{{Name: "e2e"}, {Name: "unit", Required: true}}) {
		t.Errorf("canonical lanes = %+v, want sorted by name", got)
	}
	if got := (Shape{Workloads: []ShapeWorkload{{Name: "api", Runtime: "hosted", TestLanes: []ShapeTestLane{}}}}).Canonical().Workloads[0].TestLanes; got != nil {
		t.Errorf("an empty lane list encodes as %v, want absent", got)
	}
	for name, lanes := range map[string][]ShapeTestLane{
		"bad name":  {{Name: "test:short"}},
		"duplicate": {{Name: "unit"}, {Name: "unit", Required: true}},
	} {
		t.Run(name, func(t *testing.T) {
			err := (Shape{Workloads: []ShapeWorkload{{Name: "api", Runtime: "hosted", TestLanes: lanes}}}).Validate()
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Validate = %v, want ErrInvalid", err)
			}
		})
	}
}

// A reader that does not decode the DORA policy or the test lanes is sent the
// shape without them (they refuse nothing), without mutating the input; a
// policy left all-default is dropped.
func TestLimitDora(t *testing.T) {
	p := DefaultDeliveryPolicy()
	p.Dora = &ShapeDoraPolicy{CountAsFailure: []string{"obs_check_regressed"}, FailureWindow: "24h", RestoreSources: []string{"release_ledger"}}
	full := Shape{DeliveryPolicy: &p, Workloads: []ShapeWorkload{{Name: "api", Runtime: "hosted", TestLanes: []ShapeTestLane{{Name: "unit"}}}}}
	before, _ := json.Marshal(full)

	old := &BundleReader{Features: slices.DeleteFunc(BundleDocFeatures(), func(f string) bool {
		return f == BundleFeatureDoraPolicy || f == BundleFeatureWorkloadTestLanes
	})}
	got := old.LimitShape(full)
	if got.DeliveryPolicy != nil {
		t.Errorf("a policy that differed only by its DORA definition was kept: %+v", got.DeliveryPolicy)
	}
	if got.Workloads[0].TestLanes != nil {
		t.Errorf("test lanes sent to a reader that does not decode them: %+v", got.Workloads[0].TestLanes)
	}
	if after, _ := json.Marshal(full); string(after) != string(before) {
		t.Error("LimitShape mutated its input")
	}

	// Kept beside another non-default control, without the DORA policy.
	p.Approvals.Mode = DeliveryEnforce
	if got := old.LimitShape(Shape{DeliveryPolicy: &p}); got.DeliveryPolicy == nil || got.DeliveryPolicy.Dora != nil || got.DeliveryPolicy.Approvals.Mode != DeliveryEnforce {
		t.Errorf("limited policy = %+v, want the approvals kept and dora dropped", got.DeliveryPolicy)
	}

	current := &BundleReader{Features: BundleDocFeatures()}
	if got := current.LimitShape(full); !reflect.DeepEqual(got, full) {
		t.Errorf("a reader that decodes both lost them:\n got %+v\nwant %+v", got, full)
	}
	// Never refused: there is nothing a reader that ignores them would admit.
	if err := old.CheckDeliveryControls(full); err != nil {
		t.Errorf("a DORA policy was refused to an old reader: %v", err)
	}
}

func doraPtr(v ShapeDoraPolicy) *ShapeDoraPolicy { return &v }
