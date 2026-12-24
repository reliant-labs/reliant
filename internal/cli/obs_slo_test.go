package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/release"
)

// sloCounts are one SLO's fake counts: window -> {total, bad}, all served by
// release v7 unless a window lists more releases in sloSplit.
type sloCounts map[time.Duration][2]float64

// sloRunner answers the SLO statements: a count statement by the service it
// selects (ServiceName = '<svc>') and its kind (the histogram table for
// latency), the suggest statements by their purpose.
type sloRunner struct {
	counts  map[string]sloCounts // "<service>/<kind>"
	split   map[string][][]any   // extra rows per "<service>/<kind>"
	observe [][]any              // availability rows
	latency [][]any              // latency rows
	sqls    []string
}

func (r *sloRunner) Run(_ context.Context, st obsquery.Stmt, _ obsbackend.Limits) (obsbackend.Result, error) {
	r.sqls = append(r.sqls, st.SQL)
	switch {
	case strings.Contains(st.SQL, "sumIf(arraySum(inc), NOT is_bad)"):
		return obsbackend.Result{Rows: r.observe}, nil
	case strings.Contains(st.SQL, "ARRAY JOIN bounds AS b"):
		return obsbackend.Result{Rows: r.latency}, nil
	}
	kind := release.SloKindAvailability
	if strings.Contains(st.SQL, "otel_metrics_histogram") {
		kind = release.SloKindLatency
	}
	for key, c := range r.counts {
		svc, k, _ := strings.Cut(key, "/")
		if k != kind || !strings.Contains(st.SQL, "ServiceName = '"+svc+"'") {
			continue
		}
		var rows [][]any
		for w, tb := range c {
			rows = append(rows, []any{w.Seconds(), "v7", tb[0], tb[1]})
		}
		return obsbackend.Result{Rows: append(rows, r.split[key]...)}, nil
	}
	return obsbackend.Result{}, nil
}

func defaultBurnWindows() []SloBurnWindowEntity {
	return []SloBurnWindowEntity{
		{Long: "1h", Short: "5m", Factor: 14.4, Severity: "critical"},
		{Long: "6h", Short: "30m", Factor: 6, Severity: "critical"},
		{Long: "72h", Short: "6h", Factor: 1, Severity: "warning"},
	}
}

func checkoutSlo() SloEntity {
	return SloEntity{ShapeSlo: release.ShapeSlo{Workload: "api", Name: "checkout-availability", Service: "api", Kind: release.SloKindAvailability,
		Target: 0.999, WindowDays: 28, MinRequests: 100, Procedures: []string{"/shop.v1.CheckoutService/*"}}, Alerts: defaultBurnWindows()}
}

func searchSlo() SloEntity {
	return SloEntity{ShapeSlo: release.ShapeSlo{Workload: "search", Name: "latency", Service: "search", Kind: release.SloKindLatency,
		Target: 0.95, WindowDays: 7, MinRequests: 100, LatencyThreshold: "250ms"}, Alerts: defaultBurnWindows()}
}

const day = 24 * time.Hour

// healthyCheckout spends half its budget, burning at 0.5x.
func healthyCheckout() sloCounts {
	return sloCounts{28 * day: {1_000_000, 500}, time.Hour: {2000, 1}, 6 * time.Hour: {12000, 6}, 5 * time.Minute: {200, 0},
		30 * time.Minute: {1000, 0}, 72 * time.Hour: {100000, 50}}
}

// runSlo runs `forge obs slo <args>` against r and the declaration.
func runSlo(t *testing.T, r *sloRunner, decl sloDeclaration, args ...string) (string, string, error) {
	t.Helper()
	old := obsSloDeclarationOverride
	t.Cleanup(func() { obsSloDeclarationOverride = old })
	obsSloDeclarationOverride = func(context.Context, string) (sloDeclaration, error) { return decl, nil }
	return obsRun(t, devFacts(), r, append([]string{"slo"}, args...)...)
}

