package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/pkg/release"
)

// uptimeChecksReply is the control plane's QueryPanel reply to the checks
// statement, as it splits a sql panel's row into its non-numeric group and
// its numeric values: site down since 11:57 with two incidents, api up.
func uptimeChecksReply() string {
	at := func(d time.Duration) int64 { return obsNow.Add(-d).Unix() }
	cols := []string{`{"name":"env","type":"String"}`, `{"name":"check","type":"String"}`, `{"name":"state","type":"String"}`}
	for _, c := range []string{"probes", "failed", "incidents", "downtime_seconds", "down_since", "has_timing", "p50_ms", "p95_ms", "has_cert", "tls_days_left", "last_probe", "last_up"} {
		cols = append(cols, `{"name":"`+c+`","numeric":true}`)
	}
	cols = append(cols, `{"name":"last_status","type":"String"}`)
	return `{"sqlColumns":[` + strings.Join(cols, ",") + `],"rows":[` +
		fmt.Sprintf(`{"group":{"env":"prod","check":"site","state":"down","last_status":"timeout"},"values":[60,8,2,420,%d,1,112,480,1,30.5,%d,0]},`, at(3*time.Minute), at(time.Minute)) +
		fmt.Sprintf(`{"group":{"env":"prod","check":"api","state":"up","last_status":"HTTP 200"},"values":[60,0,0,0,0,1,40,95,0,0,%d,1]}`, at(time.Minute)) +
		`]}`
}

// uptimeIncidentsReply holds site's two incidents: one open, one closed.
func uptimeIncidentsReply() string {
	at := func(d time.Duration) int64 { return obsNow.Add(-d).Unix() }
	cols := []string{`{"name":"env","type":"String"}`, `{"name":"check","type":"String"}`}
	for _, c := range []string{"started_at", "is_open", "ended_at", "duration_seconds", "failed_probes"} {
		cols = append(cols, `{"name":"`+c+`","numeric":true}`)
	}
	cols = append(cols, `{"name":"last_error","type":"String"}`)
	return `{"sqlColumns":[` + strings.Join(cols, ",") + `],"rows":[` +
		fmt.Sprintf(`{"group":{"env":"prod","check":"site","last_error":"timeout"},"values":[%d,1,0,180,3]},`, at(3*time.Minute)) +
		fmt.Sprintf(`{"group":{"env":"prod","check":"site","last_error":"HTTP 503"},"values":[%d,0,%d,240,4]}`, at(50*time.Minute), at(46*time.Minute)) +
		`]}`
}

// uptimeFacts is a hosted prod whose declaration was read: site and api
// probed, checkout declared and never probed.
func uptimeFacts() obsbackend.Facts {
	f := issuesCloudFacts()
	f.UptimeRead = true
	f.UptimeChecks = []release.ShapeUptimeCheck{
		{Name: "site", Target: "web", Path: "/", Method: "GET", IntervalSeconds: 60, TimeoutSeconds: 10, Source: release.UptimeSourceDefault},
		{Name: "checkout", URL: "https://shop.example.com/healthz", Method: "GET", IntervalSeconds: 60, TimeoutSeconds: 10, Source: release.UptimeSourceUser},
	}
	return f
}

func runUptimeCloud(t *testing.T, facts obsbackend.Facts, args ...string) (string, *trafficCaller, error) {
	t.Helper()
	tc := &trafficCaller{answers: map[string]string{"AS last_status": uptimeChecksReply(), "AS failed_probes": uptimeIncidentsReply()}}
	old := obsDepsOverride
	t.Cleanup(func() { obsDepsOverride = old })
	obsDepsOverride = &obsDeps{
		Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return facts, nil },
		Cloud: func(_ context.Context, env string) (obsbackend.Cloud, error) {
			return obsbackend.Cloud{Env: env, EnvID: "env-prod", OrgID: "org-1", Caller: tc}, nil
		},
		Now: func() time.Time { return obsNow },
	}
	var out, errb bytes.Buffer
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(append([]string{"obs", "uptime"}, args...))
	err := cmd.ExecuteContext(context.Background())
	return out.String(), tc, err
}

