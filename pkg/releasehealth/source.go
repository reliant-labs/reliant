package releasehealth

// WHAT A SOURCE CANNOT ANSWER (selfhosted-metrics.md §4, decision 4). A
// telemetry source that holds only some signals (a Prometheus holds metrics,
// not logs or spans) cannot judge every finding. [WithSourceCapabilities]
// names each finding it could not judge in not_evaluated, one entry per code
// with a fixed reason phrase, never backend text:
//
//	new_issue: not evaluated (the prometheus source holds no logs)
//
// Such an entry holds the verdict (INCONCLUSIVE, [ReasonSourceNotEvaluated])
// only when fail_on names the finding EXPLICITLY: the env's
// release_health.fail_on lists it itself rather than by default, or this
// call's --fail-on does. A finding gated only by the default fail_on is
// listed and holds nothing, so a Prometheus-only env is not held forever by
// new_issue, which the default gates and no Prometheus can answer. A held
// entry ends with [sourceGated].

import (
	"slices"
	"strings"

	"github.com/reliant-labs/forge/pkg/release"
)

// ReasonSourceNotEvaluated is the reason when the requests would prove the
// release good, but fail_on explicitly names a finding the telemetry source
// cannot judge; see [SourceHolds].
const ReasonSourceNotEvaluated = "source_not_evaluated"

// sourceGated marks a not_evaluated entry of a finding fail_on names
// explicitly: it holds the verdict.
const sourceGated = " — fail_on names it"

// SourceCapabilities is what one telemetry source cannot judge.
type SourceCapabilities struct {
	// Source names the source kind ("prometheus").
	Source string
	// Unanswered maps each finding code the source could not judge to why,
	// a fixed phrase ("the prometheus source holds no logs").
	Unanswered map[string]string
	// FailOnExplicit are the codes the env's release_health.fail_on names
	// itself, not by default.
	FailOnExplicit []string
}

// WithSourceCapabilities records what the source could not judge (above):
// one not_evaluated entry per unanswered code, in release.HealthFindings
// order, marked as holding when fail_on names the code explicitly, and
// recomputes the verdict. A code already judged by a finding is left alone,
// and any earlier entry for the same code (a bare code, or one written by an
// earlier call) is replaced, so the function is idempotent.
func WithSourceCapabilities(r Report, caps SourceCapabilities) Report {
	if len(caps.Unanswered) == 0 {
		return r
	}
	explicit := caps.FailOnExplicit
	for _, th := range r.Thresholds {
		if th.Name == ThresholdFailOn && th.Source == SourceRequest {
			explicit = failOnOf(r.Thresholds) // this call's --fail-on is explicit
		}
	}
	failOn := failOnOf(r.Thresholds)
	out := r
	out.NotEvaluated = slices.DeleteFunc(slices.Clone(r.NotEvaluated), func(e string) bool {
		_, unanswered := caps.Unanswered[NotEvaluatedCode(e)]
		return unanswered
	})
	for _, code := range release.HealthFindings {
		why, ok := caps.Unanswered[code]
		if !ok || slices.ContainsFunc(r.Findings, func(f Finding) bool { return f.Code == code }) {
			continue
		}
		e := code + ": not evaluated (" + why + ")"
		if slices.Contains(explicit, code) && slices.Contains(failOn, code) {
			e += sourceGated
		}
		out.NotEvaluated = append(out.NotEvaluated, e)
	}
	if len(out.NotEvaluated) == 0 {
		out.NotEvaluated = nil
	}
	if slices.Equal(out.NotEvaluated, r.NotEvaluated) {
		return out
	}
	out.Verdict = verdictOf(out.Findings, out.AfterComplete, out.Services, gaugeOf(out.Thresholds), out.unproven(), out.Runs)
	return out
}

// SourceHolds reports whether not_evaluated entry e is a finding the source
// could not judge that fail_on names explicitly: it keeps the release from
// being proven good.
func SourceHolds(e string) bool {
	return NotEvaluatedCode(e) != "" && strings.HasSuffix(e, sourceGated)
}

// SourceHeld is r's not_evaluated entries that hold its verdict
// (SourceHolds), in order; nil when none does.
func (r Report) SourceHeld() []string {
	var out []string
	for _, e := range r.NotEvaluated {
		if SourceHolds(e) {
			out = append(out, e)
		}
	}
	return out
}
