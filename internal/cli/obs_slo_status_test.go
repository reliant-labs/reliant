package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/release"
)

const (
	procSloList   = "controlplane.v1.SloService/ListSlos"
	procSloGet    = "controlplane.v1.SloService/GetSlo"
	procSloMetric = "controlplane.v1.ObservabilityService/QueryPanel"
)

// sloControlPlane is a hosted env's control plane, at the procedures `obs
// slo` reaches: GetCapabilities (advertising serves-slo-status unless
// told not to), SloService's ListSlos and GetSlo answering statuses, and
// QueryPanel answering the raw-metrics fallback with counts.
type sloControlPlane struct {
	mu       sync.Mutex
	noStatus bool                 // advertise no serves-slo-status
	statuses []map[string]any     // SloStatus, proto3 JSON
	releases []map[string]any     // GetSlo's releases
	errs     map[string]error     // by procedure
	metrics  map[string]sloCounts // "<service>/<kind>"
	calls    map[string][]string  // procedure -> request bodies
}

func (f *sloControlPlane) Call(_ context.Context, procedure string, req, out any) error {
	b, _ := json.Marshal(req)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string][]string{}
	}
	f.calls[procedure] = append(f.calls[procedure], string(b))
	if err := f.errs[procedure]; err != nil {
		return err
	}
	var reply any
	switch procedure {
	case deploytarget.ProcDeployCapabilities:
		features := append(release.BundleDocFeatures(), release.CapabilityEnforcesErrorBudget)
		if !f.noStatus {
			features = append(features, release.CapabilityServesSloStatus)
		}
		reply = map[string]any{"bundleDocumentFeatures": features}
	case procSloList:
		reply = map[string]any{"slos": f.statuses, "errorBudgetMode": "enforce", "now": obsNow.Format(time.RFC3339Nano)}
	case procSloGet:
		var r struct {
			Key string `json:"key"`
		}
		_ = json.Unmarshal(b, &r)
		for _, st := range f.statuses {
			if st["key"] == r.Key {
				reply = map[string]any{"slo": st, "releases": f.releases, "now": obsNow.Format(time.RFC3339Nano)}
			}
		}
		if reply == nil {
			return &cloud.Error{Code: "not_found", Message: "no such SLO"}
		}
	case procSloMetric:
		reply = f.countsReply(string(b))
	default:
		return fmt.Errorf("unexpected call %s", procedure)
	}
	raw, _ := json.Marshal(reply)
	return json.Unmarshal(raw, out)
}

// countsReply answers an SLO count statement the way QueryPanel answers a
// sql panel: one row per window, all served by release v7.
func (f *sloControlPlane) countsReply(body string) map[string]any {
	kind := release.SloKindAvailability
	if strings.Contains(body, "otel_metrics_histogram") {
		kind = release.SloKindLatency
	}
	var rows []map[string]any
	for key, c := range f.metrics {
		svc, k, _ := strings.Cut(key, "/")
		if k != kind || !strings.Contains(body, "ServiceName = '"+svc+"'") {
			continue
		}
		for w, tb := range c {
			rows = append(rows, map[string]any{"group": map[string]any{"version": "v7"}, "values": []float64{w.Seconds(), tb[0], tb[1]}})
		}
	}
	return map[string]any{"draw": "table", "rows": rows, "sqlColumns": []map[string]any{
		{"name": "window_seconds", "numeric": true}, {"name": "version"}, {"name": "total", "numeric": true}, {"name": "bad", "numeric": true}}}
}

func (f *sloControlPlane) called(procedure string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls[procedure])
}

// recordedCheckout is the control plane's status of checkoutSlo, computed
// two minutes before obsNow: a quarter of its budget left (the metrics say
// half, so a test can tell the sources apart), burning at 2x over the hour.
func recordedCheckout() map[string]any {
	return map[string]any{
		"environmentId": "env-prod", "key": "api/checkout-availability", "workload": "api", "name": "checkout-availability",
		"service": "api", "kind": "availability", "target": 0.999, "windowDays": 28, "procedures": []string{"/shop.v1.CheckoutService/*"},
		"minRequests": 100, "state": "SLO_STATE_OK", "computedAt": obsNow.Add(-2 * time.Minute).Format(time.RFC3339Nano),
		"requests": 1_000_000, "bad": 750, "sli": 0.99925, "budgetRemaining": 0.25, "burnRate1h": 2.0, "burnRate6h": 1.0,
		"counts": []map[string]any{
			{"windowSeconds": "2419200", "total": 1_000_000, "bad": 750},
			{"windowSeconds": "3600", "total": 2000, "bad": 4},
			{"windowSeconds": "21600", "total": 12000, "bad": 12},
			{"windowSeconds": "300", "total": 1000, "bad": 2},
			{"windowSeconds": "1800", "total": 6000, "bad": 6},
			{"windowSeconds": "259200", "total": 100000, "bad": 50},
		},
		"gateName": "@forge/slo/api/checkout-availability",
	}
}

