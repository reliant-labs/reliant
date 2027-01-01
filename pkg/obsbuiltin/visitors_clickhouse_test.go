package obsbuiltin

import (
	"testing"
	"time"
)

// visitorsSeed is one day of browsers in two environments of one org, e1 (a
// landing page) and e2 (its app):
//
//	a   one browser of the full tier (visitor id va) whose address changed at
//	    noon, so the edge gave it two hashes (salt day unknown: kept separate)
//	b   a signed-in user of e2 (no visitor id) on two addresses, the first
//	    hash seen before sign-in too: one visitor; and its sign-up, a server
//	    row carrying the second hash
//	x   user id u1 of e1: another app's user, never merged with b
//	c   an anonymous cookieless browser on two addresses: two, nothing links them
//	d   one browser on the landing page and on the app: the edge salts per org,
//	    so both carry one hash: one visitor in a read over both
//	s   one visitor id on more hashes than one browser makes (a rid in a shared
//	    link): nothing merged
const visitorsSeed = `
INSERT INTO forge_obsbuiltin_visitors.product_events
    (Timestamp, ServiceName, EnvId, UserId, EventName, Props, Client, VisitorId, DayVisitor, Country, DeviceType, Browser, OS) VALUES
    ('2026-03-16 10:00:00', 'web', 'e1', '', 'page_viewed', {'route': '/'}, 'web', 'va', 'a1', 'US', 'desktop', 'Chrome', 'Mac OS'),
    ('2026-03-16 10:01:00', 'web', 'e1', '', 'page_viewed', {'route': '/pricing'}, 'web', 'va', 'a1', 'US', 'desktop', 'Chrome', 'Mac OS'),
    ('2026-03-16 12:00:00', 'web', 'e1', '', 'page_viewed', {'route': '/'}, 'web', 'va', 'a2', 'US', 'desktop', 'Chrome', 'Mac OS'),
    ('2026-03-16 09:00:00', 'web', 'e2', '', 'page_viewed', {'route': '/'}, 'web', '', 'b1', 'US', 'desktop', 'Firefox', 'Linux'),
    ('2026-03-16 09:05:00', 'web', 'e2', 'u1', 'page_viewed', {'route': '/'}, 'web', '', 'b1', 'US', 'desktop', 'Firefox', 'Linux'),
    ('2026-03-16 15:00:00', 'web', 'e2', 'u1', 'page_viewed', {'route': '/'}, 'web', '', 'b2', 'US', 'desktop', 'Firefox', 'Linux'),
    ('2026-03-16 15:01:00', 'api', 'e2', 'u1', 'auth_signed_up', {}, 'backend', '', 'b2', '', '', '', ''),
    ('2026-03-16 11:00:00', 'web', 'e1', 'u1', 'page_viewed', {'route': '/'}, 'web', '', 'x1', 'US', 'desktop', 'Firefox', 'Linux'),
    ('2026-03-16 10:00:00', 'web', 'e1', '', 'page_viewed', {'route': '/'}, 'web', '', 'c1', 'US', 'mobile', 'Safari', 'iOS'),
    ('2026-03-16 14:00:00', 'web', 'e1', '', 'page_viewed', {'route': '/'}, 'web', '', 'c2', 'US', 'mobile', 'Safari', 'iOS'),
    ('2026-03-16 08:00:00', 'web', 'e1', '', 'page_viewed', {'route': '/'}, 'web', '', 'd', 'US', 'desktop', 'Chrome', 'Mac OS'),
    ('2026-03-16 08:10:00', 'web', 'e2', '', 'page_viewed', {'route': '/app'}, 'web', '', 'd', 'US', 'desktop', 'Chrome', 'Mac OS'),
    ('2026-03-16 13:01:00', 'web', 'e1', '', 'page_viewed', {'route': '/'}, 'web', 'vs', 's1', 'US', 'desktop', 'Chrome', 'Windows'),
    ('2026-03-16 13:02:00', 'web', 'e1', '', 'page_viewed', {'route': '/'}, 'web', 'vs', 's2', 'US', 'desktop', 'Chrome', 'Windows'),
    ('2026-03-16 13:03:00', 'web', 'e1', '', 'page_viewed', {'route': '/'}, 'web', 'vs', 's3', 'US', 'desktop', 'Chrome', 'Windows'),
    ('2026-03-16 13:04:00', 'web', 'e1', '', 'page_viewed', {'route': '/'}, 'web', 'vs', 's4', 'US', 'desktop', 'Chrome', 'Windows'),
    ('2026-03-16 13:05:00', 'web', 'e1', '', 'page_viewed', {'route': '/'}, 'web', 'vs', 's5', 'US', 'desktop', 'Chrome', 'Windows'),
    ('2026-03-16 13:06:00', 'web', 'e1', '', 'page_viewed', {'route': '/'}, 'web', 'vs', 's6', 'US', 'desktop', 'Chrome', 'Windows'),
    ('2026-03-16 13:07:00', 'web', 'e1', '', 'page_viewed', {'route': '/'}, 'web', 'vs', 's7', 'US', 'desktop', 'Chrome', 'Windows'),
    ('2026-03-16 13:08:00', 'web', 'e1', '', 'page_viewed', {'route': '/'}, 'web', 'vs', 's8', 'US', 'desktop', 'Chrome', 'Windows'),
    ('2026-03-16 13:09:00', 'web', 'e1', '', 'page_viewed', {'route': '/'}, 'web', 'vs', 's9', 'US', 'desktop', 'Chrome', 'Windows');
`

// TestVisitorsAreDistinctBrowsers pins the visitor count of every dashboard
// that shows one over visitorsSeed. Unknown salt days conservatively retain
// separate address hashes, even with a linking id. A read over several
// environments still counts a shared hash once: e1 is a (2), x, c (2), d,
// and s (9): 15; e2 is b (2) and d: 3; both are 17, not 18.
func TestVisitorsAreDistinctBrowsers(t *testing.T) {
	ch := newClickHouse(t, "forge_obsbuiltin_visitors", visitorsSeed)
	start := time.Date(2026, 3, 16, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	in := Input{Project: "shop", Web: true}

	for _, c := range []struct {
		name, sql string
		envs      []string
		want      string
	}{
		{"traffic, e1", panel(t, Traffic(in), TrafficVisitorsPanel).SQL, []string{"e1"}, "15\t0"},
		{"traffic, e2", panel(t, Traffic(in), TrafficVisitorsPanel).SQL, []string{"e2"}, "3\t0"},
		{"traffic, both", panel(t, Traffic(in), TrafficVisitorsPanel).SQL, []string{"e1", "e2"}, "17\t0"},
		{"traffic trend, both", panel(t, Traffic(in), TrafficVisitorsPanel).TrendSQL, []string{"e1", "e2"}, "2026-03-16 00:00:00\t17"},
		{"acquisition, both", panel(t, Acquisition(in), "visitors").SQL, []string{"e1", "e2"}, "17"},
		{"acquisition visit to sign-up, e2", panel(t, Acquisition(in), "visit-to-signup").SQL, []string{"e2"}, "0.3333"},
		{"acquisition visit to sign-up, both", panel(t, Acquisition(in), "visit-to-signup").SQL, []string{"e1", "e2"}, "0.0588"},
		{"product overview, both", panel(t, ProductOverview(in), "visitors").SQL, []string{"e1", "e2"}, "17"},
	} {
		if got := ch.filtered(c.sql, start, end, nil, 86400, c.envs...); got != c.want {
			t.Errorf("%s = %q, want %q", c.name, got, c.want)
		}
	}
}