func TestObsUptimeTextListsEachCheck(t *testing.T) {
	out, tc, err := runUptimeCloud(t, uptimeFacts(), "prod")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"CHECK", "STATE", "AVAILABILITY", "FAILED", "P50", "P95", "LAST PROBE", "INCIDENTS",
		"site", "down 3m", "86.667%", "8/60", "112ms", "480ms", "fail timeout 1m ago", "2 (7m down)",
		"api", "100%", "0/60", "pass HTTP 200 1m ago",
		"checkout", "no-data",
		"3 checks: 1 up, 1 down, 0 unknown, 1 no data; 93.333% of 120 probes passed",
		"INCIDENTS (UTC)", "2026-10-22 11:57", "open", "2026-10-22 11:14", "HTTP 503", "3 failed probes in a row"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	// Down first, then no data, then up.
	site, checkout, api := strings.Index(out, "\nsite"), strings.Index(out, "\ncheckout"), strings.Index(out, "\napi")
	if site >= checkout || checkout >= api {
		t.Errorf("order: site %d, checkout %d, api %d, want site, checkout, api:\n%s", site, checkout, api, out)
	}
	if len(tc.sqls) != 2 || !strings.Contains(tc.sqls[0], "FROM otel_metrics_gauge") || !strings.Contains(tc.sqls[1], "FROM incidents") {
		t.Errorf("statements = %v", tc.sqls)
	}
}