func TestObsSloListShowsBudgetBurnAndState(t *testing.T) {
	r := &sloRunner{counts: map[string]sloCounts{
		"api/availability": healthyCheckout(),
		"search/latency":   {7 * day: {50, 10}},
	}}
	decl := sloDeclaration{Slos: []SloEntity{checkoutSlo(), searchSlo()},
		ErrorBudget: &release.ShapeErrorBudget{Mode: release.DeliveryAudit, Slos: []string{"api/*"}}}
	out, _, err := runSlo(t, r, decl, "list", "dev", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	if doc["schema"] != schemaObsSloList || doc["source"] != sloSourceMetrics || doc["ok"] != true {
		t.Fatalf("head = %v %v %v", doc["schema"], doc["source"], doc["ok"])
	}
	slos := doc["slos"].([]any)
	api := slos[0].(map[string]any)
	for k, want := range map[string]any{
		"key": "api/checkout-availability", "state": "ok", "requests": 1_000_000.0, "bad": 500.0, "window": "28d",
		"gate": "@forge/slo/api/checkout-availability",
	} {
		if api[k] != want {
			t.Errorf("api.%s = %v, want %v", k, api[k], want)
		}
	}
	near := func(name string, got any, want float64) {
		t.Helper()
		if f, ok := got.(float64); !ok || f < want-1e-9 || f > want+1e-9 {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	near("sli", api["sli"], 0.9995)
	near("budget_remaining", api["budget_remaining"], 0.5)
	near("burn_rate_1h", api["burn_rate_1h"], 0.5)
	burns := api["burn_windows"].([]any)
	if len(burns) != 3 || burns[0].(map[string]any)["firing"] != false {
		t.Errorf("burn_windows = %v", burns)
	}
	search := slos[1].(map[string]any)
	if search["state"] != "thin" || search["gate"] != nil {
		t.Errorf("search = state %v gate %v, want thin and no gate (the budget selects api/*)", search["state"], search["gate"])
	}

	// Every SLO's windows are counted: its own, the display ones and each
	// burn window's long and short.
	for _, w := range []string{"2419200", "604800", "3600", "21600", "300", "1800", "259200"} {
		if !strings.Contains(strings.Join(r.sqls, "\n"), w) {
			t.Errorf("no statement counts the %ss window", w)
		}
	}

	text, _, err := runSlo(t, r, decl, "list", "dev")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"BUDGET LEFT", "api/checkout-availability", "99.9%/28d", "99.95%", "50%", "0.5x", "ok", "search/latency", "latency ≤250ms", "thin"} {
		if !strings.Contains(text, want) {
			t.Errorf("table missing %q:\n%s", want, text)
		}
	}
}

func TestObsSloCheckExitCodes(t *testing.T) {
	exhausted := healthyCheckout()
	exhausted[28*day] = [2]float64{1_000_000, 1500}
	burning := healthyCheckout()
	burning[time.Hour] = [2]float64{2000, 40}
	burning[5*time.Minute] = [2]float64{200, 5}
	warningOnly := healthyCheckout()
	warningOnly[72*time.Hour] = [2]float64{100000, 200}
	warningOnly[6*time.Hour] = [2]float64{12000, 24}
	for _, tc := range []struct {
		name   string
		counts sloCounts
		policy *release.ShapeErrorBudget
		args   []string
		code   int
		reason string
	}{
		{"healthy", healthyCheckout(), nil, nil, 0, ""},
		{"exhausted", exhausted, nil, nil, exitWrong, release.RefusalSloBudgetExhausted},
		{"fast burn", burning, nil, nil, exitWrong, release.RefusalSloBurning},
		// The 72h ticket fires, and a default policy blocks only on critical.
		{"a warning burn passes by default", warningOnly, nil, nil, 0, ""},
		{"a warning burn fails where block_on names it", warningOnly,
			&release.ShapeErrorBudget{Mode: release.DeliveryEnforce, Slos: []string{"*"}, BlockOn: []string{"critical", "warning"}, Freeze: "features", OnThin: "pass"},
			nil, exitWrong, release.RefusalSloBurning},
		{"min_remaining", healthyCheckout(),
			&release.ShapeErrorBudget{Mode: release.DeliveryEnforce, Slos: []string{"api/*"}, MinRemaining: 0.6, BlockOn: []string{"critical"}, Freeze: "features", OnThin: "pass"},
			nil, exitWrong, release.RefusalSloBudgetExhausted},
		{"thin", sloCounts{28 * day: {40, 0}}, nil, nil, exitUndetermined, sloReasonLowTraffic},
		{"thin, allowed", sloCounts{28 * day: {40, 0}}, nil, []string{"--allow-thin"}, 0, sloReasonLowTraffic},
		{"thin fails under on_thin = fail", sloCounts{28 * day: {40, 0}},
			&release.ShapeErrorBudget{Mode: release.DeliveryAudit, Slos: []string{"*"}, BlockOn: []string{"critical"}, Freeze: "features", OnThin: "fail"},
			nil, exitWrong, sloReasonThin},
		{"nothing selected", healthyCheckout(),
			&release.ShapeErrorBudget{Mode: release.DeliveryAudit, Slos: []string{"other/*"}, BlockOn: []string{"critical"}, Freeze: "features", OnThin: "pass"},
			nil, exitUndetermined, sloReasonNoSlos},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &sloRunner{counts: map[string]sloCounts{"api/availability": tc.counts}}
			decl := sloDeclaration{Slos: []SloEntity{checkoutSlo()}, ErrorBudget: tc.policy}
			out, _, err := runSlo(t, r, decl, append([]string{"check", "prod", "--json"}, tc.args...)...)
			if got := exitCodeForError(err); got != tc.code {
				t.Fatalf("exit = %d, want %d (%v)\n%s", got, tc.code, err, out)
			}
			doc := decode(t, out)
			if doc["exit_code"] != float64(tc.code) {
				t.Errorf("exit_code = %v, want %d", doc["exit_code"], tc.code)
			}
			if got, _ := doc["reason_code"].(string); got != tc.reason {
				t.Errorf("reason_code = %q, want %q", got, tc.reason)
			}
			if policy := doc["policy"].(map[string]any); policy["declared"] != (tc.policy != nil) {
				t.Errorf("policy.declared = %v", policy["declared"])
			}
		})
	}
}

