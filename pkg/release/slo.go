package release

// Service level objectives (forge.Slo on a workload) and the error-budget
// promotion control (forge.ErrorBudget on an env's delivery policy).
//
// An SLO is a target over a rolling window: the fraction of a workload's
// eligible rpc requests that must be good. Its error budget is the rest,
// (1 - target) of the window's requests. forge records each enabled SLO in
// the release shape ([Shape.Slos]) and derives its multi-window burn-rate
// alerts as ordinary [ShapeAlert]s, so the alerts are evaluated wherever the
// env's alert rules are. The budget itself is computed by a control plane:
// the error-budget control ([ShapeErrorBudget]) is judged at promote by one
// that advertises [CapabilityEnforcesErrorBudget], and is a declaration
// everywhere else.

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// The kinds of SLI an SLO counts ([ShapeSlo.Kind]).
const (
	// SloKindAvailability: good is an rpc that did not fail with a server
	// fault. Errors whose error_class is "user" (the caller's fault) or
	// "canceled" (the caller went away) are neither good nor bad: they are
	// counted as good requests, exactly as ServiceErrorRateHigh leaves them
	// out of its errors.
	SloKindAvailability = "availability"
	// SloKindLatency: good is an rpc that finished within
	// [ShapeSlo.LatencyThreshold], read from rpc.server.duration's buckets.
	SloKindLatency = "latency"
)

// SloWindowDays are the rolling windows an SLO may be judged over.
var SloWindowDays = []int{7, 14, 28, 30}

// SloLatencyBounds are the rpc.server.duration bucket bounds, in seconds
// (pkg/observe/metrics.SecondsBuckets): a latency SLO's threshold is one of
// them, so its good count is read from the histogram exactly rather than
// interpolated between two bounds.
var SloLatencyBounds = []float64{0.005, 0.01, 0.025, 0.05, 0.075, 0.1, 0.25, 0.5, 0.75, 1, 2.5, 5, 7.5, 10}

// MinSloTarget is the lowest target an SLO may declare: below it an
// objective is not one anybody pages on. The target is below 1, which would
// leave no budget to burn.
const MinSloTarget = 0.9

var (
	sloNameRE      = regexp.MustCompile(`^[a-z][a-z0-9-]{0,40}$`)
	sloWorkloadRE  = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	sloProcedureRE = regexp.MustCompile(`^/[A-Za-z_][A-Za-z0-9_.]*/([A-Za-z_][A-Za-z0-9_]*|\*)$`)
	// An error-budget selector: *, <workload>/*, or <workload>/<slo>.
	errorBudgetSelectorRE = regexp.MustCompile(`^(\*|[a-z0-9]([-a-z0-9]*[a-z0-9])?/(\*|[a-z][a-z0-9-]{0,40}))$`)
)

// ShapeSlo is one enabled forge.Slo of a workload, as an env resolved it (a
// per-env patch already applied; a disabled SLO is not recorded).
type ShapeSlo struct {
	// Workload is the workload that serves the traffic; Name is unique
	// within it. [ShapeSlo.Key] joins them.
	Workload string `json:"workload"`
	Name     string `json:"name"`
	// Service is the service.name the workload's metrics carry
	// (OTEL_SERVICE_NAME: its Telemetry's service_name, else its name).
	Service string `json:"service"`
	// Kind is [SloKindAvailability] or [SloKindLatency].
	Kind string `json:"kind"`
	// Target is the fraction of eligible requests that must be good,
	// in [MinSloTarget, 1).
	Target float64 `json:"target"`
	// WindowDays is the rolling window, one of [SloWindowDays].
	WindowDays int `json:"window_days"`
	// Procedures select the rpcs counted, each /pkg.Service/Method or
	// /pkg.Service/* (every method of the service); empty is every rpc the
	// workload serves. ExcludeProcedures take rpcs back out.
	Procedures        []string `json:"procedures,omitempty"`
	ExcludeProcedures []string `json:"exclude_procedures,omitempty"`
	// LatencyThreshold is a latency SLO's bound, a Go duration equal to one
	// of [SloLatencyBounds] ("250ms", "1s"). Empty for availability.
	LatencyThreshold string `json:"latency_threshold,omitempty"`
	// MinRequests is the fewest eligible requests a window must hold to be
	// judged: below it, the window burns nothing.
	MinRequests int `json:"min_requests"`
	// Description says what the objective protects, for a reader.
	Description string `json:"description,omitempty"`
}