func TestObsUptimeJSONDocument(t *testing.T) {
	out, _, err := runUptimeCloud(t, uptimeFacts(), "prod", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	for k, want := range map[string]any{"schema": "forge.obs.uptime/v1", "ok": true, "query_mode": "structured", "declaration_read": true, "hosted": true, "check": ""} {
		if doc[k] != want {
			t.Errorf("%s = %v, want %v", k, doc[k], want)
		}
	}
	if r := doc["rules"].(map[string]any); r["incident_after_failures"] != float64(3) || r["unknown_after_seconds"] != float64(900) {
		t.Errorf("rules = %v", r)
	}
	checks := doc["checks"].([]any)
	if len(checks) != 3 {
		t.Fatalf("checks = %v", checks)
	}
	site := checks[0].(map[string]any)
	for k, want := range map[string]any{
		"check": "site", "env": "prod", "state": "down", "availability_pct": 86.667, "probes": float64(60), "failures": float64(8),
		"p50_ms": float64(112), "p95_ms": float64(480), "last_result": "fail", "last_status": "timeout", "last_probe_at": "2026-10-22T11:59:00Z",
		"incident_count": float64(2), "downtime_seconds": float64(420), "down_since": "2026-10-22T11:57:00Z", "tls_days_left": 30.5,
		"declared": true, "source": "default", "target": "web", "path": "/", "interval_seconds": float64(60),
	} {
		if site[k] != want {
			t.Errorf("site.%s = %v, want %v", k, site[k], want)
		}
	}
	inc := site["incidents"].([]any)
	if len(inc) != 2 {
		t.Fatalf("site incidents = %v", inc)
	}
	open, closed := inc[0].(map[string]any), inc[1].(map[string]any)
	if open["open"] != true || open["started_at"] != "2026-10-22T11:57:00Z" || open["duration_seconds"] != float64(180) {
		t.Errorf("open incident = %v", open)
	}
	if _, ok := open["ended_at"]; ok {
		t.Errorf("an open incident has no end: %v", open)
	}
	if closed["open"] != false || closed["ended_at"] != "2026-10-22T11:14:00Z" || closed["failed_probes"] != float64(4) || closed["last_error"] != "HTTP 503" {
		t.Errorf("closed incident = %v", closed)
	}
	checkout := checks[1].(map[string]any)
	if checkout["check"] != "checkout" || checkout["state"] != "no-data" || checkout["declared"] != true || checkout["url"] != "https://shop.example.com/healthz" || checkout["source"] != "user" {
		t.Errorf("checkout = %v", checkout)
	}
	if _, ok := checkout["availability_pct"]; ok {
		t.Errorf("a check with no probe has no availability: %v", checkout)
	}
	api := checks[2].(map[string]any)
	if api["declared"] != false || len(api["incidents"].([]any)) != 0 {
		t.Errorf("api is probed but not declared here, with no incident: %v", api)
	}
	if _, ok := api["tls_days_left"]; ok {
		t.Errorf("api saw no certificate: %v", api)
	}
	sum := doc["summary"].(map[string]any)
	for k, want := range map[string]any{"checks": float64(3), "up": float64(1), "down": float64(1), "no_data": float64(1), "probes": float64(120), "failures": float64(8), "incidents": float64(2), "availability_pct": 93.333} {
		if sum[k] != want {
			t.Errorf("summary.%s = %v, want %v", k, sum[k], want)
		}
	}
	if s := doc["suggested"].([]any); len(s) == 0 || !strings.Contains(s[0].(string), "obs uptime prod --check site") {
		t.Errorf("suggested = %v", s)
	}
}

func TestObsUptimeHistoricalDownDuration(t *testing.T) {
	res := obsbackend.UptimeResult{}
	var out bytes.Buffer
	// The fixture is an incident open for three minutes at obsNow. Render
	// days later, without changing the historical range's state or duration.
	doc := uptimeDoc(obsout.Scope{To: obsNow}, uptimeFacts(), "site", res)
	down := obsNow.Add(-3 * time.Minute)
	doc.Checks[0].State = "down"
	doc.Checks[0].DownSince = &down
	renderObsUptime(&out, doc, obsNow.Add(72*time.Hour))
	if !strings.Contains(out.String(), "down 3m") {
		t.Fatalf("historical duration = %s", out.String())
	}
}

func TestObsUptimeCheckNarrowsToOne(t *testing.T) {
	out, tc, err := runUptimeCloud(t, uptimeFacts(), "prod", "--json", "--check", "api")
	for _, sql := range tc.sqls {
		if !strings.Contains(sql, "check = 'api'") {
			t.Errorf("missing server-side check predicate: %s", sql)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	checks := doc["checks"].([]any)
	if len(checks) != 1 || checks[0].(map[string]any)["check"] != "api" || doc["check"] != "api" {
		t.Errorf("--check api = %v", checks)
	}
	if sum := doc["summary"].(map[string]any); sum["checks"] != float64(1) || sum["probes"] != float64(60) {
		t.Errorf("summary = %v", sum)
	}
	text, _, _ := runUptimeCloud(t, uptimeFacts(), "prod", "--check", "nope")
	if !strings.Contains(text, `no uptime check "nope"`) {
		t.Errorf("text = %q", text)
	}
}

// Without a read declaration (a hosted MCP caller, an env forge.yaml
// declares), the checks are the probed ones and none says whether it is
// declared.
func TestObsUptimeWithoutDeclaration(t *testing.T) {
	out, _, err := runUptimeCloud(t, issuesCloudFacts(), "prod", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	if doc["declaration_read"] != false {
		t.Errorf("declaration_read = %v", doc["declaration_read"])
	}
	checks := doc["checks"].([]any)
	if len(checks) != 2 {
		t.Fatalf("checks = %v", checks)
	}
	for _, c := range checks {
		if _, ok := c.(map[string]any)["declared"]; ok {
			t.Errorf("declared without a declaration: %v", c)
		}
	}
}

func TestObsUptimeLimitCutsTheList(t *testing.T) {
	out, _, err := runUptimeCloud(t, uptimeFacts(), "prod", "--json", "--limit", "1")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	if len(doc["checks"].([]any)) != 1 || doc["truncated"] != true {
		t.Errorf("--limit 1 = %v truncated %v", doc["checks"], doc["truncated"])
	}
	// The summary is every check's, not the page's.
	if sum := doc["summary"].(map[string]any); sum["checks"] != float64(3) {
		t.Errorf("summary = %v", sum)
	}
}

// Every key the document can carry is a --fields path, so a consumer can
// select anything it reads.
func TestObsUptimeSchemaDeclaresEveryField(t *testing.T) {
	head := map[string]bool{"schema": true, "ok": true, "exit_code": true, "error": true, "truncated": true}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				if prefix == "" && head[k] {
					continue
				}
				p := k
				if prefix != "" {
					p = prefix + "." + k
				}
				if strings.HasPrefix(p, "statements.params.") {
					p = "statements.params.k"
				}
				if _, err := obsUptimeSchema.ParseFields(p); err != nil {
					t.Errorf("%s: %v", p, err)
				}
				walk(p, c)
			}
		case []any:
			for _, c := range x {
				walk(prefix, c)
			}
		}
	}
	for _, args := range [][]string{{"--json", "--explain"}, {"--json"}} {
		out, _, err := runUptimeCloud(t, uptimeFacts(), append([]string{"prod"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		m := decode(t, out)
		walk("", m)
		if args[len(args)-1] == "--json" {
			for _, want := range []string{"scope", "rules", "summary", "checks"} {
				if _, ok := m[want]; !ok {
					t.Errorf("the document under test lacks %s, so the walk proves nothing about it:\n%s", want, out)
				}
			}
		}
	}
	if _, err := obsUptimeSchema.ParseFields("checks.check,checks.availability_pct,checks.incidents.started_at"); err != nil {
		t.Error(err)
	}
}

func TestObsUptimeFieldsSelectsColumns(t *testing.T) {
	out, _, err := runUptimeCloud(t, uptimeFacts(), "prod", "--json", "--fields", "checks.check,checks.state")
	if err != nil {
		t.Fatal(err)
	}
	c := decode(t, out)["checks"].([]any)[0].(map[string]any)
	if len(c) != 2 || c["check"] != "site" || c["state"] != "down" {
		t.Errorf("check = %v, want check and state only", c)
	}
}

func TestObsUptimeRefusesBadFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--service", "web"},
		{"--filter", "a=b"},
		{"--limit", "0"},
		{"--limit", "501"},
		{"--since", "31d"},
	} {
		_, _, err := runUptimeCloud(t, uptimeFacts(), append([]string{"prod"}, args...)...)
		if exitCodeForError(err) != 1 {
			t.Errorf("%v: exit %d (%v), want 1", args, exitCodeForError(err), err)
		}
	}
}

// A local env has no prober: the statements run on the ClickStack and find
// nothing, and the command says why.
func TestObsUptimeLocalSaysTheProberIsHostedOnly(t *testing.T) {
	runner := &scriptedRunner{}
	out, _, err := obsRun(t, devFacts(), runner, "uptime", "dev")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "the platform probes hosted envs only") {
		t.Errorf("text = %q", out)
	}
	if len(runner.ran) != 2 || !strings.Contains(runner.ran[0], "uptime.check.up") {
		t.Errorf("ran = %v", runner.ran)
	}
	js, _, err := obsRun(t, devFacts(), &scriptedRunner{}, "uptime", "dev", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, js)
	if len(doc["checks"].([]any)) != 0 {
		t.Errorf("checks are [] when empty: %v", doc)
	}
	if s := doc["suggested"].([]any); len(s) != 1 || !strings.Contains(s[0].(string), "observability/uptime") {
		t.Errorf("suggested = %v", s)
	}
}

// The cached obs target carries the env's uptime checks, so a command that
// reads it from the cache lists the declared ones too.
func TestObsTargetCacheKeepsUptimeChecks(t *testing.T) {
	dir := t.TempDir()
	want := obsTarget{Facts: uptimeFacts()}
	want.Facts.Env = "prod"
	writeObsTarget(dir, "prod", "fp", want)
	got, ok := readObsTarget(dir, "prod", "fp")
	if !ok {
		t.Fatal("the cache did not read back")
	}
	if !got.Facts.UptimeRead || len(got.Facts.UptimeChecks) != 2 || got.Facts.UptimeChecks[1].URL != "https://shop.example.com/healthz" {
		t.Errorf("uptime checks = %v %+v", got.Facts.UptimeRead, got.Facts.UptimeChecks)
	}
}
