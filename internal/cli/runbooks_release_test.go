package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/bundle"
	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/alerting"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/runbook"
)

func writeRunbookProject(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const errorRatePage = "---\nname: alerts/error-rate\ndescription: Over 5% of a service's requests failed.\nkind: alert\nbinds:\n  alerts: [error-rate, ServiceErrorRateHigh]\n---\n\n# Error rate\n"

const ordersPage = "---\nname: services/orders\ndescription: The orders service.\nkind: service\nbinds:\n  services: [api]\n---\n\n# Orders\n"

// An alert rule with no runbook_url gets the console's runbook view for its
// rule ID; one that sets its own keeps it; an env on no control plane, whose
// alerts no console shows, gets none.
func TestResolveShapeAlerts_FillsRunbookURLs(t *testing.T) {
	t.Setenv(cloud.ConsoleURLEnv, "")
	rules := &AlertsEntity{Rules: []AlertRuleEntity{
		{Alert: "OrdersBacklog", Expr: "SELECT 1 AS value", Labels: map[string]string{"severity": "warning"}, Annotations: map[string]string{"summary": "s"}, Enabled: true},
		{Alert: "OwnPage", Expr: "SELECT 1 AS value", Labels: map[string]string{"severity": "warning"}, Annotations: map[string]string{alerting.AnnotationRunbookURL: "https://wiki/own"}, Enabled: true},
	}}
	hosted := func() *KCLEntities {
		e := obsEntities(rules)
		e.ControlPlane = &ControlPlaneEntity{Endpoint: cloud.DefaultEndpoint}
		return e
	}
	dir := writeAlertDefaults(t, alertProject())
	writeRunbookProject(t, dir, map[string]string{"forge.yaml": "name: shop\n"})

	got, _, err := resolveShapeAlerts(context.Background(), io.Discard, dir, "prod", hosted())
	if err != nil {
		t.Fatal(err)
	}
	// Neither an unknown reader nor support for bundle assets implies that
	// the console can resolve runbook links. Explicit annotations survive.
	for _, reader := range []*release.BundleReader{nil, {}, {Features: []string{release.BundleFeatureRunbooks}}} {
		fillRunbookURLs(got, runbookConsole(dir, hosted()), "prod", reader)
		for _, a := range got {
			want := ""
			if a.Alert == "OwnPage" {
				want = "https://wiki/own"
			}
			if u := a.Annotations[alerting.AnnotationRunbookURL]; u != want {
				t.Errorf("unsupported console: %s runbook_url = %q, want %q", a.Alert, u, want)
			}
		}
	}
	reader := &release.BundleReader{Features: []string{release.CapabilityServesRunbookView}}
	fillRunbookURLs(got, runbookConsole(dir, hosted()), "prod", reader)
	by := map[string]release.ShapeAlert{}
	for _, a := range got {
		by[a.Alert] = a
	}
	for alert, want := range map[string]string{
		"ServiceErrorRateHigh": "https://app.reliantlabs.io/forge/p/shop/observability/runbooks?alert=error-rate&env=prod",
		"OrdersBacklog":        "https://app.reliantlabs.io/forge/p/shop/observability/runbooks?alert=OrdersBacklog&env=prod",
		"OwnPage":              "https://wiki/own",
	} {
		if u := by[alert].Annotations[alerting.AnnotationRunbookURL]; u != want {
			t.Errorf("%s runbook_url = %q, want %q", alert, u, want)
		}
	}
	if by["OrdersBacklog"].Annotations["summary"] != "s" || rules.Rules[0].Annotations[alerting.AnnotationRunbookURL] != "" {
		t.Errorf("the declared rule's annotations were lost or mutated: %v / %v", by["OrdersBacklog"].Annotations, rules.Rules[0].Annotations)
	}
	for _, a := range got {
		if a.Annotations[alerting.AnnotationRunbookURL] == "" {
			t.Errorf("%s has no runbook_url", a.Alert)
		}
		if err := alerting.ValidateAnnotations(a.Annotations); err != nil {
			t.Errorf("%s: %v", a.Alert, err)
		}
	}

	// forge.yaml monitoring.console_url is the base the obs verbs link to.
	writeRunbookProject(t, dir, map[string]string{"forge.yaml": "name: shop\nmonitoring:\n  console_url: https://console.example.com/\n"})
	got, _, err = resolveShapeAlerts(context.Background(), io.Discard, dir, "prod", hosted())
	if err != nil {
		t.Fatal(err)
	}
	fillRunbookURLs(got, runbookConsole(dir, hosted()), "prod", reader)
	for _, a := range got {
		if a.Alert == "OrdersBacklog" && a.Annotations[alerting.AnnotationRunbookURL] != "https://console.example.com/forge/p/shop/observability/runbooks?alert=OrdersBacklog&env=prod" {
			t.Errorf("configured console: runbook_url = %q", a.Annotations[alerting.AnnotationRunbookURL])
		}
	}

	got, _, err = resolveShapeAlerts(context.Background(), io.Discard, dir, "dev", obsEntities(rules))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range got {
		if u := a.Annotations[alerting.AnnotationRunbookURL]; u != "" && u != "https://wiki/own" {
			t.Errorf("an env on no control plane linked %s to %s", a.Alert, u)
		}
	}
}

// runbooks/ reaches only a control plane whose layer validator admits it.
func TestWithholdRunbooks(t *testing.T) {
	files := []bundle.ObservabilityFile{
		{Path: release.BundleDashboardsPath + "/a_gen.json"},
		{Path: release.BundleRunbooksIndexPath},
		{Path: "runbooks/alerts/error-rate_gen.md"},
	}
	for name, tc := range map[string]struct {
		reader   *release.BundleReader
		withheld bool
	}{
		"the machine ledger":            {nil, true},
		"a control plane that predates": {&release.BundleReader{Features: []string{release.BundleFeatureServiceCatalog}}, true},
		"a control plane that admits":   {&release.BundleReader{Features: []string{release.BundleFeatureRunbooks}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			out, withheld := withholdRunbooks(files, tc.reader)
			if withheld != tc.withheld {
				t.Fatalf("withheld = %v, want %v", withheld, tc.withheld)
			}
			want := 3
			if tc.withheld {
				want = 1
			}
			if len(out) != want || out[0].Path != files[0].Path {
				t.Errorf("files = %v", out)
			}
		})
	}
}

// The build carries every repo page under runbooks/, and a page that does
// not validate fails it, naming the file; a deploy that builds nothing warns
// and ships the rest.
func TestBundleObservabilityFiles_CarriesRunbooks(t *testing.T) {
	dir := t.TempDir()
	writeRunbookProject(t, dir, map[string]string{
		"docs/runbooks/alerts/error-rate_gen.md": errorRatePage,
		"docs/runbook.md":                        "# Shop runbook\n",
	})
	files, err := bundleObservabilityFiles(dir, bundleBuildInputs{StrictObservability: true, errOut: io.Discard}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range files {
		if strings.HasPrefix(f.Path, release.BundleRunbooksPath+"/") {
			paths = append(paths, f.Path)
		}
	}
	if want := "runbooks/alerts/error-rate_gen.md,runbooks/index.json,runbooks/runbook.md"; strings.Join(paths, ",") != want {
		t.Errorf("runbook files = %v, want %s", paths, want)
	}

	writeRunbookProject(t, dir, map[string]string{"docs/runbooks/alerts/broken.md": "---\nname: alerts/broken\n---\n"})
	if _, err := bundleObservabilityFiles(dir, bundleBuildInputs{StrictObservability: true, errOut: io.Discard}, nil); err == nil ||
		!strings.Contains(err.Error(), "docs/runbooks/alerts/broken.md") {
		t.Fatalf("a strict build with an invalid page: err = %v, want one naming the file", err)
	}
	var warn bytes.Buffer
	files, err = bundleObservabilityFiles(dir, bundleBuildInputs{errOut: &warn}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasPrefix(f.Path, release.BundleRunbooksPath+"/") {
			t.Errorf("a non-strict write shipped %s from an invalid set", f.Path)
		}
	}
	if !strings.Contains(warn.String(), "docs/runbooks/alerts/broken.md") {
		t.Errorf("warning = %q", warn.String())
	}
}

func TestBundleObservabilityFiles_InvalidDashboardKeepsRunbooks(t *testing.T) {
	dir := t.TempDir()
	writeRunbookProject(t, dir, map[string]string{
		"docs/runbooks/alerts/error-rate_gen.md":      errorRatePage,
		"deploy/observability/dashboards/broken.json": "{not json}",
	})
	var warn bytes.Buffer
	files, err := bundleObservabilityFiles(dir, bundleBuildInputs{errOut: &warn}, nil)
	if err != nil {
		t.Fatal(err)
	}
	paths := make(map[string]bool)
	for _, f := range files {
		paths[f.Path] = true
		if strings.HasPrefix(f.Path, release.BundleDashboardsPath+"/") {
			t.Errorf("invalid dashboard set shipped %s", f.Path)
		}
	}
	if !paths[release.BundleRunbooksIndexPath] || !paths["runbooks/alerts/error-rate_gen.md"] {
		t.Errorf("valid runbooks were omitted: %v", paths)
	}
	if !strings.Contains(warn.String(), "no dashboards") || !strings.Contains(warn.String(), "broken.json") {
		t.Errorf("warning = %q", warn.String())
	}
	if _, err := bundleObservabilityFiles(dir, bundleBuildInputs{StrictObservability: true, errOut: io.Discard}, nil); err == nil {
		t.Error("strict build accepted an invalid dashboard")
	}
}

// `forge obs issue` lists the pages bound to the issue's ID or fingerprint,
// or to its service, in text and JSON.
func TestObsIssueShowsBoundRunbooks(t *testing.T) {
	noSuspects(t)
	dir := t.TempDir()
	writeRunbookProject(t, dir, map[string]string{
		"docs/runbooks/services/orders.md": ordersPage,
		"docs/runbooks/issues/boom.md":     "---\nname: issues/boom\ndescription: The boom.\nbinds:\n  issues: [" + issueFP + "]\n---\n",
		"docs/runbooks/alerts/x.md":        errorRatePage,
	})
	var seen []runbook.Query
	resolver := func(_ context.Context, errOut io.Writer, q runbook.Query) []obsRunbookDoc {
		seen = append(seen, q)
		return resolveRunbooksIn(dir, errOut, q)
	}
	run := func(args ...string) string {
		t.Helper()
		old := obsDepsOverride
		t.Cleanup(func() { obsDepsOverride = old })
		fc := discussedIssueCaller()
		obsDepsOverride = &obsDeps{
			Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return issuesCloudFacts(), nil },
			Cloud: func(_ context.Context, env string) (obsbackend.Cloud, error) {
				return obsbackend.Cloud{Env: env, EnvID: "env-prod", OrgID: "org-1", Caller: fc}, nil
			},
			Now:      func() time.Time { return obsNow },
			Release:  cloudLiveRelease,
			Runbooks: resolver,
		}
		var out bytes.Buffer
		cmd := newTestRootCmd(t)
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(append([]string{"obs"}, args...))
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
		return out.String()
	}

	var doc struct {
		Runbooks []map[string]any `json:"runbooks"`
	}
	if err := json.Unmarshal([]byte(run("issue", "ISS-7f3a", "prod", "--json", "--events", "0")), &doc); err != nil {
		t.Fatal(err)
	}
	if len(seen) == 0 || seen[0] != (runbook.Query{Issue: "ISS-7f3a", Service: "api", Env: "prod"}) {
		t.Errorf("queries = %+v", seen)
	}
	got := map[string]string{}
	for _, r := range doc.Runbooks {
		for _, k := range []string{"name", "description", "store", "path", "on"} {
			if _, ok := r[k]; !ok {
				t.Errorf("runbook entry lacks %q: %v", k, r)
			}
		}
		got[r["name"].(string)] = strings.Join(toStrings(r["on"]), ",") + " " + r["path"].(string)
	}
	want := map[string]string{
		"services/orders": "service docs/runbooks/services/orders.md",
		"issues/boom":     "issue docs/runbooks/issues/boom.md",
	}
	if len(got) != len(want) || got["services/orders"] != want["services/orders"] || got["issues/boom"] != want["issues/boom"] {
		t.Errorf("runbooks = %v, want %v", got, want)
	}

	text := run("issue", "ISS-7f3a", "prod", "--events", "0")
	if !strings.Contains(text, "\nrunbooks:\n") || !strings.Contains(text, "  issues/boom  docs/runbooks/issues/boom.md\n    The boom.") || !strings.Contains(text, "services/orders  docs/runbooks/services/orders.md\n    The orders service.") {
		t.Errorf("text lacks the runbooks section:\n%s", text)
	}
}

// `forge obs alerts check` resolves each rule's pages by its rule ID: every
// rule's in JSON, the firing ones' in text.
func TestObsAlertsCheckShowsBoundRunbooks(t *testing.T) {
	dir := t.TempDir()
	writeRunbookProject(t, dir, map[string]string{"docs/runbooks/alerts/error-rate_gen.md": errorRatePage})
	old := obsAlertsRunbooks
	t.Cleanup(func() { obsAlertsRunbooks = old })
	obsAlertsRunbooks = func() runbookResolver {
		return func(_ context.Context, errOut io.Writer, q runbook.Query) []obsRunbookDoc {
			return resolveRunbooksIn(dir, errOut, q)
		}
	}

	var seen []string
	var out bytes.Buffer
	_ = runObsAlertsCheck(context.Background(), &out, io.Discard, obsAlertsCheckOpts{env: "dev", maxRows: 200}, fakeLoader(checkAlerts()), fakeRunner(t, &seen))
	if !strings.Contains(out.String(), "FIRING x2") || !strings.Contains(out.String(), "    runbook alerts/error-rate  docs/runbooks/alerts/error-rate_gen.md\n") {
		t.Errorf("text lacks the firing rule's runbook:\n%s", out.String())
	}

	out.Reset()
	_ = runObsAlertsCheck(context.Background(), &out, io.Discard, obsAlertsCheckOpts{env: "dev", maxRows: 200, asJSON: true}, fakeLoader(checkAlerts()), fakeRunner(t, &seen))
	var res struct {
		Rules []struct {
			Alert    string          `json:"alert"`
			ID       string          `json:"id"`
			Runbooks []obsRunbookDoc `json:"runbooks"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, r := range res.Rules {
		switch r.Alert {
		case "ServiceErrorRateHigh":
			if r.ID != "error-rate" || len(r.Runbooks) != 1 || r.Runbooks[0].Name != "alerts/error-rate" || r.Runbooks[0].Store != runbook.StoreRepo || strings.Join(r.Runbooks[0].On, ",") != "alert" {
				t.Errorf("ServiceErrorRateHigh = %+v", r)
			}
		default:
			if r.Runbooks == nil || len(r.Runbooks) != 0 {
				t.Errorf("%s runbooks = %#v, want an empty list", r.Alert, r.Runbooks)
			}
		}
	}
}