// runSloHosted runs `forge obs slo <args>` against a hosted env (prod)
// whose control plane is cp and whose checkout declares decl.
func runSloHosted(t *testing.T, cp *sloControlPlane, decl sloDeclaration, args ...string) (string, error) {
	t.Helper()
	oldDecl, oldDeps := obsSloDeclarationOverride, obsDepsOverride
	t.Cleanup(func() { obsSloDeclarationOverride, obsDepsOverride = oldDecl, oldDeps })
	obsSloDeclarationOverride = func(context.Context, string) (sloDeclaration, error) { return decl, nil }
	obsDepsOverride = &obsDeps{
		Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return issuesCloudFacts(), nil },
		Cloud: func(_ context.Context, env string) (obsbackend.Cloud, error) {
			return obsbackend.Cloud{Env: env, EnvID: "env-prod", OrgID: "org-1", Caller: cp}, nil
		},
		Now:     func() time.Time { return obsNow },
		Release: func(context.Context, string, time.Time) (*liveRelease, error) { return nil, nil },
	}
	var out, errb bytes.Buffer
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(append([]string{"obs", "slo"}, args...))
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

func checkoutDecl() sloDeclaration {
	return sloDeclaration{Slos: []SloEntity{checkoutSlo()},
		ErrorBudget: &release.ShapeErrorBudget{Mode: release.DeliveryEnforce, Slos: []string{"*"}, BlockOn: []string{"critical"}, Freeze: "features", OnThin: "pass"}}
}

// A hosted env whose control plane serves SLO status is read from it: no
// metrics query, the recorded figures, computed_at, and source
// control_plane.
func TestObsSloListReadsTheControlPlanesStatus(t *testing.T) {
	cp := &sloControlPlane{statuses: []map[string]any{recordedCheckout()}, metrics: map[string]sloCounts{"api/availability": healthyCheckout()}}
	out, err := runSloHosted(t, cp, checkoutDecl(), "list", "prod", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	doc := decode(t, out)
	if doc["source"] != sloSourceControlPlane || doc["source_detail"] != nil {
		t.Fatalf("source = %v (%v), want control_plane", doc["source"], doc["source_detail"])
	}
	if n := cp.called(procSloMetric); n != 0 {
		t.Errorf("%d metrics queries, want none: the control plane's status answers", n)
	}
	if body := cp.calls[procSloList][0]; !strings.Contains(body, `"environmentId":"env-prod"`) {
		t.Errorf("ListSlos request = %s, want the env's id", body)
	}
	api := doc["slos"].([]any)[0].(map[string]any)
	for k, want := range map[string]any{
		"key": "api/checkout-availability", "state": "ok", "requests": 1_000_000.0, "bad": 750.0, "budget_remaining": 0.25,
		"burn_rate_1h": 2.0, "computed_at": obsNow.Add(-2 * time.Minute).Format(time.RFC3339), "gate": "@forge/slo/api/checkout-availability",
	} {
		if api[k] != want {
			t.Errorf("api.%s = %v, want %v", k, api[k], want)
		}
	}
	// Both rates come from recorded counts; nothing fires.
	w := api["burn_windows"].([]any)[0].(map[string]any)
	if w["burn_rate"] != 2.0 || w["short_burn_rate"] != 2.0 || w["requests"] != 2000.0 || w["firing"] != false {
		t.Errorf("burn window 1h/5m = %v", w)
	}

	text, err := runSloHosted(t, cp, checkoutDecl(), "list", "prod")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "source: the control plane's recorded SLO status, computed "+obsNow.Add(-2*time.Minute).Format(time.RFC3339)) {
		t.Errorf("text names no source:\n%s", text)
	}
}

