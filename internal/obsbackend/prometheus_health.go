package obsbackend

// Release health over a Prometheus-compatible source (selfhosted-metrics.md
// §4). The windows, thresholds and verdict are pkg/releasehealth's, the rule
// the control plane and the local backend apply; this file maps each check to
// PromQL.
//
// WINDOWS. Each counter and histogram figure of a window [From, To) is one
// instant query at To over `increase(x[To-From])`. increase extrapolates at
// the window's edges, so a count compared with min_requests or
// error_rate_min_errors is an estimate, rounded; a window shorter than about
// two scrape intervals holds no samples and reads as no traffic.
//
// VERSIONS. The before window is read whole, every version; the after window
// is read at the judged release's version label when the subject names one.
// Version share divides the release's increase in calls by every version's
// in the same scope, per service: a zero denominator is no traffic, never a
// 100% share.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend/promread"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

// requestMetric is one family of request metrics a service may expose.
type requestMetric struct {
	// calls counts requests; errors counts failed ones, or, when "", the
	// calls that errorMatch selects are the failed ones.
	calls, errors string
	errorMatch    promread.Matcher
	// bucket is the duration histogram's buckets, in seconds.
	bucket string
	// endpoint is the label naming the endpoint, where the series carry it.
	endpoint string
}

// The request metric families, preferred first: a forge-built Go service's
// interceptor metrics (pkg/observe/interceptors.go, rpc.server.*) as an OTel
// Prometheus exporter writes them, then OTel semconv
// http.server.request.duration for any other app.
var requestMetrics = []requestMetric{
	{calls: "rpc_server_calls_total", errors: "rpc_server_errors_total", bucket: "rpc_server_duration_seconds_bucket", endpoint: "procedure"},
	{calls: "http_server_request_duration_seconds_count", errorMatch: promread.Re("http_response_status_code", "5.."),
		bucket: "http_server_request_duration_seconds_bucket", endpoint: "http_route"},
}

// The findings a Prometheus can never judge, and why: it holds no logs (so no
// issue), no spans (so no per-op figures) and no browser telemetry. The
// control-plane features (probes, site audits) are not listed: a self-hosted
// env has none to judge.
var prometheusUnanswered = map[string]string{
	release.HealthNewIssue:              "the prometheus source holds no logs",
	release.HealthRegressedIssue:        "the prometheus source holds no logs",
	release.HealthChangedOpErrors:       "the prometheus source holds no spans",
	release.HealthChangedOpLatency:      "the prometheus source holds no spans",
	release.HealthBrowserErrors:         "the prometheus source holds no browser telemetry",
	release.HealthBrowserFailedRequests: "the prometheus source holds no browser telemetry",
	release.HealthBrowserPageLoad:       "the prometheus source holds no browser telemetry",
	release.HealthAIErrorRate:           "the prometheus source holds no spans",
	release.HealthAILatency:             "the prometheus source holds no spans",
	release.HealthAIToolErrors:          "the prometheus source holds no spans",
	release.HealthAICost:                "the prometheus source holds no spans",
	release.HealthAIScore:               "the prometheus source holds no scores",
	release.HealthAIFeedback:            "the prometheus source holds no scores",
}

// prometheusNoLogs are Evaluate's own not_evaluated entries: issues are not
// judged here, so an issue alert counts as an alert (issue_alerts.go).
var prometheusNoLogs = []string{release.HealthNewIssue, release.HealthRegressedIssue}

