// Copyright (c) 2026 Reliant Labs

package analytics

import (
	"strconv"
	"strings"

	"github.com/reliant-labs/reliant/internal/gtm"
)

// The sql templates. Each is ONE read-only SELECT over the org's hosted
// product_events table, bound by the control plane like any sql panel
// ({from}, {to}, {env_ids}), the way forge's built-in product dashboards read
// it (forge pkg/obsbuiltin/fragments.go). Nothing from a query is spliced in
// except validated names, as escaped string literals, and the row limit, as
// an integer. Every column a template returns is an aggregate or the
// dimension it groups by (an event name, a day, a property value); none is a
// user, session, visitor or any other identifier. In event_counts and
// property_breakdown UserId is read in exactly one expression, peopleExpr's
// uniqIf(UserId, UserId != ''), for the k-anonymity threshold; active_users
// and retention count distinct users in inner queries, and their outermost
// SELECT returns only a period index and counts (periodSQL).
// campaign_attribution reads the visitor-day and user keys only inside its
// two distinct counts (visitorDayExpr, signupUsersExpr), compared with
// gtm.MinAttributionGroup and never returned (attributionSQL).

// scope is the window and the environments: forge's product-analytics
// {scope}. The control plane binds {env_ids} to the environments the
// credential may read; a sql panel's statement is never narrowed for it, so
// the predicate is what keeps an environment-bound token inside its binding.
const scope = "Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)} AND " + envScope

// envScope is scope's environment predicate alone.
const envScope = "(empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, EnvId))"

// MinGroupPeople is the k of event_counts' and property_breakdown's
// k-anonymity: a group (an event, a property value) is returned only when at
// least this many distinct signed-in users are in it. The rest are counted
// in AnalyticsResult.HiddenGroups, never listed.
const MinGroupPeople = 3

// peopleExpr is the one expression a template reads UserId in: the number of
// distinct signed-in users in a group, compared with MinGroupPeople (for the
// groups shown and the groups hidden alike) and never returned. Anonymous
// events (an empty UserId) count no one, so two users and any amount of
// anonymous traffic stay hidden.
const peopleExpr = "uniqIf(UserId, UserId != '') AS people"

// Result columns. countColumn, groupsColumn and hiddenColumn are numeric
// (the response's columns and values); the rest come back in each row's
// group.
const (
	kindColumn   = "kind"
	eventColumn  = "event"
	dayColumn    = "day"
	valueColumn  = "value"
	countColumn  = "events"
	groupsColumn = "n_groups"
	hiddenColumn = "hidden_groups"
)

// The kinds of row a k-anonymous template returns: the shown groups, then
// one summary row with the counts of shown and hidden groups.
const (
	kindGroup   = "group"
	kindSummary = "summary"
)

// buildSQL is the statement for one of the sql templates. q is validated.
func buildSQL(q gtm.AnalyticsQuery) string {
	switch q.Template {
	case gtm.AnalyticsEventCounts:
		where := scope
		if len(q.Events) > 0 {
			where += " AND EventName IN (" + lits(q.Events) + ")"
		}
		return kAnonymous("EventName", eventColumn, where, q.Limit)
	case gtm.AnalyticsEventTrend:
		// Newest days first under the LIMIT, so a cut drops the oldest;
		// decode puts them back in time order. count() OVER () counts the
		// groups before LIMIT, so the result knows it was cut.
		return "SELECT toString(toDate(Timestamp, 'UTC')) AS " + dayColumn + ", EventName AS " + eventColumn +
			", count() AS " + countColumn + ", count() OVER () AS " + groupsColumn +
			"\nFROM product_events\nWHERE " + scope + " AND EventName IN (" + lits(q.Events) + ")" +
			"\nGROUP BY " + dayColumn + ", " + eventColumn +
			"\nORDER BY " + dayColumn + " DESC, " + eventColumn +
			"\nLIMIT " + strconv.Itoa(q.Limit)
	case gtm.AnalyticsPropertyBreakdown:
		return kAnonymous("Props["+lit(q.Property)+"]", valueColumn, scope+" AND EventName = "+lit(q.Events[0]), q.Limit)
	case gtm.AnalyticsActiveUsers, gtm.AnalyticsRetention:
		return periodSQL(q)
	case gtm.AnalyticsCampaignAttribution:
		return attributionSQL(q)
	}
	return ""
}

