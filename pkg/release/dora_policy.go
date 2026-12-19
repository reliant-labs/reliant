package release

// DORA's definitions per env (forge.DoraPolicy, kcl/dora.k): what counts as a
// failed change and what restores service, and a workload's test lanes
// (forge.TestLane). Neither refuses anything. They say how the env's
// promotions, and a lane's runs, are COUNTED, so a reader that does not
// decode them is sent the shape without them and counts by its own default:
// stripped, never refused.

import (
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/reliant-labs/forge/pkg/testreport"
)

// The failure signals of [ShapeDoraPolicy.CountAsFailure], besides
// [DoraAlertPrefix]<RuleName>.
const (
	// DoraFailureRollback: a promotion back to a release the env ran before.
	DoraFailureRollback = "rollback"
	// DoraFailureObsCheckRegressed: the release's release-health verdict
	// (`forge obs check`) is FAIL.
	DoraFailureObsCheckRegressed = "obs_check_regressed"
	// DoraFailureIssueRegressed: the release regressed a resolved issue.
	DoraFailureIssueRegressed = "issue_regressed"
	// DoraFailureIssueNewCritical: a new critical issue first seen in the
	// release.
	DoraFailureIssueNewCritical = "issue_new_critical"
)

// The restore sources of [ShapeDoraPolicy.RestoreSources], besides
// [DoraAlertPrefix]<RuleName>.
const (
	// DoraRestoreReleaseLedger: a failed change until the promotion that
	// replaced it.
	DoraRestoreReleaseLedger = "release_ledger"
)

// DoraAlertPrefix names an alert rule as a failure signal or a restore source:
// "alert:CheckoutErrors". The rule is the env's own (forge.AlertRule.alert)
// or a platform alert ("alert:DeployFailed").
const DoraAlertPrefix = "alert:"

// DoraFailureSignals is every failure signal but the alert form, in the
// order kcl/dora.k's DORA_FAILURE_SIGNALS lists them.
var DoraFailureSignals = []string{DoraFailureRollback, DoraFailureObsCheckRegressed, DoraFailureIssueRegressed, DoraFailureIssueNewCritical}

// DefaultDoraFailureWindow is forge.DoraPolicy.failure_window's default.
// With the other defaults it is today's definition: a rollback within 24h,
// restored by the replacing promotion or the DeployFailed alert.
const DefaultDoraFailureWindow = "24h"

// MaxDoraFailureWindow bounds DoraPolicy.failure_window: a failure later than
// a week is a later change's.
const MaxDoraFailureWindow = 168 * time.Hour

var (
	defaultDoraCountAsFailure = []string{DoraFailureRollback}
	defaultDoraRestoreSources = []string{DoraAlertPrefix + "DeployFailed", DoraRestoreReleaseLedger}
	// doraAlertRE is AlertRule.alert's rule after the prefix.
	doraAlertRE = regexp.MustCompile(`^alert:[a-zA-Z_][a-zA-Z0-9_]*$`)
)

// ShapeDoraPolicy is forge.DoraPolicy: what counts as a failed change in this
// env's delivery figures, and what restores service. A deployment is a failed
// change when a signal of CountAsFailure follows it within FailureWindow (a
// Go duration). ExcludeFromDora keeps the env out of blended figures.
//
// Nil on [ShapeDeliveryPolicy] is the default ([DefaultDoraPolicy]): a
// policy that declares none, or only the defaults, encodes as it did before
// the field. Every field is encoded otherwise: the policy is a key of its
// own ([BundleFeatureDoraPolicy]), so nothing older ever reads it. Read it
// with [ShapeDeliveryPolicy.DoraResolved].
type ShapeDoraPolicy struct {
	CountAsFailure  []string `json:"count_as_failure"`
	FailureWindow   string   `json:"failure_window"`
	RestoreSources  []string `json:"restore_sources"`
	ExcludeFromDora bool     `json:"exclude_from_dora"`
}

// DefaultDoraPolicy is forge.DoraPolicy's defaults, canonical.
func DefaultDoraPolicy() ShapeDoraPolicy {
	return ShapeDoraPolicy{
		CountAsFailure: slices.Clone(defaultDoraCountAsFailure),
		FailureWindow:  DefaultDoraFailureWindow,
		RestoreSources: slices.Clone(defaultDoraRestoreSources),
	}
}

// DoraResolved is the DORA policy in force for the env: the declared one,
// else [DefaultDoraPolicy]. Nil p is an env with every control default.
func (p *ShapeDeliveryPolicy) DoraResolved() ShapeDoraPolicy {
	if p == nil || p.Dora == nil {
		return DefaultDoraPolicy()
	}
	return p.Dora.canonicalValue()
}

// CountsAsFailure reports whether signal (a failure signal, or
// "alert:<RuleName>") makes a deployment a failed change under d.
func (d ShapeDoraPolicy) CountsAsFailure(signal string) bool {
	return slices.Contains(d.CountAsFailure, signal)
}

