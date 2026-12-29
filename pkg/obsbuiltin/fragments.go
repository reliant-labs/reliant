package obsbuiltin

import (
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

// The shared fragments every panel inlines (product-analytics design §2.1).
// Each panel is ONE read-only SELECT over the hosted per-org product_events
// table, bound by the console like any sql panel ({from}, {to}, {env_ids}),
// so these are text, composed in Go, never views or rollups.
//
// The cookieless visitor is the edge's daily hash, DayVisitor. A hash is new
// every UTC day and its day is the day the ingest edge RECEIVED the batch, not
// the event's: a row of 23:59 sent after midnight carries the next day's hash.
// So a visitor is keyed by its hash alone, never paired with
// toDate(Timestamp); counting distinct hashes counts visitor-days, and a visit
// that crosses midnight inside one batch stays one visit. The hashes of one
// browser on one day can only be merged with trustworthy salt-day metadata
// (vmapCTE); until it is available, distinct hashes remain separate. The edge
// salts per org, so the count is distinct across environments (visitor).

// The time and environment scope of a read.
const (
	from     = "{from:DateTime64(9)}"
	to       = "{to:DateTime64(9)}"
	envScope = "(empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, EnvId))"
	// inRange is the dashboard's range.
	inRange = "Timestamp >= " + from + " AND Timestamp < " + to
	// scope is the range and the environments: product-analytics' {scope}.
	scope = inRange + " AND " + envScope
)

// active is the rows that count their UserId as active, shared with the
// console's Users card (GetUserActivity) and `forge obs users`.
const active = obsquery.UserActivityEvidence

// user is the distinct-user key. A user is counted once per environment, as
// the Users card counts them (per env), so a project dashboard over several
// environments equals the sum of their cards.
const user = "(EnvId, UserId)"

// visitor is the distinct visitor-day key. It is the hash alone, not paired
// with its environment: the edge's salt is the org's, so one browser on two of
// an org's apps is one hash, and a read over several environments counts it
// once (a count per environment, added up, would count it twice). Rows keyed
// (EnvId, h), as visits and first are, are counted with uniqExact(h).
const visitor = "h"

// newUsers is obsquery.NewUsersSource over product_events for the window that
// ends at end: one row per new user, EnvId, UserId, NewAt, ReportsSignups.
func newUsers(end string) string {
	return obsquery.NewUsersSource("product_events", end, envScope)
}

// newDecided is obsquery.NewUsersDecidedFrom over product_events for the
// window that ends at end: one row per environment, EnvId, ReportsSignups,
// DataFrom, DecidedFrom.
func newDecided(end string) string {
	return obsquery.NewUsersDecidedFrom("product_events", end, envScope)
}

// signupsFrom is, over the environments in scope that report sign-ups, the
// latest of their earliest retained sign-ups (newDecided's DecidedFrom for
// the window that ends at end): the moment from which every one of them
// counts its sign-ups as new users. The epoch when none reports sign-ups.
func signupsFrom(end string) string {
	return "(SELECT max(DecidedFrom) FROM (" + newDecided(end) + ") WHERE ReportsSignups = 1)"
}

// signupsSince is a New or Returning figure's subtitle (Panel.SubtitleSQL)
// over [lo, end): "since 14 Nov" when the environments' sign-ups are
// reported only from a moment after lo (signupsFrom), so a user who signed up
// before it has no sign-up and counts as returning; empty otherwise. Once
// the range starts after that moment the subtitle goes by itself. An
// environment that reports no sign-ups decides New by first-seen, which the
// auth-sources note describes instead.
func signupsSince(lo, end string) string {
	return "SELECT if(decided > " + lo + ", concat('since ', replaceRegexpOne(formatDateTime(decided, '%d %b', 'UTC'), '^0', '')), '') AS \"Subtitle\"\n" +
		"FROM (SELECT " + signupsFrom(end) + " AS decided)"
}

// unlessUndecided is the figure expression fig over the range [from, end), or
// NULL when no environment ACTIVE in the range can tell a new user from a
// returning one there: each one with UserActivityEvidence rows in the range reports
// no sign-ups and its DecidedFrom is at or after end. A new or returning
// figure there would be a guess (every user returning), so the panel shows no
// figure. An environment with no activity in the range contributes a
// determinate nothing, so it neither nulls the figure nor needs deciding: a
// range nobody was active in answers 0. With several environments in scope,
// one that decides any part of the range (DecidedFrom before end) keeps the
// figure, and each environment's own contribution is NewUsersSource's for it.
func unlessUndecided(from, end, fig string) string {
	return "if((SELECT count() > 0 AND countIf(DecidedFrom < " + end + ") = 0 FROM (" + newDecided(end) + ")" +
		" WHERE EnvId IN (SELECT EnvId FROM product_events WHERE " + active + " AND " + envScope +
		" AND Timestamp >= " + from + " AND Timestamp < " + end + ")), NULL, " + fig + ")"
}

// lastDays is the predicate on Timestamp for the n days before end.
func lastDays(n int, end string) string {
	return fmt.Sprintf("Timestamp >= %s - INTERVAL %d DAY AND Timestamp < %s", end, n, end)
}

// webCTE is the analytics rows of browsers in rng: the edge-hashed events of
// the web and landing clients, bots excluded (the edge computes no hash for a
// bot, so this is a second guard), without the events that are not
// interaction (an identity heartbeat, a sign-out, a flag exposure, an
// engagement beacon).
// Its h is the visitor-day (vmapCTE), so it comes with the vmap CTE.
func webCTE(rng string) string {
	return vmapCTE(rng) + ",\n" + webOf("web", "", rng)
}

// webOf is webCTE named name, its rows carrying the extra columns cols
// (", <expr> AS <name>", or ""). It needs vmapCTE.
func webOf(name, cols, rng string) string {
	return name + ` AS (
  SELECT Timestamp AS ts, EnvId, ` + visitorDay("DayVisitor") + ` AS h, UserId, EventName, Props, Country, DeviceType, Browser, OS` + cols + `
  FROM product_events LEFT JOIN vmap AS m ON m.dh = DayVisitor
  WHERE ` + rng + ` AND ` + envScope + ` AND ` + browserRows + `
    AND EventName NOT IN ('auth_signed_in', 'auth_signed_out', 'flag_evaluated', 'page_engaged', '` + obsquery.EventAuthAccounts + `'))`
}

// maxLinkedHashes bounds how many hashes of one day vmapCTE merges into one
// visitor-day. One browser changing networks makes a few; more means the
// linking id is not one browser's (a visitor id copied around in a shared
// link), and then nothing is merged.
const maxLinkedHashes = 8

// vmapCTE maps each edge hash of rng (dh) to its visitor-day (vh). The edge's
// hash is of the address and the User-Agent, so one browser whose address
// changes during a day (Wi-Fi to cellular, IPv4 to IPv6, a VPN or a relay
// changing its exit) arrives as several hashes. A hash is linked when its rows
// name exactly one consented persistent visitor id (the full tier), else
// exactly one signed-in user of one environment (never under GPC or DNT, as
// the stitch); the hashes one link joins on one UTC day, with the same
// device type, browser and OS, are one visitor-day, named by the least of
// them, so h stays one of the browser's own hashes. Unlinked hashes are their
// own visitor-day: an anonymous cookieless browser whose address changes is
// still two. A visitor id is random per browser, so its link spans
// environments (the landing page hands it to the app); a user id is only
// unique inside its environment, so that link is per environment. Read the
// visitor-day of a hash with visitorDay.
// The stored rows currently have no trustworthy salt-day metadata. Keep d
// unknown and do not merge: event timestamps cannot establish an ingest day.
// This deliberately preserves separate hashes until that metadata is available.
func vmapCTE(rng string) string {
	const user = "UserId != '' AND Privacy = ''"
	return `vmap AS (
  SELECT dh, if(d = '' OR link = '' OR count() OVER w > ` + fmt.Sprint(maxLinkedHashes) + `, dh, min(dh) OVER w) AS vh
  FROM (
    SELECT DayVisitor AS dh, '' AS d,
           anyIf(DeviceType, DeviceType != '') AS dt, anyIf(Browser, Browser != '') AS br, anyIf(OS, OS != '') AS os,
           multiIf(uniqExactIf(VisitorId, VisitorId != '') = 1, concat('v:', anyIf(VisitorId, VisitorId != '')),
                   uniqExactIf((EnvId, UserId), ` + user + `) = 1, concat('u:', anyIf(concat(EnvId, ':', UserId), ` + user + `)),
                   '') AS link
    FROM product_events
    WHERE ` + rng + ` AND ` + envScope + ` AND DayVisitor != '' AND DeviceType != 'bot'
    GROUP BY dh)
  WINDOW w AS (PARTITION BY link, d, dt, br, os))`
}

// visitorDay is the visitor-day of the hash col, on a row joined to vmap as m.
func visitorDay(col string) string {
	return "coalesce(nullIf(m.vh, ''), " + col + ")"
}

// browserRows are the edge-hashed rows of the web and landing clients, bots
// excluded.
const browserRows = "Client IN ('web', 'landing') AND DayVisitor != '' AND DeviceType != 'bot'"

// visitsCTE sessionises web into visits: one visitor's events in time order,
// a new visit after a gap of more than 30 minutes. Each visit carries where it
// came from (its first page view's referrer, campaign and ad-network flag),
// its entry and exit routes, and what the edge saw.
var visitsCTE = visitsOf("visits", "web", "EnvId, h")

// visitsOf is visitsCTE named name, over the rows of src, sessionised per
// keys: "EnvId, h", or "EnvId, h, cur" for a read of two periods at once
// (trafficChain), whose visits never span the two.
func visitsOf(name, src, keys string) string {
	return name + ` AS (
  SELECT ` + keys + `, vix, min(ts) AS start, max(ts) AS stop,
         countIf(EventName = 'page_viewed') AS views,
         countIf(EventName != 'page_viewed') AS actions,
         argMinIf(Props['route'], ts, EventName = 'page_viewed') AS entry_route,
         argMaxIf(Props['route'], ts, EventName = 'page_viewed') AS exit_route,
         argMinIf(lower(Props['referrer_host']), ts, EventName = 'page_viewed') AS ref,
         argMinIf(Props['referrer_path'], ts, EventName = 'page_viewed') AS ref_path,
         argMinIf(lower(if(Props['utm_source'] != '', Props['utm_source'], Props['ref'])), ts, EventName = 'page_viewed') AS src,
         argMinIf(lower(Props['utm_medium']), ts, EventName = 'page_viewed') AS med,
         argMinIf(Props['utm_campaign'], ts, EventName = 'page_viewed') AS campaign,
         argMinIf(Props['utm_term'], ts, EventName = 'page_viewed') AS term,
         argMinIf(Props['utm_content'], ts, EventName = 'page_viewed') AS content,
         argMinIf(Props['click_id'], ts, EventName = 'page_viewed') AS click,
         anyIf(Country, Country != '') AS country, anyIf(DeviceType, DeviceType != '') AS device,
         anyIf(Browser, Browser != '') AS browser, anyIf(OS, OS != '') AS os
  FROM (
    SELECT *, sum(brk) OVER (PARTITION BY ` + keys + ` ORDER BY ts ROWS UNBOUNDED PRECEDING) AS vix
    FROM (
      SELECT *, dateDiff('second',
               lagInFrame(ts, 1, ts - INTERVAL 1 HOUR) OVER (PARTITION BY ` + keys + ` ORDER BY ts
                                                         ROWS BETWEEN 1 PRECEDING AND CURRENT ROW), ts) > 1800 AS brk
      FROM ` + src + `))
  GROUP BY ` + keys + `, vix)`
}

// firstCTE is each visitor-day's first touch: the channel and source of its
// first visit, its landing page, campaign and audience, its visits and
// bounces. d is the day of its last event, the day a visitor is drawn on.
// The names differ from visits' columns so no alias shadows one.
func firstCTE(rules []ChannelRule) string {
	return firstOf("first", "visits", "EnvId, h", rules) + ",\n" + firstOf("visitor_first", "visits", "h", rules)
}

// firstOf is firstCTE named name, over the visits of src, one row per keys.
func firstOf(name, src, keys string, rules []ChannelRule) string {
	return name + ` AS (
  SELECT ` + keys + `, toDate(max(stop)) AS d,
         argMin(` + channelExpr(rules, "ref", "src", "med", "click") + `, start) AS channel,
         argMin(` + sourceExpr("ref", "src") + `, start) AS source,
         argMin(entry_route, start) AS landing,
         argMin(ref, start) AS referrer, argMin(ref_path, start) AS referrer_path,
         argMin(src, start) AS utm_source, argMin(med, start) AS utm_medium, argMin(campaign, start) AS utm_campaign,
         argMin(term, start) AS utm_term, argMin(content, start) AS utm_content,
         argMin(country, start) AS country_code, argMin(device, start) AS device_type,
         argMin(browser, start) AS browser_name, argMin(os, start) AS os_name,
         count() AS n_visits, countIf(views = 1 AND actions = 0) AS bounces
  FROM ` + src + ` GROUP BY ` + keys + `)`
}

// stitchCTE links a visitor-day to the one user seen on it: the hash's rows
// that also carry a UserId, when exactly one user did (a hash two users share,
// an office NAT, links nobody), never from a row whose browser asked not to be
// tracked. d is the day of the hash's last linking row.
func stitchCTE(rng string) string {
	return `stitch AS (
  SELECT EnvId, DayVisitor AS h, any(UserId) AS uid, toDate(max(Timestamp)) AS d
  FROM product_events
  WHERE ` + rng + ` AND ` + envScope + ` AND DayVisitor != '' AND UserId != '' AND Privacy = ''
  GROUP BY EnvId, h HAVING uniqExact(UserId) = 1)`
}

// suCTE is the sign-ups whose first auth_signed_up (in the window
// obsquery.NewUsersSource reads: the 90 days before {to}) is in [lo, hi), with
// the visitor hash the sign-up itself carried (a hosted backend's request is
// stamped by the edge, so devidp's sign-up has one with no browser code) and
// its method, provider and verification. Its rows are user evidence (active,
// which a sign-up always is), so a project's activity rules leave a marked
// user's sign-up out of every cohort and sign-up count too (withActivity).
func suCTE(lo, hi string) string {
	return `su AS (
  SELECT * FROM (
    SELECT EnvId, UserId, min(Timestamp) AS at, toDate(min(Timestamp)) AS d,
           argMinIf(DayVisitor, Timestamp, DayVisitor != '') AS own_h,
           argMin(Props['method'], Timestamp) AS method, argMin(Props['provider'], Timestamp) AS provider,
           argMin(Props['social_provider'], Timestamp) AS social, argMin(Props['verified'], Timestamp) AS verified
    FROM product_events
    WHERE EventName = 'auth_signed_up' AND ` + active + ` AND ` + envScope + ` AND ` +
		lastDays(obsquery.NewUsersWindowDays, to) + `
    GROUP BY EnvId, UserId)
  WHERE at >= ` + lo + ` AND at < ` + hi + `)`
}

// suhCTE gives each sign-up its visitor-day: that of its own hash, else of the
// one hash the stitch links to the user on the sign-up's day. ” is a sign-up
// with no visit: Unattributed, never Direct. It needs vmapCTE.
var suhCTE = `su_h AS (
  SELECT s.EnvId AS EnvId, s.UserId AS UserId, s.at AS at, s.d AS d, ` + visitorDay("s.h") + ` AS h,
         s.method AS method, s.provider AS provider, s.social AS social, s.verified AS verified
  FROM (
    SELECT su.EnvId AS EnvId, su.UserId AS UserId, su.at AS at, su.d AS d,
           if(su.own_h != '', su.own_h, l.h) AS h,
           su.method AS method, su.provider AS provider, su.social AS social, su.verified AS verified
    FROM su LEFT JOIN (SELECT EnvId, uid, d, any(h) AS h FROM stitch GROUP BY EnvId, uid, d HAVING count() = 1) AS l
      ON l.EnvId = su.EnvId AND l.uid = su.UserId AND l.d = su.d) AS s
  LEFT JOIN vmap AS m ON m.dh = s.h)`

// activationPredicate is the event that marks a user activated: the declared
// one, else any <entity>_created (the automatic CRUD event).
func activationPredicate(a *Analytics) string {
	if a != nil && a.Activation != "" {
		return "EventName = " + lit(a.Activation)
	}
	return "match(EventName, '_created$')"
}

// activationTitle names the activation event in a description.
func activationTitle(a *Analytics) string {
	if a != nil && a.Activation != "" {
		return "the first " + a.Activation + " event"
	}
	return "the first <entity>_created event (the automatic CRUD event)"
}

// actCTE is each user's first activation event in [lo, hi), and the user's
// person key.
func actCTE(a *Analytics, lo, hi string) string {
	return `act AS (
  SELECT EnvId, UserId, concat('u:', UserId) AS person, min(Timestamp) AS at
  FROM product_events
  WHERE UserId != '' AND ` + activationPredicate(a) + ` AND ` + envScope + ` AND Timestamp >= ` + lo + ` AND Timestamp < ` + hi + `
  GROUP BY EnvId, UserId)`
}

// personsCTE is the rows of rng matching extra (bots aside), each with its person key:
// the signed-in user, else the user the stitch links the row's visitor-day
// to, else the consented persistent visitor id, else the visitor-day. ”
// is a row no identity reaches (a server event of an anonymous request). It
// needs stitchCTE.
func personsCTE(rng, extra string) string {
	if extra != "" {
		extra = " AND " + extra
	}
	return `persons AS (
  SELECT e.ts AS ts, e.EnvId AS EnvId, e.EventName AS EventName, e.Props AS Props, e.UserId AS UserId,
         multiIf(e.UserId != '', concat('u:', e.UserId),
                 l.uid != '' AND e.Privacy = '', concat('u:', l.uid),
                 e.VisitorId != '', concat('v:', e.VisitorId),
                 e.DayVisitor != '', concat('d:', e.DayVisitor), '') AS person
  FROM (SELECT Timestamp AS ts, EnvId, EventName, Props, UserId, VisitorId, DayVisitor, Privacy
        FROM product_events WHERE ` + rng + ` AND ` + envScope + ` AND DeviceType != 'bot'` + extra + `) AS e
  LEFT JOIN stitch AS l ON l.EnvId = e.EnvId AND l.h = e.DayVisitor)`
}

// with joins CTEs into a WITH clause.
func with(ctes ...string) string {
	return "WITH " + strings.Join(ctes, ",\n")
}

// channelExpr is CHANNEL(ref, src, med, click): the deterministic channel
// table (published in the observability/product-analytics skill), with the
// project's own rules tried first. Every input is lowercase already.
func channelExpr(rules []ChannelRule, ref, src, med, click string) string {
	var b strings.Builder
	b.WriteString("multiIf(\n")
	for _, r := range rules {
		var conds []string
		if r.Host != "" {
			h := strings.ToLower(r.Host)
			conds = append(conds, fmt.Sprintf("(%s = %s OR endsWith(%s, %s))", ref, lit(h), ref, lit("."+h)))
		}
		if r.Source != "" {
			conds = append(conds, src+" = "+lit(strings.ToLower(r.Source)))
		}
		if r.Medium != "" {
			conds = append(conds, med+" = "+lit(strings.ToLower(r.Medium)))
		}
		if len(conds) == 0 {
			continue
		}
		fmt.Fprintf(&b, "  %s, %s,\n", strings.Join(conds, " AND "), lit(r.Channel))
	}
	r := strings.NewReplacer("REF", ref, "SRC", src, "MED", med, "CLICK", click)
	b.WriteString(r.Replace(`  MED IN ('cpc', 'ppc', 'paid', 'paidsearch', 'paid_search') OR CLICK IN ('google', 'microsoft'), 'Paid search',
  MED IN ('paid_social', 'paidsocial', 'social_paid', 'paid-social') OR CLICK IN ('meta', 'tiktok', 'linkedin'), 'Paid social',
  MED IN ('display', 'banner', 'cpm', 'programmatic'), 'Display',
  MED IN ('email', 'e-mail', 'e_mail', 'newsletter'), 'Email',
  MED = 'affiliate', 'Affiliate',
  match(REF, '(^|\\.)(chatgpt\\.com|chat\\.openai\\.com|perplexity\\.ai|claude\\.ai|gemini\\.google\\.com|copilot\\.microsoft\\.com|you\\.com)$')
    OR SRC IN ('chatgpt.com', 'chatgpt', 'perplexity', 'claude'), 'AI assistants',
  MED IN ('social', 'social-network', 'social-media', 'sm')
    OR match(REF, '(^|\\.)(facebook|instagram|linkedin|lnkd|reddit|youtube|tiktok|pinterest|threads|bsky|mastodon|t)\\.(com|co|in|app|social|net)$|(^|\\.)(x\\.com|news\\.ycombinator\\.com)$'), 'Organic social',
  MED = 'organic' OR match(REF, '(^|\\.)(google|bing|duckduckgo|yahoo|baidu|yandex|ecosia|brave|kagi|startpage|qwant)\\.'), 'Organic search',
  SRC != '' OR MED != '', 'Other campaign',
  REF = '', 'Direct',
  'Referral')`))
	return b.String()
}

// sourceExpr is SOURCE(ref, src): the campaign source (utm_source, else
// Plausible's ?ref=), else the referrer host, else "(direct)".
func sourceExpr(ref, src string) string {
	return fmt.Sprintf("if(%s != '', %s, if(%s != '', %s, '(direct)'))", src, src, ref, ref)
}

// lit is s as a ClickHouse string literal.
func lit(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// lits is ss as a ClickHouse array of string literals.
func lits(ss []string) string {
	q := make([]string, len(ss))
	for i, s := range ss {
		q[i] = lit(s)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// windowSeconds is a declared window ("7d", "30m") in seconds, or the
// fallback when it does not parse (KCL validates it, so only a hand-built
// Analytics reaches the fallback).
func windowSeconds(w, fallback string) int64 {
	d, err := obsquery.FunnelWindow(w)
	if err != nil || d <= 0 {
		d, _ = obsquery.FunnelWindow(fallback)
	}
	return int64(d / time.Second)
}

// activationWindow is the declared activation window as an INTERVAL.
func activationWindow(a *Analytics) string {
	return fmt.Sprintf("INTERVAL %d SECOND", windowSeconds(a.EffectiveActivationWindow(), DefaultActivationWindow))
}
