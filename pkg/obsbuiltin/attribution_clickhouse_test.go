package obsbuiltin

import (
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

// Excluding either a declared ID or a marker-matched user removes their
// sign-up, not their visitor-day, from both custom and dashboard reads.
func TestAttributionCTEsForExclusionsOnAPopulation(t *testing.T) {
	seed := `
INSERT INTO forge_obsbuiltin_attribution_activity.product_events
    (Timestamp, EnvId, UserId, EventName, Props, Client, DayVisitor) VALUES
    ('2026-03-10 09:00:00', 'e1', '', 'page_viewed', {'route': '/', 'utm_campaign': 'launch'}, 'web', 'h1'),
    ('2026-03-10 09:05:00', 'e1', 'customer', 'auth_signed_up', {}, 'backend', 'h1'),
    ('2026-03-10 10:00:00', 'e1', '', 'page_viewed', {'route': '/', 'utm_campaign': 'launch'}, 'web', 'h2'),
    ('2026-03-10 10:05:00', 'e1', 'staff', 'auth_signed_up', {}, 'backend', 'h2'),
    ('2026-03-10 11:00:00', 'e1', '', 'page_viewed', {'route': '/', 'utm_campaign': 'launch'}, 'web', 'h3'),
    ('2026-03-10 11:05:00', 'e1', 'tester', 'auth_signed_up', {}, 'backend', 'h3'),
    ('2026-03-11 11:00:00', 'e1', 'tester', 'internal_user', {}, 'backend', '');`
	ch := newClickHouse(t, "forge_obsbuiltin_attribution_activity", seed)
	end := time.Date(2026, 3, 16, 12, 0, 0, 0, time.UTC)
	start := end.Add(-30 * 24 * time.Hour)
	for _, tc := range []struct {
		activity obsquery.Activity
		count    string
	}{
		{obsquery.Activity{}, "3"},
		{obsquery.Activity{ExcludeUserIDs: []string{"staff"}}, "2"},
		{obsquery.Activity{ExcludeUsersWith: []string{"internal_user"}}, "2"},
		{obsquery.Activity{ExcludeUserIDs: []string{"staff"}, ExcludeUsersWith: []string{"internal_user"}}, "1"},
	} {
		in := Input{Activity: tc.activity}
		got := ch.run(AttributionCTEsFor(in)+campaignResults, start, end, "e1")
		if want := "launch\t3\t" + tc.count; got != want {
			t.Errorf("activity %+v: campaign results = %q, want %q", tc.activity, got, want)
		}
		dashboardCount := ch.run(panel(t, Acquisition(in), "signups").SQL, start, end, "e1")
		if dashboardCount != tc.count {
			t.Errorf("activity %+v: Acquisition signups = %q, want %q", tc.activity, dashboardCount, tc.count)
		}
	}
}

// A read composed on AttributionCTEs over the population: the newsletter's
// "spring" visitor-day (h2) signed nobody up; no other visit carried a
// campaign. With a campaign on h3's paid click, u5's sign-up is credited to
// it, as the dashboard credits it.
func TestAttributionCTEsOnAPopulation(t *testing.T) {
	seed := populationSeed + `
INSERT INTO forge_obsbuiltin_attribution.product_events
    (Timestamp, ServiceName, EnvId, UserId, EventName, Props, Client, DayVisitor, Country, DeviceType, Browser, OS, Privacy) VALUES
    ('2026-03-10 09:00:00', 'shop-web', 'e1', '', 'page_viewed', {'route': '/', 'utm_source': 'linkedin', 'utm_medium': 'social', 'utm_campaign': 'launch', 'utm_content': 'step-1'}, 'web', 'hl1', 'US', 'desktop', 'Chrome', 'macOS', ''),
    ('2026-03-10 09:05:00', 'api', 'e1', 'ul1', 'auth_signed_up', {'method': 'password'}, 'backend', 'hl1', '', '', '', '', ''),
    ('2026-03-11 09:00:00', 'shop-web', 'e1', '', 'page_viewed', {'route': '/', 'utm_source': 'linkedin', 'utm_medium': 'social', 'utm_campaign': 'launch'}, 'web', 'hl2', 'US', 'desktop', 'Chrome', 'macOS', '');
`
	ch := newClickHouse(t, "forge_obsbuiltin_attribution", strings.ReplaceAll(seed, "forge_obsbuiltin_population.", "forge_obsbuiltin_attribution."))
	end := time.Date(2026, 3, 16, 12, 0, 0, 0, time.UTC)
	got := ch.run(AttributionCTEs(fullInput().Analytics.Channels)+campaignResults, end.Add(-30*24*time.Hour), end, "e1")
	if want := "launch\t2\t1\nspring\t1\t0"; got != want {
		t.Errorf("campaign results =\n%s\nwant\n%s", got, want)
	}
}
