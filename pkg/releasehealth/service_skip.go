package releasehealth

// SERVICE SKIPS (release_health.services). An env may declare that a
// finding is not judged for one service: control-plane prod's Temporal
// worker, whose p95 measures long workflow activities rather than requests,
// so its latency comparison is noise while its error rate still matters. The
// declaration is the env's policy (release.ShapeReleaseHealth.Services),
// resolved into Thresholds.Skip and listed in a report's thresholds as
// ThresholdSkip, so a fold that adds findings after the judge (changed ops,
// AI) reads it from the report as it reads every other threshold, on either
// side of the wire.
//
// A skipped finding is not a finding: it neither fails, warns, nor holds an
// early pass. The report names each declared skip in not_evaluated
// ("latency not judged for temporal-worker: release_health.services declares
// it"), so a PASS is never read as covering it. Every other finding of the
// service, and every finding of every other service, is judged as before;
// only the comparisons judged from a service's own figures can be skipped
// (release.ServiceSkippableFindings).

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/pkg/release"
)

// ThresholdSkip lists the findings the env's policy does not judge for one
// service (release_health.services), as "service:code" pairs, sorted and
// comma-separated. Listed only when the policy declares one, so a report of
// an env that declares none lists the thresholds it always did. It is the
// policy's, never a --threshold override.
const ThresholdSkip = "skip"

// skipNote is the not_evaluated entry of one declared skip.
func skipNote(service, code string) string {
	return fmt.Sprintf("%s not judged for %s: release_health.services declares it", code, service)
}

// skipsOfShape is the policy's Services as Thresholds.Skip: each service that
// skips something, its codes sorted; nil when none does.
func skipsOfShape(h release.ShapeReleaseHealth) map[string][]string {
	var out map[string][]string
	for name, s := range h.Services {
		codes := slices.Compact(slices.Sorted(slices.Values(s.Skip)))
		if len(codes) == 0 {
			continue
		}
		if out == nil {
			out = map[string][]string{}
		}
		out[name] = codes
	}
	return out
}

// skipText is skips as ThresholdSkip's value.
func skipText(skips map[string][]string) string {
	var pairs []string
	for _, name := range slices.Sorted(maps.Keys(skips)) {
		for _, c := range skips[name] {
			pairs = append(pairs, name+":"+c)
		}
	}
	return strings.Join(pairs, ",")
}

// skipsOf reads the skips from a judged report's thresholds; nil when it
// lists none (an env that declares none, or a judge that predates the field).
// A pair that does not parse, or names a code no service may skip, is
// ignored: it can only judge more, never less.
func skipsOf(ths []Threshold) map[string][]string {
	var out map[string][]string
	for _, th := range ths {
		if th.Name != ThresholdSkip {
			continue
		}
		for _, pair := range strings.Split(th.Value, ",") {
			i := strings.LastIndex(pair, ":")
			if i <= 0 {
				continue
			}
			name, code := strings.TrimSpace(pair[:i]), strings.TrimSpace(pair[i+1:])
			if name == "" || !slices.Contains(release.ServiceSkippableFindings, code) {
				continue
			}
			if out == nil {
				out = map[string][]string{}
			}
			if !slices.Contains(out[name], code) {
				out[name] = append(out[name], code)
			}
		}
	}
	return out
}

// skipped reports whether f is a finding skips does not judge.
func skipped(skips map[string][]string, f Finding) bool {
	return f.Service != "" && slices.Contains(skips[f.Service], f.Code)
}

// skipNotes are the not_evaluated entries of skips, in a stable order.
func skipNotes(skips map[string][]string) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(skips)) {
		for _, c := range skips[name] {
			out = append(out, skipNote(name, c))
		}
	}
	return out
}

// WithServiceSkips applies the env's declared service skips, read from the
// report's thresholds, to a judged report: a finding the policy does not
// judge for its service is removed, each declared skip is named in
// NotEvaluated, and the verdict is recomputed when a finding is removed, so
// it can improve: what the env declared unjudged was never evidence. It is
// idempotent, and [Evaluate], [WithChangedOps] and [WithAI] apply the rule
// themselves; over a report that lists no skip it changes nothing.
func WithServiceSkips(r Report) Report {
	skips := skipsOf(r.Thresholds)
	if len(skips) == 0 {
		return r
	}
	out := r
	out.NotEvaluated = withNotEvaluated(r.NotEvaluated, skipNotes(skips))
	out.Findings = slices.DeleteFunc(slices.Clone(r.Findings), func(f Finding) bool { return skipped(skips, f) })
	if len(out.Findings) == len(r.Findings) {
		out.Findings = r.Findings
		return out
	}
	out.Verdict = verdictOf(out.Findings, out.AfterComplete, out.Services, gaugeOf(out.Thresholds), out.unproven(), out.Runs)
	// Alert evidence is independent of service comparisons. A report from an
	// older judge may list a critical alert without its failing finding.
	return WithStandingAlerts(out, nil)
}
