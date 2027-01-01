// Package releasehealth is the rule that judges a release: given the stats of
// the window before a promotion and the window after it, plus the issues,
// alerts and workload restarts the release opened, it produces findings and a
// verdict (PASS, FAIL or INCONCLUSIVE).
//
// It is pure: no I/O, no clock, no control-plane or ClickHouse types. Callers
// fetch the facts, this package decides.
//
// ONE DEFINITION, THREE CALLERS. `forge obs check` runs these functions over
// the local ClickStack's numbers; on a hosted env it renders the control
// plane's GetReleaseHealth answer into the same [Report] and re-judges it with
// [Rejudge]. The control plane's own implementation (control-plane phase C4)
// is meant to import this package from forge rather than re-derive the rule,
// so every function and type a server needs is exported on purpose: [Plan]
// (the windows), [Resolve] (effective thresholds and where each came from),
// [Evaluate] (findings and verdict) and [Rejudge] (a different fail-on set).
// Keep them exported.
//
// THE RULE (DESIGN §6.1).
//
//   - Windows: before = [P-w, P), after = [P, P+w). Each stops at the
//     neighbouring promotion; the after window also stops at now.
//   - A service is judged on the comparative findings (error_rate, latency,
//     browser_*) only when BOTH windows have at least min_requests requests
//     (page views, for browser figures): a thinner before window is no
//     baseline. One with enough after but too few before is named in
//     not_evaluated (baseline.go). The other findings need no baseline.
//   - Signals (signals.go): a service's requests are its own server spans;
//     Combine can stand ingress figures in for a service that sent none, but
//     no caller passes them yet, so a service with no spans is not judged on
//     its requests; a frontend's browser telemetry is judged beside spans
//     (browser_* findings), or alone.
//   - Runs (runs.go): an env whose workloads are all crons and jobs serves
//     no requests, so it is judged by its runs in the after window
//     (WithRuns): a failed run is a job_run_failed finding that fails the
//     release, a succeeded one proves it, and none is INCONCLUSIVE
//     (no_runs).
//   - Health checks (health.go): given the env's rollout, restart and uptime
//     evidence (Input.Health), a service with too little traffic to compare
//     is judged by it, and the report says so (judged_by). Traffic that
//     disappeared is never a pass. Without evidence nothing changes.
//   - Findings: error_rate, latency, new_issue, regressed_issue, alert_firing,
//     workload_restarts, browser_errors, browser_failed_requests,
//     browser_page_load, probe_failed, probe_latency, changed_op_errors,
//     changed_op_latency, seo_regressed, a11y_regressed. A finding's policy is "fail" when its code is in
//     fail_on, "warn" otherwise.
//   - error_rate (error_rate.go): with per-endpoint figures, the rise is the
//     after-window request-weighted mean of each endpoint's rise over its
//     own baseline (its before window, or the longer baseline_window when
//     that held fewer than min_requests), so an endpoint the before window
//     happened to miss does not read as new errors; and it fires only with
//     error_rate_min_errors errors in the after window.
//   - Changed ops (changed_ops.go): each op the release's commit range
//     changed (Input.Ops, chosen by the caller) is judged on its own figures
//     once it has changed_op_min_calls calls in BOTH windows; a thinner op
//     is named in not_evaluated, never a finding. changed_op_errors: its
//     error rate rose by more than changed_op_max_error_rate_increase, with
//     changed_op_min_errors errors after the promotion. changed_op_latency:
//     its p95 grew by more than changed_op_max_p95_ratio over a before p95
//     above 0. Each names the newest commit that changed the op. Both warn
//     unless fail_on lists them. When the subject names a release, an op is
//     judged only on after figures of that release's service.version
//     (OpHealth.AfterVersion) against before figures of one other version
//     (OpHealth.BeforeVersion, the caller's baseline); one without either is
//     named in not_evaluated.
//     Being the release's own calls, they are attributed whatever their
//     service's version share. They never prove a release good: a PASS
//     still rests on the services.
//   - Site audits (site_audit.go): a static frontend's audit of the
//     release (Input.SiteAudits) against the same env's audit of the
//     previous release. seo_regressed: its SEO score, site-wide or on a
//     route, dropped by more than seo_max_score_drop points, or a new
//     error-severity SEO finding appeared; a11y_regressed: the same for
//     accessibility (a11y_max_score_drop, a new critical axe violation).
//     Both warn unless fail_on lists them. No previous audit is no finding;
//     an audit that has not finished is named in not_evaluated (site_audit)
//     and never changes the verdict on its own.
//   - Issues count when they were first seen (new) or regressed in the after
//     window [P, after.To), with enough after-window events: new_issue_min_events for
//     a new issue, regressed_issue_min_events (unset: the same) for a
//     regressed one. The platform's NewIssue and IssueRegressed alerts are
//     judged as their issue, not as alert_firing findings, unless critical
//     (issue_alerts.go).
//   - Alerts count when they opened in the after window [P, after.To); a
//     critical one (label severity=critical) fails the release whatever
//     fail_on says. One that opened after the window is not the release's.
//     One that also fired alert_baseline_min_firings times in the
//     baseline_window before P was flapping before the release: a warn
//     finding, listed in baseline_alerts, unless critical
//     (alert_baseline.go).
//   - Verdict: FAIL when any finding's policy is fail; else INCONCLUSIVE when
//     the after window has not finished, no service can be compared (each is
//     below min_requests in the after window or in the before window), or a
//     critical alert that opened before the promotion is
//     still firing (the release was promoted into it, so nothing proves it
//     good); else PASS. A clear failure is a failure even while the window is
//     still open.
//   - Attribution (attribution.go): P is when the release went live, which a
//     retried promotion reaches after its first promoted_at ([LiveAt]); a
//     finding the after window cannot pin on the judged release (its version
//     served too little of the traffic, the issue's events are all another
//     version's) never fails it, and a window that is not the live release's
//     is INCONCLUSIVE.
package releasehealth

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// Verdict is the outcome of a release-health check.
type Verdict string

const (
	// Pass means nothing that fails the release was found, and enough traffic
	// was seen to say so.
	Pass Verdict = "PASS"
	// Fail means a finding whose policy is fail fired.
	Fail Verdict = "FAIL"
	// Inconclusive means not proven good and not proven bad.
	Inconclusive Verdict = "INCONCLUSIVE"
)

// Finding policies.
const (
	PolicyFail = "fail"
	PolicyWarn = "warn"
)

// Where an effective threshold came from.
const (
	SourceReleaseShape = "release_shape"
	SourceDefault      = "default"
	SourceRequest      = "request"
)

// Threshold names, as they appear in a response and in --threshold.
const (
	ThresholdWindow               = "window"
	ThresholdMinRequests          = "min_requests"
	ThresholdMaxErrorRateIncrease = "max_error_rate_increase"
	ThresholdMaxP95Ratio          = "max_p95_ratio"
	ThresholdNewIssueMinEvents    = "new_issue_min_events"
	// ThresholdRegressedIssueMinEvents follows new_issue_min_events unless
	// the env's policy or the request sets it.
	ThresholdRegressedIssueMinEvents = "regressed_issue_min_events"
	// ThresholdErrorRateMinErrors is the after-window errors a service needs
	// before error_rate can fire (error_rate.go).
	ThresholdErrorRateMinErrors = "error_rate_min_errors"
	// ThresholdBaselineWindow is the stretch before the promotion an
	// endpoint with a thin before window is compared against (error_rate.go).
	ThresholdBaselineWindow = "baseline_window"
	// ThresholdAlertBaselineMinFirings is how often an alert must have fired
	// in the baseline window for its opening after the promotion not to fail
	// the release; 0 counts every alert (alert_baseline.go).
	ThresholdAlertBaselineMinFirings = "alert_baseline_min_firings"
	ThresholdFailOn                  = "fail_on"
	ThresholdRequireBaseline         = "require_baseline"
	// The changed-op thresholds (changed_ops.go): the calls an op needs in
	// both windows to be compared, the error-rate rise and the after-window
	// errors changed_op_errors needs, and the p95 ratio changed_op_latency
	// needs. No release shape carries them yet: each is the default or the
	// request's.
	ThresholdChangedOpMinCalls             = "changed_op_min_calls"
	ThresholdChangedOpMaxErrorRateIncrease = "changed_op_max_error_rate_increase"
	ThresholdChangedOpMinErrors            = "changed_op_min_errors"
	ThresholdChangedOpMaxP95Ratio          = "changed_op_max_p95_ratio"
	// The site-audit thresholds (site_audit.go): the points a static
	// frontend's SEO or accessibility score may drop against the previous
	// release's audit. The env's policy sets them (release_health); they are
	// not --threshold overrides: a site audit is judged by the control
	// plane, from the shape.
	ThresholdSEOMaxScoreDrop  = "seo_max_score_drop"
	ThresholdA11yMaxScoreDrop = "a11y_max_score_drop"
)

// ErrInvalid marks a request the rule refuses (an unknown threshold, a value
// out of range). A caller reports it as "we looked, and the request is wrong".
var ErrInvalid = errors.New("invalid release-health request")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// ── windows ─────────────────────────────────────────────────────────────

// Range is a half-open time range [From, To).
type Range struct{ From, To time.Time }

// Windows are the two windows a promotion is judged over.
type Windows struct {
	Before Range
	After  Range
	// AfterComplete is true once the after window can no longer grow: its
	// intended end (P+w, or the next promotion if that came first) is not in
	// the future.
	AfterComplete bool
}

