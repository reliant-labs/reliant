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
// session, not another span name. The default read counts every measurement
// and says how many are bots'. --class human leaves the bots out of every p75,
// counts a client of no known type as a person, and keeps the totals row of a
// frontend only bots measured.
func TestVitalsAgainstClickHouse(t *testing.T) {
	testkit.Slow(t, "boots a ClickHouse container and runs the vitals statements against it")
	runner, write := obstest.Start(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	write(t, strings.Join(vitalsSeed(now), ";\n")+";")

	l := obsbackend.Local{Env: "dev", Runner: runner}
	n := obsbackend.Narrow{Range: obsbackend.Range{From: now.Add(-2 * time.Hour), To: now}}
	got, err := obsbackend.Vitals(context.Background(), l, obsbackend.VitalsRequest{Narrow: n, Class: obsquery.VitalsHuman})
	if err != nil {
		t.Fatalf("%v\n%+v", err, got.Statements)
	}
	if len(got.Totals) != 2 || got.Totals[0].Service != "web" || got.Totals[1].Service != "crawled-web" {
		t.Fatalf("totals = %+v, want web, then crawled-web (only bots measured it)", got.Totals)
	}
	tot := got.Totals[0]
	// LCP over / (1000, 2000, 3000, 4000) and /pricing (5000): p75 of the
	// five, ClickHouse's quantile interpolating between 4000 and 5000. The
	// four bots' 20000s are counted apart, not in it.
	if tot.LCP.Samples != 5 || tot.LCP.P75 == nil || *tot.LCP.P75 != 4000 || tot.LCP.Grade != obsquery.VitalNeedsImprovement || tot.LCP.BotSamples != 4 {
		t.Errorf("total lcp = %+v (p75 %v), want the people's 5 samples, p75 4000, 4 bots left out", tot.LCP, deref(tot.LCP.P75))
	}
	if tot.FCP.Samples != 1 || tot.FCP.BotSamples != 0 || tot.FCP.P75 == nil || *tot.FCP.P75 != 1500 {
		t.Errorf("total fcp = %+v, want the CUBOT phone's one measurement, counted as a person", tot.FCP)
	}
	if c := got.Totals[1]; c.LCP.Samples != 0 || c.LCP.P75 != nil || c.LCP.BotSamples != 1 {
		t.Errorf("crawled-web = %+v, want no people's sample, no p75, 1 bot sample", c.LCP)
	}
	if tot.INP.Samples != 0 || tot.INP.P75 != nil {
		t.Errorf("no INP was measured: %+v", tot.INP)
	}
	if tot.CLS.Samples != 1 || tot.CLS.P75 == nil || *tot.CLS.P75 != 0.3 || tot.CLS.Grade != obsquery.VitalPoor {
		t.Errorf("total cls = %+v", tot.CLS)
	}
	if len(got.Rows) != 2 || got.Rows[0].Key != "/" || got.Rows[1].Key != "/pricing" {
		t.Fatalf("rows = %+v, want / (busiest) then /pricing, and no row for a route only bots loaded", got.Rows)
	}
	if r := got.Rows[0]; r.LCP.Samples != 4 || *r.LCP.P75 != 3250 || r.CLS.Samples != 1 || r.LCP.BotSamples != 3 {
		t.Errorf("/ = %+v (lcp p75 %v)", r, deref(r.LCP.P75))
	}
	if r := got.Rows[1]; r.LCP.Samples != 1 || *r.LCP.P75 != 5000 || r.LCP.Grade != obsquery.VitalPoor {
		t.Errorf("/pricing = %+v", r)
	}

	rel, err := obsbackend.Vitals(context.Background(), l, obsbackend.VitalsRequest{Narrow: n, By: obsquery.VitalsByRelease, Class: obsquery.VitalsHuman})
	if err != nil {
		t.Fatal(err)
	}
	if len(rel.Rows) != 2 || rel.Rows[0].Key != "v2" || rel.Rows[1].Key != "v1" {
		t.Errorf("by release = %+v, want v2 (newest) then v1, not v3 (only bots measured it)", rel.Rows)
	}

	// The default: every measurement, so the routes, the release and the
	// frontend only bots loaded are there too.
	keys := func(rows []obsquery.VitalsRow) string {
		var out []string
		for _, r := range rows {
			out = append(out, r.Service+" "+r.Key)
		}
		return strings.Join(out, ", ")
	}
	all, err := obsbackend.Vitals(context.Background(), l, obsbackend.VitalsRequest{Narrow: n})
	if err != nil {
		t.Fatal(err)
	}
	if tot := all.Totals[0]; tot.LCP.Samples != 9 || tot.LCP.BotSamples != 4 || *tot.LCP.P75 != 20000 {
		t.Errorf("default lcp = %+v (p75 %v), want 9 samples, 4 of them bots', p75 20000", tot.LCP, deref(tot.LCP.P75))
	}
	if c := all.Totals[1]; c.Service != "crawled-web" || c.LCP.Samples != 1 || c.LCP.BotSamples != 1 || c.LCP.P75 == nil || *c.LCP.P75 != 9000 {
		t.Errorf("default crawled-web = %+v (p75 %v), want the bot's one measurement counted", c.LCP, deref(c.LCP.P75))
	}
	if got, want := keys(all.Rows), "web /, crawled-web /, web /bots-only, web /pricing"; got != want {
		t.Errorf("default rows = %s, want %s", got, want)
	}
	allRel, err := obsbackend.Vitals(context.Background(), l, obsbackend.VitalsRequest{Narrow: n, By: obsquery.VitalsByRelease})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := keys(allRel.Rows), "web v3, crawled-web v1, web v2, web v1"; got != want {
		t.Errorf("default by release = %s, want %s", got, want)
	}
	bots, err := obsbackend.Vitals(context.Background(), l, obsbackend.VitalsRequest{Narrow: n, Class: obsquery.VitalsBot})
	if err != nil {
		t.Fatal(err)
	}
	if len(bots.Rows) != 3 || bots.Rows[0].Service != "web" || bots.Rows[0].Key != "/" || bots.Rows[0].LCP.Samples != 3 {
		t.Errorf("--class bot rows = %+v, want web / (3 bots) first, then crawled-web / and web /bots-only", bots.Rows)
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
	vitalAs := func(minutesAgo int, version, page, metric, value, client string) string {
		return span(minutesAgo, "web", "dev", version, rum+client, "webvitals", fmt.Sprintf("'%s','%s','location.href','https://shop.example%s'", metric, value, page))
	}
	vital := func(minutesAgo int, version, page, metric, value string) string {
		return vitalAs(minutesAgo, version, page, metric, value, "")
	}
	// The clients Reliant Cloud's ingest types from the User-Agent.
	const (
		desktop    = ",'reliant.device.type','desktop','user_agent.original','Mozilla/5.0 (X11; Linux x86_64) Chrome/120.0'"
		untyped    = ",'reliant.device.type',''"
		bot        = ",'reliant.device.type','bot','user_agent.original','Mozilla/5.0 (compatible; ExaSearchBot)'"
		headless   = ",'reliant.device.type','desktop','user_agent.original','Mozilla/5.0 (X11; Linux x86_64) HeadlessChrome/120.0'"
		bytespider = ",'reliant.device.type','mobile','user_agent.original','Mozilla/5.0 (Linux; Android 5.0) Mobile Safari/537.36 (compatible; Bytespider)'"
		// A person on a phone whose brand ends in "bot".
		cubot = ",'reliant.device.type','mobile','user_agent.original','Mozilla/5.0 (Linux; Android 13; CUBOT X70) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36'"
	)
	return []string{
		vital(90, "v1", "/", "lcp", "1000"),
		vital(80, "v1", "/?utm=x", "lcp", "2000"),
		vitalAs(30, "v2", "/", "lcp", "3000", desktop),
		vitalAs(20, "v2", "/", "lcp", "4000", untyped),
		vital(10, "v2", "/pricing", "lcp", "5000"),
		vital(10, "v2", "/", "cls", "0.3"),
		vitalAs(10, "v2", "/", "fcp", "1500", cubot),
		// Bots: typed one by the ingest, or mislabelled a desktop (a headless
		// browser) or a mobile (Bytespider, before the ingest knew it); a route
		// and a release only bots loaded; a frontend only a bot measured.
		vitalAs(15, "v2", "/", "lcp", "20000", bot),
		vitalAs(15, "v2", "/", "lcp", "20000", headless),
		vitalAs(15, "v2", "/", "lcp", "20000", bytespider),
		vitalAs(5, "v3", "/bots-only", "lcp", "20000", bot),
		span(10, "crawled-web", "dev", "v1", rum+bot, "webvitals", "'lcp','9000','location.href','https://crawled.example/'"),
		// Not counted: another env, a span with no RUM session, another span
		// name, and a measurement outside the range.
		span(10, "web", "prod", "v2", rum, "webvitals", "'lcp','9000','location.href','https://shop.example/'"),
		span(10, "web", "dev", "v2", "", "webvitals", "'lcp','9000','location.href','https://shop.example/'"),
		span(10, "web", "dev", "v2", rum, "documentLoad", "'lcp','9000','location.href','https://shop.example/'"),
		span(180, "web", "dev", "v2", rum, "webvitals", "'lcp','9000','location.href','https://shop.example/'"),
	}
}