// ReleaseHealth implements HealthReader.
func (p Prometheus) ReleaseHealth(ctx context.Context, req HealthRequest) (HealthResult, error) {
	var out HealthResult
	th, err := releasehealth.Resolve(req.Options)
	if err != nil {
		return out, Wrong("%s", trimInvalid(err))
	}
	if !promread.ValidLabelName(p.serviceLabel()) || !promread.ValidLabelName(p.versionLabel()) {
		return out, Wrong("observability.read.prometheus.labels: %q and %q must be label names", p.serviceLabel(), p.versionLabel())
	}
	scope, err := p.scope()
	if err != nil {
		return out, err
	}
	now := req.Now
	if now.IsZero() {
		now = time.Now()
	}
	subject, prev, next, err := p.subject(ctx, req)
	if err != nil {
		return out, err
	}
	if subject.PromotedAt.After(now) {
		return out, Wrong("the instant to judge from is in the future")
	}
	// No release names no version to narrow the after window to: judging by
	// version would silently judge every version's calls. Only judge_by =
	// "time" judges without one, and then every service is marked time-only.
	if subject.Release == "" && p.Source.JudgeBy != JudgeByTime {
		return out, Wrong("no release to judge by version (observability.read.prometheus.judge_by = %q): name the release the instant promoted with --release, or set judge_by = \"time\"", JudgeByVersion)
	}
	win := releasehealth.Plan(subject.PromotedAt, th.Window, prev, next, now)
	span := releasehealth.Range{From: win.Before.From, To: win.After.To}

	families, err := p.requestFamilies(ctx, scope, span)
	if err != nil {
		return out, err
	}

	version := subject.Release
	services, versionNotes, noLatency, err := p.services(ctx, &out, families, scope, win, th, version)
	if err != nil {
		return out, err
	}
	unanswered := maps.Clone(prometheusUnanswered)
	if len(noLatency) > 0 {
		// Request counters with no duration histogram: latency was never
		// measured for these services, so it is not evaluated rather than
		// read as zero.
		unanswered[release.HealthLatency] = fmt.Sprintf("no duration histogram for %s, so its latency was not measured", strings.Join(noLatency, ", "))
	}
	alerts, history, why, err := p.alertHistory(ctx, &out, scope, win, th)
	if errors.Is(err, promread.ErrTooManySeries) {
		alerts, history, why, err = nil, nil, "too many series", nil
	}
	if err != nil {
		return out, err
	}
	if why != "" {
		unanswered[release.HealthAlertFiring] = why
	}
	workloads, why, err := p.restarts(ctx, &out, scope, win.After)
	if errors.Is(err, promread.ErrTooManySeries) {
		workloads, why, err = nil, "too many series", nil
	}
	if err != nil {
		return out, err
	}
	if why != "" {
		unanswered[release.HealthWorkloadRestarts] = why
	}
	out.Report = releasehealth.Evaluate(releasehealth.Input{
		Subject:      subject,
		Windows:      win,
		Services:     services,
		Alerts:       alerts,
		AlertHistory: history,
		Workloads:    workloads,
		Thresholds:   th,
		NotEvaluated: append(slices.Clone(prometheusNoLogs), versionNotes...),
	})
	// What the source could not judge, each with its reason; one that the
	// env's fail_on names explicitly holds the verdict (decision 4).
	out.Report = releasehealth.WithSourceCapabilities(out.Report, releasehealth.SourceCapabilities{
		Source: BackendPrometheus, Unanswered: unanswered, FailOnExplicit: p.FailOnExplicit,
	})
	return out, nil
}