// Plan computes the windows of the promotion at promotedAt. prev and next are
// the neighbouring promotions of the same env (nil when there is none): each
// window stops at its neighbour so a release is never blamed for the one
// before it or credited with the one after it. The after window also stops at
// now.
func Plan(promotedAt time.Time, window time.Duration, prev, next *time.Time, now time.Time) Windows {
	p := promotedAt.UTC()
	w := Windows{Before: Range{From: p.Add(-window), To: p}}
	if prev != nil && prev.After(w.Before.From) && prev.Before(p) {
		w.Before.From = prev.UTC()
	}
	end := p.Add(window)
	if next != nil && next.After(p) && next.Before(end) {
		end = next.UTC()
	}
	w.AfterComplete = !end.After(now)
	w.After = Range{From: p, To: end}
	if now.Before(end) {
		w.After.To = now.UTC()
	}
	return w
}

// ── thresholds ──────────────────────────────────────────────────────────

// Thresholds are the effective values a release is judged by.
type Thresholds struct {
	Window               time.Duration
	MinRequests          int
	MaxErrorRateIncrease float64
	MaxP95Ratio          float64
	NewIssueMinEvents    int
	// RegressedIssueMinEvents is the after-window events a regressed issue
	// needs before it is a finding; NewIssueMinEvents unless set.
	RegressedIssueMinEvents int
	// ErrorRateMinErrors is the after-window errors a service needs before
	// error_rate can fire; BaselineWindow the longer baseline of an endpoint
	// whose before window is thin (error_rate.go).
	ErrorRateMinErrors int
	BaselineWindow     time.Duration
	// AlertBaselineMinFirings is the firings in BaselineWindow before the
	// promotion that make an alert opened after it the env's noise, not the
	// release's: 0 counts every alert (alert_baseline.go).
	AlertBaselineMinFirings int
	FailOn                  []string
	// RequireBaseline is release.BaselineAny, BaselineEvery or BaselineNone
	// (baseline.go); empty reads as BaselineAny.
	RequireBaseline string
	// The changed-op thresholds (changed_ops.go); 0 reads as the default
	// (DefaultChangedOp*), which Resolve fills in.
	ChangedOpMinCalls             int
	ChangedOpMaxErrorRateIncrease float64
	ChangedOpMinErrors            int
	ChangedOpMaxP95Ratio          float64
	// SEOMaxScoreDrop and A11yMaxScoreDrop are the score points a site
	// audit may drop before seo_regressed or a11y_regressed fires
	// (site_audit.go); 0 fires on any drop. Resolve fills them from the
	// env's policy, else release.DefaultSiteAuditMaxScoreDrop.
	SEOMaxScoreDrop  int
	A11yMaxScoreDrop int
	// Skip are the findings not judged for one service, by service name
	// (release_health.services; service_skip.go): each service's codes
	// sorted, nil when the env declares none. Resolve fills it from the
	// env's policy; no request overrides it.
	Skip map[string][]string
	// Sources maps a threshold name to SourceReleaseShape, SourceDefault or
	// SourceRequest.
	Sources map[string]string
}

// Threshold is one effective threshold, tagged with where it came from.
type Threshold struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

// Options are what [Resolve] reads.
type Options struct {
	// Shape is the env's recorded policy; nil means every default.
	Shape *release.ShapeReleaseHealth
	// Window overrides the window when positive.
	Window time.Duration
	// FailOn overrides the fail-on set when non-nil.
	FailOn []string
	// Overrides are --threshold name=value pairs, by name.
	Overrides map[string]string
}

// OverrideNames are the thresholds a request may override by name.
var OverrideNames = []string{ThresholdMaxErrorRateIncrease, ThresholdMaxP95Ratio, ThresholdMinRequests, ThresholdNewIssueMinEvents, ThresholdRegressedIssueMinEvents, ThresholdRequireBaseline,
	ThresholdErrorRateMinErrors, ThresholdBaselineWindow, ThresholdAlertBaselineMinFirings,
	ThresholdChangedOpMinCalls, ThresholdChangedOpMaxErrorRateIncrease, ThresholdChangedOpMinErrors, ThresholdChangedOpMaxP95Ratio,
	ThresholdAIMinCalls, ThresholdAIMaxErrorRateIncrease, ThresholdAIMinErrors, ThresholdAIMaxP95Ratio, ThresholdAIToolMaxErrorRateIncrease,
	ThresholdInferenceMinRequests, ThresholdInferenceMaxTTFTP95Ratio, ThresholdInferenceMaxITLP95Ratio, ThresholdInferenceMaxE2EP95Ratio,
	ThresholdInferenceMaxErrorRateIncrease, ThresholdInferenceMinErrors, ThresholdInferenceMaxThroughputDrop, ThresholdInferenceMaxKVCacheUsage}

// ParseOverrides reads --threshold name=value pairs.
func ParseOverrides(pairs []string) (map[string]string, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(pairs))
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" || v == "" {
			return nil, invalid("--threshold %q: use name=value", p)
		}
		switch k {
		case ThresholdWindow:
			return nil, invalid("--threshold window: use --window")
		case ThresholdFailOn:
			return nil, invalid("--threshold fail_on: use --fail-on")
		}
		if !slices.Contains(OverrideNames, k) {
			return nil, invalid("--threshold %q is not a threshold; use one of %s", k, strings.Join(OverrideNames, ", "))
		}
		out[k] = v
	}
	return out, nil
}

// Resolve computes the effective thresholds: the env's recorded policy (or the
// defaults), then the request's overrides, each tagged with its source.
func Resolve(o Options) (Thresholds, error) {
	base := release.DefaultReleaseHealth()
	src := SourceDefault
	if o.Shape != nil {
		// quiet sets no threshold, and every render writes it: a policy that
		// states nothing else is still the defaults.
		unquiet := *o.Shape
		unquiet.Quiet = ""
		if !unquiet.IsDefault() {
			base, src = *o.Shape, SourceReleaseShape
		}
	}
	t := Thresholds{
		Window:               base.Window(),
		MinRequests:          base.MinRequests,
		MaxErrorRateIncrease: base.MaxErrorRateIncrease,
		MaxP95Ratio:          base.MaxP95Ratio,
		NewIssueMinEvents:    base.NewIssueMinEvents,
		ErrorRateMinErrors:   base.ErrorMinErrors(),
		BaselineWindow:       base.BaselineWindow(),
		FailOn:               normalizeCodes(base.FailOn),
		RequireBaseline:      base.Baseline(),
		// alert_baseline_min_firings: 0 is a value (count every alert), so
		// the policy's own accessor fills the default.
		AlertBaselineMinFirings: base.AlertBaselineFirings(),
		// No release shape carries the changed-op thresholds: whatever the
		// env's policy, they are the defaults until a request overrides one.
		ChangedOpMinCalls:             DefaultChangedOpMinCalls,
		ChangedOpMaxErrorRateIncrease: DefaultChangedOpMaxErrorRateIncrease,
		ChangedOpMinErrors:            DefaultChangedOpMinErrors,
		ChangedOpMaxP95Ratio:          DefaultChangedOpMaxP95Ratio,
		SEOMaxScoreDrop:               base.SEOScoreDrop(),
		A11yMaxScoreDrop:              base.A11yScoreDrop(),
		Skip:                          skipsOfShape(base),
		Sources: map[string]string{
			ThresholdWindow: src, ThresholdMinRequests: src, ThresholdMaxErrorRateIncrease: src,
			ThresholdMaxP95Ratio: src, ThresholdNewIssueMinEvents: src, ThresholdFailOn: src,
			ThresholdRequireBaseline: src, ThresholdErrorRateMinErrors: src, ThresholdBaselineWindow: src,
			ThresholdAlertBaselineMinFirings: src, ThresholdSEOMaxScoreDrop: src, ThresholdA11yMaxScoreDrop: src,
		},
	}
	if t.Skip != nil {
		t.Sources[ThresholdSkip] = src
	}
	for _, n := range ChangedOpThresholds {
		t.Sources[n] = SourceDefault
	}
	// regressed_issue_min_events follows new_issue_min_events (after any
	// override of it) unless the policy or the request sets it.
	regressedSet := base.RegressedIssueMinEvents != 0
	if regressedSet {
		t.RegressedIssueMinEvents, t.Sources[ThresholdRegressedIssueMinEvents] = base.RegressedIssueMinEvents, src
	}
	if o.Window > 0 {
		t.Window, t.Sources[ThresholdWindow] = o.Window, SourceRequest
	}
	if o.FailOn != nil {
		t.FailOn, t.Sources[ThresholdFailOn] = normalizeCodes(o.FailOn), SourceRequest
	}
	for k, v := range o.Overrides {
		var err error
		if slices.Contains(AIThresholds, k) {
			// Judged by WithAI, which lists them: checked here, so a bad
			// value is refused before anything is read.
			if !ValidAIThreshold(k, v) {
				return Thresholds{}, invalid("threshold %s=%q is out of range (counts at least 1, increases in (0, 1], ratios above 1)", k, v)
			}
			continue
		}
		if slices.Contains(InferenceThresholds, k) {
			// Judged by WithInference, likewise.
			if !ValidInferenceThreshold(k, v) {
				return Thresholds{}, invalid("threshold %s=%q is out of range (counts at least 1, ratios above 1, the error-rate increase and kv-cache usage in (0, 1], the throughput drop in (0, 1))", k, v)
			}
			continue
		}
		switch k {
		case ThresholdMinRequests:
			t.MinRequests, err = strconv.Atoi(v)
		case ThresholdNewIssueMinEvents:
			t.NewIssueMinEvents, err = strconv.Atoi(v)
		case ThresholdRegressedIssueMinEvents:
			t.RegressedIssueMinEvents, err = strconv.Atoi(v)
			regressedSet = true
		case ThresholdErrorRateMinErrors:
			t.ErrorRateMinErrors, err = strconv.Atoi(v)
		case ThresholdAlertBaselineMinFirings:
			t.AlertBaselineMinFirings, err = strconv.Atoi(v)
		case ThresholdBaselineWindow:
			if t.BaselineWindow, err = time.ParseDuration(v); err != nil {
				return Thresholds{}, invalid("threshold baseline_window=%q is not a duration (24h)", v)
			}
		case ThresholdMaxErrorRateIncrease:
			t.MaxErrorRateIncrease, err = strconv.ParseFloat(v, 64)
		case ThresholdMaxP95Ratio:
			t.MaxP95Ratio, err = strconv.ParseFloat(v, 64)
		case ThresholdChangedOpMinCalls:
			t.ChangedOpMinCalls, err = strconv.Atoi(v)
		case ThresholdChangedOpMinErrors:
			t.ChangedOpMinErrors, err = strconv.Atoi(v)
		case ThresholdChangedOpMaxErrorRateIncrease:
			t.ChangedOpMaxErrorRateIncrease, err = strconv.ParseFloat(v, 64)
		case ThresholdChangedOpMaxP95Ratio:
			t.ChangedOpMaxP95Ratio, err = strconv.ParseFloat(v, 64)
		case ThresholdRequireBaseline:
			if !slices.Contains(release.BaselinePolicies, v) {
				return Thresholds{}, invalid("threshold require_baseline=%q: use one of %s", v, strings.Join(release.BaselinePolicies, ", "))
			}
			t.RequireBaseline = v
		default:
			return Thresholds{}, invalid("unknown threshold %q; use one of %s", k, strings.Join(OverrideNames, ", "))
		}
		if err != nil {
			return Thresholds{}, invalid("threshold %s=%q is not a number", k, v)
		}
		t.Sources[k] = SourceRequest
	}
	if !regressedSet {
		t.RegressedIssueMinEvents, t.Sources[ThresholdRegressedIssueMinEvents] = t.NewIssueMinEvents, t.Sources[ThresholdNewIssueMinEvents]
	}
	return t, t.validate()
}

