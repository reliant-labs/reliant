package obsdash

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/alerting"
	"github.com/reliant-labs/forge/pkg/release"
)

// groupedUptimeInput is an env with route checks on two backends, a url
// check with none, and the certificate hosts their URLs name.
func groupedUptimeInput() AlertInput {
	in := AlertInputOf(fixture())
	in.UptimeBackends = map[string]AlertUptimeBackend{}
	for _, c := range []string{"route-a", "route-b", "route-c", "route-d", "route-e"} {
		in.UptimeBackends[c] = AlertUptimeBackend{Backend: "app/api:8080", Host: "api.example.com"}
	}
	for _, c := range []string{"route-billing-x", "route-billing-y"} {
		in.UptimeBackends[c] = AlertUptimeBackend{Backend: "app/billing:8443", Host: "billing.example.com"}
	}
	for _, c := range []string{"route-web-a", "route-web-b"} {
		in.UptimeBackends[c] = AlertUptimeBackend{Backend: "app/web:80", Host: "web.example.com"}
	}
	for c := range in.UptimeBackends {
		in.UptimeChecks = append(in.UptimeChecks, c)
	}
	in.UptimeChecks = append(in.UptimeChecks, "status")
	sort.Strings(in.UptimeChecks)
	return in
}

// An env with no route check renders exactly the per-check SQL it always
// did, so a url- or target-only env's alerts are unchanged.
func TestUptimeAlertsWithoutBackendsAreUnchanged(t *testing.T) {
	plain := rulesByAlert(t, uptimeInput("checkout", "web"), "prod", nil)
	in := uptimeInput("checkout", "web")
	in.UptimeBackends = map[string]AlertUptimeBackend{"other": {Backend: "app/x:1", Host: "x.example.com"}} // not an armed check
	same := rulesByAlert(t, in, "prod", nil)
	for _, a := range []string{"UptimeCheckFailing", "UptimeCheckDown", "CertificateExpiring", "CertificateExpiringSoon"} {
		if plain[a].Expr != same[a].Expr || strings.Contains(plain[a].Expr, "grouped_by") {
			t.Errorf("%s changed for an env with no armed route check", a)
		}
	}
}

func groupedUptimeTuning() map[string]AlertTuning {
	return map[string]AlertTuning{
		"uptime-check-failing": {Enabled: true, Params: map[string]float64{PMinGroupedChecks: 2}},
		"certificate-expiring": {Enabled: true, Params: map[string]float64{PMinGroupedChecks: 2}},
	}
}

// Backend metadata must not change existing check-based routes or silences.
// In particular route-b must still match check=route-b, not check=route-a.
func TestUptimeGroupingIsOptIn(t *testing.T) {
	in := groupedUptimeInput()
	plain := in
	plain.UptimeBackends = nil
	want := rulesByAlert(t, plain, "prod", nil)
	for _, tuning := range []map[string]AlertTuning{nil, {
		"uptime-check-failing": {Enabled: true, Params: map[string]float64{PMinGroupedChecks: 0}},
		"certificate-expiring": {Enabled: true, Params: map[string]float64{PMinGroupedChecks: 0}},
	}} {
		if err := ValidateAlertTuning(tuning); err != nil {
			t.Fatal(err)
		}
		got := rulesByAlert(t, in, "prod", tuning)
		for _, a := range []string{"UptimeCheckFailing", "UptimeCheckDown", "CertificateExpiring", "CertificateExpiringSoon"} {
			if got[a].Expr != want[a].Expr || !strings.Contains(got[a].Expr, "SELECT check,") {
				t.Errorf("%s no longer returns each check's own label by default", a)
			}
		}
	}
	for _, id := range []string{"uptime-check-failing", "certificate-expiring"} {
		if err := ValidateAlertTuning(map[string]AlertTuning{id: {Enabled: true, Params: map[string]float64{PMinGroupedChecks: -1}}}); err == nil {
			t.Errorf("%s accepts a negative grouping threshold", id)
		}
	}
}