func TestObsSloCheckText(t *testing.T) {
	burning := healthyCheckout()
	burning[time.Hour] = [2]float64{2000, 40}
	burning[5*time.Minute] = [2]float64{200, 5}
	r := &sloRunner{counts: map[string]sloCounts{"api/availability": burning}}
	out, _, err := runSlo(t, r, sloDeclaration{Slos: []SloEntity{checkoutSlo()}}, "check", "prod")
	if exitCodeForError(err) != exitWrong || !strings.Contains(err.Error(), "api/checkout-availability (slo_burning: burning 20.0x over 1h") {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{"FAIL slo_burning", "over the critical alert's 14.4x", "prod: FAIL (error_budget not declared: judged by the defaults)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestObsSloShowSplitsTheBudgetByRelease(t *testing.T) {
	r := &sloRunner{
		counts: map[string]sloCounts{"api/availability": healthyCheckout()},
		split:  map[string][][]any{"api/availability": {{(28 * day).Seconds(), "v8", 300_000.0, 1500.0}}},
	}
	out, _, err := runSlo(t, r, sloDeclaration{Slos: []SloEntity{checkoutSlo()}}, "show", "prod", "api/checkout-availability", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	rels := doc["releases"].([]any)
	first := rels[0].(map[string]any)
	if len(rels) != 2 || first["version"] != "v8" || first["bad"] != 1500.0 || first["bad_share"] != 0.75 {
		t.Errorf("releases = %v, want v8 first with 75%% of the bad requests", rels)
	}
	slo := doc["slo"].(map[string]any)
	if slo["requests"] != 1_300_000.0 || slo["state"] != "exhausted" {
		t.Errorf("slo = requests %v state %v, want both releases summed and the budget spent", slo["requests"], slo["state"])
	}

	text, _, err := runSlo(t, r, sloDeclaration{Slos: []SloEntity{checkoutSlo()}}, "show", "prod", "api/checkout-availability")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"objective   99.9% of requests succeed", "selects     /shop.v1.CheckoutService/*", "BURN WINDOW", "1h/5m", "SHARE OF BAD", "v8", "75%"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}

	_, _, err = runSlo(t, r, sloDeclaration{Slos: []SloEntity{checkoutSlo()}}, "show", "prod", "api/nope")
	if exitCodeForError(err) != exitWrong || !strings.Contains(err.Error(), "declares no SLO api/nope") {
		t.Errorf("unknown slo: %v", err)
	}
}

func TestObsSloExplainPrintsTheStatements(t *testing.T) {
	r := &sloRunner{}
	out, _, err := runSlo(t, r, sloDeclaration{Slos: []SloEntity{checkoutSlo()}}, "list", "dev", "--explain")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.sqls) != 0 {
		t.Errorf("--explain ran %d statements", len(r.sqls))
	}
	for _, want := range []string{"-- slo api/checkout-availability", "rpc.server.errors", "startsWith(Attributes['procedure'], '/shop.v1.CheckoutService/')", "--param_to="} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestObsSloSuggestProposesTargetsAsKCL(t *testing.T) {
	r := &sloRunner{
		observe: [][]any{
			{"api", "/shop.v1.CheckoutService/PlaceOrder", 1_000_000.0, 300.0},
			{"api", "/shop.v1.CheckoutService/GetCart", 2_000_000.0, 10.0},
			{"api", "/grpc.health.v1.Health/Check", 5_000_000.0, 0.0},
			{"api", "/shop.v1.CheckoutService/Rare", 50.0, 0.0},
			{"api", "/shop.v1.CheckoutService/Broken", 10_000.0, 3000.0},
		},
	}
	for _, b := range release.SloLatencyBounds {
		good := 1_000_000.0
		switch {
		case b < 0.1:
			good = 500_000
		case b < 0.25:
			good = 960_000
		case b < 0.5:
			good = 980_000
		}
		r.latency = append(r.latency, []any{"api", "/shop.v1.CheckoutService/PlaceOrder", b, 1_000_000.0, good})
	}
	decl := sloDeclaration{Workloads: []string{"api"}, Slos: []SloEntity{{ShapeSlo: release.ShapeSlo{Workload: "api", Name: "cart", Service: "api",
		Kind: release.SloKindAvailability, Target: 0.999, WindowDays: 28, Procedures: []string{"/shop.v1.CheckoutService/GetCart"}}}}}
	out, _, err := runSlo(t, r, decl, "suggest", "prod", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	rpcs := doc["rpcs"].([]any)
	byProc := map[string]map[string]any{}
	for _, x := range rpcs {
		m := x.(map[string]any)
		byProc[m["procedure"].(string)] = m
	}
	if _, ok := byProc["/grpc.health.v1.Health/Check"]; ok {
		t.Error("the health check was proposed")
	}
	place := byProc["/shop.v1.CheckoutService/PlaceOrder"]
	sugg := place["suggestions"].([]any)
	if len(sugg) != 2 {
		t.Fatalf("PlaceOrder suggestions = %v", sugg)
	}
	// 0.03% bad: 99.95% would spend 60% of its budget, 99.9% spends 30%.
	avail := sugg[0].(map[string]any)
	if avail["target"] != 0.999 || avail["name"] != "place-order-availability" {
		t.Errorf("availability suggestion = %v", avail)
	}
	// 2% slower than 250ms: a 95% target there spends 40% of its budget.
	lat := sugg[1].(map[string]any)
	if lat["latency_threshold"] != "250ms" || lat["target"] != 0.95 {
		t.Errorf("latency suggestion = %v", lat)
	}
	if got := byProc["/shop.v1.CheckoutService/GetCart"]["covered_by"]; got == nil {
		t.Error("GetCart is selected by api/cart and was not marked covered")
	}
	if got, _ := byProc["/shop.v1.CheckoutService/Rare"]["skipped"].(string); !strings.Contains(got, "too few") {
		t.Errorf("Rare skipped = %q", got)
	}
	if got, _ := byProc["/shop.v1.CheckoutService/Broken"]["skipped"].(string); !strings.Contains(got, "below every target") {
		t.Errorf("Broken skipped = %q", got)
	}
	kcl := doc["kcl"].(string)
	for _, want := range []string{"# workload api: add to its slos", `name = "place-order-availability"`, `procedures = ["/shop.v1.CheckoutService/PlaceOrder"]`,
		"target = 0.999", `latency = forge.SloLatency {threshold = "250ms"}`} {
		if !strings.Contains(kcl, want) {
			t.Errorf("kcl missing %q:\n%s", want, kcl)
		}
	}
	if strings.Contains(kcl, "GetCart") {
		t.Errorf("a covered rpc is in the KCL:\n%s", kcl)
	}
}

func TestSloSuggestName(t *testing.T) {
	for in, want := range map[string]string{
		"/shop.v1.CheckoutService/PlaceOrder":                      "place-order-availability",
		"/a.v1.S/GetHTTPConfig":                                    "get-httpconfig-availability",
		"/a.v1.S/AVeryLongMethodNameThatGoesOnAndOnForeverAndEver": "avery-long-method-name-that-availability",
		"/a.v1.S/_private":                                         "private-availability",
	} {
		got := sloSuggestName(in, "availability")
		if got != want {
			t.Errorf("sloSuggestName(%q) = %q, want %q", in, got, want)
		}
		if err := release.ValidateSlos([]release.ShapeSlo{{Workload: "a", Name: got, Service: "a", Kind: release.SloKindAvailability, Target: 0.99, WindowDays: 28}}, nil); err != nil {
			t.Errorf("%q is not a valid SLO name: %v", got, err)
		}
	}
}

// TestObsSloListOnAHostedEnv reads the counts through the control plane's
// QueryPanel, the path `forge obs query --sql` takes, as raw rows.
func TestObsSloListOnAHostedEnv(t *testing.T) {
	old := obsSloDeclarationOverride
	t.Cleanup(func() { obsSloDeclarationOverride = old })
	obsSloDeclarationOverride = func(context.Context, string) (sloDeclaration, error) {
		return sloDeclaration{Slos: []SloEntity{checkoutSlo()}}, nil
	}
	tc := &trafficCaller{answers: map[string]string{"ServiceName = 'api'": `{"draw":"table","sqlColumns":[{"name":"window_seconds","numeric":true},{"name":"version","type":"String"},{"name":"total","numeric":true},{"name":"bad","numeric":true}],
"rows":[{"group":{"version":"v7"},"values":[2419200,1000000,250]},{"group":{"version":"v7"},"values":[3600,2000,1]}]}`}}
	out, err := runTrafficCloudWith(t, tc, "slo", "list", "prod", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	slo := doc["slos"].([]any)[0].(map[string]any)
	if slo["requests"] != 1_000_000.0 || slo["budget_remaining"] != 0.75 || slo["burn_rate_1h"] != 0.5 || slo["state"] != "ok" {
		t.Errorf("slo = %v", slo)
	}
	// The control plane advertises no serves-slo-status (its capabilities
	// answer is empty), so the metrics are counted, and the document says why.
	if doc["source"] != sloSourceMetrics || !strings.Contains(fmt.Sprint(doc["source_detail"]), release.CapabilityServesSloStatus) {
		t.Errorf("source = %v (%v)", doc["source"], doc["source_detail"])
	}
	var sqls []string
	for _, s := range tc.sqls {
		if s != "" {
			sqls = append(sqls, s)
		}
	}
	if len(sqls) != 1 || !strings.Contains(sqls[0], "{to:DateTime64(9)}") {
		t.Errorf("statements = %v", sqls)
	}
}