// Key is the SLO's identity within an env: "<workload>/<name>".
func (s ShapeSlo) Key() string { return s.Workload + "/" + s.Name }

// Budget is the fraction of the window's requests that may be bad.
func (s ShapeSlo) Budget() float64 { return 1 - s.Target }

// Window is the rolling window as a duration.
func (s ShapeSlo) Window() time.Duration { return time.Duration(s.WindowDays) * 24 * time.Hour }

// Threshold is a latency SLO's bound, 0 for availability (or one that does
// not parse: validate refuses that).
func (s ShapeSlo) Threshold() time.Duration {
	d, _ := time.ParseDuration(s.LatencyThreshold)
	return d
}

// SloGatePrefix starts the gate the error-budget control records for each
// SLO it judges: SloGatePrefix + [ShapeSlo.Key]. The @forge/ identities can
// never be caller gate names (@ has never been accepted by
// [ValidateRequiredGateName]), so a CI step cannot record a passed one.
const SloGatePrefix = "@forge/slo/"

// SloGateName is the gate an SLO's verdict is recorded under at promote.
func SloGateName(key string) string { return SloGatePrefix + key }

// ErrorBudgetGateName records the error-budget control's verdict on the
// promotion: what it judged, and any override or fix it admitted.
const ErrorBudgetGateName = "@forge/error_budget"

// The refusal reasons of the error-budget control: the codes a pipeline
// branches on.
const (
	// RefusalSloBudgetExhausted: a selected SLO's budget remaining is at or
	// below min_remaining and the release is neither a rollback nor a
	// declared fix.
	RefusalSloBudgetExhausted = "slo_budget_exhausted"
	// RefusalSloBurning: a selected SLO's burn-rate alert of a blocking
	// severity is firing.
	RefusalSloBurning = "slo_burning"
	// RefusalSloThin: a selected SLO had fewer eligible requests in its
	// window than its min_requests, and the control declares on_thin =
	// "fail". More traffic (or on_thin = "pass") admits it.
	RefusalSloThin = "slo_thin"
	// RefusalSloStatusStale: a selected SLO has no recorded budget fresher
	// than [SloStatusStaleAfter] (the control plane's recorder has not
	// judged it yet, or stopped), so the budget is unknown and an enforcing
	// control fails closed. Waiting for the recorder admits it.
	RefusalSloStatusStale = "slo_status_stale"
)

// SloStatusStaleAfter is how old a control plane's recorded SLO status may
// be and still stand for the budget now: the promote-time error-budget
// control refuses an older one ([RefusalSloStatusStale]), and `forge obs
// slo` reads the raw metrics instead of it.
const SloStatusStaleAfter = 10 * time.Minute

// What a spent budget still admits ([ShapeErrorBudget.Freeze]).
const (
	// ErrorBudgetFreezeFeatures: rollbacks (a release this env already ran)
	// and promotions that declare a fix (`--slo-fix "<why>"`) pass; feature
	// releases are refused. The default.
	ErrorBudgetFreezeFeatures = "features"
	// ErrorBudgetFreezeAll: everything but a rollback is refused.
	ErrorBudgetFreezeAll = "all"
)

// What an SLO with too little traffic to judge counts as
// ([ShapeErrorBudget.OnThin]).
const (
	ErrorBudgetOnThinPass = "pass"
	ErrorBudgetOnThinFail = "fail"
)

// ShapeErrorBudget is forge.ErrorBudget: what a spent or fast-burning error
// budget does to promotions INTO this env. Each SLO it selects is judged at
// promote and recorded as the gate [SloGateName]; the control's verdict is
// [ErrorBudgetGateName]. Every field is encoded, defaults included: the
// control is a key of its own ([BundleFeatureErrorBudget]), so nothing older
// ever reads it.
type ShapeErrorBudget struct {
	// Mode defaults to audit: the control can block a deploy.
	Mode DeliveryMode `json:"mode"`
	// Slos select the SLOs judged: "*", "<workload>/*" or
	// "<workload>/<slo>". See [ShapeErrorBudget.Selects].
	Slos []string `json:"slos"`
	// MinRemaining is the fraction of budget that must be left, [0, 1):
	// 0 refuses only an exhausted budget.
	MinRemaining float64 `json:"min_remaining"`
	// BlockOn are the burn-alert severities that refuse while firing.
	BlockOn []string `json:"block_on"`
	// Freeze is [ErrorBudgetFreezeFeatures] or [ErrorBudgetFreezeAll].
	Freeze string `json:"freeze"`
	// Floor raises a DECLARED rollback floor (reason prefix "slo:") at the
	// last release that had budget while the budget is spent, so it cannot
	// be "fixed" by rolling below it. Off by default.
	Floor bool `json:"floor"`
	// OnThin is what an SLO with fewer than its min_requests in the window
	// counts as: [ErrorBudgetOnThinPass] (the default) or
	// [ErrorBudgetOnThinFail].
	OnThin string `json:"on_thin"`
}