func (t Thresholds) validate() error {
	switch {
	case t.Window < release.MinHealthWindow || t.Window > release.MaxHealthWindow:
		return invalid("window %s is outside %s to %s", t.Window, release.MinHealthWindow, release.MaxHealthWindow)
	case t.MinRequests < 1:
		return invalid("min_requests must be at least 1")
	case t.MaxErrorRateIncrease <= 0 || t.MaxErrorRateIncrease > 1:
		return invalid("max_error_rate_increase %v must be a fraction in (0, 1]", t.MaxErrorRateIncrease)
	case t.MaxP95Ratio <= 1:
		return invalid("max_p95_ratio %v must be above 1", t.MaxP95Ratio)
	case t.NewIssueMinEvents < 1:
		return invalid("new_issue_min_events must be at least 1")
	case t.RegressedIssueMinEvents < 1:
		return invalid("regressed_issue_min_events must be at least 1")
	case t.ErrorRateMinErrors < 1:
		return invalid("error_rate_min_errors must be at least 1")
	case t.AlertBaselineMinFirings < 0:
		return invalid("alert_baseline_min_firings must be at least 0 (0 counts every alert opened after the promotion)")
	case t.BaselineWindow < t.Window || t.BaselineWindow > release.MaxHealthBaselineWindow:
		return invalid("baseline_window %s is outside the window (%s) to %s", t.BaselineWindow, t.Window, release.MaxHealthBaselineWindow)
	case t.RequireBaseline != "" && !slices.Contains(release.BaselinePolicies, t.RequireBaseline):
		return invalid("require_baseline %q is not a policy; use %s", t.RequireBaseline, strings.Join(release.BaselinePolicies, ", "))
	case t.ChangedOpMinCalls < 1:
		return invalid("changed_op_min_calls must be at least 1")
	case t.ChangedOpMaxErrorRateIncrease <= 0 || t.ChangedOpMaxErrorRateIncrease > 1:
		return invalid("changed_op_max_error_rate_increase %v must be a fraction in (0, 1]", t.ChangedOpMaxErrorRateIncrease)
	case t.ChangedOpMinErrors < 1:
		return invalid("changed_op_min_errors must be at least 1")
	case t.ChangedOpMaxP95Ratio <= 1:
		return invalid("changed_op_max_p95_ratio %v must be above 1", t.ChangedOpMaxP95Ratio)
	case t.SEOMaxScoreDrop < 0 || t.SEOMaxScoreDrop > release.MaxSiteAuditScoreDrop:
		return invalid("seo_max_score_drop %d must be 0 to %d score points", t.SEOMaxScoreDrop, release.MaxSiteAuditScoreDrop)
	case t.A11yMaxScoreDrop < 0 || t.A11yMaxScoreDrop > release.MaxSiteAuditScoreDrop:
		return invalid("a11y_max_score_drop %d must be 0 to %d score points", t.A11yMaxScoreDrop, release.MaxSiteAuditScoreDrop)
	}
	for _, c := range t.FailOn {
		if !slices.Contains(release.HealthFindings, c) {
			return invalid("fail_on %q is not a finding; use %s", c, strings.Join(release.HealthFindings, ", "))
		}
	}
	for name, codes := range t.Skip {
		for _, c := range codes {
			if !slices.Contains(release.ServiceSkippableFindings, c) {
				return invalid("services %q skips %q; a service may skip only %s", name, c, strings.Join(release.ServiceSkippableFindings, ", "))
			}
		}
	}
	return nil
}

// ParseFailOn reads --fail-on's comma-separated codes.
func ParseFailOn(csv string) ([]string, error) {
	var out []string
	for _, c := range strings.Split(csv, ",") {
		if c = strings.TrimSpace(c); c == "" {
			continue
		}
		if !slices.Contains(release.HealthFindings, c) {
			return nil, invalid("--fail-on %q is not a finding; use %s", c, strings.Join(release.HealthFindings, ", "))
		}
		out = append(out, c)
	}
	return normalizeCodes(out), nil
}

func normalizeCodes(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return slices.Compact(out)
}

// List is the thresholds in a stable order, for a response.
func (t Thresholds) List() []Threshold {
	src := func(n string) string {
		if s := t.Sources[n]; s != "" {
			return s
		}
		return SourceDefault
	}
	c := t.changedOps()
	out := []Threshold{
		{ThresholdWindow, durationText(t.Window), src(ThresholdWindow)},
		{ThresholdBaselineWindow, durationText(t.BaselineWindow), src(ThresholdBaselineWindow)},
		{ThresholdMinRequests, strconv.Itoa(t.MinRequests), src(ThresholdMinRequests)},
		{ThresholdMaxErrorRateIncrease, strconv.FormatFloat(t.MaxErrorRateIncrease, 'g', -1, 64), src(ThresholdMaxErrorRateIncrease)},
		{ThresholdErrorRateMinErrors, strconv.Itoa(t.ErrorRateMinErrors), src(ThresholdErrorRateMinErrors)},
		{ThresholdMaxP95Ratio, strconv.FormatFloat(t.MaxP95Ratio, 'g', -1, 64), src(ThresholdMaxP95Ratio)},
		{ThresholdNewIssueMinEvents, strconv.Itoa(t.NewIssueMinEvents), src(ThresholdNewIssueMinEvents)},
		{ThresholdRegressedIssueMinEvents, strconv.Itoa(t.RegressedIssueMinEvents), src(ThresholdRegressedIssueMinEvents)},
		{ThresholdAlertBaselineMinFirings, strconv.Itoa(t.AlertBaselineMinFirings), src(ThresholdAlertBaselineMinFirings)},
		{ThresholdSEOMaxScoreDrop, strconv.Itoa(t.SEOMaxScoreDrop), src(ThresholdSEOMaxScoreDrop)},
		{ThresholdA11yMaxScoreDrop, strconv.Itoa(t.A11yMaxScoreDrop), src(ThresholdA11yMaxScoreDrop)},
		{ThresholdChangedOpMinCalls, strconv.Itoa(c.minCalls), src(ThresholdChangedOpMinCalls)},
		{ThresholdChangedOpMaxErrorRateIncrease, strconv.FormatFloat(c.maxIncrease, 'g', -1, 64), src(ThresholdChangedOpMaxErrorRateIncrease)},
		{ThresholdChangedOpMinErrors, strconv.Itoa(c.minErrors), src(ThresholdChangedOpMinErrors)},
		{ThresholdChangedOpMaxP95Ratio, strconv.FormatFloat(c.maxRatio, 'g', -1, 64), src(ThresholdChangedOpMaxP95Ratio)},
		{ThresholdFailOn, strings.Join(t.FailOn, ","), src(ThresholdFailOn)},
		{ThresholdRequireBaseline, baselineOr(t.RequireBaseline), src(ThresholdRequireBaseline)},
	}
	if len(t.Skip) > 0 {
		out = append(out, Threshold{ThresholdSkip, skipText(t.Skip), src(ThresholdSkip)})
	}
	return out
}

func durationText(d time.Duration) string {
	switch {
	case d%time.Hour == 0:
		return strconv.FormatInt(int64(d/time.Hour), 10) + "h"
	case d%time.Minute == 0:
		return strconv.FormatInt(int64(d/time.Minute), 10) + "m"
	}
	return d.String()
}

// ── facts ───────────────────────────────────────────────────────────────

// WindowStats are one service's figures over one window, over weighted server
// spans (tail sampling already corrected for).
type WindowStats struct {
	Requests  int64   `json:"requests"`
	ErrorRate float64 `json:"error_rate"` // fraction, 0..1
	P50Ms     float64 `json:"p50_ms"`
	P95Ms     float64 `json:"p95_ms"`
	P99Ms     float64 `json:"p99_ms"`
}

