package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/release"
)

// renderUptime renders a hosted env with the given `uptime = ...` expression
// ("" for none) through the seam `forge env shape` uses.
func renderUptime(t *testing.T, decl string) *KCLEntities {
	t.Helper()
	if testing.Short() {
		t.Skip("-short: renders KCL; runs in task test")
	}
	dir := t.TempDir()
	if decl != "" {
		decl = "uptime = " + decl
	}
	files := map[string]string{
		"kcl.mod": "[package]\nname = \"uptime\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n",
		"main.k": `import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    observability = forge.Observability {}
    workloads = [fw.Workload {
        name = "api"
        image = "ghcr.io/acme/api"
        ports = [fw.Port {name = "http", port = 8080, expose = True}]
        runtime = forge.OnHosted {}
    }]
    frontends = [forge.Frontend {
        name = "site"
        image = "ghcr.io/acme/site"
        path = "site"
        type = "vite"
        public_dir = "dist"
        runtime = forge.OnHosted {}
    }]
    ` + decl + `
})
`,
	}
	for f, c := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	kclplugin.Register()
	out, err := kclrender.Run(dir, dir, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	e, err := parseKCLEntities(out)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return e
}

func uptimeNames(checks []release.ShapeUptimeCheck) string {
	var n []string
	for _, c := range checks {
		n = append(n, c.Name)
	}
	return strings.Join(n, ",")
}

// KCL -> render contract -> shape field -> Shape.Validate, for the checks forge
// derives with no declaration and for the ones the author adds.
func TestUptimeChecksReachTheShape(t *testing.T) {
	e := renderUptime(t, "")
	got := shapeUptimeChecksOf(e)
	if uptimeNames(got) != "api,site" {
		t.Fatalf("a hosted env with an exposed workload and a frontend derived %q, want api,site", uptimeNames(got))
	}
	for _, c := range got {
		if c.Source != release.UptimeSourceDefault || c.Target != c.Name || c.Method != "GET" || c.IntervalSeconds != 60 || c.TimeoutSeconds != 10 {
			t.Errorf("derived check = %+v", c)
		}
		// An API that serves nothing at `/` answers 404 and is up; a
		// frontend that does is down. Neither is up on a 5xx.
		if workload := c.Name == "api"; c.StatusOK(404) != workload || c.StatusOK(401) != workload {
			t.Errorf("derived check %s: 404 up = %v, 401 up = %v, want both %v", c.Name, c.StatusOK(404), c.StatusOK(401), workload)
		}
		if !c.StatusOK(200) || !c.StatusOK(302) || c.StatusOK(502) || c.StatusOK(503) {
			t.Errorf("derived check %s: want 200 and 302 up, 502 and 503 down: %+v", c.Name, c)
		}
	}
	if err := (release.Shape{Kind: release.EnvPersistent, UptimeChecks: got}).Canonical().Validate(); err != nil {
		t.Errorf("checks KCL rendered must satisfy the shape's validation: %v", err)
	}

	e = renderUptime(t, `forge.Uptime {
        skip = ["site"]
        checks = [forge.UptimeCheck {name = "shop", url = "https://shop.example.com/healthz", expect_body = "ok"}]
    }`)
	got = shapeUptimeChecksOf(e)
	if uptimeNames(got) != "api,shop" {
		t.Fatalf("skip + declared = %q, want api,shop", uptimeNames(got))
	}
	if shop := got[1]; shop.Source != release.UptimeSourceUser || shop.URL != "https://shop.example.com/healthz" || shop.ExpectBody != "ok" {
		t.Errorf("declared check = %+v", shop)
	}

	if shapeUptimeChecksOf(renderUptime(t, "forge.Uptime {defaults = False}")) != nil {
		t.Error("defaults = False still recorded checks")
	}
}

// The checks an env has decide whether its uptime alerts exist, and which
// checks they read: a check the env opted out of can never alert.
func TestUptimeChecksArmTheAlertDefaults(t *testing.T) {
	dir := writeAlertDefaults(t, alertProject())
	rules := func(e *KCLEntities) map[string]release.ShapeAlert {
		t.Helper()
		got, _, err := resolveShapeAlerts(context.Background(), io.Discard, dir, "prod", e)
		if err != nil {
			t.Fatal(err)
		}
		by := map[string]release.ShapeAlert{}
		for _, a := range got {
			by[a.Alert] = a
		}
		return by
	}

	e := renderUptime(t, "")
	by := rules(e)
	for _, name := range []string{"UptimeCheckFailing", "UptimeCheckDown", "CertificateExpiring", "CertificateExpiringSoon"} {
		a, ok := by[name]
		if !ok {
			t.Errorf("%s missing for an env with checks", name)
			continue
		}
		if a.Source != release.AlertSourceDefault || !strings.Contains(a.Expr, "['api', 'site']") {
			t.Errorf("%s = source %q, expr scoped wrong:\n%s", name, a.Source, a.Expr)
		}
	}

	if by := rules(renderUptime(t, "forge.Uptime {defaults = False}")); by["UptimeCheckFailing"].Alert != "" || by["CertificateExpiring"].Alert != "" {
		t.Error("an env with no uptime checks still carries uptime alerts")
	}
	if by := rules(renderUptime(t, `forge.Uptime {skip = ["site"]}`)); !strings.Contains(by["UptimeCheckFailing"].Expr, "['api']") || strings.Contains(by["UptimeCheckFailing"].Expr, "'site'") {
		t.Errorf("a skipped check is still read by the alert:\n%s", by["UptimeCheckFailing"].Expr)
	}

	// default_alerts = False: the check stays in the shape (probed, drawn,
	// on a status page) and out of every uptime alert. A derived check is
	// kept out by declaring it under its own name.
	e = renderUptime(t, `forge.Uptime {checks = [
        forge.UptimeCheck {name = "site", target = "site", default_alerts = False}
        forge.UptimeCheck {name = "canary", url = "https://canary.example.com/", default_alerts = False}
    ]}`)
	checks := shapeUptimeChecksOf(e)
	if uptimeNames(checks) != "api,canary,site" {
		t.Fatalf("checks = %q, want api,canary,site", uptimeNames(checks))
	}
	for _, c := range checks {
		if c.AlertsArmed() != (c.Name == "api") {
			t.Errorf("check %s: AlertsArmed = %v (default_alerts %v)", c.Name, c.AlertsArmed(), c.DefaultAlerts)
		}
	}
	if err := (release.Shape{Kind: release.EnvPersistent, UptimeChecks: checks}).Canonical().Validate(); err != nil {
		t.Errorf("checks kept out of the alerts must satisfy the shape's validation: %v", err)
	}
	by = rules(e)
	for _, name := range []string{"UptimeCheckFailing", "UptimeCheckDown", "CertificateExpiring", "CertificateExpiringSoon"} {
		if expr := by[name].Expr; !strings.Contains(expr, "['api']") || strings.Contains(expr, "'site'") || strings.Contains(expr, "'canary'") {
			t.Errorf("%s reads a check declared with default_alerts = False:\n%s", name, expr)
		}
	}
	quiet := renderUptime(t, `forge.Uptime {defaults = False, checks = [forge.UptimeCheck {name = "canary", url = "https://canary.example.com/", default_alerts = False}]}`)
	if by := rules(quiet); by["UptimeCheckFailing"].Alert != "" || by["CertificateExpiring"].Alert != "" {
		t.Error("an env whose every check has default_alerts = False still carries uptime alerts")
	}
	if len(shapeUptimeChecksOf(quiet)) != 1 {
		t.Error("a check with default_alerts = False left the shape")
	}
}

// An env tuned with v1.50.0's min_grouped_checks still renders, and is told the
// param does nothing.
func TestMinGroupedChecksWarnsAtRender(t *testing.T) {
	dir := writeAlertDefaults(t, alertProject())
	resolve := func(params map[string]float64) (string, map[string]string) {
		t.Helper()
		e := &KCLEntities{
			UptimeChecks:  []release.ShapeUptimeCheck{{Name: "route-a", URL: "https://api.example.com/v1", Backend: "app/api:8080"}},
			Observability: &ObservabilityEntity{Enabled: true, Alerts: &AlertsEntity{Defaults: map[string]AlertDefaultEntity{"uptime-check-failing": {Enabled: true, Params: params}}}},
		}
		var warn strings.Builder
		got, _, err := resolveShapeAlerts(context.Background(), &warn, dir, "prod", e)
		if err != nil {
			t.Fatal(err)
		}
		exprs := map[string]string{}
		for _, a := range got {
			exprs[a.Alert] = a.Expr
		}
		return warn.String(), exprs
	}
	quiet, plain := resolve(nil)
	if strings.Contains(quiet, "deprecated") {
		t.Errorf("an env that does not set it is warned: %q", quiet)
	}
	for _, v := range []float64{0, 1000} {
		warn, exprs := resolve(map[string]float64{"min_grouped_checks": v})
		if !strings.Contains(warn, "Warning (deprecated): env prod: ") || !strings.Contains(warn, "min_grouped_checks") {
			t.Errorf("min_grouped_checks = %v: warned %q", v, warn)
		}
		if exprs["UptimeCheckDown"] == "" || exprs["UptimeCheckDown"] != plain["UptimeCheckDown"] {
			t.Errorf("min_grouped_checks = %v changed the rule", v)
		}
	}
}

// Only armed checks that record a backend feed the uptime grouping, with the
// host their URL names.
func TestUptimeCheckBackends(t *testing.T) {
	e := &KCLEntities{UptimeChecks: []release.ShapeUptimeCheck{
		{Name: "route-a", URL: "https://api.example.com/v1", Backend: "app/api:8080"},
		{Name: "route-quiet", URL: "https://api.example.com/q", Backend: "app/api:8080", DefaultAlerts: new(bool)},
		{Name: "status", URL: "https://api.example.com/health"},
		{Name: "site", Target: "site"},
	}}
	got := uptimeCheckBackends(e)
	if len(got) != 1 || got["route-a"].Backend != "app/api:8080" || got["route-a"].Host != "api.example.com" {
		t.Errorf("uptimeCheckBackends = %+v, want only route-a with its backend and host", got)
	}
	if uptimeCheckBackends(&KCLEntities{}) != nil {
		t.Error("an env with no route check has backends")
	}
}
