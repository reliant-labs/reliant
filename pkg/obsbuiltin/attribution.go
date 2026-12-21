package obsbuiltin

import (
	"strings"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

// AttributionCTEs is the raw-hash attribution WITH clause for a product that
// composes its own read over
// product_events (a campaign's results, say). Use BrowserAttributionCTEs for
// dashboard attribution instead. Follow it with ONE read-only
// SELECT, and run the statement as a sql panel (obsquery.SQLPanel), which
// binds {from}, {to} and {env_ids} like any other: the range is the visits'
// and the sign-ups', and the environments in scope are the only ones read.
// rules are the project's channel rules (Analytics.Channels), tried before
// the published channel table; nil is the table alone. This entry point uses
// default activity rules only. Use AttributionCTEsFor with the project's Input
// for dashboard-equivalent counts when it declares user exclusions.
//
// Two of the CTEs it defines are the contract, and their columns named here
// keep their meaning within this major version (more may be added):
//
//	first  one row per cookieless DayVisitor hash in one environment
//	       seen in the range,
//	       keyed by (EnvId, h); count visitors with uniqExact(h), which
//	       counts a browser seen in two environments once; carrying its
//	       first visit's touch: d (the UTC day it is drawn on), channel,
//	       source, landing, referrer, referrer_path, utm_source (lower-cased;
//	       ?ref= when there is no utm_source), utm_medium (lower-cased),
//	       utm_campaign, utm_content, utm_term, country_code, device_type,
//	       browser_name, os_name, n_visits and bounces.
//	su_h   one row per user whose first auth_signed_up (within the 90 days
//	       before {to}) is in the range, keyed by (EnvId, UserId): at, d, and h,
//	       the visitor-day the sign-up is credited to (empty when no visit of
//	       its own day is linked to it: Unattributed, never Direct), with method,
//	       provider, social and verified.
//
// A sign-up is credited to the first touch of its own day: join su_h to
// first on (EnvId, h), as AttributedSignupsJoin does. A visitor who came on
// Monday and signed up on Wednesday counts Wednesday's touch. The other CTEs
// (web, visits, stitch, su) are steps on the way, not part of the contract.
func AttributionCTEs(rules []ChannelRule) string {
	clause := attributedCTEs(rules)
	return strings.Replace(clause, vmapCTE(inRange), "vmap AS (SELECT DayVisitor AS dh, DayVisitor AS vh FROM product_events WHERE 0)", 1)
}

// BrowserAttributionCTEs returns dashboard attribution. first remains per
// environment for sign-ups; visitor_first is the cross-environment first touch
// per h for visitor breakdowns. Hashes are merged only when their salt day can
// be established; unknown days retain raw hashes.
func BrowserAttributionCTEs(rules []ChannelRule) string {
	return attributedCTEs(rules)
}

// BrowserAttributionCTEsFor applies the project's activity and channel rules
// to BrowserAttributionCTEs.
func BrowserAttributionCTEsFor(in Input) string {
	return attributionActivity(BrowserAttributionCTEs(in.channelRules()), in)
}

// AttributionCTEsFor is AttributionCTEs with the project's channel and activity
// rules applied, just as Acquisition applies them. Pass the same Input as the
// dashboard builder for dashboard-equivalent sign-up counts, including declared
// user IDs and marker-matched users excluded from su_h. Visitor counts are
// unchanged by user exclusions.
func AttributionCTEsFor(in Input) string {
	return attributionActivity(AttributionCTEs(in.channelRules()), in)
}

func attributionActivity(clause string, in Input) string {
	if in.Activity.IsZero() {
		return clause
	}
	evidence, err := obsquery.ActiveEvidenceFor("product_events", in.Activity)
	if err != nil { // the table is a constant: unreachable
		return clause
	}
	return strings.ReplaceAll(clause, obsquery.UserActivityEvidence, evidence)
}

// AttributedSignupsJoin is the FROM clause that credits each sign-up of su_h
// (alias u) to its visitor-day's first touch in first (alias f), keeping a
// sign-up with none (its f.h empty): put it after AttributionCTEs and a
// SELECT list.
const AttributedSignupsJoin = "su_h AS u LEFT JOIN first AS f ON f.EnvId = u.EnvId AND f.h = u.h"