// ServiceHealth is one service's before and after.
type ServiceHealth struct {
	Service string      `json:"service"`
	Before  WindowStats `json:"before"`
	After   WindowStats `json:"after"`
	// VersionShare is the fraction (0..1) of after-window traffic served by
	// the judged version: rollout and canary progress. Nil when unknown (a
	// local env has no promoted version).
	VersionShare *float64 `json:"version_share,omitempty"`
	// Endpoints are the service's figures per endpoint (server span name).
	// When set, latency is judged endpoint by endpoint (LatencyRatioMin), so a
	// change in which endpoints were called cannot pass for a regression.
	// Empty = judge the service-level p95.
	Endpoints []EndpointHealth `json:"endpoints,omitempty"`
	// Signal is what Before and After were measured from: SignalSpans (the
	// service's own server spans; "" from a producer that predates the field
	// means the same), SignalIngress (the hosting platform's ingress, for a
	// service that sent no server span in either window), or SignalBrowser
	// (none: a frontend judged on Browser alone). See [Combine].
	Signal string `json:"signal,omitempty"`
	// JudgedBy is what a PASS rests on for this service, when the release was
	// judged with health evidence (health.go): JudgedByRequests or
	// JudgedByHealthChecks. Set by the rule, "" otherwise.
	JudgedBy string `json:"judged_by,omitempty"`
	// Browser is a frontend's own browser telemetry over both windows, judged
	// beside the server figures. Nil when the service sent none.
	Browser *BrowserHealth `json:"browser,omitempty"`
	// TimeOnly says the after window was judged by time alone, every
	// version's traffic, because its series carry no version label and the
	// source opts into that (a Prometheus source's judge_by = "time"): an old
	// version still serving would be judged as the release.
	TimeOnly bool `json:"time_only,omitempty"`
}

// EndpointHealth is one endpoint's before and after.
type EndpointHealth struct {
	Endpoint string      `json:"endpoint"`
	Before   WindowStats `json:"before"`
	After    WindowStats `json:"after"`
	// Baseline is the endpoint's figures over the baseline_window before the
	// promotion, read for an endpoint whose before window is thin: what its
	// error rate (error_rate.go) and p95 ([EndpointHealth.BaselineP95]) are
	// compared against then. Nil when not read.
	Baseline *WindowStats `json:"baseline,omitempty"`
}

// LatencyRatioMin is how much slower the service got, and whether there is a
// comparison at all. With per-endpoint figures it is the after-window
// request-weighted mean of each endpoint's after p95 over its baseline p95
// ([EndpointHealth.BaselineP95]): a window filled with one client's fast
// calls (a deploy polling its own release) and then emptied of them moves the
// service-level p95 without any endpoint getting slower (forge#1728). An
// endpoint's baseline is its before window's p95 when that window held
// minRequests requests, else its baseline_window's when THAT did, else the
// service-level before p95: a p95 over a handful of requests is noise, and an
// unknown baseline is never read as safe, so a new, slow endpoint counts. It
// is the baseline rule error_rate uses (error_rate.go). An endpoint gone from
// the after window has nothing to judge. Without per-endpoint figures it is
// the service-level ratio. Pass 1 for minRequests to take any before traffic,
// as require_baseline none does.
func (s ServiceHealth) LatencyRatioMin(minRequests int) (float64, bool) {
	if len(s.Endpoints) == 0 {
		if s.Before.P95Ms <= 0 {
			return 0, false
		}
		return s.After.P95Ms / s.Before.P95Ms, true
	}
	var sum, weight float64
	for _, e := range s.Endpoints {
		// An after p95 of zero is no measurement, not a 0x ratio: counted as
		// zero, a busy fast route would add weight and nothing else, diluting
		// a slow route beside it below the limit. Skipping it can only raise
		// the ratio, never hide a slow endpoint.
		if e.After.P95Ms <= 0 || e.After.Requests <= 0 {
			continue
		}
		base := e.BaselineP95(s.Before.P95Ms, minRequests)
		if base <= 0 {
			continue
		}
		w := float64(e.After.Requests)
		sum += w * e.After.P95Ms / base
		weight += w
	}
	if weight == 0 {
		return 0, false
	}
	return sum / weight, true
}

// BaselineP95 is the p95 e's after window is compared against: its before
// window's when that held minRequests requests and measured a p95, else its
// baseline_window's when that did, else serviceBefore, the service's before
// p95.
func (e EndpointHealth) BaselineP95(serviceBefore float64, minRequests int) float64 {
	m := int64(max(minRequests, 1))
	switch {
	case e.Before.Requests >= m && e.Before.P95Ms > 0:
		return e.Before.P95Ms
	case e.Baseline != nil && e.Baseline.Requests >= m && e.Baseline.P95Ms > 0:
		return e.Baseline.P95Ms
	}
	return serviceBefore
}

// LatencyRatio is [ServiceHealth.LatencyRatioMin] with no request floor and
// no baseline_window: an endpoint's before p95 is its baseline however few
// requests it held, and an endpoint with none is judged against the
// service-level before p95.
//
// Deprecated: use LatencyRatioMin, which holds an endpoint's before window to
// min_requests and falls back to its baseline_window figures, as the
// error_rate rule does. LatencyRatio keeps its original rule.
func (s ServiceHealth) LatencyRatio() (float64, bool) {
	if len(s.Endpoints) == 0 {
		if s.Before.P95Ms <= 0 {
			return 0, false
		}
		return s.After.P95Ms / s.Before.P95Ms, true
	}
	var sum, weight float64
	for _, e := range s.Endpoints {
		// An after p95 of zero is no measurement, not a 0x ratio: counted as
		// zero, a busy fast route would add weight and nothing else, diluting
		// a slow route beside it below the limit. Skipping it can only raise
		// the ratio, never hide a slow endpoint.
		if e.After.P95Ms <= 0 || e.After.Requests <= 0 {
			continue
		}
		base := e.Before.P95Ms
		if base <= 0 {
			base = s.Before.P95Ms
		}
		if base <= 0 {
			continue
		}
		w := float64(e.After.Requests)
		sum += w * e.After.P95Ms / base
		weight += w
	}
	if weight == 0 {
		return 0, false
	}
	return sum / weight, true
}

// Issue is an error group a release opened or regressed.
type Issue struct {
	ID           string    `json:"id"`
	Service      string    `json:"service,omitempty"`
	Title        string    `json:"title,omitempty"`
	Culprit      string    `json:"culprit,omitempty"`
	Events       int64     `json:"events"`
	FirstSeenAt  time.Time `json:"first_seen_at,omitzero"`
	FirstVersion string    `json:"first_version,omitempty"`
	RegressedAt  time.Time `json:"regressed_at,omitzero"`
}

// Alert is an alert instance that opened at or after the promotion.
type Alert struct {
	Rule        string            `json:"rule"`
	Fingerprint string            `json:"fingerprint,omitempty"`
	FiringAt    time.Time         `json:"firing_at,omitzero"`
	Labels      map[string]string `json:"labels,omitempty"`
	// BaselineFirings is how many times the same alert fired in the
	// baseline window before the promotion, set on an alert of
	// [Report.BaselineAlerts] (alert_baseline.go); 0 elsewhere.
	BaselineFirings int `json:"baseline_firings,omitempty"`
	// Issue is set on an alert of [Report.PreExistingAlerts]: the issue it
	// fired for, which predates the release (pre_existing_alerts.go); nil
	// elsewhere.
	Issue *PreExistingIssue `json:"issue,omitempty"`
}

// Critical reports whether the alert is labelled severity=critical.
func (a Alert) Critical() bool { return strings.EqualFold(a.Labels["severity"], "critical") }

// LabelReleaseHealth is the alert label that says whether a rule's alerts judge
// the env's releases. Set to [ReleaseHealthExclude] (`labels = {release_health =
// "exclude"}` on the forge.AlertRule), it says the rule watches something other
// than the env's own workloads: the machines that build it, a fleet the env
// monitors. Such an alert is the env's to page on, never a release's doing: it
// is not a finding, not a standing critical alert, and it never fails or holds
// a promotion. It is listed as ExcludedAlerts instead, so the report still
// says it was firing. Any other value, or none, counts as before.
const LabelReleaseHealth = "release_health"

// ReleaseHealthExclude is the [LabelReleaseHealth] value that keeps an alert
// out of release health.
const ReleaseHealthExclude = "exclude"

// Excluded reports whether the alert's rule keeps it out of release health
// ([LabelReleaseHealth]).
func (a Alert) Excluded() bool {
	return strings.EqualFold(strings.TrimSpace(a.Labels[LabelReleaseHealth]), ReleaseHealthExclude)
}

// Workload is a restart or OOM kill during the after window.
type Workload struct {
	Workload             string `json:"workload"`
	Restarts             int64  `json:"restarts"`
	LastTerminatedReason string `json:"last_terminated_reason,omitempty"`
}

// Subject names the promotion judged.
type Subject struct {
	PromotionID     string    `json:"promotion_id,omitempty"`
	Release         string    `json:"release,omitempty"`
	GitCommit       string    `json:"git_commit,omitempty"`
	PromotedAt      time.Time `json:"promoted_at"`
	PreviousRelease string    `json:"previous_release,omitempty"`
	// LiveAt is when an attempt of the promotion shipped its release
	// ([LiveAt]), when its deploy gates say so: later than PromotedAt for a
	// promotion whose first attempt failed.
	LiveAt time.Time `json:"live_at,omitzero"`
	// Inferred is true when no deploy was recorded and PromotedAt is the
	// first time the environment's telemetry showed service.version =
	// Release (a control plane's GetReleaseHealth for an app whose deploys
	// nothing records). PromotionID and GitCommit are empty then. It is a
	// weaker marker than a recorded promotion — a canary or a slow rollout
	// moves it — so every rendering of a report says so.
	Inferred bool `json:"inferred,omitempty"`
	// MarkerSource is where PromotedAt came from: MarkerPromotion or
	// MarkerFirstSeen; "" from a source that does not say (a promotion).
	MarkerSource string `json:"marker_source,omitempty"`
}

