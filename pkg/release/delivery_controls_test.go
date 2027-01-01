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

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// TestFreezeWindowPeriod: the freeze clock, for weekly windows (wrapping the
// week, across both US DST changes) and dated ones, before, inside and after.
func TestFreezeWindowPeriod(t *testing.T) {
	ny := mustZone(t, "America/New_York")
	weekend := ShapeFreezeWindow{Name: "weekend", Reason: "no weekend deploys", Timezone: "America/New_York", WeeklyStart: "Fri 15:00", WeeklyEnd: "Mon 09:00"}
	overnight := ShapeFreezeWindow{Name: "overnight", Reason: "r", Timezone: "America/New_York", WeeklyStart: "Sun 01:00", WeeklyEnd: "Sun 04:00"}
	holidays := ShapeFreezeWindow{Name: "holidays", Reason: "year-end", Timezone: "UTC", Start: "2026-12-20", End: "2027-01-03T09:00"}
	at := func(loc *time.Location, y int, m time.Month, d, h, min int) time.Time {
		return time.Date(y, m, d, h, min, 0, 0, loc)
	}
	for _, tc := range []struct {
		name       string
		w          ShapeFreezeWindow
		now        time.Time
		active, ok bool
		start, end time.Time
	}{
		{"weekly: inside, Friday evening", weekend, at(ny, 2026, 12, 18, 16, 0), true, true, at(ny, 2026, 12, 18, 15, 0), at(ny, 2026, 12, 21, 9, 0)},
		{"weekly: inside, wrapped into Monday", weekend, at(ny, 2026, 12, 21, 8, 59), true, true, at(ny, 2026, 12, 18, 15, 0), at(ny, 2026, 12, 21, 9, 0)},
		{"weekly: the start is inside", weekend, at(ny, 2026, 12, 18, 15, 0), true, true, at(ny, 2026, 12, 18, 15, 0), at(ny, 2026, 12, 21, 9, 0)},
		{"weekly: the end is outside, next is Friday", weekend, at(ny, 2026, 12, 21, 9, 0), false, true, at(ny, 2026, 12, 25, 15, 0), at(ny, 2026, 12, 28, 9, 0)},
		{"weekly: midweek, next is this Friday", weekend, at(ny, 2026, 12, 16, 12, 0), false, true, at(ny, 2026, 12, 18, 15, 0), at(ny, 2026, 12, 21, 9, 0)},
		{"weekly: judged in the window's zone, not the caller's", weekend, time.Date(2026, 12, 18, 19, 30, 0, 0, time.UTC), false, true, at(ny, 2026, 12, 18, 15, 0), at(ny, 2026, 12, 21, 9, 0)},
		// Fall back (2026-11-01 02:00 EDT -> 01:00 EST): the weekend is an
		// hour longer, and still ends at 09:00 wall clock.
		{"weekly: across fall-back, ends 09:00 EST", weekend, at(ny, 2026, 11, 1, 12, 0), true, true, at(ny, 2026, 10, 30, 15, 0), time.Date(2026, 11, 2, 14, 0, 0, 0, time.UTC)},
		// Spring forward (2026-03-08 02:00 EST -> 03:00 EDT): 01:00-04:00 is
		// two real hours.
		{"weekly: across spring-forward", overnight, at(ny, 2026, 3, 8, 3, 30), true, true, time.Date(2026, 3, 8, 6, 0, 0, 0, time.UTC), time.Date(2026, 3, 8, 8, 0, 0, 0, time.UTC)},
		{"dated: before", holidays, at(time.UTC, 2026, 12, 19, 23, 59), false, true, at(time.UTC, 2026, 12, 20, 0, 0), at(time.UTC, 2027, 1, 3, 9, 0)},
		{"dated: inside", holidays, at(time.UTC, 2027, 1, 1, 0, 0), true, true, at(time.UTC, 2026, 12, 20, 0, 0), at(time.UTC, 2027, 1, 3, 9, 0)},
		{"dated: over", holidays, at(time.UTC, 2027, 1, 3, 9, 0), false, false, time.Time{}, time.Time{}},
		{"unknown zone: no period", ShapeFreezeWindow{Name: "x", Timezone: "Mars/Olympus", WeeklyStart: "Fri 15:00", WeeklyEnd: "Mon 09:00"}, at(time.UTC, 2026, 12, 18, 20, 0), false, false, time.Time{}, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, active, ok := tc.w.Period(tc.now)
			if active != tc.active || ok != tc.ok {
				t.Fatalf("Period(%s) = active %v ok %v, want active %v ok %v (%+v)", tc.now, active, ok, tc.active, tc.ok, p)
			}
			if !ok {
				return
			}
			if !p.Start.Equal(tc.start) || !p.End.Equal(tc.end) {
				t.Errorf("Period(%s) = [%s, %s), want [%s, %s)", tc.now, p.Start, p.End, tc.start, tc.end)
			}
			if p.Window != tc.w.Name || p.Reason != tc.w.Reason {
				t.Errorf("period names %q / %q, want the window's", p.Window, p.Reason)
			}
		})
	}
}