// campaign_attribution's columns: the group's campaign, content and source
// (strings), and its counts (numeric).
const (
	campaignColumn       = "campaign"
	contentColumn        = "content"
	sourceColumn         = "source"
	visitorsColumn       = "visitors"
	signupsColumn        = "signups"
	visitorsHiddenColumn = "visitors_hidden"
	signupsHiddenColumn  = "signups_hidden"
)

// Visitor and user keys campaign_attribution counts. A visitor-day is the
// edge's daily hash in its environment (forge's visitor-day: the hash is new
// every UTC day, so it is never paired with a date); a row stored before the
// edge hashed visitors counts its VisitorId on its UTC day instead. Each is
// read only inside a distinct count, compared with gtm.MinAttributionGroup
// and never returned.
const (
	visitorDayExpr  = "uniqExact(if(DayVisitor != '', (EnvId, DayVisitor, ''), (EnvId, toString(toDate(Timestamp, 'UTC')), VisitorId))) AS " + visitorsColumn
	signupUsersExpr = "uniqExactIf((EnvId, UserId), UserId != '') AS " + signupsColumn
)

// attributionSQL is campaign_attribution: page views and sign-up events that
// carried one of q.Campaigns, grouped by campaign, content and source. A
// group is returned when its visitor-days or its signed-in users reach
// gtm.MinAttributionGroup, its other count withheld (0 and flagged) when
// under it; the rest are counted in hidden_groups. One summary row follows,
// as kAnonymous'.
func attributionSQL(q gtm.AnalyticsQuery) string {
	k := strconv.Itoa(gtm.MinAttributionGroup)
	campaigns := "Props['utm_campaign'] IN (" + lits(q.Campaigns) + ")"
	known := "match(Props['utm_content'], '^step-[0-9]{1,2}$')"
	if len(q.Contents) > 0 {
		known = "Props['utm_content'] IN (" + lits(q.Contents) + ") OR " + known
	}
	dims := "Props['utm_campaign'] AS " + campaignColumn +
		", multiIf(Props['utm_content'] = '', '', " + known + ", Props['utm_content'], " + lit(gtm.OtherContent) + ") AS " + contentColumn +
		", lower(Props['utm_source']) AS " + sourceColumn
	group := campaignColumn + ", " + contentColumn + ", " + sourceColumn
	// g's counts are vd and su, never the output columns' names: an alias in
	// a SELECT shadows a column of that name in ClickHouse.
	shown := "vd >= " + k + " OR su >= " + k
	return "WITH v AS (\n" +
		"  SELECT " + dims + ", " + visitorDayExpr + "\n" +
		"  FROM product_events\n" +
		"  WHERE " + scope + " AND EventName = 'page_viewed' AND " + campaigns + "\n" +
		"    AND DeviceType != 'bot' AND (DayVisitor != '' OR VisitorId != '')\n" +
		"  GROUP BY " + group + "\n" +
		"), s AS (\n" +
		"  SELECT " + dims + ", " + signupUsersExpr + "\n" +
		"  FROM product_events\n" +
		"  WHERE " + scope + " AND EventName IN (" + lits(q.Events) + ") AND " + campaigns + "\n" +
		"  GROUP BY " + group + "\n" +
		"), g AS (\n" +
		"  SELECT " + group + ", sum(" + visitorsColumn + ") AS vd, sum(" + signupsColumn + ") AS su\n" +
		"  FROM (SELECT " + group + ", " + visitorsColumn + ", toUInt64(0) AS " + signupsColumn + " FROM v\n" +
		"        UNION ALL SELECT " + group + ", toUInt64(0) AS " + visitorsColumn + ", " + signupsColumn + " FROM s)\n" +
		"  GROUP BY " + group + "\n" +
		")\n" +
		"SELECT " + kindColumn + ", " + group + ", " + visitorsColumn + ", " + signupsColumn + ", " + visitorsHiddenColumn + ", " + signupsHiddenColumn + ", " + groupsColumn + ", " + hiddenColumn + " FROM (\n" +
		"  SELECT '" + kindGroup + "' AS " + kindColumn + ", " + group + ",\n" +
		"         if(vd >= " + k + ", vd, toUInt64(0)) AS " + visitorsColumn + ", if(su >= " + k + ", su, toUInt64(0)) AS " + signupsColumn + ",\n" +
		"         toUInt64(vd > 0 AND vd < " + k + ") AS " + visitorsHiddenColumn + ", toUInt64(su > 0 AND su < " + k + ") AS " + signupsHiddenColumn + ",\n" +
		"         toUInt64(0) AS " + groupsColumn + ", toUInt64(0) AS " + hiddenColumn + "\n" +
		"  FROM (SELECT " + group + ", vd, su FROM g WHERE " + shown + "\n" +
		"        ORDER BY vd DESC, su DESC, " + group + " LIMIT " + strconv.Itoa(q.Limit) + ")\n" +
		"  UNION ALL\n" +
		"  SELECT '" + kindSummary + "' AS " + kindColumn + ", '' AS " + campaignColumn + ", '' AS " + contentColumn + ", '' AS " + sourceColumn + ",\n" +
		"         toUInt64(0) AS " + visitorsColumn + ", toUInt64(0) AS " + signupsColumn + ", toUInt64(0) AS " + visitorsHiddenColumn + ", toUInt64(0) AS " + signupsHiddenColumn + ",\n" +
		"         countIf(" + shown + ") AS " + groupsColumn + ", countIf(NOT (" + shown + ")) AS " + hiddenColumn + "\n" +
		"  FROM g\n" +
		")"
}