// Where a Subject's PromotedAt came from.
const (
	MarkerPromotion = "promotion"
	MarkerFirstSeen = "telemetry_first_seen"
)

// Input is everything [Evaluate] reads, already fetched.
type Input struct {
	Subject Subject
	Windows Windows
	// Services are the per-service figures of both windows.
	Services []ServiceHealth
	// NewIssues are candidate issues first seen in the after window;
	// RegressedIssues are issues that regressed. Evaluate keeps the ones that
	// count (see the finding rules).
	NewIssues       []Issue
	RegressedIssues []Issue
	// Alerts are the alerts firing now. Those opened after the promotion are
	// findings; critical ones opened before it are StandingCritical.
	Alerts []Alert
	// AlertHistory is the env's alert state transitions over at least the
	// baseline window before the promotion, read by the caller: what tells
	// an alert that was already flapping from one the release opened
	// (alert_baseline.go). Nil when not read, which counts every alert.
	AlertHistory []AlertEvent
	// AlertIssues are the issues the firing alerts name (label issue_id),
	// read by the caller: what tells an alert on an issue that predates the
	// release from one the release caused (pre_existing_alerts.go). Nil when
	// not read, which counts every alert.
	AlertIssues []AlertIssue
	Workloads   []Workload
	// Ops are the figures of the ops the release's commit range changed,
	// selected by the caller (changed_ops.go); nil judges no op.
	Ops []OpHealth
	// SiteAudits are the site audits of the judged release's static
	// frontends, each beside the same env's audit of the previous release,
	// read by the caller (site_audit.go); nil judges none.
	SiteAudits []SiteAuditFacts
	Thresholds Thresholds
	// NotEvaluated names the checks the backend could not run (a local env has
	// no alert state or workload restarts), so a PASS is not read as covering
	// them.
	NotEvaluated []string
	// Health is the env's rollout, restart and uptime evidence (health.go),
	// read by the caller; nil judges on traffic and runs alone.
	Health *HealthEvidence
}

// Finding is one thing a release did.
type Finding struct {
	// Code is one of release.HealthFindings, or of ClientFindings for a
	// mobile app's build (JudgeClient), or one of the codes that always
	// fail: job_run_failed, health_check_failed, workload_unhealthy.
	Code string `json:"code"`
	// Service is empty for a finding that is not about one service.
	Service string `json:"service,omitempty"`
	// Ref names the object (issue id, alert rule, workload).
	Ref string `json:"ref,omitempty"`
	// Value and Threshold are in the unit the code implies: a fraction for
	// error_rate and changed_op_errors, a ratio for latency and
	// changed_op_latency, a count for the rest.
	Value     float64 `json:"value"`
	Threshold float64 `json:"threshold"`
	// Policy is PolicyFail or PolicyWarn.
	Policy  string `json:"policy"`
	Message string `json:"message"`
	// Unattributed says why the finding is not the judged release's doing
	// ([Attribute]); such a finding is a warn whatever fail_on says.
	Unattributed string `json:"unattributed,omitempty"`
	// PreExisting is set on an alert_firing finding whose alert's condition
	// predates the release: the same alert fired in the baseline window
	// (alert_baseline.go), or its issue was first seen before the promotion
	// and fires no faster under it (pre_existing_alerts.go). Such a finding
	// is a warn, with the reason in Unattributed.
	PreExisting bool `json:"pre_existing,omitempty"`
	// Alert names the alert behind an alert_firing finding: its fingerprint,
	// or its rule and labels when it has none. It is what matches the finding
	// to its own alert (pre_existing_alerts.go); "" on a finding judged
	// before the field existed, and on every other code.
	Alert string `json:"alert,omitempty"`
	// Op, Commit and PR are set on a changed-op finding (changed_ops.go):
	// the op (its span name, also the Ref), the newest commit of the
	// release's range that changed it, and that commit's pull request when
	// known.
	Op     string `json:"op,omitempty"`
	Commit string `json:"commit,omitempty"`
	PR     int    `json:"pr,omitempty"`
}

// Report is a judged release: the facts and the verdict.
type Report struct {
	Subject         Subject         `json:"subject"`
	Before          Range           `json:"-"`
	After           Range           `json:"-"`
	AfterComplete   bool            `json:"after_complete"`
	Services        []ServiceHealth `json:"services"`
	NewIssues       []Issue         `json:"new_issues,omitempty"`
	RegressedIssues []Issue         `json:"regressed_issues,omitempty"`
	FiringAlerts    []Alert         `json:"firing_alerts,omitempty"`
	// StandingCritical are critical alerts that opened before the promotion
	// and are still firing. They are not the release's doing, so they are not
	// findings, but a release promoted into one is not proven good: they make
	// a PASS INCONCLUSIVE.
	StandingCritical []Alert `json:"standing_critical_alerts,omitempty"`
	// ExcludedAlerts were firing, but their rule says they are not about the
	// env's workloads ([LabelReleaseHealth]), so they judged nothing.
	ExcludedAlerts []Alert `json:"excluded_alerts,omitempty"`
	// IssueAlerts were firing, but each is a platform issue alert (NewIssue,
	// IssueRegressed) naming one issue, which release health judges itself
	// by new_issue and regressed_issue and their thresholds, so the alert
	// added nothing of its own (issue_alerts.go). A critical one is never
	// here: it is an alert_firing finding and fails the release.
	IssueAlerts []Alert `json:"issue_alerts,omitempty"`
	// BaselineAlerts opened after the promotion and still fire, but the same
	// alert fired alert_baseline_min_firings times in the baseline window
	// before it: the env's chronic noise, not the release's. Each is a warn
	// alert_firing finding saying so, never a failing one
	// (alert_baseline.go). A critical one is never here.
	BaselineAlerts []Alert `json:"baseline_alerts,omitempty"`
	// PreExistingAlerts opened after the promotion and still fire, but each
	// names an issue first seen before the promotion that fires no faster
	// under the release (pre_existing_alerts.go): the issue's old condition,
	// not the release's. Each is a warn alert_firing finding saying so, with
	// the issue on the alert. A critical one is never here.
	PreExistingAlerts []Alert `json:"pre_existing_alerts,omitempty"`
	// AlertStateUnread says why a caller that applies the critical-alert rule
	// itself could not read the alert state (WithAlertStateUnread): a PASS
	// that could not look at it is not proven good.
	AlertStateUnread string     `json:"alert_state_unread,omitempty"`
	Workloads        []Workload `json:"workload_findings,omitempty"`
	// Uninstrumented names the env's services whose request telemetry is
	// their own to export — built from their own Dockerfile or command, or a
	// third-party image, not by forge, which instruments what it builds
	// (WithUninstrumented). Read only to say why a report with no request
	// telemetry could not be judged; it never changes a verdict.
	Uninstrumented []string `json:"uninstrumented_services,omitempty"`
	// ChangedOps are the figures of the ops the release's commit range
	// changed, as judged (changed_ops.go): the thin ones too, which are
	// named in NotEvaluated rather than judged.
	ChangedOps []OpHealth `json:"changed_ops,omitempty"`
	// AI are the per-service figures of the GenAI spans, as judged (ai.go):
	// the thin ones too, which are named in NotEvaluated rather than judged.
	AI []AIHealth `json:"ai,omitempty"`
	// AIScores are the env's scores, by name, as judged (ai_scores.go): the
	// thin ones too, which are named in NotEvaluated rather than judged.
	AIScores []AIScore `json:"ai_scores,omitempty"`
	// Inference are the per-service figures of the inference servers'
	// scraped metrics, as judged (inference.go): the thin ones too.
	Inference    []InferenceHealth `json:"inference,omitempty"`
	Verdict      Verdict           `json:"verdict"`
	Findings     []Finding         `json:"findings"`
	Thresholds   []Threshold       `json:"thresholds"`
	NotEvaluated []string          `json:"not_evaluated,omitempty"`
	// VersionShare is the judged release's share (0..1) of the after
	// window's traffic, over the services whose share was measured; nil when
	// none was.
	VersionShare *float64 `json:"version_share,omitempty"`
	// WindowNotLive says why the after window is not the live release's
	// ([WithLiveAt]); RolloutIncomplete why the release served too little
	// of it ([MinVersionShare]). Either makes a PASS INCONCLUSIVE.
	WindowNotLive     string `json:"window_not_live,omitempty"`
	RolloutIncomplete string `json:"rollout_incomplete,omitempty"`
	// LiveByTraffic says why the after window is judged as the release's
	// although the promotion's deploy gates say no attempt shipped it: the
	// release served at least [MinVersionShare] of the window's measured
	// traffic ([WithLiveAt]). Empty otherwise.
	LiveByTraffic string `json:"live_by_traffic,omitempty"`
	// IssueWindowVersions are each issue's after-window events by
	// service.version, keyed by issue id, for the issues the judge read them
	// for: what attributes an issue to the judged release or to another
	// ([Attribute]). An issue with no entry was not read. It lives here, not
	// on [Issue], so Issue stays a comparable value.
	IssueWindowVersions map[string]map[string]int64 `json:"issue_window_versions,omitempty"`
	// Runs are the runs of the env's crons and jobs in the after window, for
	// an env judged by them because it serves no requests ([WithRuns],
	// runs.go); nil for every other env.
	Runs *RunHealth `json:"runs,omitempty"`
	// JudgedBy says what a PASS rests on: JudgedByRequests,
	// JudgedByHealthChecks, JudgedByRuns or JudgedByMixed. "" on any other
	// verdict, and on a report judged without health evidence.
	JudgedBy string `json:"judged_by,omitempty"`
	// HealthChecks are the env's uptime checks over the two windows, and
	// Health what the health evidence said of each target (health.go); nil on
	// a report judged without it.
	HealthChecks []HealthCheckReport `json:"health_checks,omitempty"`
	Health       *HealthJudgement    `json:"health,omitempty"`
	// NotCompared are the findings a PASS on health checks did not judge,
	// because there was too little traffic to compare.
	NotCompared []string `json:"not_compared,omitempty"`
}