func TestObsSloShowReadsReleasesFromTheControlPlane(t *testing.T) {
	cp := &sloControlPlane{statuses: []map[string]any{recordedCheckout()}, releases: []map[string]any{
		{"version": "v8", "requests": 400_000, "bad": 600, "badShare": 0.8},
		{"requests": 600_000, "bad": 150, "badShare": 0.2},
	}}
	out, err := runSloHosted(t, cp, checkoutDecl(), "show", "prod", "api/checkout-availability", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	doc := decode(t, out)
	if doc["source"] != sloSourceControlPlane {
		t.Fatalf("source = %v (%v)", doc["source"], doc["source_detail"])
	}
	if body := cp.calls[procSloGet][0]; !strings.Contains(body, `"key":"api/checkout-availability"`) {
		t.Errorf("GetSlo request = %s", body)
	}
	rel := doc["releases"].([]any)
	if len(rel) != 2 || rel[0].(map[string]any)["version"] != "v8" || rel[0].(map[string]any)["bad_share"] != 0.8 ||
		rel[1].(map[string]any)["version"] != "(unversioned)" {
		t.Errorf("releases = %v", rel)
	}
}

// check judges the recorded counts using this checkout's alerts.
func TestObsSloCheckJudgesTheControlPlanesStatus(t *testing.T) {
	burning := recordedCheckout()
	burning["state"], burning["burningSeverities"] = "SLO_STATE_BURNING", []string{"critical"}
	burning["counts"].([]map[string]any)[1]["bad"] = 40
	burning["counts"].([]map[string]any)[3]["bad"] = 20
	exhausted := recordedCheckout()
	exhausted["state"], exhausted["budgetRemaining"] = "SLO_STATE_EXHAUSTED", -0.5
	exhausted["counts"].([]map[string]any)[0]["bad"] = 1500
	thin := recordedCheckout()
	thin["state"], thin["requests"], thin["budgetRemaining"], thin["sli"] = "SLO_STATE_THIN", 40, nil, nil
	thin["counts"].([]map[string]any)[0]["total"] = 40
	thin["counts"].([]map[string]any)[0]["bad"] = 0
	for _, tc := range []struct {
		name   string
		status map[string]any
		code   int
		reason string
	}{
		{"ok", recordedCheckout(), 0, ""},
		{"burning", burning, exitWrong, release.RefusalSloBurning},
		{"exhausted", exhausted, exitWrong, release.RefusalSloBudgetExhausted},
		{"thin", thin, exitUndetermined, sloReasonLowTraffic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := &sloControlPlane{statuses: []map[string]any{tc.status}}
			out, err := runSloHosted(t, cp, checkoutDecl(), "check", "prod", "--json")
			if got := exitCodeForError(err); got != tc.code {
				t.Fatalf("exit = %d, want %d (%v)\n%s", got, tc.code, err, out)
			}
			doc := decode(t, out)
			if doc["source"] != sloSourceControlPlane {
				t.Errorf("source = %v (%v)", doc["source"], doc["source_detail"])
			}
			if got, _ := doc["reason_code"].(string); got != tc.reason {
				t.Errorf("reason_code = %q, want %q", got, tc.reason)
			}
			if tc.name == "burning" {
				if s := doc["slos"].([]any)[0].(map[string]any)["summary"]; fmt.Sprint(s) != "burning 20.0x over 1h (and 20.0x over 5m), over the critical alert's 14.4x" {
					t.Errorf("summary = %v", s)
				}
			}
		})
	}
}

func TestObsSloRecordedCountsJudgeCheckoutAlerts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		edit   func(*SloEntity)
		firing []bool
	}{
		{"only first critical window", func(*SloEntity) {}, []bool{true, false, false}},
		{"tightened factor", func(s *SloEntity) { s.Alerts[1].Factor = 0.5 }, []bool{true, true, false}},
		{"changed severity", func(s *SloEntity) { s.Alerts[0].Severity = "warning" }, []bool{true, false, false}},
		{"disabled alerts", func(s *SloEntity) { s.Alerts = nil }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := recordedCheckout()
			// The running release reports no firing alerts (for example,
			// they are disabled there). Its counts still answer our question.
			st["counts"].([]map[string]any)[1]["bad"] = 40
			st["counts"].([]map[string]any)[3]["bad"] = 20
			if tc.name == "disabled alerts" {
				st["state"], st["burningSeverities"] = "SLO_STATE_BURNING", []string{"critical"}
			}
			decl := checkoutDecl()
			tc.edit(&decl.Slos[0])
			cp := &sloControlPlane{statuses: []map[string]any{st}}
			out, err := runSloHosted(t, cp, decl, "list", "prod", "--json")
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			doc := decode(t, out)
			if doc["source"] != sloSourceControlPlane || cp.called(procSloMetric) != 0 {
				t.Fatalf("expected recorded counts: %s", out)
			}
			s := doc["slos"].([]any)[0].(map[string]any)
			windows := s["burn_windows"].([]any)
			if len(windows) != len(tc.firing) {
				t.Fatalf("windows = %v", windows)
			}
			for i, want := range tc.firing {
				if windows[i].(map[string]any)["firing"] != want {
					t.Errorf("window %d = %v, want firing %v", i, windows[i], want)
				}
			}
			wantState := sloStateBurning
			if len(tc.firing) == 0 {
				wantState = sloStateOK
			}
			if s["state"] != wantState {
				t.Errorf("state = %v, want %s", s["state"], wantState)
			}
		})
	}
}

