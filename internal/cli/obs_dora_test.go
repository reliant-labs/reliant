package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/devtelemetry"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
)

// doraCaller is a control plane that answers GetDoraMetrics the way
// DeliveryInsightsService does (protojson), echoing the window it was asked
// for, and records every request.
type doraCaller struct {
	mu     sync.Mutex
	procs  []string
	bodies []map[string]any
	err    error
}

const doraReplyTmpl = `{
 "windowStart": "%START%", "windowEnd": "%END%", "failureWindowHours": %N%, "environmentCount": 1,
 "deploymentFrequency": {"definition": "Deployments per day: promotions in the window that put a different release in an environment.",
   "deployments": 14, "perDay": 0.4666, "rollbacks": 2, "reapplies": 1},
 "leadTime": {"definition": "Time from the release's source commit time to its promotion.",
   "measuredChanges": 12, "unknownChanges": 2, "unknownReleases": 1, "median": "11520s", "mean": "20400.5s"},
 "changeFailureRate": {"definition": "Share of deployments in the window that were rolled back within 24h0m0s of being promoted.",
   "changes": 14, "failedChanges": 2, "rate": 0.14285714285714285},
 "timeToRestore": {"definition": "Time from a failed change's promotion to the rollback that restored the previous release.",
   "source": "release_ledger", "failures": 2, "median": "1320s", "mean": "1860s"},
 "alertTimeToRestore": {"definition": "Time from the platform alert DeployFailed firing to it resolving.",
   "source": "alert_events", "failures": 1, "median": "900s", "mean": "900s", "ongoing": 1}
}`

func (c *doraCaller) Call(_ context.Context, procedure string, req, out any) error {
	b, _ := json.Marshal(req)
	var body map[string]any
	_ = json.Unmarshal(b, &body)
	c.mu.Lock()
	c.procs = append(c.procs, procedure)
	c.bodies = append(c.bodies, body)
	c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	tr := body["scope"].(map[string]any)["timeRange"].(map[string]any)
	n := "24"
	if v, ok := body["failureWindowHours"]; ok {
		n = doraJSON(v)
	}
	reply := strings.NewReplacer("%START%", tr["start"].(string), "%END%", tr["end"].(string), "%N%", n).Replace(doraReplyTmpl)
	return json.Unmarshal([]byte(reply), out)
}

func doraJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func runDora(t *testing.T, c *doraCaller, args ...string) (string, error) {
	t.Helper()
	old := obsDepsOverride
	t.Cleanup(func() { obsDepsOverride = old })
	obsDepsOverride = &obsDeps{
		Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return issuesCloudFacts(), nil },
		Cloud: func(_ context.Context, env string) (obsbackend.Cloud, error) {
			return obsbackend.Cloud{Env: env, EnvID: "env-prod", OrgID: "org-1", Caller: c}, nil
		},
		Now: func() time.Time { return obsNow },
	}
	var out, errb bytes.Buffer
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(append([]string{"obs"}, args...))
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