// ── evaluation ──────────────────────────────────────────────────────────

// Evaluate applies the rule to the facts.
func Evaluate(in Input) Report {
	t := in.Thresholds
	p := in.Subject.PromotedAt
	r := Report{
		Subject: in.Subject, Before: in.Windows.Before, After: in.Windows.After, AfterComplete: in.Windows.AfterComplete,
		Services: in.Services, Findings: []Finding{}, Thresholds: t.List(),
		NotEvaluated: withNotEvaluated(withNotEvaluated(in.NotEvaluated, t.gauge().entries(in.Services)), skipNotes(t.Skip)),
	}
	critical := criticalRules(in.Alerts, p, in.Windows.After.To)
	add := func(f Finding) {
		if skipped(t.Skip, f) {
			return // the env does not judge this finding for its service (service_skip.go)
		}
		f.Policy = findingPolicy(f, t.FailOn, critical)
		r.Findings = append(r.Findings, f)
	}

	for _, s := range in.Services {
		if !t.gauge().comparable(s) {
			continue // too little traffic in a window to compare (baseline.go)
		}
		if f, ok := errorRateFinding(s, t); ok {
			add(f) // error_rate.go
		}
		if ratio, ok := s.LatencyRatioMin(t.gauge().endpointMin()); ok && ratio > t.MaxP95Ratio {
			per := ""
			if len(s.Endpoints) > 0 {
				per = " per endpoint"
			}
			add(Finding{Code: release.HealthLatency, Service: s.Service, Value: ratio, Threshold: t.MaxP95Ratio,
				Message: fmt.Sprintf("%s: p95 %s -> %s (%.2fx%s, limit %.2gx)", s.Service,
					ms(s.Before.P95Ms), ms(s.After.P95Ms), ratio, per, t.MaxP95Ratio)})
		}
	}

	for _, s := range in.Services {
		for _, f := range browserFindings(s, t) {
			add(f)
		}
	}

	fs, thin := changedOpFindings(in.Ops, t.changedOps(), in.Subject)
	for _, f := range fs {
		add(f) // changed_ops.go
	}
	r.ChangedOps = in.Ops
	r.NotEvaluated = withNotEvaluated(r.NotEvaluated, thin)

	sfs, unaudited := siteAuditFindings(in.SiteAudits, t, in.Subject)
	for _, f := range sfs {
		add(f) // site_audit.go
	}
	if unaudited {
		r.NotEvaluated = withNotEvaluated(r.NotEvaluated, []string{NotEvaluatedSiteAudit})
	}

	for _, is := range in.NewIssues {
		if in.Subject.Release != "" && is.FirstVersion != "" && is.FirstVersion != in.Subject.Release {
			continue
		}
		if !is.FirstSeenAt.IsZero() && is.FirstSeenAt.Before(p) {
			continue
		}
		if afterWindowEnd(is.FirstSeenAt, in.Windows.After.To) {
			continue // first seen after the window: not this release's
		}
		if is.Events < int64(t.NewIssueMinEvents) {
			continue
		}
		r.NewIssues = append(r.NewIssues, is)
		add(Finding{Code: release.HealthNewIssue, Service: is.Service, Ref: is.ID, Value: float64(is.Events), Threshold: float64(t.NewIssueMinEvents),
			Message: fmt.Sprintf("new issue %s: %s (%d events)", is.ID, firstNonEmpty(is.Title, is.Culprit), is.Events)})
	}
	for _, is := range in.RegressedIssues {
		if !is.RegressedAt.IsZero() && is.RegressedAt.Before(p) {
			continue
		}
		// Regressed after the window closed: a later incident's (a database
		// restart hours on), which must not rewrite a closed promotion's
		// verdict.
		if afterWindowEnd(is.RegressedAt, in.Windows.After.To) {
			continue
		}
		// One stray event of an old, transient signature is not a release
		// regressing (forge bug, control-plane v1.20.0-rc.4): the bar is
		// new_issue's unless the env sets its own.
		if is.Events < int64(t.RegressedIssueMinEvents) {
			continue
		}
		r.RegressedIssues = append(r.RegressedIssues, is)
		add(Finding{Code: release.HealthRegressedIssue, Service: is.Service, Ref: is.ID, Value: float64(is.Events), Threshold: float64(t.RegressedIssueMinEvents),
			Message: fmt.Sprintf("issue %s regressed: %s (%d events)", is.ID, firstNonEmpty(is.Title, is.Culprit), is.Events)})
	}
	for _, a := range in.Alerts {
		if afterWindow(a, in.Windows.After.To) {
			continue // a later promotion's, or later still: not this release's
		}
		if a.Excluded() {
			r.ExcludedAlerts = append(r.ExcludedAlerts, a)
			continue
		}
		if !a.FiringAt.IsZero() && a.FiringAt.Before(p) {
			if a.Critical() {
				r.StandingCritical = append(r.StandingCritical, a)
			}
			continue
		}
		if mirrorsJudgedIssue(a, in.NotEvaluated) {
			r.IssueAlerts = append(r.IssueAlerts, a) // judged as its issue, above (issue_alerts.go)
			continue
		}
		r.FiringAlerts = append(r.FiringAlerts, a)
		add(Finding{Code: release.HealthAlertFiring, Ref: a.Rule, Alert: alertKey(a), Value: 1, Threshold: 1,
			Message: fmt.Sprintf("alert %s opened after the promotion and is still firing", a.Rule)})
	}
	for _, w := range in.Workloads {
		if w.Restarts < 1 {
			continue
		}
		r.Workloads = append(r.Workloads, w)
		why := ""
		if w.LastTerminatedReason != "" {
			why = " (" + w.LastTerminatedReason + ")"
		}
		add(Finding{Code: release.HealthWorkloadRestarts, Ref: w.Workload, Value: float64(w.Restarts), Threshold: 1,
			Message: fmt.Sprintf("%s restarted %d time(s) after the promotion%s", w.Workload, w.Restarts, why)})
	}

	if in.Health != nil {
		judgeHealth(&r, in, add) // health.go
	}

	// An alert that was already flapping before the promotion is the env's,
	// not the release's (alert_baseline.go).
	r = discountBaselineAlerts(r, in.AlertHistory, nil, t.AlertBaselineMinFirings, t.BaselineWindow)
	// So is an alert on an issue that predates the release and fires no
	// faster under it (pre_existing_alerts.go).
	r = discountPreExistingAlerts(r, in.AlertIssues, nil, t.NewIssueMinEvents)

	sortFindings(r.Findings)
	r.setVerdict(r.verdictWith(t.gauge()))
	return Attribute(r)
}

// unproven reports whether something outside the findings keeps a PASS from
// being proven: a standing critical alert, alert state that was not read,
// unevaluated AI calls, or an after window that is not the live release's or
// that it barely served, or traffic that disappeared.
func (r Report) unproven() bool {
	return len(r.StandingCritical) > 0 || r.AlertStateUnread != "" || r.WindowNotLive != "" || r.RolloutIncomplete != "" ||
		r.trafficDropped() ||
		slices.ContainsFunc(r.NotEvaluated, AIHolds) || slices.ContainsFunc(r.NotEvaluated, InferenceHolds) ||
		slices.ContainsFunc(r.NotEvaluated, SourceHolds)
}

// requestsProve reports whether r's request and browser evidence alone, with
// no fail finding, would prove the release good: what tells an INCONCLUSIVE
// held by its AI evidence from one held by too little traffic.
func (r Report) requestsProve() bool {
	return !r.trafficDropped() && verdictOf(r, gaugeOf(r.Thresholds), false) == Pass
}

// WithStandingAlerts applies the critical-alert rule to a judged report from
// the alerts firing now, read by the caller (`forge obs check` reads them
// itself, so the rule holds over a control plane whose answer predates it):
// a critical alert opened in the after window [P, after.To) is a failing
// alert_firing finding, whatever the policy that judged the report; one opened
// before P joins StandingCritical; one opened after the window, or with no
// opening time, is not attributed. The report's own FiringAlerts are applied the same
// way. The verdict is recomputed; alerts that are not critical are ignored.
func WithStandingAlerts(r Report, firing []Alert) Report {
	out := r
	out.Findings = slices.Clone(r.Findings)
	out.StandingCritical = slices.Clone(r.StandingCritical)
	p := r.Subject.PromotedAt
	seen := map[string]bool{}
	for _, a := range r.StandingCritical {
		seen[alertKey(a)] = true
	}
	for _, a := range append(slices.Clone(r.FiringAlerts), firing...) {
		// An alert with no opening time cannot be placed against the
		// promotion, and one that opened after the judged after window (a
		// later promotion's, or later still) is not this release's.
		if !a.Critical() || a.Excluded() || a.FiringAt.IsZero() || !a.FiringAt.Before(r.After.To) || seen[alertKey(a)] {
			continue
		}
		seen[alertKey(a)] = true
		if a.FiringAt.Before(p) {
			out.StandingCritical = append(out.StandingCritical, a)
			continue
		}
		out.Findings = failAlert(out.Findings, a.Rule)
		if !slices.ContainsFunc(out.FiringAlerts, func(b Alert) bool { return alertKey(b) == alertKey(a) }) {
			out.FiringAlerts = append(out.FiringAlerts, a)
		}
	}
	sortFindings(out.Findings)
	out.setVerdict(worse(r.Verdict, out.verdict()))
	return out
}