func TestGroupedUptimeAlertSQLIsValid(t *testing.T) {
	r := rulesByAlert(t, groupedUptimeInput(), "prod", groupedUptimeTuning())
	for _, a := range []string{"UptimeCheckFailing", "UptimeCheckDown", "CertificateExpiring", "CertificateExpiringSoon"} {
		expr := r[a].Expr
		if err := alerting.ValidateExpr(expr); err != nil {
			t.Errorf("%s: the alert guard refuses its own expr: %v", a, err)
		}
		key := "'app/api:8080'"
		if strings.HasPrefix(a, "Certificate") {
			key = "'api.example.com'"
		}
		if !strings.Contains(expr, "grouped_by") || !strings.Contains(expr, key) {
			t.Errorf("%s does not group the route checks:\n%s", a, expr)
		}
		if err := alerting.ValidateAnnotations(r[a].Annotations); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
	if err := ValidateAlertTuning(map[string]AlertTuning{"uptime-check-failing": {Enabled: true, Params: map[string]float64{PMinGroupedChecks: 2.5}}}); err == nil {
		t.Error("a fractional number of checks is accepted")
	}
	// min_grouped_checks above every host's check count leaves the
	// certificate default per check.
	big := rulesByAlert(t, groupedUptimeInput(), "prod", map[string]AlertTuning{"certificate-expiring": {Enabled: true, Params: map[string]float64{PMinGroupedChecks: 100}}})
	if strings.Contains(big["CertificateExpiring"].Expr, "grouped_by") {
		t.Error("certificate-expiring grouped hosts below min_grouped_checks")
	}
}

// TestUptimeAlertsGroupByBackendOnClickHouse replays outages minute by minute
// on a real ClickHouse and collects every alert instance identity (its
// labels) the uptime defaults raise along the way, the way the evaluator
// fingerprints them. One outage of a backend must be ONE identity per level
// from the first failure to the last, however the backend's checks stagger.
//
// Set FORGE_ALERT_CLICKHOUSE as for TestUptimeAlertsOnClickHouse.
func TestUptimeAlertsGroupByBackendOnClickHouse(t *testing.T) {
	container := os.Getenv("FORGE_ALERT_CLICKHOUSE")
	if testing.Short() || container == "" {
		t.Skip("needs a ClickHouse container; set FORGE_ALERT_CLICKHOUSE=<container>")
	}
	run := func(sql string) string {
		t.Helper()
		cmd := exec.Command("docker", "exec", "-i", container, "clickhouse-client", "--password", "pw", "--multiquery", "--format", "JSONEachRow", "--output_format_json_quote_64bit_integers=0")
		cmd.Stdin = strings.NewReader(sql)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("clickhouse: %v\n%s\n--- sql ---\n%s", err, out, sql)
		}
		return strings.TrimSpace(string(out))
	}

	// fails says whether a check's probe at minute m (0 = the outage's
	// first) failed; minutes -5..-1 are history before it.
	type script struct {
		check    string
		fails    func(m int) bool
		certDays float64
	}
	from := func(start int) func(int) bool { return func(m int) bool { return m >= start } }
	never := func(int) bool { return false }
	scripts := []script{
		// api: five routes to one backend start failing ONE PROBE APART.
		{"route-a", from(0), 10}, {"route-b", from(1), 10}, {"route-c", from(2), 10}, {"route-d", from(3), 10}, {"route-e", from(4), 10},
		// billing: one broken route, its sibling healthy.
		{"route-billing-x", from(0), 80}, {"route-billing-y", never, 80},
		// web: one broken route; its sibling blipped BEFORE the run began.
		{"route-web-a", from(0), 80}, {"route-web-b", func(m int) bool { return m == -3 }, 80},
		// status: a url check, no backend.
		{"status", from(0), 10},
	}
	const ticks = 14 // minute 0..13: past UptimeCheckDown's 10 failures

	rules, err := ResolveAlertDefaults(groupedUptimeInput(), "prod", groupedUptimeTuning())
	if err != nil {
		t.Fatal(err)
	}
	by := byAlert(rules)
	alerts := []string{"UptimeCheckFailing", "UptimeCheckDown", "CertificateExpiring", "CertificateExpiringSoon"}

	// identities[alert] = every distinct label set it raised over the replay.
	identities := map[string]map[string]bool{}
	var lastWhy = map[string]alerting.Why{}
	for _, a := range alerts {
		identities[a] = map[string]bool{}
	}
	for tick := 0; tick < ticks; tick++ {
		run(`TRUNCATE TABLE otel_metrics_gauge`)
		var rows []string
		for _, s := range scripts {
			for m := -5; m <= tick; m++ {
				ago := tick - m
				up, status, errType := 1, "200", ""
				if s.fails(m) {
					up, status, errType = 0, "503", "status"
				}
				res := "map('deployment.environment.name','prod')"
				attrs := fmt.Sprintf("map('check','%s','http.response.status_code','%s','error.type','%s')", s.check, status, errType)
				plain := fmt.Sprintf("map('check','%s')", s.check)
				// Probes land a few seconds into their minute, so the newest
				// one is always in the past.
				at := fmt.Sprintf("now() - INTERVAL %d SECOND", ago*60+5)
				rows = append(rows,
					fmt.Sprintf("(%s, 'uptime-prober', 'uptime.check.up', %s, %s, %d)", res, attrs, at, up),
					fmt.Sprintf("(%s, 'uptime-prober', 'uptime.check.duration', %s, %s, 0.2)", res, plain, at),
					fmt.Sprintf("(%s, 'uptime-prober', 'tls.cert.expiry_seconds', %s, %s, %g)", res, plain, at, s.certDays*86400))
			}
		}
		run("INSERT INTO otel_metrics_gauge (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Value) VALUES\n" + strings.Join(rows, ",\n"))

		for _, a := range alerts {
			seen := map[string]bool{}
			for _, line := range strings.Split(run(by[a].Expr), "\n") {
				if line == "" {
					continue
				}
				var row map[string]any
				if err := json.Unmarshal([]byte(line), &row); err != nil {
					t.Fatalf("%s: %v\n%s", a, err, line)
				}
				id := labelIdentity(row)
				if seen[id] {
					t.Errorf("tick %d: %s returned two rows with the labels %s: the evaluator refuses that", tick, a, id)
				}
				seen[id] = true
				identities[a][id] = true
				lastWhy[a+" "+id] = whyOf(t, row)
			}
		}
	}

	const (
		apiGroup   = "backend=app/api:8080 check=route-a grouped_by=backend"
		billing    = "backend=app/billing:8443 check=route-billing-x"
		web        = "backend=app/web:80 check=route-web-a"
		status     = "check=status"
		apiCert    = "check=route-a grouped_by=host host=api.example.com"
		statusCert = "check=status"
	)
	for _, a := range []string{"UptimeCheckFailing", "UptimeCheckDown"} {
		got := keys(identities[a])
		want := []string{apiGroup, billing, web, status}
		sort.Strings(want)
		if strings.Join(got, " | ") != strings.Join(want, " | ") {
			t.Errorf("%s raised %d identities over the outage:\n  %s\nwant one per outage (the api backend's five staggered checks once, the lone broken routes and the url check each by name):\n  %s",
				a, len(got), strings.Join(got, "\n  "), strings.Join(want, "\n  "))
		}
	}
	if got := keys(identities["CertificateExpiring"]); strings.Join(got, " | ") != apiCert+" | "+statusCert {
		t.Errorf("CertificateExpiring raised %v, want the api host once and the url check by name", got)
	}

	// The grouped instance's why: one dedupe key for the backend, every
	// failing check a finding.
	w := lastWhy["UptimeCheckDown "+apiGroup]
	if w.DedupeKey != "uptime_check/backend:app/api:8080/-" || w.Observed == nil || *w.Observed != 14 {
		t.Errorf("grouped why = %+v", w)
	}
	refs := map[string]bool{}
	for _, f := range w.Context.Findings {
		if f.Code == "failing_checks" && f.Value != 5 {
			t.Errorf("failing_checks = %+v, want 5", f)
		}
		if f.Code == "last_status" {
			refs[f.Ref] = true
		}
	}
	if len(refs) != 5 {
		t.Errorf("the grouped why names %v, want all five failing checks", refs)
	}
	if w := lastWhy["UptimeCheckDown "+billing]; w.DedupeKey != "uptime_check/route-billing-x/-" {
		t.Errorf("a lone route's dedupe key = %q, want its own check's", w.DedupeKey)
	}
	if w := lastWhy["CertificateExpiring "+apiCert]; w.DedupeKey != "certificate_expiring/host:api.example.com/-" || w.Observed == nil || *w.Observed != 10 {
		t.Errorf("grouped certificate why = %+v", w)
	}

	// A stale member never sets the severity (review B2). route-a probes
	// every 10 minutes and has failed its last 3 (from 20 minutes ago, so a
	// warning); route-b failed 13 in a row from 28 minutes ago, but the
	// prober stopped writing it 16 minutes ago. route-b failed after
	// route-a's run began, so it is a member and the backend is grouped,
	// but only route-a, the fresh one, is judged: UptimeCheckFailing at 3,
	// no UptimeCheckDown, and the findings name route-a alone.
	run(`TRUNCATE TABLE otel_metrics_gauge`)
	var rows []string
	probe := func(check string, agoMin, up int) {
		status, errType := "200", ""
		if up == 0 {
			status, errType = "503", "status"
		}
		rows = append(rows, fmt.Sprintf("(map('deployment.environment.name','prod'), 'uptime-prober', 'uptime.check.up', map('check','%s','http.response.status_code','%s','error.type','%s'), now() - INTERVAL %d SECOND, %d)",
			check, status, errType, agoMin*60+5, up))
	}
	probe("route-a", 29, 1)
	for _, ago := range []int{20, 10, 0} {
		probe("route-a", ago, 0)
	}
	for ago := 28; ago >= 16; ago-- {
		probe("route-b", ago, 0)
	}
	run("INSERT INTO otel_metrics_gauge (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Value) VALUES\n" + strings.Join(rows, ",\n"))
	if out := run(by["UptimeCheckDown"].Expr); out != "" {
		t.Errorf("a stale member's 13-probe run raised UptimeCheckDown:\n%s", out)
	}
	out := run(by["UptimeCheckFailing"].Expr)
	var row map[string]any
	if err := json.Unmarshal([]byte(out), &row); err != nil || labelIdentity(row) != apiGroup || row["value"] != float64(3) {
		t.Fatalf("UptimeCheckFailing = %s (%v), want the api group at 3, the fresh member's run", out, err)
	}
	w = whyOf(t, row)
	if len(w.Context.Findings) != 2 || firstFinding(w, "last_status").Ref != "route-a" || firstFinding(w, "failing_checks").Value != 1 {
		t.Errorf("findings = %+v, want failing_checks 1 and route-a's last status only", w.Context.Findings)
	}

	// Without opt-in, a non-representative check retains its routing and
	// silence label, even when its backend's representative is healthy.
	run(`TRUNCATE TABLE otel_metrics_gauge`)
	rows = nil
	for ago := 0; ago < 12; ago++ {
		probe("route-a", ago, 1)
		probe("route-b", ago, 0)
	}
	run("INSERT INTO otel_metrics_gauge (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Value) VALUES\n" + strings.Join(rows, ",\n"))
	run(`INSERT INTO otel_metrics_gauge (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Value) VALUES
		(map('deployment.environment.name','prod'), 'uptime-prober', 'tls.cert.expiry_seconds', map('check','route-a'), now(), 6912000),
		(map('deployment.environment.name','prod'), 'uptime-prober', 'tls.cert.expiry_seconds', map('check','route-b'), now(), 86400)`)
	defaults := rulesByAlert(t, groupedUptimeInput(), "prod", nil)
	for _, a := range []string{"UptimeCheckDown", "CertificateExpiringSoon"} {
		out := run(defaults[a].Expr)
		var row map[string]any
		if err := json.Unmarshal([]byte(out), &row); err != nil || labelIdentity(row) != "check=route-b" {
			t.Errorf("%s = %s (%v): must match check=route-b routes and silences, never check=route-a", a, out, err)
		}
	}
}