func TestDeliveryLedgerIndependentOfTelemetry(t *testing.T) {
	panel := filepath.Join(t.TempDir(), "delivery.json")
	if err := os.WriteFile(panel, []byte(`{"id":"dora","kind":"delivery"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"dora", "panel"} {
		for _, telemetry := range []string{"disabled", "external", "prometheus", "undeclared"} {
			t.Run(mode+"/"+telemetry, func(t *testing.T) {
				f := obsbackend.Facts{Env: "prod", HasCluster: true, ControlPlane: "https://cp", Declared: true, Enabled: true}
				switch telemetry {
				case "disabled":
					f.Enabled = false
				case "external":
					f.Destination = &obsbackend.Destination{Endpoint: "https://external"}
				case "prometheus":
					f.Read = &obsbackend.ReadSource{Prometheus: &obsbackend.PrometheusSource{URL: "https://prometheus"}}
				case "undeclared":
					f.Declared = false
				}
				c := &doraCaller{}
				var out bytes.Buffer
				d := obsDeps{
					Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return f, nil },
					Cloud: func(_ context.Context, env string) (obsbackend.Cloud, error) {
						return obsbackend.Cloud{Env: env, EnvID: "env-prod", OrgID: "org-1", Caller: c}, nil
					},
					Now: func() time.Time { return obsNow }, Stdout: &out, Stderr: io.Discard,
				}
				common := obsCommon{out: obsout.Flags{JSON: true, Limit: 60}, since: 30 * 24 * time.Hour}
				var err error
				if mode == "dora" {
					err = runObsDora(context.Background(), d, "prod", obsDoraOpts{out: common.out, since: common.since})
				} else {
					err = runObsQuery(context.Background(), d, "prod", obsQueryOpts{obsCommon: common, panel: panel})
				}
				if err != nil {
					t.Fatal(err)
				}
				if len(c.procs) != 1 || !strings.HasSuffix(c.procs[0], "/GetDoraMetrics") {
					t.Fatalf("procedures = %v", c.procs)
				}
				scope := decode(t, out.String())["scope"].(map[string]any)
				if scope["backend"] != "cloud" || scope["env"] != "prod" {
					t.Errorf("scope = %v", scope)
				}
			})
		}
	}
}

func TestDeliveryLedgerRefusesLocalAndHostedDev(t *testing.T) {
	for _, backend := range []string{"", "cloud"} {
		for _, hosted := range []bool{false, true} {
			f := devFacts()
			f.ControlPlane = "https://cp"
			if hosted {
				f.DevTelemetry = &devtelemetry.Record{Backend: "cloud", OrgID: "org-1", EnvironmentID: "env-dev", InstanceID: "instance-1"}
			}
			d := obsDeps{
				Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return f, nil },
				Cloud: func(context.Context, string) (obsbackend.Cloud, error) {
					t.Fatal("opened cloud for local releases")
					return obsbackend.Cloud{}, nil
				},
			}
			_, err := openDeliveryLedger(context.Background(), d, "dev", backend)
			if exitCodeForError(err) != 2 || !strings.Contains(err.Error(), "recorded on this machine") {
				t.Errorf("backend=%q hosted=%v: %v", backend, hosted, err)
			}
		}
	}
}

func TestObsDoraReadsTheDeliveryPanelsRPC(t *testing.T) {
	c := &doraCaller{}
	out, err := runDora(t, c, "dora", "prod")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.procs) != 1 || c.procs[0] != "controlplane.v1.DeliveryInsightsService/GetDoraMetrics" {
		t.Fatalf("procedures = %v", c.procs)
	}
	scope := c.bodies[0]["scope"].(map[string]any)
	if scope["orgId"] != "org-1" || doraJSON(scope["envIds"]) != `["env-prod"]` {
		t.Errorf("scope = %v", scope)
	}
	tr := scope["timeRange"].(map[string]any)
	if tr["start"] != "2026-09-22T12:00:00Z" || tr["end"] != "2026-10-22T12:00:00Z" {
		t.Errorf("default range = %v, want the last 30 days", tr)
	}
	// The panel sends no failure window, so the control plane's 24h applies.
	if _, ok := c.bodies[0]["failureWindowHours"]; ok {
		t.Errorf("sent a failure window by default: %v", c.bodies[0])
	}
	for _, want := range []string{
		"DORA metrics of prod", "1 environment",
		"deployment frequency", "0.47/day", "14 deployments; 2 rollbacks and 1 re-apply not counted",
		"lead time", "median 3h12m, mean 5h40m", "12 measured, 2 unknown (1 release recorded no commit time)",
		"change failure rate", "14.3%", "2 of 14 deployments rolled back within 24h",
		"time to restore", "median 22m, mean 31m", "2 failed changes restored by a rollback",
		"by alerts", "median 15m", "1 incident resolved, 1 ongoing",
		"How each figure is computed:", "rolled back within 24h0m0s",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestObsDoraJSONDocument(t *testing.T) {
	out, err := runDora(t, &doraCaller{}, "dora", "prod", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	for k, want := range map[string]any{"schema": "forge.obs.dora/v1", "ok": true, "query_mode": "structured", "by": "", "failure_window_hours": float64(24)} {
		if doc[k] != want {
			t.Errorf("%s = %v, want %v", k, doc[k], want)
		}
	}
	if w := doc["windows"].([]any); len(w) != 0 {
		t.Errorf("windows without --by = %v, want []", w)
	}
	tot := doc["totals"].(map[string]any)
	lt := tot["lead_time"].(map[string]any)
	if lt["median_seconds"] != float64(11520) || lt["mean_seconds"] != 20400.5 || lt["unknown_changes"] != float64(2) {
		t.Errorf("lead_time = %v", lt)
	}
	cf := tot["change_failure_rate"].(map[string]any)
	if cf["failed_changes"] != float64(2) || cf["rate"] != 0.14285714285714285 || !strings.Contains(cf["definition"].(string), "rolled back") {
		t.Errorf("change_failure_rate = %v", cf)
	}
	if r := tot["alert_time_to_restore"].(map[string]any); r["source"] != "alert_events" || r["ongoing"] != float64(1) {
		t.Errorf("alert_time_to_restore = %v", r)
	}
	if s := doc["suggested"].([]any); len(s) == 0 || !strings.Contains(s[0].(string), "obs changes prod") {
		t.Errorf("suggested = %v, want the change feed first (rollbacks in range)", s)
	}
}

// --by week reads the whole range once and each ISO week of it once, cut to
// the range at both ends; only totals carries the definitions.
func TestObsDoraByWeek(t *testing.T) {
	c := &doraCaller{}
	out, err := runDora(t, c, "dora", "prod", "--by", "week", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	ws := doc["windows"].([]any)
	if len(ws) != 5 || len(c.procs) != 6 {
		t.Fatalf("windows = %d, calls = %d; want 5 weeks and 6 calls", len(ws), len(c.procs))
	}
	prevTo := "2026-09-22T12:00:00Z"
	for i, w := range ws {
		m := w.(map[string]any)
		if m["from"] != prevTo {
			t.Errorf("window %d starts %v, want %v (contiguous)", i, m["from"], prevTo)
		}
		from, _ := time.Parse(time.RFC3339, m["from"].(string))
		if i > 0 && from.Weekday() != time.Monday {
			t.Errorf("window %d starts on a %s", i, from.Weekday())
		}
		if _, ok := m["deployment_frequency"].(map[string]any)["definition"]; ok {
			t.Errorf("window %d repeats the definition", i)
		}
		prevTo = m["to"].(string)
	}
	if prevTo != "2026-10-22T12:00:00Z" {
		t.Errorf("last window ends %v, want the range end", prevTo)
	}
	if _, ok := doc["totals"].(map[string]any)["lead_time"].(map[string]any)["definition"]; !ok {
		t.Error("totals lacks the definitions")
	}
	text, err := runDora(t, &doraCaller{}, "dora", "prod", "--by", "week")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"WEEK OF", "DEPLOYS", "LEAD TIME p50", "CHANGE FAILURE", "14.3% (2/14)", "2026-09-28"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
}

func TestObsDoraLimitKeepsTheNewestWindows(t *testing.T) {
	c := &doraCaller{}
	out, err := runDora(t, c, "dora", "prod", "--by", "day", "--limit", "7", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	ws := doc["windows"].([]any)
	if len(ws) != 7 || doc["truncated"] != true || doc["omitted"] != float64(24) {
		t.Fatalf("windows = %d truncated = %v omitted = %v", len(ws), doc["truncated"], doc["omitted"])
	}
	if last := ws[6].(map[string]any)["to"]; last != "2026-10-22T12:00:00Z" {
		t.Errorf("last window ends %v, want the newest", last)
	}
	if len(c.procs) != 8 {
		t.Errorf("calls = %d, want the range and 7 days", len(c.procs))
	}
	if s := strings.Join(toStrings(doc["suggested"]), "\n"); !strings.Contains(s, "--by week") {
		t.Errorf("suggested = %s, want a coarser --by", s)
	}
}

func TestObsDoraFailureWindowIsSent(t *testing.T) {
	c := &doraCaller{}
	if _, err := runDora(t, c, "dora", "prod", "--failure-window", "2d"); err != nil {
		t.Fatal(err)
	}
	if got := doraJSON(c.bodies[0]["failureWindowHours"]); got != "48" {
		t.Errorf("failureWindowHours = %s, want 48", got)
	}
}

func TestObsDoraRefusesBadFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--by", "hour"},
		{"--limit", "0"},
		{"--limit", "121"},
		{"--since", "367d"},
		{"--failure-window", "90m"},
		{"--failure-window", "169h"},
	} {
		c := &doraCaller{}
		_, err := runDora(t, c, append([]string{"dora", "prod"}, args...)...)
		if exitCodeForError(err) != 1 {
			t.Errorf("%v: exit %d (%v), want 1", args, exitCodeForError(err), err)
		}
		if len(c.procs) != 0 {
			t.Errorf("%v: called the control plane", args)
		}
	}
}

// An older control plane has no DeliveryInsightsService: could not look.
func TestObsDoraOlderControlPlaneIsUndetermined(t *testing.T) {
	_, err := runDora(t, &doraCaller{err: &cloud.Error{Code: cloud.CodeUnimplemented}}, "dora", "prod")
	if exitCodeForError(err) != 2 || !strings.Contains(err.Error(), "does not serve GetDoraMetrics") {
		t.Errorf("err = %v (exit %d), want exit 2 naming the procedure", err, exitCodeForError(err))
	}
}

// A local env's releases are this machine's: no figures, exit 2.
func TestObsDoraLocalEnvHasNoFigures(t *testing.T) {
	out, _, err := obsRun(t, devFacts(), &scriptedRunner{}, "dora", "dev", "--json")
	if exitCodeForError(err) != 2 {
		t.Fatalf("err = %v (exit %d), want 2", err, exitCodeForError(err))
	}
	doc := decode(t, out)
	if doc["ok"] != false || !strings.Contains(doc["error"].(string), "recorded on this machine") {
		t.Errorf("doc = %v", doc)
	}
}

// Every key the document can carry is a --fields path.
func TestObsDoraSchemaDeclaresEveryField(t *testing.T) {
	out, err := runDora(t, &doraCaller{}, "dora", "prod", "--json", "--by", "day", "--limit", "2")
	if err != nil {
		t.Fatal(err)
	}
	m := decode(t, out)
	head := map[string]bool{"schema": true, "ok": true, "exit_code": true, "error": true, "truncated": true, "omitted": true}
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
				if _, err := obsDoraSchema.ParseFields(p); err != nil {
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
	walk("", m)
	for _, want := range []string{"totals", "windows", "scope", "suggested"} {
		if _, ok := m[want]; !ok {
			t.Errorf("the document under test lacks %s, so the walk proves nothing about it:\n%s", want, out)
		}
	}
	got := decode(t, mustDora(t, "dora", "prod", "--json", "--fields", "totals.change_failure_rate.rate"))
	if cf := got["totals"].(map[string]any)["change_failure_rate"].(map[string]any); len(cf) != 1 || cf["rate"] != 0.14285714285714285 {
		t.Errorf("--fields totals.change_failure_rate.rate = %v", cf)
	}
}

func mustDora(t *testing.T, args ...string) string {
	t.Helper()
	out, err := runDora(t, &doraCaller{}, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A delivery panel has no SQL; obs query --panel runs its read.
func TestObsQueryDeliveryPanelRunsTheDoraRead(t *testing.T) {
	p := filepath.Join(t.TempDir(), "dora.json")
	if err := os.WriteFile(p, []byte(`{"id":"dora","title":"Delivery","kind":"delivery"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &doraCaller{}
	out, err := runDora(t, c, "query", "prod", "--panel", p, "--since", "30d", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.procs) != 1 || !strings.HasSuffix(c.procs[0], "/GetDoraMetrics") {
		t.Fatalf("procedures = %v", c.procs)
	}
	doc := decode(t, out)
	if doc["query_mode"] != "structured" {
		t.Errorf("query_mode = %v", doc["query_mode"])
	}
	rows := doc["rows"].([]any)
	byMetric := map[string][]any{}
	for _, r := range rows {
		row := r.([]any)
		byMetric[row[0].(string)+"/"+row[1].(string)] = row
	}
	if r := byMetric["deployment_frequency/release_ledger"]; r == nil || r[2] != 0.4666 || r[4] != float64(14) {
		t.Errorf("deployment_frequency row = %v", r)
	}
	if r := byMetric["change_failure_rate/release_ledger"]; r == nil || r[3] != "ratio" {
		t.Errorf("change_failure_rate row = %v", r)
	}
	if r := byMetric["time_to_restore_median/alert_events"]; r == nil || r[2] != float64(900) {
		t.Errorf("alert time to restore row = %v", r)
	}
	if len(rows) != 8 {
		t.Errorf("rows = %d, want 8", len(rows))
	}
}

func TestObsQueryLedgerPanelsNameTheirVerbs(t *testing.T) {
	for kind, verb := range map[string]string{"promotions": "obs changes", "release_health": "obs check"} {
		p := filepath.Join(t.TempDir(), kind+".json")
		if err := os.WriteFile(p, []byte(`{"id":"x","kind":"`+kind+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		c := &doraCaller{}
		out, err := runDora(t, c, "query", "prod", "--panel", p, "--json")
		if exitCodeForError(err) != 1 || !strings.Contains(out, verb) {
			t.Errorf("%s: exit %d, out %s; want 1 naming %s", kind, exitCodeForError(err), out, verb)
		}
		if len(c.procs) != 0 {
			t.Errorf("%s: called the control plane", kind)
		}
	}
}
