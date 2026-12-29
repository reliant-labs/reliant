package obsbuiltin

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/dashspec"
	"github.com/reliant-labs/forge/pkg/obsquery"
)

func TestRayDashboardGolden(t *testing.T) {
	d := Ray(Input{Project: "shop"})
	b := marshal(t, d)
	golden(t, d.ID+".json", b)
	if _, err := dashspec.ParseDashboard(d.ID+".json", b); err != nil {
		t.Errorf("%s does not validate as a spec dashboard:\n%v", d.ID, err)
	}
	if !IsRayDashboard(d.ID) || IsDashboard(d.ID) || IsAIDashboard(d.ID) || IsCardDashboard(d.ID) {
		t.Errorf("%s: IsRayDashboard %v, IsDashboard %v, IsAIDashboard %v, IsCardDashboard %v",
			d.ID, IsRayDashboard(d.ID), IsDashboard(d.ID), IsAIDashboard(d.ID), IsCardDashboard(d.ID))
	}
	if d.Scope != dashspec.ScopePlatform || len(d.Filters) != 0 || len(d.FilterParams) != 0 {
		t.Errorf("the Ray dashboard reads platform telemetry: scope %q, filters %v, filter params %v; want platform and none", d.Scope, d.Filters, d.FilterParams)
	}
}

// Every Ray statement passes the alert-rule guard, compiles against the
// console's binding, uses only the range and step (platform telemetry has no
// environment, so it reads none), and reads only the metrics tables.
func TestEveryRayStatementIsAGuardedMetricsRead(t *testing.T) {
	bound := map[string]bool{dashspec.SQLParamFrom: true, dashspec.SQLParamTo: true, dashspec.SQLParamStep: true}
	end := time.Date(2026, 3, 16, 12, 0, 0, 0, time.UTC)
	sc := obsquery.Scope{Database: "t_org_a", Start: end.Add(-6 * time.Hour), End: end, EnvRestricted: true, EnvIDs: []string{"e1"}}
	d := Ray(Input{Project: "shop"})
	if len(d.Panels) == 0 {
		t.Fatal("the Ray dashboard has no panels")
	}
	sections := map[string]bool{}
	for _, s := range d.Sections {
		sections[s.ID] = true
	}
	for _, p := range d.Panels {
		name := d.ID + "/" + p.ID
		if p.Kind != dashspec.KindSQL {
			t.Errorf("%s: kind %s, want sql", name, p.Kind)
		}
		if !sections[p.Section] {
			t.Errorf("%s: section %q is not one of the dashboard's", name, p.Section)
		}
		if err := dashspec.CheckSQL(p.SQL); err != nil {
			t.Errorf("%s: refused by the SQL guard: %v", name, err)
		}
		if _, err := (obsquery.SQLPanel{Scope: sc, SQL: p.SQL, StepSeconds: 600}).Compile(); err != nil {
			t.Errorf("%s: does not compile: %v", name, err)
		}
		for _, m := range param.FindAllStringSubmatch(p.SQL, -1) {
			if !bound[m[1]] {
				t.Errorf("%s: uses {%s}; a platform dashboard reads only the range and step", name, m[1])
			}
		}
		for _, table := range []string{"otel_traces", "otel_logs", "product_events"} {
			if strings.Contains(p.SQL, table) {
				t.Errorf("%s: reads %s; the Ray dashboard reads metrics only", name, table)
			}
		}
		if !strings.Contains(p.SQL, "FROM otel_metrics_") {
			t.Errorf("%s: reads no otel_metrics_* table", name)
		}
	}
}

// RayMetrics is every name the panels read, each from its own table; the
// k3d e2e (internal/cli ml_ray_metrics_k3d_e2e_test.go) checks RayMetrics
// against a live scrape through the pinned collector.
func TestRayMetricsAreTheDashboards(t *testing.T) {
	d := Ray(Input{Project: "shop"})
	var all strings.Builder
	for _, p := range d.Panels {
		all.WriteString(p.SQL)
	}
	listed := map[string]RayMetric{}
	for _, m := range RayMetrics() {
		listed[m.Name] = m
		if !strings.Contains(all.String(), "'"+m.Name+"'") {
			t.Errorf("RayMetrics lists %s, which no panel reads", m.Name)
		}
	}
	for _, p := range d.Panels {
		for _, n := range rayNameRE.FindAllStringSubmatch(p.SQL, -1) {
			m, ok := listed[n[1]]
			if !ok {
				t.Errorf("%s reads %s, which RayMetrics does not list", p.ID, n[1])
				continue
			}
			if !strings.Contains(p.SQL, "FROM otel_metrics_"+m.Table) {
				t.Errorf("%s reads %s, a %s, but not from otel_metrics_%s", p.ID, m.Name, m.Table, m.Table)
			}
		}
	}
}

var rayNameRE = regexp.MustCompile(`'((?:ray|kuberay)_[a-z_]+)'`)

func TestIsRayTelemetry(t *testing.T) {
	for svc, want := range map[string]bool{"ray": true, "kuberay": true, "postgres": false, "": false, "ray-head": false} {
		if got := IsRayTelemetry(svc); got != want {
			t.Errorf("IsRayTelemetry(%q) = %v, want %v", svc, got, want)
		}
	}
}