// Whenever the control plane's status cannot stand for the budget now, the
// whole read counts the metrics instead, and says why.
func TestObsSloFallsBackToTheMetrics(t *testing.T) {
	stale := recordedCheckout()
	stale["computedAt"] = obsNow.Add(-15 * time.Minute).Format(time.RFC3339Nano)
	unjudged := recordedCheckout()
	unjudged["state"] = "SLO_STATE_UNSPECIFIED"
	delete(unjudged, "computedAt")
	failing := recordedCheckout()
	failing["error"] = "clickhouse: timeout"
	redefined := recordedCheckout()
	redefined["target"] = 0.995
	other := recordedCheckout()
	other["key"] = "api/other"
	missingWindow := recordedCheckout()
	missingWindow["counts"] = missingWindow["counts"].([]map[string]any)[:3]
	for _, tc := range []struct {
		name     string
		cp       *sloControlPlane
		args     []string
		detail   string
		askedCap bool
	}{
		{"not advertised", &sloControlPlane{noStatus: true, statuses: []map[string]any{recordedCheckout()}}, nil, "does not advertise serves-slo-status", true},
		{"stale", &sloControlPlane{statuses: []map[string]any{stale}}, nil, "stale: computed 15m0s ago", true},
		{"unjudged", &sloControlPlane{statuses: []map[string]any{unjudged}}, nil, "has not judged it yet", true},
		{"last pass failed", &sloControlPlane{statuses: []map[string]any{failing}}, nil, "clickhouse: timeout", true},
		{"defined differently", &sloControlPlane{statuses: []map[string]any{redefined}}, nil, "defines it differently from this checkout (target)", true},
		{"not recorded", &sloControlPlane{statuses: []map[string]any{other}}, nil, "is not among the SLOs the control plane records", true},
		{"missing alert counts", &sloControlPlane{statuses: []map[string]any{missingWindow}}, nil, "does not count the 5m0s window", true},
		{"SloService fails", &sloControlPlane{errs: map[string]error{procSloList: &cloud.Error{Code: "unavailable", Message: "no database"}}}, nil, "reading the SLO status from the control plane", true},
		{"--to", &sloControlPlane{statuses: []map[string]any{recordedCheckout()}}, []string{"--to", obsNow.Format(time.RFC3339)}, "--to judges a past moment", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.cp.metrics = map[string]sloCounts{"api/availability": healthyCheckout()}
			out, err := runSloHosted(t, tc.cp, checkoutDecl(), append([]string{"list", "prod", "--json"}, tc.args...)...)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			doc := decode(t, out)
			if doc["source"] != sloSourceMetrics || !strings.Contains(fmt.Sprint(doc["source_detail"]), tc.detail) {
				t.Errorf("source = %v, detail %q, want rpc_metrics with %q", doc["source"], doc["source_detail"], tc.detail)
			}
			if tc.cp.called(procSloMetric) == 0 {
				t.Error("the fallback ran no metrics query")
			}
			if asked := tc.cp.called(deploytarget.ProcDeployCapabilities) > 0; asked != tc.askedCap {
				t.Errorf("asked for capabilities = %v, want %v", asked, tc.askedCap)
			}
			api := doc["slos"].([]any)[0].(map[string]any)
			if api["budget_remaining"] != 0.5 || api["computed_at"] != nil {
				t.Errorf("api = budget %v computed_at %v, want the metrics' 0.5 and no computed_at", api["budget_remaining"], api["computed_at"])
			}
		})
	}

	// A local env has no control plane to ask: no detail, as before.
	out, _, err := runSlo(t, &sloRunner{counts: map[string]sloCounts{"api/availability": healthyCheckout()}}, checkoutDecl(), "list", "dev", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if doc := decode(t, out); doc["source"] != sloSourceMetrics || doc["source_detail"] != nil {
		t.Errorf("local: source = %v, detail %v", doc["source"], doc["source_detail"])
	}
}