// kAnonymous is a top-limit count of events grouped by dim (as col), over
// the rows where holds, returning only the groups of at least MinGroupPeople
// users. One summary row follows the groups (kind 'summary') with the number
// of groups shown before the LIMIT and the number hidden by the threshold, so
// a caller can tell suppressed data from missing data even when every group
// is hidden.
func kAnonymous(dim, col, where string, limit int) string {
	k := strconv.Itoa(MinGroupPeople)
	return "WITH g AS (\n" +
		"  SELECT " + dim + " AS " + col + ", count() AS " + countColumn + ", " + peopleExpr + "\n" +
		"  FROM product_events\n" +
		"  WHERE " + where + "\n" +
		"  GROUP BY " + col + "\n" +
		")\n" +
		"SELECT " + kindColumn + ", " + col + ", " + countColumn + ", " + groupsColumn + ", " + hiddenColumn + " FROM (\n" +
		"  SELECT '" + kindGroup + "' AS " + kindColumn + ", " + col + ", " + countColumn + ", toUInt64(0) AS " + groupsColumn + ", toUInt64(0) AS " + hiddenColumn + "\n" +
		"  FROM (SELECT " + col + ", " + countColumn + " FROM g WHERE people >= " + k + " ORDER BY " + countColumn + " DESC, " + col + " LIMIT " + strconv.Itoa(limit) + ")\n" +
		"  UNION ALL\n" +
		"  SELECT '" + kindSummary + "' AS " + kindColumn + ", '' AS " + col + ", toUInt64(0) AS " + countColumn +
		", countIf(people >= " + k + ") AS " + groupsColumn + ", countIf(people < " + k + ") AS " + hiddenColumn + "\n" +
		"  FROM g\n" +
		")"
}

// lit is s as a ClickHouse string literal. Validation already keeps quotes
// and backslashes out of every name; lit escapes them anyway.
func lit(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// lits is ss as a comma-separated list of string literals.
func lits(ss []string) string {
	q := make([]string, len(ss))
	for i, s := range ss {
		q[i] = lit(s)
	}
	return strings.Join(q, ", ")
}