// worse is the less favourable verdict: these folds only ever add evidence
// against a release, so they never upgrade the verdict they were handed.
func worse(a, b Verdict) Verdict {
	rank := map[Verdict]int{Pass: 0, Inconclusive: 1, Fail: 2}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// failAlert makes the alert_firing finding for rule fail, adding it when the
// report has none. A finding that crossed a wire without its ref is matched
// by its message, which names the rule.
func failAlert(fs []Finding, rule string) []Finding {
	for i, f := range fs {
		if f.Code == release.HealthAlertFiring && (f.Ref == rule || (f.Ref == "" && strings.Contains(f.Message, "alert "+rule+" "))) {
			if f.Unattributed != "" {
				return fs // not the live release's window (Attribute): INCONCLUSIVE, critical or not
			}
			fs[i].Ref, fs[i].Policy = rule, PolicyFail
			return fs
		}
	}
	return append(fs, Finding{Code: release.HealthAlertFiring, Ref: rule, Value: 1, Threshold: 1, Policy: PolicyFail,
		Message: fmt.Sprintf("critical alert %s opened after the promotion and is still firing", rule)})
}

// WithoutExcludedAlerts takes the alerts whose rule keeps them out of release
// health ([LabelReleaseHealth]) out of a judged report: from FiringAlerts and
// StandingCritical into ExcludedAlerts (listed once each), with the
// alert_firing finding of each such rule that has no counted alert left. live
// is the env's alert state read now, or nil: it names an excluded rule the
// report itself does not list (a control plane that omits its alert arrays),
// and a counted alert of that rule in it keeps the finding. A finding is
// removed only when its rule is known to be excluded and no counted alert of
// it remains. The verdict is recomputed from what is left, so it can improve:
// the excluded alerts were never the release's evidence. It is how the rule
// reaches a control plane's answer judged without it (`forge obs check`
// applies it before its own alert read).
func WithoutExcludedAlerts(r Report, live []Alert) Report {
	out := r
	out.ExcludedAlerts = nil
	seen := map[string]bool{}
	excluded := map[string]bool{}
	counted := map[string]bool{}
	exclude := func(a Alert) {
		excluded[a.Rule] = true
		if !seen[alertKey(a)] {
			seen[alertKey(a)] = true
			out.ExcludedAlerts = append(out.ExcludedAlerts, a)
		}
	}
	keep := func(as []Alert) []Alert {
		var kept []Alert
		for _, a := range as {
			if a.Excluded() {
				exclude(a)
				continue
			}
			kept = append(kept, a)
		}
		return kept
	}
	for _, a := range r.ExcludedAlerts {
		exclude(a)
	}
	out.FiringAlerts = keep(r.FiringAlerts)
	out.StandingCritical = keep(r.StandingCritical)
	for _, a := range out.FiringAlerts {
		counted[a.Rule] = true
	}
	for _, a := range live {
		switch {
		case afterWindow(a, r.After.To):
			// a later promotion's, or later still: not this release's
		case a.Excluded():
			exclude(a)
		default:
			counted[a.Rule] = true
		}
	}
	findingRule := func(f Finding) string {
		if f.Ref != "" {
			return f.Ref
		}
		for rule := range excluded {
			if strings.Contains(f.Message, "alert "+rule+" ") {
				return rule
			}
		}
		return ""
	}
	out.Findings = slices.DeleteFunc(slices.Clone(r.Findings), func(f Finding) bool {
		if f.Code != release.HealthAlertFiring {
			return false
		}
		rule := findingRule(f)
		return excluded[rule] && !counted[rule]
	})
	if len(out.Findings) == len(r.Findings) && len(out.StandingCritical) == len(r.StandingCritical) {
		// Nothing the verdict rests on changed: the verdict as judged.
		if len(out.FiringAlerts) == len(r.FiringAlerts) && len(out.ExcludedAlerts) == len(r.ExcludedAlerts) {
			return r // nothing excluded here: the report as judged
		}
		return out
	}
	out.setVerdict(out.verdict())
	return out
}

// WithAlertStateUnread records that the alert state could not be read, so a
// PASS is not proven: the verdict becomes INCONCLUSIVE, naming why. A FAIL
// stays a FAIL.
func WithAlertStateUnread(r Report, why string) Report {
	out := r
	out.AlertStateUnread = why
	out.setVerdict(worse(r.Verdict, out.verdict()))
	return out
}

func alertKey(a Alert) string {
	if a.Fingerprint != "" {
		return a.Fingerprint
	}
	keys := make([]string, 0, len(a.Labels))
	for k, v := range a.Labels {
		keys = append(keys, k+"="+v)
	}
	sort.Strings(keys)
	return a.Rule + "\x00" + strings.Join(keys, ",")
}

// afterWindow reports whether a opened at or after end, the after window's
// end: [P, end) is what a release answers for. A zero end bounds nothing.
func afterWindow(a Alert, end time.Time) bool {
	return afterWindowEnd(a.FiringAt, end)
}

// afterWindowEnd reports whether at is at or after end, the after window's
// end. A zero end, or a zero at (unknown), bounds nothing.
func afterWindowEnd(at, end time.Time) bool {
	return !end.IsZero() && !at.IsZero() && !at.Before(end)
}

// criticalRules are the rules with a critical alert opened in [p, end).
func criticalRules(alerts []Alert, p, end time.Time) map[string]bool {
	out := map[string]bool{}
	for _, a := range alerts {
		if a.Critical() && !a.Excluded() && !afterWindow(a, end) && (a.FiringAt.IsZero() || !a.FiringAt.Before(p)) {
			out[a.Rule] = true
		}
	}
	return out
}

// findingPolicy is policyOf, except that a critical alert, a failed run of an
// env judged by its runs (runs.go) and the health findings (health.go) always
// fail.
func findingPolicy(f Finding, failOn []string, critical map[string]bool) string {
	if (f.Code == release.HealthAlertFiring && critical[f.Ref]) || f.Code == FindingJobRunFailed ||
		f.Code == FindingHealthCheckFailed || f.Code == FindingWorkloadUnhealthy {
		return PolicyFail
	}
	return policyOf(f.Code, failOn)
}

// Rejudge applies a different fail-on set to a judged report: each finding's
// policy follows the set and the verdict is recomputed. It is how `--fail-on`
// reaches a control plane's answer, whose own verdict used the env's policy.
// The min_requests it needs is read from the report's thresholds.
func Rejudge(r Report, failOn []string) Report {
	failOn = normalizeCodes(failOn)
	out := r
	out.Findings = make([]Finding, len(r.Findings))
	critical := criticalRules(r.FiringAlerts, r.Subject.PromotedAt, r.After.To)
	for i, f := range r.Findings {
		if f.Unattributed == "" {
			f.Policy = findingPolicy(f, failOn, critical)
		}
		out.Findings[i] = f
	}
	out.Thresholds = slices.Clone(r.Thresholds)
	set := false
	for i, th := range out.Thresholds {
		if th.Name == ThresholdFailOn {
			out.Thresholds[i] = Threshold{ThresholdFailOn, strings.Join(failOn, ","), SourceRequest}
			set = true
		}
	}
	if !set {
		out.Thresholds = append(out.Thresholds, Threshold{ThresholdFailOn, strings.Join(failOn, ","), SourceRequest})
	}
	out.setVerdict(out.verdict())
	return out
}

// AfterEnds is when the after window finishes: After.To once the window is
// complete, else the window's start plus the window the report was judged
// with. While the window is open After.To is the moment it was read (Plan
// stops the window at now), so it advances with every read and is not the end
// to wait for. The start is After.From, which a judge anchoring at the live
// time ([LiveAt]) puts after the promotion's promoted_at.
func (r Report) AfterEnds() time.Time {
	if r.AfterComplete {
		return r.After.To
	}
	from := r.After.From
	if from.IsZero() {
		from = r.Subject.PromotedAt
	}
	if from.IsZero() {
		return r.After.To
	}
	return from.Add(windowOf(r.Thresholds))
}

func windowOf(ths []Threshold) time.Duration {
	for _, th := range ths {
		if th.Name == ThresholdWindow {
			if d, err := time.ParseDuration(th.Value); err == nil && d > 0 {
				return d
			}
		}
	}
	return release.DefaultReleaseHealth().Window()
}

func minRequestsOf(ths []Threshold) int {
	for _, th := range ths {
		if th.Name == ThresholdMinRequests {
			if n, err := strconv.Atoi(th.Value); err == nil && n > 0 {
				return n
			}
		}
	}
	return release.DefaultReleaseHealth().MinRequests
}

func policyOf(code string, failOn []string) string {
	if slices.Contains(failOn, code) {
		return PolicyFail
	}
	return PolicyWarn
}

// verdict is r's verdict as its findings, evidence and holds stand, under the
// gauge its thresholds list; verdictWith, under a gauge of the caller's.
func (r Report) verdict() Verdict { return r.verdictWith(gaugeOf(r.Thresholds)) }

func (r Report) verdictWith(g gauge) Verdict { return verdictOf(r, g, r.unproven()) }

func verdictOf(r Report, g gauge, unproven bool) Verdict {
	for _, f := range r.Findings {
		if f.Policy == PolicyFail {
			return Fail
		}
	}
	if !r.AfterComplete || unproven || g.holds(r.Services) {
		return Inconclusive
	}
	// Requests prove a release good: any service with min_requests of them in
	// the after window AND in the before window it is compared against (a
	// thinner baseline proves nothing; baseline.go). Page views prove it only
	// for an app nobody reached by request at all (a frontend alone, served
	// with no ingress or span figures): a busy frontend never stands in for a
	// backend that saw requests but too few to judge.
	var browserJudged, requestsSeen bool
	for _, s := range r.Services {
		if r.trafficProves(g, s) {
			return Pass
		}
		requestsSeen = requestsSeen || s.After.Requests > 0
		browserJudged = browserJudged || g.browserComparable(s)
	}
	if browserJudged && !requestsSeen {
		return Pass
	}
	// An env judged by its runs (runs.go) has no requests at all: a run of
	// the release that succeeded, with none failed, proves it.
	// With health evidence, runs prove only an env that pins no long-running
	// workload: crons never prove the services beside them.
	if !requestsSeen && r.Runs.proves() && (r.Health == nil || len(r.Health.Targets) == 0) {
		return Pass
	}
	// Targets too quiet to compare are proven by their health (health.go).
	if r.healthProves(g) {
		return Pass
	}
	return Inconclusive
}

// Why a report is INCONCLUSIVE, as a stable code (InconclusiveCode) a gate
// or an agent can branch on; InconclusiveWhy is the same in a sentence.
const (
	ReasonWindowNotLive      = "window_not_live"
	ReasonRolloutIncomplete  = "rollout_incomplete"
	ReasonAlertStateUnread   = "alert_state_unread"
	ReasonStandingCritical   = "standing_critical_alert"
	ReasonWindowOpen         = "window_open"
	ReasonNoRequestTelemetry = "no_request_telemetry"
	ReasonLowTraffic         = "low_traffic"
	// ReasonAINotEvaluated: the requests would prove the release good, but
	// AI calls that exist could not be judged (unread, below ai_min_calls,
	// or not the judged release's version), or an AI outcome finding the
	// env's fail_on gates (ai_cost, ai_score, ai_feedback) could not be;
	// see AIHolds.
	ReasonAINotEvaluated = "ai_not_evaluated"
	// ReasonInferenceNotEvaluated: the requests would prove the release
	// good, but the env's fail_on names an inference finding and inference
	// figures that exist could not be judged (unread, below
	// inference_min_requests, or not the judged release's version); see
	// InferenceHolds.
	ReasonInferenceNotEvaluated = "inference_not_evaluated"
)

// NoRequestTelemetry reports whether not one service sent a request in
// either window: there is no request data at all, which is not the same as
// too little of it. Release health measures requests from each service's
// own OpenTelemetry server spans, so an app that exports none looks like
// this however much traffic it serves — as does an instrumented one nobody
// called.
func (r Report) NoRequestTelemetry() bool {
	for _, s := range r.Services {
		if s.Before.Requests > 0 || s.After.Requests > 0 || s.Browser.seen() {
			return false
		}
	}
	return true
}

// WithUninstrumented records the env's services whose telemetry is their
// own to export (Report.Uninstrumented), sorted. The verdict is unchanged.
func WithUninstrumented(r Report, services []string) Report {
	out := r
	out.Uninstrumented = normalizeCodes(services)
	return out
}

// InconclusiveCode is why a report is INCONCLUSIVE, as one of the Reason*
// codes, in the precedence InconclusiveWhy explains it.
func InconclusiveCode(r Report) string {
	switch {
	case r.WindowNotLive != "":
		return ReasonWindowNotLive
	case r.RolloutIncomplete != "":
		return ReasonRolloutIncomplete
	case r.AlertStateUnread != "":
		return ReasonAlertStateUnread
	case len(r.StandingCritical) > 0:
		return ReasonStandingCritical
	case !r.AfterComplete:
		return ReasonWindowOpen
	case len(r.AIHeld()) > 0 && r.requestsProve():
		return ReasonAINotEvaluated
	case len(r.InferenceHeld()) > 0 && r.requestsProve():
		return ReasonInferenceNotEvaluated
	case len(r.SourceHeld()) > 0 && r.requestsProve():
		return ReasonSourceNotEvaluated
	case r.healthCode() != "":
		return r.healthCode()
	case r.Runs != nil && r.NoRequestTelemetry():
		return ReasonNoRuns
	case r.NoRequestTelemetry():
		return ReasonNoRequestTelemetry
	case r.hasThinBaseline():
		return ReasonThinBaseline
	}
	return ReasonLowTraffic
}

// InconclusiveWhy says why a report is INCONCLUSIVE, in one line.
func InconclusiveWhy(r Report) string { return inconclusiveWhy(r) + r.cutNote() }

func inconclusiveWhy(r Report) string {
	if r.WindowNotLive != "" {
		return r.WindowNotLive
	}
	if r.RolloutIncomplete != "" {
		return r.RolloutIncomplete
	}
	if r.AlertStateUnread != "" {
		return "the env's alert state could not be read, so a firing critical alert cannot be ruled out: " + r.AlertStateUnread
	}
	if n := len(r.StandingCritical); n > 0 {
		rules := make([]string, 0, n)
		for _, a := range r.StandingCritical {
			if !slices.Contains(rules, a.Rule) {
				rules = append(rules, a.Rule)
			}
		}
		return fmt.Sprintf("promoted into %d firing critical alert(s) (%s) that opened before the promotion; resolve them, then check again", n, strings.Join(rules, ", "))
	}
	if !r.AfterComplete {
		return fmt.Sprintf("the after window has not finished (it ends %s)", r.AfterEnds().UTC().Format(time.RFC3339))
	}
	if held := r.AIHeld(); len(held) > 0 && r.requestsProve() {
		notes := make([]string, len(held))
		for i, e := range held {
			notes[i] = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(e, NotEvaluatedAI), NotEvaluatedAIScores))
		}
		return r.prover() + " would pass the release, but its AI calls could not be judged: " + strings.Join(notes, "; ")
	}
	if held := r.InferenceHeld(); len(held) > 0 && r.requestsProve() {
		notes := make([]string, len(held))
		for i, e := range held {
			notes[i] = strings.TrimSpace(strings.TrimPrefix(e, NotEvaluatedInference))
		}
		return r.prover() + " would pass the release, but its inference figures could not be judged: " + strings.Join(notes, "; ")
	}
	if held := r.SourceHeld(); len(held) > 0 && r.requestsProve() {
		notes := make([]string, len(held))
		for i, e := range held {
			notes[i] = strings.TrimSuffix(e, sourceGated)
		}
		return r.prover() + " would pass the release, but fail_on names findings the telemetry source cannot judge: " + strings.Join(notes, "; ")
	}
	if code := r.healthCode(); code != "" {
		return r.healthWhy(code)
	}
	if r.Runs != nil && r.NoRequestTelemetry() {
		return noRunsWhy(r)
	}
	if r.NoRequestTelemetry() {
		return noRequestTelemetryWhy(r)
	}
	if r.hasThinBaseline() {
		return thinBaselineWhy(r)
	}
	return fmt.Sprintf("no service had at least %d requests after the promotion, so there is not enough traffic to judge", minRequestsOf(r.Thresholds))
}