// Selects reports whether the control judges the SLO of key
// ("<workload>/<name>").
func (b ShapeErrorBudget) Selects(key string) bool {
	workload, _, _ := strings.Cut(key, "/")
	for _, s := range b.Slos {
		if s == "*" || s == key || s == workload+"/*" {
			return true
		}
	}
	return false
}

// SelectedSlos is every SLO of slos the control judges, in order.
func (b ShapeErrorBudget) SelectedSlos(slos []ShapeSlo) []ShapeSlo {
	var out []ShapeSlo
	for _, s := range slos {
		if b.Selects(s.Key()) {
			out = append(out, s)
		}
	}
	return out
}

// Blocks reports whether a firing burn alert of severity refuses.
func (b ShapeErrorBudget) Blocks(severity string) bool { return slices.Contains(b.BlockOn, severity) }

func (b *ShapeErrorBudget) canonical() *ShapeErrorBudget {
	out := *b
	out.Slos = sortedNonNil(b.Slos)
	out.BlockOn = sortedNonNil(b.BlockOn)
	return &out
}

func (b ShapeErrorBudget) validate() error {
	switch b.Mode {
	case DeliveryOff, DeliveryAudit, DeliveryEnforce:
	default:
		return fmt.Errorf("error_budget mode %q (expected off, audit or enforce)", b.Mode)
	}
	if len(b.Slos) == 0 {
		return errors.New("error_budget selects no SLO: name \"*\", \"<workload>/*\" or \"<workload>/<slo>\"")
	}
	for i, s := range b.Slos {
		if !errorBudgetSelectorRE.MatchString(s) {
			return fmt.Errorf("error_budget slos names %q: write \"*\", \"<workload>/*\" or \"<workload>/<slo>\"", s)
		}
		if slices.Contains(b.Slos[:i], s) {
			return fmt.Errorf("error_budget slos names %q twice", s)
		}
	}
	if b.MinRemaining < 0 || b.MinRemaining >= 1 {
		return fmt.Errorf("error_budget min_remaining %v must be in [0, 1)", b.MinRemaining)
	}
	for i, s := range b.BlockOn {
		if s != "critical" && s != "warning" && s != "info" {
			return fmt.Errorf("error_budget block_on names %q (expected critical, warning or info)", s)
		}
		if slices.Contains(b.BlockOn[:i], s) {
			return fmt.Errorf("error_budget block_on names %q twice", s)
		}
	}
	if b.Freeze != ErrorBudgetFreezeFeatures && b.Freeze != ErrorBudgetFreezeAll {
		return fmt.Errorf("error_budget freeze %q (expected %s or %s)", b.Freeze, ErrorBudgetFreezeFeatures, ErrorBudgetFreezeAll)
	}
	if b.OnThin != ErrorBudgetOnThinPass && b.OnThin != ErrorBudgetOnThinFail {
		return fmt.Errorf("error_budget on_thin %q (expected %s or %s)", b.OnThin, ErrorBudgetOnThinPass, ErrorBudgetOnThinFail)
	}
	return nil
}

// canonicalSlos sorts the SLOs by key and each selector list; nil when
// there is none.
func canonicalSlos(in []ShapeSlo) []ShapeSlo {
	if len(in) == 0 {
		return nil
	}
	out := make([]ShapeSlo, len(in))
	for i, s := range in {
		s.Procedures = sortedOrNil(s.Procedures)
		s.ExcludeProcedures = sortedOrNil(s.ExcludeProcedures)
		out[i] = s
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key() < out[j].Key() })
	return out
}