// subject is the promotion a check judges and its neighbours: the instant
// the caller named (--since), else the ledger's promotion by id, by release,
// or its newest.
func (p Prometheus) subject(ctx context.Context, req HealthRequest) (releasehealth.Subject, *time.Time, *time.Time, error) {
	if !req.PromotedAt.IsZero() {
		return releasehealth.Subject{PromotedAt: req.PromotedAt.UTC(), Release: req.Release}, nil, nil, nil
	}
	if p.Promotions == nil {
		return releasehealth.Subject{}, nil, nil, Wrong("env %s has no ledger forge can read here: give the instant to judge from (--since)", p.Env)
	}
	ps, err := p.Promotions(ctx)
	if err != nil {
		return releasehealth.Subject{}, nil, nil, Undetermined("cannot read env %s's release ledger", p.Env).Cause(err).
			With(Cmd("forge", "obs", "check", p.Env, "--since", "20m"))
	}
	at := -1
	for i := len(ps) - 1; i >= 0; i-- {
		if (req.PromotionID == "" || ps[i].ID == req.PromotionID) && (req.Release == "" || ps[i].Release == req.Release) {
			at = i
			break
		}
	}
	if at < 0 {
		what := "no promotion"
		switch {
		case req.PromotionID != "":
			what = "no promotion " + req.PromotionID
		case req.Release != "":
			what = "no promotion of " + req.Release
		}
		return releasehealth.Subject{}, nil, nil, Undetermined("%s is recorded in env %s's release ledger: give the instant to judge from (--since)", what, p.Env).
			With(Cmd("forge", "obs", "check", p.Env, "--since", "20m"))
	}
	pr := ps[at]
	s := releasehealth.Subject{PromotionID: pr.ID, Release: pr.Release, PromotedAt: pr.PromotedAt.UTC(), MarkerSource: releasehealth.MarkerPromotion}
	var prev, next *time.Time
	if at > 0 {
		t := ps[at-1].PromotedAt.UTC()
		prev, s.PreviousRelease = &t, ps[at-1].Release
	}
	if at+1 < len(ps) {
		t := ps[at+1].PromotedAt.UTC()
		next = &t
	}
	return s, prev, next, nil
}

// requestFamilies are the request metric families the source holds over
// span, preferred first.
func (p Prometheus) requestFamilies(ctx context.Context, scope promread.Selector, span releasehealth.Range) ([]requestMetric, error) {
	names := make([]string, len(requestMetrics))
	for i, m := range requestMetrics {
		names[i] = m.calls
	}
	match, err := promread.MetricMatching(strings.Join(names, "|"), scope)
	if err != nil {
		return nil, Wrong("%v", err)
	}
	stored, err := p.Client.MetricNames(ctx, []string{match}, span.From, span.To)
	if err != nil {
		return nil, p.readErr(err)
	}
	var out []requestMetric
	for _, m := range requestMetrics {
		for _, s := range stored {
			if s == m.calls {
				out = append(out, m)
				break
			}
		}
	}
	return out, nil
}

// NotEvaluatedVersion prefixes the not_evaluated entries about a service
// whose series carry no version label (decision 5).
const NotEvaluatedVersion = "version:"

