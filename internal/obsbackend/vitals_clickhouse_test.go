package obsbackend_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsbackend/obstest"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestVitalsAgainstClickHouse runs the vitals statements on the exporter's
// otel_traces as the browser SDK writes them: one webvitals span per
// measurement, the metric as its attribute, the page as location.href. Only
// this env's browser spans count: not another env's, not a span with no RUM
// session, not another span name.
func TestVitalsAgainstClickHouse(t *testing.T) {
	testkit.Slow(t, "boots a ClickHouse container and runs the vitals statements against it")
	runner, write := obstest.Start(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	write(t, strings.Join(vitalsSeed(now), ";\n")+";")

	l := obsbackend.Local{Env: "dev", Runner: runner}
	n := obsbackend.Narrow{Range: obsbackend.Range{From: now.Add(-2 * time.Hour), To: now}}
	got, err := obsbackend.Vitals(context.Background(), l, obsbackend.VitalsRequest{Narrow: n})
	if err != nil {
		t.Fatalf("%v\n%+v", err, got.Statements)
	}
	if len(got.Totals) != 1 || got.Totals[0].Service != "web" {
		t.Fatalf("totals = %+v, want web alone", got.Totals)
	}
	tot := got.Totals[0]
	// LCP over / (1000, 2000, 3000, 4000) and /pricing (5000): p75 of the
	// five, ClickHouse's quantile interpolating between 4000 and 5000.
	if tot.LCP.Samples != 5 || tot.LCP.P75 == nil || *tot.LCP.P75 != 4000 || tot.LCP.Grade != obsquery.VitalNeedsImprovement {
		t.Errorf("total lcp = %+v (p75 %v)", tot.LCP, deref(tot.LCP.P75))
	}
	if tot.INP.Samples != 0 || tot.INP.P75 != nil {
		t.Errorf("no INP was measured: %+v", tot.INP)
	}
	if tot.CLS.Samples != 1 || tot.CLS.P75 == nil || *tot.CLS.P75 != 0.3 || tot.CLS.Grade != obsquery.VitalPoor {
		t.Errorf("total cls = %+v", tot.CLS)
	}
	if len(got.Rows) != 2 || got.Rows[0].Key != "/" || got.Rows[1].Key != "/pricing" {
		t.Fatalf("rows = %+v, want / (busiest) then /pricing", got.Rows)
	}
	if r := got.Rows[0]; r.LCP.Samples != 4 || *r.LCP.P75 != 3250 || r.CLS.Samples != 1 {
		t.Errorf("/ = %+v (lcp p75 %v)", r, deref(r.LCP.P75))
	}
	if r := got.Rows[1]; r.LCP.Samples != 1 || *r.LCP.P75 != 5000 || r.LCP.Grade != obsquery.VitalPoor {
		t.Errorf("/pricing = %+v", r)
	}

	rel, err := obsbackend.Vitals(context.Background(), l, obsbackend.VitalsRequest{Narrow: n, By: obsquery.VitalsByRelease})
	if err != nil {
		t.Fatal(err)
	}
	if len(rel.Rows) != 2 || rel.Rows[0].Key != "v2" || rel.Rows[1].Key != "v1" {
		t.Errorf("by release = %+v, want v2 (newest) then v1", rel.Rows)
	}

	cut, err := obsbackend.Vitals(context.Background(), l, obsbackend.VitalsRequest{Narrow: n, Limit: 1})
	if err != nil || len(cut.Rows) != 1 || !cut.Truncated {
		t.Errorf("limit 1 = %+v truncated %v (%v), want one row, truncated", cut.Rows, cut.Truncated, err)
	}

	other := n
	other.Services = []string{"admin"}
	none, err := obsbackend.Vitals(context.Background(), l, obsbackend.VitalsRequest{Narrow: other})
	if err != nil || len(none.Totals) != 0 || len(none.Rows) != 0 {
		t.Errorf("--service admin = %+v (%v), want nothing", none, err)
	}
}

func deref(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func vitalsSeed(now time.Time) []string {
	i := 0
	span := func(minutesAgo int, svc, env, version, rum, name, attrs string) string {
		i++
		res := fmt.Sprintf("map('service.name','%s','deployment.environment.name','%s','service.version','%s'%s)", svc, env, version, rum)
		return fmt.Sprintf(`INSERT INTO otel_traces (Timestamp, TraceId, SpanId, SpanName, SpanKind, ServiceName, ResourceAttributes, SpanAttributes, Duration, StatusCode)
SELECT toDateTime64('%s', 9), 't%d', 's%d', '%s', 'Internal', '%s', %s, map(%s), 0, 'Unset'`,
			now.Add(-time.Duration(minutesAgo)*time.Minute).Format("2006-01-02 15:04:05.000000000"), i, i, name, svc, res, attrs)
	}
	rum := ",'rum.sessionId','sess-1'"
	vital := func(minutesAgo int, version, page, metric, value string) string {
		return span(minutesAgo, "web", "dev", version, rum, "webvitals", fmt.Sprintf("'%s','%s','location.href','https://shop.example%s'", metric, value, page))
	}
	return []string{
		vital(90, "v1", "/", "lcp", "1000"),
		vital(80, "v1", "/?utm=x", "lcp", "2000"),
		vital(30, "v2", "/", "lcp", "3000"),
		vital(20, "v2", "/", "lcp", "4000"),
		vital(10, "v2", "/pricing", "lcp", "5000"),
		vital(10, "v2", "/", "cls", "0.3"),
		// Not counted: another env, a span with no RUM session, another span
		// name, and a measurement outside the range.
		span(10, "web", "prod", "v2", rum, "webvitals", "'lcp','9000','location.href','https://shop.example/'"),
		span(10, "web", "dev", "v2", "", "webvitals", "'lcp','9000','location.href','https://shop.example/'"),
		span(10, "web", "dev", "v2", rum, "documentLoad", "'lcp','9000','location.href','https://shop.example/'"),
		span(180, "web", "dev", "v2", rum, "webvitals", "'lcp','9000','location.href','https://shop.example/'"),
	}
}