func TestFreezeActiveAndNextPeriods(t *testing.T) {
	f := ShapeFreeze{Mode: DeliveryEnforce, AllowRollback: true, Override: FreezeOverrideReason, Windows: []ShapeFreezeWindow{
		{Name: "weekend", Reason: "r", Timezone: "UTC", WeeklyStart: "Fri 15:00", WeeklyEnd: "Mon 09:00"},
		{Name: "holidays", Reason: "r", Timezone: "UTC", Start: "2026-12-20", End: "2027-01-03"},
	}}
	// Sunday 2026-12-20 12:00 UTC: both windows hold.
	sun := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	if got := f.ActivePeriods(sun); len(got) != 2 || got[0].Window != "weekend" || got[1].Window != "holidays" {
		t.Errorf("ActivePeriods = %+v, want weekend and holidays", got)
	}
	// The next occurrence after the ones in force is the following weekend.
	next, ok := f.NextPeriod(sun)
	if !ok || next.Window != "weekend" || !next.Start.Equal(time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)) {
		t.Errorf("NextPeriod = %+v %v, want the weekend of 2026-12-25", next, ok)
	}
	// Wednesday 2026-12-16: nothing holds, the weekend comes first.
	wed := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	if got := f.ActivePeriods(wed); len(got) != 0 {
		t.Errorf("ActivePeriods on a Wednesday = %+v", got)
	}
	if next, ok := f.NextPeriod(wed); !ok || next.Window != "weekend" || !next.Start.Equal(time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)) {
		t.Errorf("NextPeriod on a Wednesday = %+v %v", next, ok)
	}
	// A dated window that is over has no next.
	over := ShapeFreeze{Windows: []ShapeFreezeWindow{f.Windows[1]}}
	if _, ok := over.NextPeriod(time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)); ok {
		t.Error("an ended dated window has a next period")
	}
}

// validFreezePolicy is the default policy with an enforced four-eyes rule and
// a freeze overridable by approval: every control of delivery_controls.go.
func validFreezePolicy() ShapeDeliveryPolicy {
	p := DefaultDeliveryPolicy()
	f := false
	p.Approvals = ShapeApprovals{Mode: DeliveryEnforce, Required: 1, Approvers: []string{}, ApproverRoles: []string{ApprovalRoleAdmin}, RequesterCounts: &f, Expires: "72h"}
	p.HealthGate = &ShapeHealthGate{Mode: DeliveryEnforce, After: []string{"staging"}, MinSoak: "1h", Require: HealthGateRequireRan}
	p.Freeze = &ShapeFreeze{Mode: DeliveryEnforce, AllowRollback: true, Override: FreezeOverrideApproval, Windows: []ShapeFreezeWindow{
		{Name: "weekend", Reason: "no weekend deploys", Timezone: "America/New_York", WeeklyStart: "Fri 15:00", WeeklyEnd: "Mon 09:00"},
		{Name: "holidays", Reason: "year-end", Timezone: "UTC", Start: "2026-12-20", End: "2027-01-03"},
	}}
	return p
}