// FailureWindowDuration is FailureWindow parsed; the default for an empty or
// unparseable one (validate refuses those before a shape is recorded).
func (d ShapeDoraPolicy) FailureWindowDuration() time.Duration {
	if w, err := time.ParseDuration(d.FailureWindow); err == nil && w > 0 {
		return w
	}
	w, _ := time.ParseDuration(DefaultDoraFailureWindow)
	return w
}

// canonicalValue sorts the two sets.
func (d ShapeDoraPolicy) canonicalValue() ShapeDoraPolicy {
	out := d
	out.CountAsFailure = sortedNonNil(d.CountAsFailure)
	out.RestoreSources = sortedNonNil(d.RestoreSources)
	return out
}

// canonical is d sorted; nil when it is the default, which is its absence.
func (d *ShapeDoraPolicy) canonical() *ShapeDoraPolicy {
	out := d.canonicalValue()
	if slices.Equal(out.CountAsFailure, defaultDoraCountAsFailure) && out.FailureWindow == DefaultDoraFailureWindow &&
		slices.Equal(out.RestoreSources, defaultDoraRestoreSources) && !out.ExcludeFromDora {
		return nil
	}
	return &out
}

// validate holds d to forge.DoraPolicy's checks in kcl/dora.k.
func (d ShapeDoraPolicy) validate() error {
	if len(d.CountAsFailure) == 0 {
		return fmt.Errorf("dora count_as_failure is empty: name at least one signal")
	}
	for i, s := range d.CountAsFailure {
		if !slices.Contains(DoraFailureSignals, s) && !doraAlertRE.MatchString(s) {
			return fmt.Errorf("dora count_as_failure names %q (expected one of %v or alert:<RuleName>)", s, DoraFailureSignals)
		}
		if slices.Contains(d.CountAsFailure[:i], s) {
			return fmt.Errorf("dora count_as_failure names %q twice", s)
		}
	}
	if err := boundedDuration(d.FailureWindow, MaxDoraFailureWindow); err != nil {
		return fmt.Errorf("dora failure_window %v", err)
	}
	if len(d.RestoreSources) == 0 {
		return fmt.Errorf("dora restore_sources is empty: name at least one")
	}
	for i, s := range d.RestoreSources {
		if s != DoraRestoreReleaseLedger && !doraAlertRE.MatchString(s) {
			return fmt.Errorf("dora restore_sources names %q (expected %s or alert:<RuleName>)", s, DoraRestoreReleaseLedger)
		}
		if slices.Contains(d.RestoreSources[:i], s) {
			return fmt.Errorf("dora restore_sources names %q twice", s)
		}
	}
	return nil
}

// ShapeTestLane is forge.TestLane: a test lane whose runs cover a workload's
// code, by the name its runs are captured under (`forge test capture --lane`).
// Required says a release of the workload is expected to carry a passing run
// of it: a reader flags one without, and refuses nothing.
type ShapeTestLane struct {
	Name     string `json:"name"`
	Required bool   `json:"required,omitempty"`
}

// canonicalTestLanes sorts lanes by name; nil when there are none, so a
// workload that declares none encodes as it did before the field.
func canonicalTestLanes(lanes []ShapeTestLane) []ShapeTestLane {
	if len(lanes) == 0 {
		return nil
	}
	out := slices.Clone(lanes)
	slices.SortFunc(out, func(a, b ShapeTestLane) int {
		switch {
		case a.Name < b.Name:
			return -1
		case a.Name > b.Name:
			return 1
		}
		return 0
	})
	return out
}

// validateTestLanes holds a workload's lanes to forge.TestLane's checks.
func validateTestLanes(workload string, lanes []ShapeTestLane) error {
	for i, l := range lanes {
		if err := testreport.ValidateLaneName(l.Name); err != nil {
			return fmt.Errorf("%w: shape workload %q test lane: %v", ErrInvalid, workload, err)
		}
		if slices.ContainsFunc(lanes[:i], func(o ShapeTestLane) bool { return o.Name == l.Name }) {
			return fmt.Errorf("%w: shape workload %q names test lane %q twice", ErrInvalid, workload, l.Name)
		}
	}
	return nil
}

// limitDora is s without the DORA policy and the workloads' test lanes when
// the reader does not decode them; s unchanged (not copied) otherwise. They
// refuse nothing, so stripping them only leaves the reader counting by its
// default.
func (r *BundleReader) limitDora(s Shape) Shape {
	if !r.Supports(BundleFeatureDoraPolicy) && s.DeliveryPolicy != nil && s.DeliveryPolicy.Dora != nil {
		pol := *s.DeliveryPolicy
		pol.Dora = nil
		if pol.IsDefault() {
			s.DeliveryPolicy = nil // all that differed from the default was the DORA policy
		} else {
			s.DeliveryPolicy = &pol
		}
	}
	if !r.Supports(BundleFeatureWorkloadTestLanes) && slices.ContainsFunc(s.Workloads, func(w ShapeWorkload) bool { return w.TestLanes != nil }) {
		ws := slices.Clone(s.Workloads)
		for i := range ws {
			ws[i].TestLanes = nil
		}
		s.Workloads = ws
	}
	return s
}