// labelIdentity is a row's label set as the evaluator builds it: every
// column but value and why, empty ones dropped.
func labelIdentity(row map[string]any) string {
	var parts []string
	for k, v := range row {
		if k == alerting.ValueColumn || k == alerting.WhyColumn {
			continue
		}
		if s := fmt.Sprint(v); s != "" {
			parts = append(parts, k+"="+s)
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, " ")
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestGoldenGroupedUptimeAlertSQL(t *testing.T) {
	rules, err := ResolveAlertDefaults(groupedUptimeInput(), "prod", groupedUptimeTuning())
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, r := range rules {
		if r.ID != "uptime-check-failing" && r.ID != "certificate-expiring" {
			continue
		}
		b.WriteString("-- " + r.Alert + " (" + r.ID + ") severity=" + r.Labels["severity"] + " for=" + r.For + " interval=" + r.Interval + "\n")
		b.WriteString("-- summary: " + r.Annotations["summary"] + "\n")
		b.WriteString(r.Expr + "\n\n")
	}
	golden(t, "alert-defaults-uptime-grouped.sql", []byte(b.String()))
}

// The representative the rule labels a grouped instance with is the one
// release.UptimeBackendRepresentatives names, which the control plane's
// maintenance silences match on.
func TestGroupedUptimeRepresentativeIsTheReleaseOne(t *testing.T) {
	in := groupedUptimeInput()
	var checks []release.ShapeUptimeCheck
	for _, c := range in.UptimeChecks {
		checks = append(checks, release.ShapeUptimeCheck{Name: c, Backend: in.UptimeBackends[c].Backend})
	}
	want := release.UptimeBackendRepresentatives(checks)
	g := uptimeGroupsOf(in, func(b AlertUptimeBackend) string { return b.Backend })
	if len(g.reps) != len(want) {
		t.Fatalf("reps = %v, release says %v", g.reps, want)
	}
	for b, r := range want {
		if g.reps[b] != r {
			t.Errorf("backend %s: the rule labels %q, release.UptimeBackendRepresentatives says %q", b, g.reps[b], r)
		}
	}
}
