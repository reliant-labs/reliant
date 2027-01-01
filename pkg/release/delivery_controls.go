package release

// The promotion controls a person reaches for around a release's path to
// prod: a deploy freeze (forge.Freeze), a soak and a "ran there" proof on the
// health gate (forge.HealthGate.min_soak / require), and the approvals rules
// beyond a head count (forge.Approvals' approver_roles, requester_counts,
// expires, exempt_rollback). The shape types, their rules and the freeze
// clock live here so every place that judges them — a control plane at its
// promote, forge for an env it promotes itself — reads one definition.

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	// The freeze clock resolves IANA zones. Embedding the zone database makes
	// the answer the same on every host, including a control plane built
	// FROM scratch with no /usr/share/zoneinfo.
	_ "time/tzdata"
)

// What the health gate asks of each env in After ([ShapeHealthGate.Require]).
const (
	// HealthGateRequireHealthy: a PASS release-health verdict there. The
	// default; canonically encoded as "".
	HealthGateRequireHealthy = "healthy"
	// HealthGateRequireRan: the release was applied there and not judged
	// FAIL. For a low-traffic hop whose verdict comes out INCONCLUSIVE.
	HealthGateRequireRan = "ran"
	// HealthGateRequireTraffic: the release passed on real requests there.
	HealthGateRequireTraffic = "traffic"
)

// Who may promote through a freeze ([ShapeFreeze.Override]).
const (
	// FreezeOverrideReason: a person, with a recorded reason. The default.
	// A machine token never overrides a freeze.
	FreezeOverrideReason = "reason"
	// FreezeOverrideApproval: a person with a reason, AND the env's approvals
	// quorum.
	FreezeOverrideApproval = "approval"
	// FreezeOverrideNone: nobody; the freeze is lifted or waited out.
	FreezeOverrideNone = "none"
)

// The org roles whose members an approvals rule may name
// ([ShapeApprovals.ApproverRoles]).
const (
	ApprovalRoleOwner = "owner"
	ApprovalRoleAdmin = "admin"
)

// DefaultApprovalExpiry is how long a pending promotion request and its
// approvals stay open when the env declares no expires.
const DefaultApprovalExpiry = "24h"

// Bounds of the durations the controls declare.
const (
	// MaxPromotionSoak bounds HealthGate.min_soak.
	MaxPromotionSoak = 720 * time.Hour
	// MaxApprovalExpiry bounds Approvals.expires.
	MaxApprovalExpiry = 720 * time.Hour
	// MaxFreezeWindow bounds one dated freeze window: a freeze with no end
	// in sight is PINNED, which is reviewed as what it is.
	MaxFreezeWindow = 31 * 24 * time.Hour
)

// The refusal reasons of the controls: the codes a pipeline branches on.
const (
	// RefusalDeployFrozen: the promotion falls inside a freeze window (or an
	// ad-hoc freeze) of the target env and no override applies.
	RefusalDeployFrozen = "deploy_frozen"
	// RefusalPromotionSoakPending: the release has not been live long enough
	// in an env the target follows. Waiting fixes it.
	RefusalPromotionSoakPending = "promotion_soak_pending"
)

// ShapeFreeze is forge.Freeze: when promotions into this env are refused.
// Inside an occurrence of one of Windows, a promotion is refused
// [RefusalDeployFrozen], except a redeploy of what the env runs and, with
// AllowRollback, a release this env already ran with a PASS verdict.
// Override says who may promote through it ([FreezeOverrideReason], the
// default; [FreezeOverrideApproval]; [FreezeOverrideNone]).
//
// Declaring windows is the opt-in, so Mode defaults to enforce; audit admits
// and records what enforce would refuse. Every field is encoded, defaults
// included: a freeze is a key of its own ([BundleFeatureDeployFreeze]), so
// nothing older ever reads it.
type ShapeFreeze struct {
	Mode          DeliveryMode        `json:"mode"`
	Windows       []ShapeFreezeWindow `json:"windows"`
	AllowRollback bool                `json:"allow_rollback"`
	Override      string              `json:"override"`
}

