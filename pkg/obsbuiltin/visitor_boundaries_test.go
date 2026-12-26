package obsbuiltin

import (
	"strings"
	"testing"
	"time"
)

func TestVisitorMappingEvidenceWindow(t *testing.T) {
	// Comparison evidence must not change the mapping used by the trend.
	evidence := vmapCTE("Timestamp >= " + prevFrom + " AND Timestamp < " + to)
	for _, prev := range []bool{false, true} {
		if !strings.Contains(trafficChain(prev, nil), evidence) {
			t.Fatalf("prev=%v: different visitor mapping evidence", prev)
		}
	}
	if !strings.Contains(evidence, "if(d = '' OR") || strings.Contains(evidence, "toDate(min(Timestamp))") {
		t.Fatal("unknown salt days must not merge based on event time")
	}
}

func TestRawAttributionContract(t *testing.T) {
	for _, clause := range []string{AttributionCTEs(nil), AttributionCTEsFor(Input{})} {
		if !strings.Contains(clause, "DayVisitor AS dh, DayVisitor AS vh") {
			t.Fatal("legacy attribution must preserve every raw DayVisitor hash")
		}
	}
	if !strings.Contains(BrowserAttributionCTEs(nil), "visitor_first AS (") {
		t.Fatal("browser attribution lacks cross-environment first touch")
	}
}

func TestVisitorDayAndCrossAppFirstTouch(t *testing.T) {
	// Both midnight hashes carry yesterday's event date. The second batch was
	// ingested after midnight: without stored salt-day metadata they must stay
	// separate. The shared hash also visits two apps with different channels.
	const seed = `INSERT INTO forge_obsbuiltin_boundaries.product_events
 (Timestamp, EnvId, EventName, Props, Client, VisitorId, DayVisitor, DeviceType, Browser, OS) VALUES
 ('2026-03-16 23:58:00', 'e1', 'page_viewed', {}, 'web', 'v', 'yesterday', 'desktop', 'Chrome', 'Linux'),
 ('2026-03-16 23:59:00', 'e1', 'page_viewed', {}, 'web', 'v', 'midnight-batch', 'desktop', 'Chrome', 'Linux'),
 ('2026-03-16 10:00:00', 'e1', 'page_viewed', {'referrer_host':'google.com'}, 'web', 'shared', 'shared', 'desktop', 'Chrome', 'Linux'),
 ('2026-03-16 11:00:00', 'e2', 'page_viewed', {}, 'web', 'shared', 'shared', 'desktop', 'Chrome', 'Linux');`
	ch := newClickHouse(t, "forge_obsbuiltin_boundaries", seed)
	start := time.Date(2026, 3, 16, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	clause := BrowserAttributionCTEs(nil)
	if got := ch.run(clause+` SELECT channel, count() FROM visitor_first GROUP BY channel ORDER BY channel`, start, end, "e1", "e2"); got != "Direct\t2\nOrganic search\t1" {
		t.Fatalf("cross-app first touches = %q", got)
	}
	if got := ch.run(AttributionCTEs(nil)+` SELECT h, count() FROM first GROUP BY h ORDER BY h`, start, end, "e1", "e2"); got != "midnight-batch\t1\nshared\t2\nyesterday\t1" {
		t.Fatalf("raw-hash attribution = %q", got)
	}
}

func TestTrafficSameDayComparisonLinkEvidence(t *testing.T) {
	const seed = `INSERT INTO forge_obsbuiltin_comparison.product_events
 (Timestamp, EnvId, EventName, Client, VisitorId, DayVisitor, DeviceType, Browser, OS) VALUES
 ('2026-03-16 09:00:00', 'e1', 'page_viewed', 'web', 'other', 'a', 'desktop', 'Chrome', 'Linux'),
 ('2026-03-16 10:10:00', 'e1', 'page_viewed', 'web', 'v', 'a', 'desktop', 'Chrome', 'Linux'),
 ('2026-03-16 10:20:00', 'e1', 'page_viewed', 'web', 'v', 'b', 'desktop', 'Chrome', 'Linux');`
	ch := newClickHouse(t, "forge_obsbuiltin_comparison", seed)
	start := time.Date(2026, 3, 16, 10, 0, 0, 0, time.UTC)
	p := panel(t, Traffic(Input{Web: true}), TrafficVisitorsPanel)
	if got := ch.filtered(p.SQL, start, start.Add(time.Hour), nil, 3600, "e1"); got != "2\t1" {
		t.Fatalf("headline = %q", got)
	}
	if got := ch.filtered(p.TrendSQL, start, start.Add(time.Hour), nil, 3600, "e1"); got != "2026-03-16 10:00:00\t2" {
		t.Fatalf("trend = %q", got)
	}
}