// TestDeliveryControlsValidate: the rules KCL holds, plus the ones only Go
// can (a zone that exists, the bounds of each window and duration).
func TestDeliveryControlsValidate(t *testing.T) {
	if err := validFreezePolicy().canonical().validate(); err != nil {
		t.Fatalf("a valid policy is refused: %v", err)
	}
	for _, tc := range []struct {
		name string
		edit func(p *ShapeDeliveryPolicy)
		want string
	}{
		{"unknown zone", func(p *ShapeDeliveryPolicy) { p.Freeze.Windows[0].Timezone = "Mars/Olympus" }, "not a known IANA time zone"},
		{"Local is no zone", func(p *ShapeDeliveryPolicy) { p.Freeze.Windows[0].Timezone = "Local" }, "not an IANA time zone"},
		{"dated window over 31 days", func(p *ShapeDeliveryPolicy) { p.Freeze.Windows[1].End = "2027-01-21" }, "more than 31 days"},
		{"dated window ending before it starts", func(p *ShapeDeliveryPolicy) { p.Freeze.Windows[1].End = "2026-12-19" }, "is not before end"},
		{"impossible date", func(p *ShapeDeliveryPolicy) { p.Freeze.Windows[1].End = "2027-02-30" }, "not a calendar date"},
		{"both forms", func(p *ShapeDeliveryPolicy) { p.Freeze.Windows[0].Start = "2026-12-20" }, "declare either"},
		{"half a dated window", func(p *ShapeDeliveryPolicy) { p.Freeze.Windows[1].End = "" }, "declare either"},
		{"weekly window of no length", func(p *ShapeDeliveryPolicy) { p.Freeze.Windows[0].WeeklyEnd = "Fri 15:00" }, "a window has a length"},
		{"weekly time unreadable", func(p *ShapeDeliveryPolicy) { p.Freeze.Windows[0].WeeklyStart = "Friday 15:00" }, "weekday and a time"},
		{"window with no reason", func(p *ShapeDeliveryPolicy) { p.Freeze.Windows[0].Reason = " " }, "has no reason"},
		{"window named twice", func(p *ShapeDeliveryPolicy) { p.Freeze.Windows[1].Name = "weekend" }, "twice"},
		{"unknown override", func(p *ShapeDeliveryPolicy) { p.Freeze.Override = "owner" }, "freeze override"},
		{"override by approval with no quorum", func(p *ShapeDeliveryPolicy) { p.Approvals.RequesterCounts = nil }, "quorum beyond the requester"},
		{"soak not a duration", func(p *ShapeDeliveryPolicy) { p.HealthGate.MinSoak = "1d" }, "not a duration"},
		{"soak over 720h", func(p *ShapeDeliveryPolicy) { p.HealthGate.MinSoak = "721h" }, "longer than 720h"},
		{"soak with no env", func(p *ShapeDeliveryPolicy) { p.HealthGate.After = nil }, "no env in after"},
		{"unknown require", func(p *ShapeDeliveryPolicy) { p.HealthGate.Require = "deployed" }, "health_gate require"},
		{"unknown role", func(p *ShapeDeliveryPolicy) { p.Approvals.ApproverRoles = []string{"member"} }, "approver_roles names \"member\""},
		{"role twice", func(p *ShapeDeliveryPolicy) { p.Approvals.ApproverRoles = []string{"admin", "admin"} }, "twice"},
		{"four eyes with nobody", func(p *ShapeDeliveryPolicy) { p.Approvals.ApproverRoles = nil }, "nobody could approve"},
		{"expiry not positive", func(p *ShapeDeliveryPolicy) { p.Approvals.Expires = "0s" }, "not positive"},
		{"two people by nobody", func(p *ShapeDeliveryPolicy) { p.Approvals.Required, p.Approvals.ApproverRoles = 2, nil }, "no approvers or approver_roles"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := validFreezePolicy()
			p.Freeze.Windows = append([]ShapeFreezeWindow{}, p.Freeze.Windows...)
			g := *p.HealthGate
			p.HealthGate = &g
			tc.edit(&p)
			err := p.canonical().validate()
			if err == nil || !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validate() = %v, want ErrInvalid naming %q", err, tc.want)
			}
			// ValidateDeliveryControls, the render-time check, refuses it too
			// (except the rules it shares with the rest of validate).
			if tc.name != "two people by nobody" {
				if err := p.ValidateDeliveryControls(); err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("ValidateDeliveryControls() = %v, want %q", err, tc.want)
				}
			}
		})
	}
	// Roles stand in for named approvers: two people by role alone.
	p := DefaultDeliveryPolicy()
	p.Approvals = ShapeApprovals{Mode: DeliveryEnforce, Required: 2, ApproverRoles: []string{"owner", "admin"}}
	if err := p.canonical().validate(); err != nil {
		t.Errorf("required = 2 by roles is refused: %v", err)
	}
	var nilPolicy *ShapeDeliveryPolicy
	if err := nilPolicy.ValidateDeliveryControls(); err != nil {
		t.Errorf("a nil policy: %v", err)
	}
}