// validate holds an SLO to the rules forge.Slo checks in kcl/schema.k.
func (s ShapeSlo) validate() error {
	switch {
	case !sloWorkloadRE.MatchString(s.Workload):
		return fmt.Errorf("slo %q: workload %q is not a workload name", s.Name, s.Workload)
	case !sloNameRE.MatchString(s.Name):
		return fmt.Errorf("slo %q: name must be lowercase letters, digits and -, starting with a letter", s.Key())
	case strings.TrimSpace(s.Service) == "":
		return fmt.Errorf("slo %q: no service", s.Key())
	case s.Target < MinSloTarget || s.Target >= 1:
		return fmt.Errorf("slo %q: target %v must be in [%v, 1)", s.Key(), s.Target, MinSloTarget)
	case !slices.Contains(SloWindowDays, s.WindowDays):
		return fmt.Errorf("slo %q: window_days %d (expected one of %v)", s.Key(), s.WindowDays, SloWindowDays)
	case s.MinRequests < 0:
		return fmt.Errorf("slo %q: min_requests %d is negative", s.Key(), s.MinRequests)
	}
	for _, p := range append(slices.Clone(s.Procedures), s.ExcludeProcedures...) {
		if !sloProcedureRE.MatchString(p) {
			return fmt.Errorf("slo %q: procedure %q is not /pkg.Service/Method or /pkg.Service/*", s.Key(), p)
		}
	}
	for _, p := range s.ExcludeProcedures {
		if slices.Contains(s.Procedures, p) {
			return fmt.Errorf("slo %q: %q is both selected and excluded", s.Key(), p)
		}
	}
	switch s.Kind {
	case SloKindAvailability:
		if s.LatencyThreshold != "" {
			return fmt.Errorf("slo %q: an availability SLO has no latency_threshold", s.Key())
		}
	case SloKindLatency:
		d, err := time.ParseDuration(s.LatencyThreshold)
		if err != nil || !slices.Contains(SloLatencyBounds, d.Seconds()) {
			return fmt.Errorf("slo %q: latency_threshold %q is not one of rpc.server.duration's bucket bounds %v (seconds)", s.Key(), s.LatencyThreshold, SloLatencyBounds)
		}
	default:
		return fmt.Errorf("slo %q: kind %q (expected %s or %s)", s.Key(), s.Kind, SloKindAvailability, SloKindLatency)
	}
	return nil
}

// validateSlos checks every SLO and that each key is recorded once, and that
// an error-budget control names no SLO the env does not declare.
func validateSlos(slos []ShapeSlo, p *ShapeDeliveryPolicy) error {
	seen := map[string]bool{}
	for _, s := range slos {
		if err := s.validate(); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		if seen[s.Key()] {
			return fmt.Errorf("%w: slo %q is recorded twice", ErrInvalid, s.Key())
		}
		seen[s.Key()] = true
	}
	if p == nil || p.ErrorBudget == nil {
		return nil
	}
	for _, sel := range p.ErrorBudget.Slos {
		if sel == "*" {
			continue
		}
		workload, name, _ := strings.Cut(sel, "/")
		if !slices.ContainsFunc(slos, func(s ShapeSlo) bool { return s.Workload == workload && (name == "*" || s.Name == name) }) {
			return fmt.Errorf("%w: delivery_policy.error_budget selects %q, which names no SLO this env declares", ErrInvalid, sel)
		}
	}
	return nil
}

// ValidateSlos is the shape's check of an env's SLOs and its error-budget
// selectors, run where a render is read so a bad declaration is refused at
// render rather than at the first cut.
func ValidateSlos(slos []ShapeSlo, p *ShapeDeliveryPolicy) error {
	return validateSlos(canonicalSlos(slos), p)
}

// CheckErrorBudget refuses a shape whose delivery policy ENFORCES an error
// budget on a reader that does not judge it: one that does not decode
// [BundleFeatureErrorBudget] and [BundleFeatureSlos] and advertise
// [CapabilityEnforcesErrorBudget] would record the control and admit every
// promotion it refuses. In audit it is sent to a reader that decodes it and
// stripped for one that does not ([BundleReader.LimitShape]). The nil reader
// (this forge's own machine ledger, whose render refuses an enforcing
// budget) always passes.
func (r *BundleReader) CheckErrorBudget(s Shape) error {
	if r == nil || s.DeliveryPolicy == nil || s.DeliveryPolicy.ErrorBudget == nil || s.DeliveryPolicy.ErrorBudget.Mode != DeliveryEnforce {
		return nil
	}
	if r.Supports(BundleFeatureErrorBudget) && r.Supports(BundleFeatureSlos) && r.Supports(CapabilityEnforcesErrorBudget) {
		return nil
	}
	return RefuseUnlessRollback(fmt.Errorf("this env enforces delivery_policy.error_budget, which this control plane does not judge (it does not advertise %q), "+
		"so a promotion a spent budget refuses would be admitted. Set the mode to \"audit\" until the control plane is upgraded, or remove the declaration",
		CapabilityEnforcesErrorBudget))
}