// services reads every service's figures over both windows: per service and
// per endpoint, each endpoint's baseline_window figures, and the release's
// share of the after window. A service in two families is read from the
// first. notes are the version entries (decision 5): a service whose after
// window has calls with no version label is, by default, not judged on the
// unversioned calls (naming the relabel rule), and with judge_by = "time" is
// judged on every version's calls and marked time-only. Either way its
// version share is not evaluated: unversioned calls cannot prove a rollout
// complete.
func (p Prometheus) services(ctx context.Context, out *HealthResult, families []requestMetric, scope promread.Selector, win releasehealth.Windows, th releasehealth.Thresholds, version string) (services []releasehealth.ServiceHealth, notes, noLatency []string, err error) {
	svc := p.serviceLabel()
	byService := map[string]*releasehealth.ServiceHealth{}
	var order []string
	baselineWin := releasehealth.Range{From: win.Before.To.Add(-th.BaselineWindow), To: win.Before.To}
	for _, m := range families {
		unmeasured := map[string]bool{} // this family's services whose latency was not measured
		before, noBefore, err := p.red(ctx, out, m, scope, win.Before, "", []string{svc})
		if err != nil {
			return nil, nil, nil, err
		}
		after, noAfter, err := p.red(ctx, out, m, scope, win.After, version, []string{svc})
		if err != nil {
			return nil, nil, nil, err
		}
		for _, k := range append(noBefore, noAfter...) {
			unmeasured[k] = true
		}
		groups := []string{svc, m.endpoint}
		var beforeEP, afterEP, baselineEP map[string]releasehealth.WindowStats
		whole := true
		if beforeEP, _, err = p.red(ctx, out, m, scope, win.Before, "", groups); err == nil {
			if afterEP, _, err = p.red(ctx, out, m, scope, win.After, version, groups); err == nil {
				baselineEP, _, err = p.red(ctx, out, m, scope, baselineWin, "", groups)
			}
		}
		switch {
		case errors.Is(err, promread.ErrTooManySeries):
			// Too many endpoints to judge one by one: the service-level
			// figures are judged instead, for both windows alike.
			whole = false
		case err != nil:
			return nil, nil, nil, err
		}
		whole = whole && len(beforeEP) <= obsquery.MaxREDEndpoints && len(afterEP) <= obsquery.MaxREDEndpoints
		var shares map[string]*float64
		var unversioned, versioned map[string]float64
		if version != "" {
			if shares, unversioned, versioned, err = p.versionShares(ctx, out, m, scope, win.After, version); err != nil {
				return nil, nil, nil, err
			}
		}
		// judge_by = "time": the unversioned services' after window is every
		// version's.
		var afterAll, afterAllEP map[string]releasehealth.WindowStats
		if p.Source.JudgeBy == JudgeByTime && len(unversioned) > 0 {
			var noAll []string
			if afterAll, noAll, err = p.red(ctx, out, m, scope, win.After, "", []string{svc}); err != nil {
				return nil, nil, nil, err
			}
			for _, k := range noAll {
				unmeasured[k] = true
			}
			if whole {
				if afterAllEP, _, err = p.red(ctx, out, m, scope, win.After, "", groups); err != nil {
					return nil, nil, nil, err
				}
			}
		}
		names := map[string]bool{}
		for k := range before {
			names[k] = true
		}
		for k := range after {
			names[k] = true
		}
		for k := range unversioned {
			names[k] = true
		}
		for name := range names {
			if _, ok := byService[name]; ok {
				continue // read from a preferred family
			}
			s := &releasehealth.ServiceHealth{Service: name, Before: before[name], After: after[name], Signal: releasehealth.SignalMetrics, VersionShare: shares[name]}
			aEP := afterEP
			if version == "" {
				// judge_by = "time" with no release named (ReleaseHealth
				// refuses one under "version").
				s.TimeOnly = true
				notes = append(notes, fmt.Sprintf("%s %s: judged by time only, not version-scoped (no release named; judge_by = \"time\")", NotEvaluatedVersion, name))
			}
			if u := unversioned[name]; u > 0 {
				s.VersionShare = nil
				label := fmt.Sprintf("no %s label on %s", p.versionLabel(), m.calls)
				switch {
				case p.Source.JudgeBy == JudgeByTime:
					s.After, s.TimeOnly, aEP = afterAll[name], true, afterAllEP
					notes = append(notes, fmt.Sprintf("%s %s: judged by time only, not version-scoped (%s; judge_by = \"time\")", NotEvaluatedVersion, name, label))
				case versioned[name] == 0:
					notes = append(notes, fmt.Sprintf("%s %s: not evaluated (%s: relabel the pod label app.kubernetes.io/version to %s, or set judge_by = \"time\")", NotEvaluatedVersion, name, label, p.versionLabel()))
				default:
					notes = append(notes, fmt.Sprintf("%s %s: version share not evaluated (%.0f%% of its calls carry %s)", NotEvaluatedVersion, name, 100*u/(u+versioned[name]), label))
				}
			}
			if whole {
				s.Endpoints = endpointsOf(name, beforeEP, aEP, baselineEP)
			}
			byService[name] = s
			order = append(order, name)
			if unmeasured[name] {
				noLatency = append(noLatency, name)
			}
		}
	}
	sort.Strings(order)
	sort.Strings(notes)
	sort.Strings(noLatency)
	services = make([]releasehealth.ServiceHealth, 0, len(order))
	for _, name := range order {
		services = append(services, *byService[name])
	}
	return services, notes, noLatency, nil
}