// ShapeFreezeWindow is forge.FreezeWindow: one period in which promotions are
// refused. Exactly one form is set: Start and End (once: [Start, End), each
// YYYY-MM-DD or YYYY-MM-DDTHH:MM, a bare date meaning 00:00, at most
// [MaxFreezeWindow] long), or WeeklyStart and WeeklyEnd (every week, each a
// weekday and a time, "Fri 15:00"; the end may wrap into the next week).
// Times are wall-clock in Timezone, an IANA zone, so a weekly window follows
// the zone across a DST change. A weekly endpoint in a spring-forward gap
// resolves to the first valid minute after the gap; an occurrence wholly in
// the gap is empty.
type ShapeFreezeWindow struct {
	Name        string `json:"name"`
	Reason      string `json:"reason"`
	Timezone    string `json:"timezone"`
	Start       string `json:"start,omitempty"`
	End         string `json:"end,omitempty"`
	WeeklyStart string `json:"weekly_start,omitempty"`
	WeeklyEnd   string `json:"weekly_end,omitempty"`
}

// FreezePeriod is one occurrence of a freeze window: promotions are refused
// from Start until (not including) End. The times are in the window's zone.
type FreezePeriod struct {
	Window string    `json:"window,omitempty"`
	Reason string    `json:"reason"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	// FreezeID names the ad-hoc freeze ([DeployFreeze]) the period is, with
	// Window empty; empty for a declared window's occurrence.
	FreezeID string `json:"freeze_id,omitempty"`
}

// Contains reports whether t falls inside the period.
func (p FreezePeriod) Contains(t time.Time) bool {
	return !t.Before(p.Start) && t.Before(p.End)
}

// isDefault reports whether f declares nothing beyond the defaults: no
// window, enforce, rollbacks allowed, overridable with a reason. Such a
// freeze refuses nothing a missing one would, so it is not recorded.
func (f ShapeFreeze) isDefault() bool {
	return f.Mode == DeliveryEnforce && len(f.Windows) == 0 && f.AllowRollback && f.Override == FreezeOverrideReason
}

// canonical sorts the windows by name; nil when f is all defaults.
func (f *ShapeFreeze) canonical() *ShapeFreeze {
	out := *f
	out.Windows = append([]ShapeFreezeWindow{}, f.Windows...)
	sort.SliceStable(out.Windows, func(i, j int) bool { return out.Windows[i].Name < out.Windows[j].Name })
	if out.isDefault() {
		return nil
	}
	return &out
}

// ActivePeriods is every window's occurrence that contains now, in window
// order. Empty when nothing is frozen at now (whatever the mode: the caller
// applies Mode, AllowRollback and Override).
func (f ShapeFreeze) ActivePeriods(now time.Time) []FreezePeriod {
	var out []FreezePeriod
	for _, w := range f.Windows {
		if p, active, ok := w.Period(now); ok && active {
			out = append(out, p)
		}
	}
	return out
}

// NextPeriod is the earliest occurrence of any window that starts after now,
// false when none is left (every window is dated and over).
func (f ShapeFreeze) NextPeriod(now time.Time) (FreezePeriod, bool) {
	var next FreezePeriod
	found := false
	for _, w := range f.Windows {
		p, active, ok := w.Period(now)
		if !ok {
			continue
		}
		if active {
			// The occurrence after the one in force.
			if p, ok = w.periodAfter(p); !ok {
				continue
			}
		}
		if !found || p.Start.Before(next.Start) {
			next, found = p, true
		}
	}
	return next, found
}

// Period is the occurrence of w that contains now (active), or else the next
// one to start after now. ok is false when w has none left (a dated window
// that has ended) or does not parse (it was never validated).
func (w ShapeFreezeWindow) Period(now time.Time) (p FreezePeriod, active, ok bool) {
	loc, err := freezeLocation(w.Timezone)
	if err != nil {
		return FreezePeriod{}, false, false
	}
	t := now.In(loc)
	if w.WeeklyStart != "" {
		sd, sh, sm, err1 := parseWeekly(w.WeeklyStart)
		if err1 != nil {
			return FreezePeriod{}, false, false
		}
		back := (int(t.Weekday()) - int(sd) + 7) % 7
		s := freezeWeeklyTime(t.Year(), t.Month(), t.Day()-back, sh, sm, loc)
		if s.After(t) {
			s = freezeWeeklyTime(t.Year(), t.Month(), t.Day()-back-7, sh, sm, loc)
		}
		p, ok := w.weeklyPeriod(s, loc)
		if !ok {
			return FreezePeriod{}, false, false
		}
		if p.Contains(t) {
			return p, true, true
		}
		p, ok = w.periodAfter(p)
		return p, false, ok
	}
	s, err1 := parseFreezeTime(w.Start, loc)
	e, err2 := parseFreezeTime(w.End, loc)
	if err1 != nil || err2 != nil || !s.Before(e) {
		return FreezePeriod{}, false, false
	}
	p = FreezePeriod{Window: w.Name, Reason: w.Reason, Start: s, End: e}
	switch {
	case p.Contains(t):
		return p, true, true
	case t.Before(s):
		return p, false, true
	}
	return FreezePeriod{}, false, false
}

// periodAfter is the occurrence of a weekly w after p; a dated window has
// one occurrence, so none.
func (w ShapeFreezeWindow) periodAfter(p FreezePeriod) (FreezePeriod, bool) {
	if w.WeeklyStart == "" {
		return FreezePeriod{}, false
	}
	loc := p.Start.Location()
	_, sh, sm, err := parseWeekly(w.WeeklyStart)
	if err != nil {
		return FreezePeriod{}, false
	}
	s := freezeWeeklyTime(p.Start.Year(), p.Start.Month(), p.Start.Day()+7, sh, sm, loc)
	return w.weeklyPeriod(s, loc)
}

// weeklyPeriod is the occurrence of a weekly w that starts at s: it ends at
// the first WeeklyEnd after s, wall-clock in loc.
func (w ShapeFreezeWindow) weeklyPeriod(s time.Time, loc *time.Location) (FreezePeriod, bool) {
	sd, sh, sm, err1 := parseWeekly(w.WeeklyStart)
	ed, eh, em, err2 := parseWeekly(w.WeeklyEnd)
	if err1 != nil || err2 != nil {
		return FreezePeriod{}, false
	}
	fwd := (int(ed) - int(sd) + 7) % 7
	// Wrap by the declaration, not by instants normalized across a DST gap.
	if fwd == 0 && eh*60+em <= sh*60+sm {
		fwd = 7
	}
	e := freezeWeeklyTime(s.Year(), s.Month(), s.Day()+fwd, eh, em, loc)
	return FreezePeriod{Window: w.Name, Reason: w.Reason, Start: s, End: e}, true
}

// freezeWeeklyTime resolves a missing wall-clock endpoint to the first valid
// minute after the gap. This clips a window in the missing hour rather than
// moving it backward (time.Date's choice in some zones) or adding a week.
func freezeWeeklyTime(year int, month time.Month, day, hour, minute int, loc *time.Location) time.Time {
	wall := time.Date(year, month, day, hour, minute, 0, 0, time.UTC)
	for {
		t := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), 0, 0, loc)
		if t.Year() == wall.Year() && t.Month() == wall.Month() && t.Day() == wall.Day() &&
			t.Hour() == wall.Hour() && t.Minute() == wall.Minute() {
			return t
		}
		wall = wall.Add(time.Minute)
	}
}

var (
	freezeTimeRE   = regexp.MustCompile(`^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])(T([01][0-9]|2[0-3]):[0-5][0-9])?$`)
	freezeWeeklyRE = regexp.MustCompile(`^(Mon|Tue|Wed|Thu|Fri|Sat|Sun) ([01][0-9]|2[0-3]):([0-5][0-9])$`)
	freezeZoneRE   = regexp.MustCompile(`^(UTC|[A-Za-z_]+(/[A-Za-z0-9_+-]+)+)$`)
	weekdays       = map[string]time.Weekday{
		"Sun": time.Sunday, "Mon": time.Monday, "Tue": time.Tuesday, "Wed": time.Wednesday,
		"Thu": time.Thursday, "Fri": time.Friday, "Sat": time.Saturday,
	}
)

// freezeLocation resolves a window's zone: an IANA name, or UTC. "Local" is
// the zone of whatever process reads it, never a declaration.
func freezeLocation(tz string) (*time.Location, error) {
	if len(tz) > 64 || !freezeZoneRE.MatchString(tz) {
		return nil, fmt.Errorf("timezone %q is not an IANA time zone, like \"America/New_York\" or \"UTC\"", tz)
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, fmt.Errorf("timezone %q is not a known IANA time zone, like \"America/New_York\" or \"UTC\"", tz)
	}
	return loc, nil
}

// parseFreezeTime reads YYYY-MM-DD (00:00) or YYYY-MM-DDTHH:MM in loc.
func parseFreezeTime(v string, loc *time.Location) (time.Time, error) {
	if !freezeTimeRE.MatchString(v) {
		return time.Time{}, fmt.Errorf("%q is not YYYY-MM-DD or YYYY-MM-DDTHH:MM", v)
	}
	layout := "2006-01-02"
	if len(v) > len(layout) {
		layout = "2006-01-02T15:04"
	}
	t, err := time.ParseInLocation(layout, v, loc)
	if err != nil {
		return time.Time{}, fmt.Errorf("%q is not a calendar date: %v", v, err)
	}
	return t, nil
}

// parseWeekly reads "Fri 15:00".
func parseWeekly(v string) (time.Weekday, int, int, error) {
	m := freezeWeeklyRE.FindStringSubmatch(v)
	if m == nil {
		return 0, 0, 0, fmt.Errorf("%q is not a weekday and a time, like \"Fri 15:00\"", v)
	}
	var h, mins int
	_, _ = fmt.Sscanf(m[2]+" "+m[3], "%d %d", &h, &mins)
	return weekdays[m[1]], h, mins, nil
}

func (w ShapeFreezeWindow) validate() error {
	if !deliveryEnvRE.MatchString(w.Name) {
		return fmt.Errorf("window name %q must be lowercase letters, digits and -", w.Name)
	}
	if strings.TrimSpace(w.Reason) == "" {
		return fmt.Errorf("window %s has no reason: it is shown to whoever is refused", w.Name)
	}
	loc, err := freezeLocation(w.Timezone)
	if err != nil {
		return fmt.Errorf("window %s: %v", w.Name, err)
	}
	dated, weekly := w.Start != "" || w.End != "", w.WeeklyStart != "" || w.WeeklyEnd != ""
	switch {
	case dated == weekly, dated && (w.Start == "" || w.End == ""), weekly && (w.WeeklyStart == "" || w.WeeklyEnd == ""):
		return fmt.Errorf("window %s: declare either start + end (once) or weekly_start + weekly_end (every week)", w.Name)
	case weekly:
		for _, v := range []string{w.WeeklyStart, w.WeeklyEnd} {
			if _, _, _, err := parseWeekly(v); err != nil {
				return fmt.Errorf("window %s: %v", w.Name, err)
			}
		}
		if w.WeeklyStart == w.WeeklyEnd {
			return fmt.Errorf("window %s: weekly_start and weekly_end are both %q; a window has a length", w.Name, w.WeeklyStart)
		}
		return nil
	}
	s, err := parseFreezeTime(w.Start, loc)
	if err != nil {
		return fmt.Errorf("window %s: start %v", w.Name, err)
	}
	e, err := parseFreezeTime(w.End, loc)
	if err != nil {
		return fmt.Errorf("window %s: end %v", w.Name, err)
	}
	if !s.Before(e) {
		return fmt.Errorf("window %s: start %s is not before end %s", w.Name, w.Start, w.End)
	}
	if e.Sub(s) > MaxFreezeWindow {
		return fmt.Errorf("window %s is %s long, more than 31 days: a freeze with no end in sight is the PINNED reconcile policy, or split it into reviewed windows", w.Name, e.Sub(s).Round(time.Hour))
	}
	return nil
}

func (f ShapeFreeze) validate() error {
	if !f.Mode.Valid() {
		return fmt.Errorf("freeze mode %q (expected off, audit or enforce)", f.Mode)
	}
	switch f.Override {
	case FreezeOverrideReason, FreezeOverrideApproval, FreezeOverrideNone:
	default:
		return fmt.Errorf("freeze override %q (expected %s, %s or %s)", f.Override, FreezeOverrideReason, FreezeOverrideApproval, FreezeOverrideNone)
	}
	names := map[string]bool{}
	for _, w := range f.Windows {
		if err := w.validate(); err != nil {
			return fmt.Errorf("freeze %v", err)
		}
		if names[w.Name] {
			return fmt.Errorf("freeze names window %q twice", w.Name)
		}
		names[w.Name] = true
	}
	return nil
}

// Soak is the declared min_soak, 0 when there is none (or it does not
// parse: validate refuses that).
func (g ShapeHealthGate) Soak() time.Duration {
	d, _ := time.ParseDuration(g.MinSoak)
	return d
}

// RequiresRan reports whether the gate asks only that the release ran in
// each env of After, not that it was proved healthy there.
func (g ShapeHealthGate) RequiresRan() bool {
	return g.Require == HealthGateRequireRan
}

// RequiresTraffic reports whether the gate asks that the release passed on
// real requests in each env of After.
func (g ShapeHealthGate) RequiresTraffic() bool {
	return g.Require == HealthGateRequireTraffic
}

// usesSoakRules reports whether the gate declares min_soak or require = "ran":
// what a control plane judges under [CapabilityEnforcesPromotionSoak].
func (g ShapeHealthGate) usesSoakRules() bool {
	return g.MinSoak != "" || g.RequiresRan()
}

// RequesterCountsToward reports whether the requester's own authorization
// counts toward Required: the default, unless requester_counts = False.
func (a ShapeApprovals) RequesterCountsToward() bool {
	return a.RequesterCounts == nil || *a.RequesterCounts
}

// Expiry is how long a pending request stays open.
func (a ShapeApprovals) Expiry() time.Duration {
	v := a.Expires
	if v == "" {
		v = DefaultApprovalExpiry
	}
	d, _ := time.ParseDuration(v)
	return d
}

// QuorumBeyondRequester reports whether the rule, enforced, needs someone
// other than the requester: more than one person, or the requester not
// counting.
func (a ShapeApprovals) QuorumBeyondRequester() bool {
	return a.Mode == DeliveryEnforce && (a.Required > 1 || !a.RequesterCountsToward())
}

// UsesRules reports whether a declares any rule beyond required and
// approvers: the part only a control plane that collects approvals can
// judge ([BundleFeatureApprovalRules], [CapabilityEnforcesApprovals]).
func (a ShapeApprovals) UsesRules() bool {
	return len(a.ApproverRoles) > 0 || !a.RequesterCountsToward() ||
		(a.Expires != "" && a.Expires != DefaultApprovalExpiry) || a.ExemptRollback
}

// canonical sorts the lists and drops each rule at its default, so a policy
// that spells a default out hashes as one that does not.
func (a ShapeApprovals) canonical() ShapeApprovals {
	out := a
	out.Approvers = sortedNonNil(a.Approvers)
	out.ApproverRoles = sortedOrNil(a.ApproverRoles)
	if a.RequesterCountsToward() {
		out.RequesterCounts = nil
	} else {
		f := false
		out.RequesterCounts = &f
	}
	if a.Expires == DefaultApprovalExpiry {
		out.Expires = ""
	}
	return out
}

// withoutRules is a without anything [ShapeApprovals.UsesRules] reports: what
// a reader predating the rules decodes.
func (a ShapeApprovals) withoutRules() ShapeApprovals {
	a.ApproverRoles, a.RequesterCounts, a.Expires, a.ExemptRollback = nil, nil, "", false
	return a
}

// boundedDuration parses a declared duration that must be positive and at
// most max.
func boundedDuration(v string, max time.Duration) error {
	d, err := time.ParseDuration(v)
	switch {
	case err != nil:
		return fmt.Errorf("%q is not a duration (30m, 1h, 24h)", v)
	case d <= 0:
		return fmt.Errorf("%q is not positive", v)
	case d > max:
		return fmt.Errorf("%q is longer than %s", v, strings.TrimSuffix(max.String(), "0m0s"))
	}
	return nil
}

// validateDeliveryControls holds the controls of this file to the rules
// forge.Freeze, forge.HealthGate and forge.Approvals check in kcl/schema.k,
// plus the ones KCL cannot: that a zone exists (the zone database is here),
// and the bounds of each duration and window.
func (p ShapeDeliveryPolicy) validateDeliveryControls() error {
	if g := p.HealthGate; g != nil {
		switch g.Require {
		case "", HealthGateRequireHealthy, HealthGateRequireRan, HealthGateRequireTraffic:
		default:
			return fmt.Errorf("health_gate require %q (expected %s, %s or %s)", g.Require, HealthGateRequireHealthy, HealthGateRequireRan, HealthGateRequireTraffic)
		}
		if g.MinSoak != "" {
			if err := boundedDuration(g.MinSoak, MaxPromotionSoak); err != nil {
				return fmt.Errorf("health_gate min_soak %v", err)
			}
		}
		if (g.usesSoakRules() || g.RequiresTraffic()) && len(g.After) == 0 {
			return errors.New("health_gate declares min_soak or require but no env in after: the soak and the proof are measured in the envs this one follows")
		}
	}
	a := p.Approvals
	if err := a.validateRules(); err != nil {
		return err
	}
	if f := p.Freeze; f != nil {
		if err := f.validate(); err != nil {
			return err
		}
		if f.Override == FreezeOverrideApproval && !a.QuorumBeyondRequester() {
			return errors.New("freeze override \"approval\" needs approvals that enforce a quorum beyond the requester: otherwise it asks nobody but the person overriding")
		}
	}
	if b := p.ErrorBudget; b != nil {
		if err := b.validate(); err != nil {
			return err
		}
	}
	return nil
}

// validateRules holds the approvals rules beyond a head count
// (approver_roles, requester_counts, expires) to forge.Approvals' checks.
// Shared by the delivery policy and admin actions.
func (a ShapeApprovals) validateRules() error {
	for i, r := range a.ApproverRoles {
		if r != ApprovalRoleOwner && r != ApprovalRoleAdmin {
			return fmt.Errorf("approvals approver_roles names %q (expected %s or %s)", r, ApprovalRoleOwner, ApprovalRoleAdmin)
		}
		if slices.Contains(a.ApproverRoles[:i], r) {
			return fmt.Errorf("approvals approver_roles names %q twice", r)
		}
	}
	if !a.RequesterCountsToward() && len(a.Approvers) == 0 && len(a.ApproverRoles) == 0 {
		return errors.New("approvals requester_counts is false but declares no approvers or approver_roles: nobody could approve")
	}
	if a.Expires != "" {
		if err := boundedDuration(a.Expires, MaxApprovalExpiry); err != nil {
			return fmt.Errorf("approvals expires %v", err)
		}
	}
	return nil
}

// ValidateDeliveryControls is the part of the policy's rules KCL cannot hold
// (that a freeze window's zone exists, and the bounds of every window and
// duration), run where a render is read so an env that declares a bad one is
// refused at render rather than at its first cut.
func (p *ShapeDeliveryPolicy) ValidateDeliveryControls() error {
	if p == nil {
		return nil
	}
	if err := p.canonical().validateDeliveryControls(); err != nil {
		return fmt.Errorf("%w: delivery_policy: %v", ErrInvalid, err)
	}
	return nil
}

// limitDeliveryControls is p without the controls of this file the reader
// does not decode; nil when all that differed from the default was those. A
// copy: p is not modified. Reached for an enforcing control (or any approvals
// rule) only by a caller that skipped [BundleReader.CheckDeliveryControls]:
// every producer refuses those first.
func (r *BundleReader) limitDeliveryControls(p *ShapeDeliveryPolicy) *ShapeDeliveryPolicy {
	pol := *p
	changed := false
	if !r.Supports(BundleFeatureDeployFreeze) && pol.Freeze != nil {
		pol.Freeze, changed = nil, true
	}
	// require = "traffic" is never removed: CheckHealthGateTraffic refuses
	// the reader first, and one that skipped it fails on the value.
	if h := pol.HealthGate; !r.Supports(BundleFeaturePromotionSoak) && h != nil && (h.MinSoak != "" || (h.Require != "" && !h.RequiresTraffic())) {
		g := *h
		g.MinSoak = ""
		if !g.RequiresTraffic() {
			g.Require = ""
		}
		pol.HealthGate, changed = &g, true
	}
	if !r.Supports(BundleFeatureApprovalRules) && !reflect.DeepEqual(pol.Approvals, pol.Approvals.withoutRules()) {
		pol.Approvals, changed = pol.Approvals.withoutRules(), true
	}
	// An error budget is judged from the shape's SLOs, so a reader sent one
	// without the other would read a budget over nothing.
	if (!r.Supports(BundleFeatureErrorBudget) || !r.Supports(BundleFeatureSlos)) && pol.ErrorBudget != nil {
		pol.ErrorBudget, changed = nil, true
	}
	if !changed {
		return p
	}
	if pol.IsDefault() {
		return nil
	}
	return &pol
}

// CheckHealthGateTraffic refuses a health gate with require = "traffic" to a
// reader that does not advertise [CapabilityEnforcesHealthGateTraffic], in
// every mode: a control plane that does not know the value cannot read the
// gate, and a gate sent without it is not the one the env declared. The
// refusal is marked [ErrRefusedUnlessRollback]: it stops a new release, and a
// rollback goes on with no declaration sent. The nil reader passes: forge
// judges its own machine ledger.
func (r *BundleReader) CheckHealthGateTraffic(s Shape) error {
	p := s.DeliveryPolicy
	if p == nil || p.HealthGate == nil || !p.HealthGate.RequiresTraffic() || r.Supports(CapabilityEnforcesHealthGateTraffic) {
		return nil
	}
	return RefuseUnlessRollback(fmt.Errorf("this env declares delivery_policy.health_gate.require = %q, and this control plane does not judge it "+
		"(it does not advertise %q). Use a control plane that does, or remove require from the gate",
		HealthGateRequireTraffic, CapabilityEnforcesHealthGateTraffic))
}

// CheckDeliveryControls refuses a shape whose delivery policy declares a
// control of this file that the reader would not judge:
//
//   - an ENFORCING freeze, or an enforcing health gate with min_soak or
//     require = "ran", to a reader that does not decode it and advertise
//     [CapabilityEnforcesDeployFreeze] / [CapabilityEnforcesPromotionSoak]:
//     it would admit every promotion the control refuses. In audit it is
//     sent to a reader that decodes it, and stripped for one that does not.
//   - a health gate with require = "traffic", as
//     [BundleReader.CheckHealthGateTraffic] does.
//   - any approvals rule ([ShapeApprovals.UsesRules]) to a reader that does
//     not decode [BundleFeatureApprovalRules] (stripping it could leave a
//     rule naming nobody), and an ENFORCING one to a reader that does not
//     advertise [CapabilityEnforcesApprovals].
//
// No policy, and the nil reader (this forge's own machine ledger, whose
// render refuses what it cannot judge), always pass. Callers run it before
// anything is written, and before [BundleReader.LimitShape] could strip a
// control.
func (r *BundleReader) CheckDeliveryControls(s Shape) error {
	p := s.DeliveryPolicy
	if p == nil || r == nil {
		return nil
	}
	if err := r.CheckHealthGateTraffic(s); err != nil {
		return err
	}
	judges := func(feature, capability string) bool { return r.Supports(feature) && r.Supports(capability) }
	var unjudged, capabilities []string
	if f := p.Freeze; f != nil && f.Mode == DeliveryEnforce && !judges(BundleFeatureDeployFreeze, CapabilityEnforcesDeployFreeze) {
		unjudged, capabilities = append(unjudged, "delivery_policy.freeze"), append(capabilities, CapabilityEnforcesDeployFreeze)
	}
	if g := p.HealthGate; g != nil && g.Mode == DeliveryEnforce && g.usesSoakRules() && !judges(BundleFeaturePromotionSoak, CapabilityEnforcesPromotionSoak) {
		unjudged, capabilities = append(unjudged, "delivery_policy.health_gate's min_soak / require"), append(capabilities, CapabilityEnforcesPromotionSoak)
	}
	if a := p.Approvals; a.UsesRules() {
		switch {
		case !r.Supports(BundleFeatureApprovalRules):
			return RefuseUnlessRollback(fmt.Errorf("this env declares delivery_policy.approvals rules (approver_roles, requester_counts, expires or exempt_rollback), "+
				"and this control plane does not read them (it does not advertise %q). Upgrade the control plane, or remove them", BundleFeatureApprovalRules))
		case a.Mode == DeliveryEnforce && !r.Supports(CapabilityEnforcesApprovals):
			unjudged, capabilities = append(unjudged, "delivery_policy.approvals"), append(capabilities, CapabilityEnforcesApprovals)
		}
	}
	if len(unjudged) == 0 {
		return nil
	}
	return RefuseUnlessRollback(fmt.Errorf("this env enforces %s, which this control plane does not judge (it does not advertise %q), "+
		"so a promotion the policy refuses would be admitted. Set the mode to \"audit\" until the control plane is upgraded, or remove the declaration",
		strings.Join(unjudged, " and "), capabilities))
}