// TestDeliveryControlsEncodeAsBeforeAtTheirDefaults: a policy that declares
// none of the new rules, or spells out their defaults, encodes to the bytes
// it encoded to before they existed, so every recorded shape hashes as it
// did.
func TestDeliveryControlsEncodeAsBeforeAtTheirDefaults(t *testing.T) {
	enc := func(p ShapeDeliveryPolicy) string {
		b, err := json.Marshal(p.canonical())
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	plain := plainGatedPolicy()
	spelled := plainGatedPolicy()
	tr := true
	spelled.Approvals.RequesterCounts, spelled.Approvals.Expires = &tr, DefaultApprovalExpiry
	spelled.HealthGate.Require = HealthGateRequireHealthy
	spelled.Freeze = &ShapeFreeze{Mode: DeliveryEnforce, AllowRollback: true, Override: FreezeOverrideReason}
	if a, b := enc(plain), enc(spelled); a != b {
		t.Errorf("spelled-out defaults encode differently:\n%s\n%s", a, b)
	}
	for _, key := range []string{"approver_roles", "requester_counts", "expires", "exempt_rollback", "min_soak", "require", "freeze"} {
		if strings.Contains(enc(plain), `"`+key+`"`) {
			t.Errorf("a policy declaring no %s encodes the key", key)
		}
	}
	if spelled.IsDefault() != plain.IsDefault() {
		t.Error("IsDefault disagrees between spelled-out and absent defaults")
	}
	d := DefaultDeliveryPolicy()
	d.Freeze = &ShapeFreeze{Mode: DeliveryEnforce, AllowRollback: true, Override: FreezeOverrideReason}
	if !d.IsDefault() {
		t.Error("a freeze with no window and default rules made the policy non-default")
	}
}

// plainGatedPolicy is the default policy with a plain health gate.
func plainGatedPolicy() ShapeDeliveryPolicy {
	p := DefaultDeliveryPolicy()
	p.HealthGate = &ShapeHealthGate{Mode: DeliveryEnforce, After: []string{"staging"}}
	return p
}

func TestApprovalsAccessors(t *testing.T) {
	f := false
	for _, tc := range []struct {
		a                         ShapeApprovals
		counts, beyond, usesRules bool
		expiry                    time.Duration
	}{
		{ShapeApprovals{Mode: DeliveryEnforce, Required: 1}, true, false, false, 24 * time.Hour},
		{ShapeApprovals{Mode: DeliveryAudit, Required: 2}, true, false, false, 24 * time.Hour},
		{ShapeApprovals{Mode: DeliveryEnforce, Required: 2}, true, true, false, 24 * time.Hour},
		{ShapeApprovals{Mode: DeliveryEnforce, Required: 1, RequesterCounts: &f}, false, true, true, 24 * time.Hour},
		{ShapeApprovals{Mode: DeliveryEnforce, Required: 1, Expires: "24h"}, true, false, false, 24 * time.Hour},
		{ShapeApprovals{Mode: DeliveryEnforce, Required: 1, Expires: "90m"}, true, false, true, 90 * time.Minute},
		{ShapeApprovals{Mode: DeliveryEnforce, Required: 1, ExemptRollback: true}, true, false, true, 24 * time.Hour},
		{ShapeApprovals{Mode: DeliveryEnforce, Required: 1, ApproverRoles: []string{"admin"}}, true, false, true, 24 * time.Hour},
	} {
		if got := tc.a.RequesterCountsToward(); got != tc.counts {
			t.Errorf("%+v RequesterCountsToward = %v", tc.a, got)
		}
		if got := tc.a.QuorumBeyondRequester(); got != tc.beyond {
			t.Errorf("%+v QuorumBeyondRequester = %v", tc.a, got)
		}
		if got := tc.a.UsesRules(); got != tc.usesRules {
			t.Errorf("%+v UsesRules = %v", tc.a, got)
		}
		if got := tc.a.Expiry(); got != tc.expiry {
			t.Errorf("%+v Expiry = %v", tc.a, got)
		}
	}
	g := ShapeHealthGate{After: []string{"staging"}, MinSoak: "1h30m", Require: HealthGateRequireRan}
	if g.Soak() != 90*time.Minute || !g.RequiresRan() || (ShapeHealthGate{}).Soak() != 0 || (ShapeHealthGate{}).RequiresRan() {
		t.Errorf("health gate accessors: soak %v ran %v", g.Soak(), g.RequiresRan())
	}
}

// TestCheckDeliveryControls: an enforcing control reaches only a reader that
// decodes AND judges it; an audit one is sent to a reader that decodes it and
// stripped for one that does not; approvals rules are never stripped.
func TestCheckDeliveryControls(t *testing.T) {
	all := append(BundleDocFeatures(), CapabilityEnforcesDeployFreeze, CapabilityEnforcesPromotionSoak, CapabilityEnforcesApprovals)
	shapeWith := func(edit func(p *ShapeDeliveryPolicy)) Shape {
		p := DefaultDeliveryPolicy()
		edit(&p)
		return Shape{DeliveryPolicy: &p}
	}
	freeze := func(mode DeliveryMode) func(p *ShapeDeliveryPolicy) {
		return func(p *ShapeDeliveryPolicy) {
			p.Freeze = &ShapeFreeze{Mode: mode, AllowRollback: true, Override: FreezeOverrideReason, Windows: []ShapeFreezeWindow{{Name: "w", Reason: "r", Timezone: "UTC", WeeklyStart: "Fri 15:00", WeeklyEnd: "Mon 09:00"}}}
		}
	}
	soak := func(mode DeliveryMode) func(p *ShapeDeliveryPolicy) {
		return func(p *ShapeDeliveryPolicy) {
			p.HealthGate = &ShapeHealthGate{Mode: mode, After: []string{"staging"}, MinSoak: "1h"}
		}
	}
	rules := func(mode DeliveryMode) func(p *ShapeDeliveryPolicy) {
		return func(p *ShapeDeliveryPolicy) {
			p.Approvals = ShapeApprovals{Mode: mode, Required: 2, ApproverRoles: []string{"admin"}}
		}
	}
	for _, tc := range []struct {
		name   string
		shape  Shape
		reader *BundleReader
		want   string // "" passes
	}{
		{"no policy", Shape{}, &BundleReader{}, ""},
		{"nil reader judges everything itself", shapeWith(freeze(DeliveryEnforce)), nil, ""},
		{"enforcing freeze, old reader", shapeWith(freeze(DeliveryEnforce)), &BundleReader{}, CapabilityEnforcesDeployFreeze},
		{"enforcing freeze, decoding reader", shapeWith(freeze(DeliveryEnforce)), &BundleReader{Features: BundleDocFeatures()}, CapabilityEnforcesDeployFreeze},
		{"enforcing freeze, judging reader", shapeWith(freeze(DeliveryEnforce)), &BundleReader{Features: all}, ""},
		{"capability without the decode feature", shapeWith(freeze(DeliveryEnforce)), &BundleReader{Features: []string{CapabilityEnforcesDeployFreeze}}, CapabilityEnforcesDeployFreeze},
		{"audit freeze, old reader", shapeWith(freeze(DeliveryAudit)), &BundleReader{}, ""},
		{"enforcing soak, decoding reader", shapeWith(soak(DeliveryEnforce)), &BundleReader{Features: BundleDocFeatures()}, CapabilityEnforcesPromotionSoak},
		{"enforcing soak, judging reader", shapeWith(soak(DeliveryEnforce)), &BundleReader{Features: all}, ""},
		{"audit soak, old reader", shapeWith(soak(DeliveryAudit)), &BundleReader{}, ""},
		{"enforcing approvals rules, decoding reader", shapeWith(rules(DeliveryEnforce)), &BundleReader{Features: BundleDocFeatures()}, CapabilityEnforcesApprovals},
		{"enforcing approvals rules, judging reader", shapeWith(rules(DeliveryEnforce)), &BundleReader{Features: all}, ""},
		{"audit approvals rules, old reader: never stripped", shapeWith(rules(DeliveryAudit)), &BundleReader{}, BundleFeatureApprovalRules},
		{"audit approvals rules, decoding reader", shapeWith(rules(DeliveryAudit)), &BundleReader{Features: BundleDocFeatures()}, ""},
		{"an existing two-person rule asks nothing new", shapeWith(func(p *ShapeDeliveryPolicy) {
			p.Approvals = ShapeApprovals{Mode: DeliveryEnforce, Required: 2, Approvers: []string{"a@x.test", "b@x.test"}}
		}), &BundleReader{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.reader.CheckDeliveryControls(tc.shape)
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("CheckDeliveryControls = %v, want a refusal naming %q", err, tc.want)
			}
		})
	}
	both := shapeWith(func(p *ShapeDeliveryPolicy) { freeze(DeliveryEnforce)(p); soak(DeliveryEnforce)(p) })
	err := (&BundleReader{}).CheckDeliveryControls(both)
	if err == nil || !strings.Contains(err.Error(), "delivery_policy.freeze and delivery_policy.health_gate") ||
		!strings.Contains(err.Error(), CapabilityEnforcesDeployFreeze) || !strings.Contains(err.Error(), CapabilityEnforcesPromotionSoak) {
		t.Errorf("two unjudged controls: %v", err)
	}
}