// endpointsOf pairs one service's endpoints across the windows. The maps are
// keyed by "<service>\x00<endpoint>".
func endpointsOf(service string, before, after, baseline map[string]releasehealth.WindowStats) []releasehealth.EndpointHealth {
	split := func(m map[string]releasehealth.WindowStats) map[string]releasehealth.WindowStats {
		out := map[string]releasehealth.WindowStats{}
		for k, v := range m {
			if s, ep, ok := strings.Cut(k, "\x00"); ok && s == service && ep != "" {
				out[ep] = v
			}
		}
		return out
	}
	return endpointHealth(split(before), split(after), split(baseline))
}

// red reads one window's request figures of one family, grouped by groups
// (the service label, and the endpoint label for per-endpoint figures),
// keyed by the groups' values joined with "\x00". version, when set, narrows
// the series to that release. noLatency are the keys with calls whose
// duration histogram answered nothing: their latency was not measured, and
// is never read as zero.
func (p Prometheus) red(ctx context.Context, out *HealthResult, m requestMetric, scope promread.Selector, w releasehealth.Range, version string, groups []string) (stats map[string]releasehealth.WindowStats, noLatency []string, err error) {
	stats = map[string]releasehealth.WindowStats{}
	if w.To.Sub(w.From) < time.Second {
		return stats, nil, nil
	}
	sel := scope
	if version != "" {
		sel = sel.With(promread.Eq(p.versionLabel(), version))
	}
	by, err := promread.By(groups...)
	if err != nil {
		return nil, nil, Wrong("%v", err)
	}
	byLe, err := promread.By(append(append([]string(nil), groups...), "le")...)
	if err != nil {
		return nil, nil, Wrong("%v", err)
	}
	rng, at := windowArgs(w)
	label := strings.Join(groups, ",") + " " + w.From.UTC().Format(time.RFC3339)
	key := func(r row) (string, bool) {
		vals := make([]string, len(groups))
		for i, g := range groups {
			if vals[i] = r.labels[g]; vals[i] == "" {
				return "", false // a series no group names cannot be attributed
			}
		}
		return strings.Join(vals, "\x00"), true
	}
	read := func(purpose, q string) (map[string]float64, error) {
		rows, err := p.vector(ctx, out, purpose+" by "+label, q, at)
		if err != nil {
			return nil, err
		}
		res := map[string]float64{}
		for _, r := range rows {
			if k, ok := key(r); ok {
				res[k] += r.value
			}
		}
		return res, nil
	}
	calls, err := read("requests", fmt.Sprintf("sum %s (increase(%s%s))", by, metric(m.calls, sel), rng))
	if err != nil {
		return nil, nil, err
	}
	var errQ string
	if m.errors != "" {
		errQ = fmt.Sprintf("sum %s (increase(%s%s))", by, metric(m.errors, sel), rng)
	} else {
		errQ = fmt.Sprintf("sum %s (increase(%s%s))", by, metric(m.calls, sel.With(m.errorMatch)), rng)
	}
	errs, err := read("errors", errQ)
	if err != nil {
		return nil, nil, err
	}
	quantile := func(q float64) (map[string]float64, error) {
		return read(fmt.Sprintf("p%g latency", q*100), fmt.Sprintf("histogram_quantile(%g, sum %s (increase(%s%s)))", q, byLe, metric(m.bucket, sel), rng))
	}
	p50, err := quantile(0.5)
	if err != nil {
		return nil, nil, err
	}
	p95, err := quantile(0.95)
	if err != nil {
		return nil, nil, err
	}
	p99, err := quantile(0.99)
	if err != nil {
		return nil, nil, err
	}
	ms := func(m map[string]float64, k string) float64 {
		if v, ok := m[k]; ok && !math.IsNaN(v) && !math.IsInf(v, 0) {
			return v * 1000
		}
		return 0
	}
	for k, n := range calls {
		ws := releasehealth.WindowStats{Requests: int64(math.Round(n)), P50Ms: ms(p50, k), P95Ms: ms(p95, k), P99Ms: ms(p99, k)}
		if n > 0 {
			ws.ErrorRate = math.Min(errs[k]/n, 1)
			if v, ok := p95[k]; !ok || math.IsNaN(v) || math.IsInf(v, 0) {
				noLatency = append(noLatency, k)
			}
		}
		stats[k] = ws
	}
	sort.Strings(noLatency)
	return stats, noLatency, nil
}

