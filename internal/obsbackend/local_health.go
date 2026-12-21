package obsbackend

// Release health over the project's own ClickStack. There are no promotions
// locally, so the caller names the instant P (`--since`, or the start of the
// last `forge env up`); the windows, thresholds and verdict are
// pkg/releasehealth's, the same rule the control plane applies.
//
// Not evaluated locally, and said so in the report: regressed issues (issues
// carry no state here), firing alerts and workload restarts (no alert state or
// orchestrator).

import (
	"context"
	"sort"
	"strconv"
	"time"

	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

// localNewIssuesSQL groups server errors by the sfp1 fingerprint over both
// windows and keeps the groups first seen at or after P. It is the
// query-time form of the control plane's `issues` table; the expressions are
// pkg/obsquery's, the values are bound parameters. Its records are the ones
// `forge obs issues` groups: ERROR log records and the failed spans'
// exceptions no log record reports (obsquery.ServerIssueRecordsSQL).
var localNewIssuesSQL = `SELECT ` + obsquery.ServerFingerprintSQL + ` AS fp,
       any(` + obsquery.ServerTitleSQL + `) AS title,
       any(` + obsquery.ServerIssueCulpritSQL + `) AS culprit,
       any(ServiceName) AS service,
       count() AS events,
       min(Timestamp) AS first_seen
FROM (` + obsquery.ServerIssueRecordsSQL("otel_logs", "otel_traces", "{from:DateTime64(9)}", "{to:DateTime64(9)}") + `)
WHERE Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}
  AND ` + obsquery.ServerErrorOrCrashFilterSQL + `
  AND ResourceAttributes['deployment.environment.name'] = {env:String}
GROUP BY fp
HAVING first_seen >= {since:DateTime64(9)}
ORDER BY events DESC, fp
LIMIT 100`

// ReleaseHealth implements HealthReader.
func (l Local) ReleaseHealth(ctx context.Context, req HealthRequest) (HealthResult, error) {
	if req.PromotedAt.IsZero() {
		return HealthResult{}, Wrong("a local env has no promotions: give the instant to judge from (--since)")
	}
	th, err := releasehealth.Resolve(req.Options)
	if err != nil {
		return HealthResult{}, Wrong("%s", trimInvalid(err))
	}
	now := req.Now
	if now.IsZero() {
		now = time.Now()
	}
	if req.PromotedAt.After(now) {
		return HealthResult{}, Wrong("--since is in the future")
	}
	win := releasehealth.Plan(req.PromotedAt, th.Window, nil, nil, now)
	var out HealthResult

	before, err := l.windowStats(ctx, win.Before, &out)
	if err != nil {
		return out, err
	}
	after, err := l.windowStats(ctx, win.After, &out)
	if err != nil {
		return out, err
	}
	beforeEP, beforeWhole, err := l.endpointStats(ctx, win.Before, &out)
	if err != nil {
		return out, err
	}
	afterEP, afterWhole, err := l.endpointStats(ctx, win.After, &out)
	if err != nil {
		return out, err
	}
	if !beforeWhole || !afterWhole {
		// A truncated endpoint set would judge latency over the endpoints
		// that survived the cap, so a slow omitted one could pass: judge the
		// service-level p95 instead, for both windows alike.
		beforeEP, afterEP = nil, nil
	}
	// The baseline_window before the promotion, per endpoint: what an
	// endpoint the before window barely saw is compared against for its
	// error rate (pkg/releasehealth error_rate.go). A truncated set is
	// dropped alone: such an endpoint then falls back to the service's
	// before rate, which is the rule without it.
	baselineEP, baselineWhole, err := l.endpointStats(ctx, releasehealth.Range{From: win.Before.To.Add(-th.BaselineWindow), To: win.Before.To}, &out)
	if err != nil {
		return out, err
	}
	if !baselineWhole {
		baselineEP = nil
	}
	issues, err := l.newIssues(ctx, win, &out)
	if err != nil {
		return out, err
	}
	browserBefore, err := l.browserStats(ctx, win.Before, &out)
	if err != nil {
		return out, err
	}
	browserAfter, err := l.browserStats(ctx, win.After, &out)
	if err != nil {
		return out, err
	}

	names := map[string]bool{}
	for s := range before {
		names[s] = true
	}
	for s := range after {
		names[s] = true
	}
	var services []releasehealth.ServiceHealth
	for s := range names {
		services = append(services, releasehealth.ServiceHealth{Service: s, Before: before[s], After: after[s],
			Endpoints: endpointHealth(beforeEP[s], afterEP[s], baselineEP[s])})
	}
	sort.Slice(services, func(i, j int) bool { return services[i].Service < services[j].Service })
	// A frontend's own browser telemetry is judged beside the server spans.
	// There is no platform ingress locally, so a service with no spans is
	// judged on its browser figures alone, or not at all.
	browser := map[string]releasehealth.BrowserHealth{}
	for s, b := range browserBefore {
		browser[s] = releasehealth.BrowserHealth{Before: b, After: browserAfter[s]}
	}
	for s, a := range browserAfter {
		if _, ok := browser[s]; !ok {
			browser[s] = releasehealth.BrowserHealth{After: a}
		}
	}
	services = releasehealth.Combine(services, nil, browser)

	out.Report = releasehealth.Evaluate(releasehealth.Input{
		Subject:      releasehealth.Subject{PromotedAt: req.PromotedAt.UTC()},
		Windows:      win,
		Services:     services,
		NewIssues:    issues,
		Thresholds:   th,
		NotEvaluated: []string{release.HealthRegressedIssue, release.HealthAlertFiring, release.HealthWorkloadRestarts},
	})
	return out, nil
}

// windowStats is the per-service RED figures of one window over weighted
// server spans.
func (l Local) windowStats(ctx context.Context, r releasehealth.Range, out *HealthResult) (map[string]releasehealth.WindowStats, error) {
	stats := map[string]releasehealth.WindowStats{}
	if r.To.Sub(r.From) < time.Second {
		return stats, nil // a window the compiler refuses as empty has no traffic to count
	}
	st, err := obsquery.Overview{Scope: l.scope(Narrow{Range: Range{From: r.From, To: r.To}})}.RED()
	if err != nil {
		return nil, compileErr(err)
	}
	out.Statements = append(out.Statements, stmt("red "+r.From.UTC().Format(time.RFC3339), st))
	res, err := l.run(ctx, st, DefaultLimits())
	if err != nil {
		return nil, err
	}
	for _, row := range res.Rows {
		if len(row) < 4 {
			return nil, Undetermined("the local ClickStack returned %d columns for release health, want 4", len(row))
		}
		q := AsFloats(row[3])
		if len(q) < 3 {
			q = []float64{0, 0, 0}
		}
		ws := releasehealth.WindowStats{Requests: AsInt(row[1]), P50Ms: finite(q[0]), P95Ms: finite(q[1]), P99Ms: finite(q[2])}
		if ws.Requests > 0 {
			ws.ErrorRate = float64(AsInt(row[2])) / float64(ws.Requests)
		}
		stats[AsString(row[0])] = ws
	}
	return stats, nil
}

// browserStats is each frontend's browser figures over one window
// (obsquery Overview.BrowserRED).
func (l Local) browserStats(ctx context.Context, r releasehealth.Range, out *HealthResult) (map[string]releasehealth.BrowserStats, error) {
	stats := map[string]releasehealth.BrowserStats{}
	if r.To.Sub(r.From) < time.Second {
		return stats, nil
	}
	st, err := obsquery.Overview{Scope: l.scope(Narrow{Range: Range{From: r.From, To: r.To}})}.BrowserRED()
	if err != nil {
		return nil, compileErr(err)
	}
	out.Statements = append(out.Statements, stmt("browser red "+r.From.UTC().Format(time.RFC3339), st))
	res, err := l.run(ctx, st, DefaultLimits())
	if err != nil {
		return nil, err
	}
	for _, row := range res.Rows {
		if len(row) < 7 {
			return nil, Undetermined("the local ClickStack returned %d columns for browser release health, want 7", len(row))
		}
		b := releasehealth.BrowserStats{PageViews: AsInt(row[1]), PageLoads: AsInt(row[2]), JSErrors: AsInt(row[3]),
			Requests: AsInt(row[4]), FailedRequests: AsInt(row[5])}
		if q := AsFloats(row[6]); len(q) == 3 {
			b.PageLoadP95Ms = finite(q[1])
		}
		stats[AsString(row[0])] = b
	}
	return stats, nil
}

// endpointStats is windowStats per endpoint: service -> endpoint -> figures.
// whole is false when the endpoint set was cut at obsquery.MaxREDEndpoints,
// so some service's endpoints are missing and the figures must not be judged.
func (l Local) endpointStats(ctx context.Context, r releasehealth.Range, out *HealthResult) (stats map[string]map[string]releasehealth.WindowStats, whole bool, err error) {
	stats = map[string]map[string]releasehealth.WindowStats{}
	if r.To.Sub(r.From) < time.Second {
		return stats, true, nil
	}
	st, err := obsquery.Overview{Scope: l.scope(Narrow{Range: Range{From: r.From, To: r.To}})}.REDByEndpoint()
	if err != nil {
		return nil, false, compileErr(err)
	}
	out.Statements = append(out.Statements, stmt("red by endpoint "+r.From.UTC().Format(time.RFC3339), st))
	res, err := l.run(ctx, st, DefaultLimits())
	if err != nil {
		return nil, false, err
	}
	if len(res.Rows) > obsquery.MaxREDEndpoints {
		return nil, false, nil
	}
	for _, row := range res.Rows {
		if len(row) < 5 {
			return nil, false, Undetermined("the local ClickStack returned %d columns for release health by endpoint, want 5", len(row))
		}
		q := AsFloats(row[4])
		if len(q) < 3 {
			q = []float64{0, 0, 0}
		}
		ws := releasehealth.WindowStats{Requests: AsInt(row[2]), P50Ms: finite(q[0]), P95Ms: finite(q[1]), P99Ms: finite(q[2])}
		if ws.Requests > 0 {
			ws.ErrorRate = float64(AsInt(row[3])) / float64(ws.Requests)
		}
		svc := AsString(row[0])
		if stats[svc] == nil {
			stats[svc] = map[string]releasehealth.WindowStats{}
		}
		stats[svc][AsString(row[1])] = ws
	}
	return stats, true, nil
}

// endpointHealth pairs one service's endpoints across the windows, by name,
// with each one's baseline_window figures when baseline holds it.
func endpointHealth(before, after, baseline map[string]releasehealth.WindowStats) []releasehealth.EndpointHealth {
	names := map[string]bool{}
	for n := range before {
		names[n] = true
	}
	for n := range after {
		names[n] = true
	}
	var out []releasehealth.EndpointHealth
	for n := range names {
		e := releasehealth.EndpointHealth{Endpoint: n, Before: before[n], After: after[n]}
		if b, ok := baseline[n]; ok {
			e.Baseline = &b
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Endpoint < out[j].Endpoint })
	return out
}

// newIssues is the sfp1 groups first seen at or after P.
func (l Local) newIssues(ctx context.Context, win releasehealth.Windows, out *HealthResult) ([]releasehealth.Issue, error) {
	end := win.After.To
	if end.Sub(win.Before.From) < time.Second {
		return nil, nil
	}
	if err := l.Instances.RefuseSQL("release health's new-issue read"); err != nil {
		return nil, err
	}
	sc := l.sqlScope(Narrow{Range: Range{From: win.Before.From, To: end}})
	st, err := obsquery.SQLPanel{Scope: sc, SQL: localNewIssuesSQL, StepSeconds: 60}.Compile()
	if err != nil {
		return nil, compileErr(err)
	}
	st.Params["env"] = l.Env
	st.Params["since"] = unixNanoText(win.After.From)
	out.Statements = append(out.Statements, stmt("new issues (sfp1 groups first seen after the promotion)", st))
	res, err := l.run(ctx, st, DefaultLimits())
	if err != nil {
		return nil, err
	}
	var issues []releasehealth.Issue
	for _, row := range res.Rows {
		if len(row) < 6 {
			return nil, Undetermined("the local ClickStack returned %d columns for issues, want 6", len(row))
		}
		issues = append(issues, releasehealth.Issue{
			ID: "sfp1-" + AsString(row[0]), Title: AsString(row[1]), Culprit: AsString(row[2]), Service: AsString(row[3]),
			Events: AsInt(row[4]), FirstSeenAt: AsTime(row[5]),
		})
	}
	return issues, nil
}

// unixNanoText renders t as the "<seconds>.<9 digits>" a DateTime64(9)
// parameter parses the same in every session timezone.
func unixNanoText(t time.Time) string {
	ns := t.UnixNano()
	sec, frac := ns/1e9, ns%1e9
	if frac < 0 {
		sec, frac = sec-1, frac+1e9
	}
	f := strconv.FormatInt(frac, 10)
	for len(f) < 9 {
		f = "0" + f
	}
	return strconv.FormatInt(sec, 10) + "." + f
}

func trimInvalid(err error) string {
	s := err.Error()
	const p = "invalid release-health request: "
	if len(s) > len(p) && s[:len(p)] == p {
		return s[len(p):]
	}
	return s
}