// TestDeliveryControlsAreFeatures: a reader that does not decode a control is
// sent the policy without it (nil when that was all that differed), the
// input is not modified, and decoding is never enforcing.
func TestDeliveryControlsAreFeatures(t *testing.T) {
	p := validFreezePolicy()
	s := Shape{DeliveryPolicy: &p}
	before, _ := json.Marshal(s)

	got := (&BundleReader{Features: []string{BundleFeatureHealthGate}}).LimitShape(s)
	if got.DeliveryPolicy == nil || got.DeliveryPolicy.Freeze != nil {
		t.Fatalf("a reader predating freezes was sent one: %+v", got.DeliveryPolicy)
	}
	if g := got.DeliveryPolicy.HealthGate; g == nil || g.MinSoak != "" || g.Require != "" || !reflect.DeepEqual(g.After, []string{"staging"}) {
		t.Errorf("a reader predating the soak: gate %+v, want the plain gate", g)
	}
	if a := got.DeliveryPolicy.Approvals; a.UsesRules() || a.Mode != DeliveryEnforce {
		t.Errorf("a reader predating the approvals rules: %+v", a)
	}
	if after, _ := json.Marshal(s); string(after) != string(before) {
		t.Fatal("LimitShape modified its input")
	}
	full := (&BundleReader{Features: BundleDocFeatures()}).LimitShape(s)
	if !reflect.DeepEqual(full, s) {
		t.Errorf("a reader of every feature lost part of the policy:\n%+v\n%+v", full.DeliveryPolicy, s.DeliveryPolicy)
	}
	onlyFreeze := DefaultDeliveryPolicy()
	onlyFreeze.Freeze = p.Freeze
	if got := (&BundleReader{}).LimitShape(Shape{DeliveryPolicy: &onlyFreeze}); got.DeliveryPolicy != nil {
		t.Errorf("a policy whose only difference was the freeze: %+v, want none", got.DeliveryPolicy)
	}
	for _, c := range []string{CapabilityEnforcesDeployFreeze, CapabilityEnforcesPromotionSoak, CapabilityEnforcesApprovals} {
		if slices.Contains(BundleDocFeatures(), c) {
			t.Errorf("BundleDocFeatures claims %s; a control plane adds enforcement by hand", c)
		}
	}
}