// versionShares is each service's share of the after window's calls served
// by version, over every version in the same scope, and its calls that carry
// no version label (unversioned) or one (versioned). A service with no
// versioned calls has no share.
func (p Prometheus) versionShares(ctx context.Context, out *HealthResult, m requestMetric, scope promread.Selector, w releasehealth.Range, version string) (shares map[string]*float64, unversioned, versioned map[string]float64, err error) {
	shares, unversioned, versioned = map[string]*float64{}, map[string]float64{}, map[string]float64{}
	if w.To.Sub(w.From) < time.Second {
		return shares, unversioned, versioned, nil
	}
	svc, ver := p.serviceLabel(), p.versionLabel()
	by, err := promread.By(svc, ver)
	if err != nil {
		return nil, nil, nil, Wrong("%v", err)
	}
	rng, at := windowArgs(w)
	rows, err := p.vector(ctx, out, "version share", fmt.Sprintf("sum %s (increase(%s%s))", by, metric(m.calls, scope), rng), at)
	if err != nil {
		return nil, nil, nil, err
	}
	target := map[string]float64{}
	for _, r := range rows {
		name := r.labels[svc]
		if name == "" || r.value <= 0 {
			continue
		}
		switch v := r.labels[ver]; v {
		case "":
			unversioned[name] += r.value
		case version:
			target[name] += r.value
			versioned[name] += r.value
		default:
			versioned[name] += r.value
		}
	}
	for name, t := range versioned {
		if t > 0 {
			s := target[name] / t
			shares[name] = &s
		}
	}
	return shares, unversioned, versioned, nil
}

// restarts reads the container restarts in the env's namespaces over the
// after window from kube-state-metrics. why says why they could not be
// judged: no namespace declared, or no kube-state-metrics series (never read
// as zero restarts).
func (p Prometheus) restarts(ctx context.Context, out *HealthResult, scope promread.Selector, w releasehealth.Range) ([]releasehealth.Workload, string, error) {
	if len(p.Namespaces) == 0 {
		return nil, "the env declares no cluster namespace to read restarts in", nil
	}
	if w.To.Sub(w.From) < time.Second {
		return nil, "", nil
	}
	rng, at := windowArgs(w)
	by, _ := promread.By("namespace", "pod", "container")
	byReason, _ := promread.By("namespace", "pod", "container", "reason")
	seen := false
	var workloads []releasehealth.Workload
	for _, ns := range p.Namespaces {
		sel := scope.With(promread.Eq("namespace", ns))
		rows, err := p.vector(ctx, out, "restarts in "+ns, fmt.Sprintf("sum %s (increase(%s%s))", by, metric("kube_pod_container_status_restarts_total", sel), rng), at)
		if err != nil {
			return nil, "", err
		}
		seen = seen || len(rows) > 0
		reasons := map[string]string{}
		rrows, err := p.vector(ctx, out, "last termination reasons in "+ns,
			fmt.Sprintf("max %s (last_over_time(%s%s)) == 1", byReason, metric("kube_pod_container_status_last_terminated_reason", sel), rng), at)
		if err != nil {
			return nil, "", err
		}
		for _, r := range rrows {
			reasons[identity(r.labels, "reason")] = r.labels["reason"]
		}
		for _, r := range rows {
			n := int64(math.Round(r.value))
			if n < 1 {
				continue
			}
			workloads = append(workloads, releasehealth.Workload{
				Workload: r.labels["namespace"] + "/" + r.labels["pod"] + "/" + r.labels["container"], Restarts: n,
				LastTerminatedReason: reasons[identity(r.labels)],
			})
		}
	}
	if !seen {
		return nil, "no kube_pod_container_status_restarts_total in the prometheus source (kube-state-metrics)", nil
	}
	sort.Slice(workloads, func(i, j int) bool { return workloads[i].Workload < workloads[j].Workload })
	return workloads, "", nil
}