// noRequestTelemetryWhy is InconclusiveWhy for a report with no request data
// at all. It says what is missing and how to supply it, and what WAS judged
// without it, rather than reading as "not enough traffic" to someone whose
// app served plenty.
func noRequestTelemetryWhy(r Report) string {
	var b strings.Builder
	b.WriteString("no request telemetry: no service sent a single server span in either window and no page sent browser telemetry, so error rate and latency could not be judged. ")
	b.WriteString("Release health measures requests from each service's own OpenTelemetry traces, and a frontend's from the browser telemetry its pages send")
	if n := len(r.Uninstrumented); n > 0 {
		verb := "exports"
		if n > 1 {
			verb = "export"
		}
		fmt.Fprintf(&b, ", and %s %s none unless it is instrumented: forge did not build it, so it did not instrument it", strings.Join(r.Uninstrumented, ", "), verb)
	}
	b.WriteString(". For a service, add an OpenTelemetry SDK that exports traces over OTLP to $OTEL_EXPORTER_OTLP_ENDPOINT (hosting sets it, and OTEL_SERVICE_NAME, on every workload); ")
	b.WriteString("for a static site, load its pages in a real browser (curl and uptime probes send no browser telemetry). ")
	b.WriteString("If the app already sends telemetry, send it traffic and check again. ")
	checked := "workload restarts, alerts and issues"
	if len(r.NotEvaluated) > 0 {
		checked += " (not evaluated here: " + strings.Join(r.NotEvaluated, ", ") + ")"
	}
	if len(r.Findings) == 0 {
		b.WriteString("What forge sees without it — " + checked + " — found nothing against the release")
	} else {
		fmt.Fprintf(&b, "What forge sees without it — %s — found %d warning(s), listed in findings", checked, len(r.Findings))
	}
	return b.String()
}

func sortFindings(fs []Finding) {
	order := func(code string) int { return slices.Index(release.HealthFindings, code) }
	sort.SliceStable(fs, func(i, j int) bool {
		a, b := fs[i], fs[j]
		if oa, ob := order(a.Code), order(b.Code); oa != ob {
			return oa < ob
		}
		if a.Service != b.Service {
			return a.Service < b.Service
		}
		return a.Ref < b.Ref
	})
}

func pct(f float64) string { return strconv.FormatFloat(f*100, 'f', 1, 64) + "%" }

func ms(v float64) string {
	if v >= 1000 {
		return strconv.FormatFloat(v/1000, 'f', 2, 64) + "s"
	}
	return strconv.FormatFloat(v, 'f', 0, 64) + "ms"
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}