func TestReservedGateNames(t *testing.T) {
	for _, n := range []string{HealthGateGateName, RequiredGatesGateName, ApprovalHookGateName, DeployFreezeGateName, PromotionApprovalsGateName, PromotionSoakGateName} {
		if err := ValidateRequiredGateName(n); err == nil {
			t.Errorf("%q is accepted as a required gate", n)
		}
	}
	for _, n := range []string{"deploy_freeze", "promotion_approvals", "promotion_soak", "deploy_freeze_check"} {
		if err := ValidateRequiredGateName(n); err != nil {
			t.Errorf("previously valid gate name %q is refused: %v", n, err)
		}
	}
}

func TestFreezeWeeklySpringGap(t *testing.T) {
	loc := mustZone(t, "America/New_York")
	at := func(day, hour, minute int) time.Time {
		return time.Date(2026, 3, day, hour, minute, 0, 0, loc)
	}
	for _, tt := range []struct {
		name, start, end                           string
		startHour, startMinute, endHour, endMinute int
	}{
		{"end in gap", "Sun 01:30", "Sun 02:30", 1, 30, 3, 0},
		{"start in gap", "Sun 02:30", "Sun 04:00", 3, 0, 4, 0},
		{"both in gap", "Sun 02:10", "Sun 02:50", 3, 0, 3, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := ShapeFreezeWindow{Name: "gap", Reason: "r", Timezone: "America/New_York", WeeklyStart: tt.start, WeeklyEnd: tt.end}
			f := ShapeFreeze{Windows: []ShapeFreezeWindow{w}}
			wantStart, wantEnd := at(8, tt.startHour, tt.startMinute), at(8, tt.endHour, tt.endMinute)
			before := at(8, 0, 0)
			p, active, ok := w.Period(before)
			if !ok || active || !p.Start.Equal(wantStart) || !p.End.Equal(wantEnd) {
				t.Fatalf("Period before gap = %+v, active=%v, ok=%v; want %v to %v", p, active, ok, wantStart, wantEnd)
			}
			if next, ok := f.NextPeriod(before); !ok || !next.Start.Equal(wantStart) || !next.End.Equal(wantEnd) {
				t.Fatalf("NextPeriod before gap = %+v, ok=%v", next, ok)
			}
			nextWeek, _, ok := w.Period(at(9, 12, 0))
			if !ok || nextWeek.Start.Day() != 15 {
				t.Fatalf("freeze extends past Sunday: %+v", nextWeek)
			}
			for _, now := range []time.Time{wantStart, wantEnd, at(9, 12, 0)} {
				p, active, ok := w.Period(now)
				wantActive := now.Before(wantEnd)
				if !ok || active != wantActive || (active && (!p.Start.Equal(wantStart) || !p.End.Equal(wantEnd))) || (!active && !p.Start.Equal(nextWeek.Start)) {
					t.Errorf("Period(%v) = %+v, active=%v, ok=%v", now, p, active, ok)
				}
				if next, ok := f.NextPeriod(now); !ok || !next.Start.Equal(nextWeek.Start) || !next.End.Equal(nextWeek.End) {
					t.Errorf("NextPeriod(%v) = %+v, ok=%v; want %+v", now, next, ok, nextWeek)
				}
			}
		})
	}
}
