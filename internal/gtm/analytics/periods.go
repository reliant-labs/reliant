// Copyright (c) 2026 Reliant Labs

package analytics

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	obsv1 "github.com/reliant-labs/reliant/gen/controlplane/services/observability/v1"
	"github.com/reliant-labs/reliant/internal/gtm"
)

// active_users and retention read their window as whole periods counted back
// from its end (gtm.AnalyticsQuery.Resolve). The control plane caps a sql
// panel's scope at MaxSQLWindow, so a window is split into reads of whole
// periods, each at most 30 days: 30 days, 4 weeks or 1 month (30 days) a
// read. Distinct users do not add up across reads, so no period is ever
// split between two.
//
// Each read's statement returns one row per period that had any activity:
// its index counted back from the read's end (0 is the newest) and its
// counts. A count of 1 or 2 people leaves ClickHouse as hiddenValue, never
// as itself (hide); a period with no row had no one.
//
// retention compares each period with the one before it, so its statement
// also reads the period before the read's scope: [from - period, from). That
// is how control plane's own product-health retention panels read the weeks
// before {from}; the scope, and what a result reports, stay the read's
// periods.

// Period result columns. periodColumn is the row's group; the rest are
// numeric.
const (
	periodColumn   = "period"
	usersColumn    = "users"
	retainedColumn = "retained"
	churnedColumn  = "churned"
	newColumn      = "new_users"
)

// hiddenValue is a count withheld because 1 or 2 people were in it.
const hiddenValue = -1

// internalUsers drops the users the platform marks internal: staff and test
// accounts, as every product dashboard does (control-plane's
// product-analytics skill, "Internal users are excluded by default"). An org
// that emits no internal_user event in the bound environments drops no one.
const internalUsers = "UserId NOT IN (SELECT UserId FROM product_events WHERE " + envScope + " AND EventName = 'internal_user')"

// nonActivity are the events that carry a user id without that user doing
// anything: org-level billing and footprint events that name the org's
// owner, a claimable deploy's anonymous account, and the internal-user
// marker (the product dashboards' "what counts as active"). They count as
// activity only when a query names them in Events.
var nonActivity = []string{
	"billing_subscription_state", "hosted_footprint", "subscription_started", "subscription_changed",
	"subscription_canceled", "subscription_past_due", "topup_purchased", "coupon_redeemed",
	"claimable_account_created", "internal_user",
}

// periodsPerRead is how many periods of p one read covers.
func periodsPerRead(p gtm.AnalyticsPeriod) int {
	n := int(MaxSQLWindow / p.Duration())
	if n < 1 {
		n = 1
	}
	return n
}

// periodReads splits q's window into reads of whole periods, newest first,
// each within MaxSQLWindow. q is resolved and validated.
func periodReads(q gtm.AnalyticsQuery) []gtm.AnalyticsQuery {
	period, per := q.Period.Duration(), periodsPerRead(q.Period)
	var reads []gtm.AnalyticsQuery
	for left, end := q.Periods(), q.To; left > 0; {
		n := min(per, left)
		r := q
		r.Events = append([]string(nil), q.Events...)
		r.To, r.From = end, end.Add(-time.Duration(n)*period)
		reads = append(reads, r)
		end, left = r.From, left-n
	}
	return reads
}

// periodSQL is the statement for one read of active_users or retention: q's
// window is whole periods, at most MaxSQLWindow.
func periodSQL(q gtm.AnalyticsQuery) string {
	periodNanos := strconv.FormatInt(q.Period.Duration().Nanoseconds(), 10)
	// back is a row's period index, counted back from {to}: 0 is
	// [to - period, to).
	back := "intDiv(toUnixTimestamp64Nano({to:DateTime64(9)}) - 1 - toUnixTimestamp64Nano(Timestamp), " + periodNanos + ")"
	activity := "EventName NOT IN (" + lits(nonActivity) + ")"
	if len(q.Events) > 0 {
		activity = "EventName IN (" + lits(q.Events) + ")"
	}
	people := "UserId != '' AND " + internalUsers + " AND " + activity
	if q.Template == gtm.AnalyticsActiveUsers {
		return "SELECT toString(back) AS " + periodColumn + ", " + hide("n") + " AS " + usersColumn + "\n" +
			"FROM (\n" +
			"  SELECT " + back + " AS back, uniqExact(UserId) AS n\n" +
			"  FROM product_events\n" +
			"  WHERE " + scope + " AND " + people + "\n" +
			"  GROUP BY back\n" +
			")"
	}
	// retention: each user's active periods, the one before the window's
	// first included (index Periods()), then per period the users in it and
	// in the one before.
	lookback := "Timestamp >= {from:DateTime64(9)} - toIntervalSecond(" + strconv.FormatInt(int64(q.Period.Duration()/time.Second), 10) + ")" +
		" AND Timestamp < {to:DateTime64(9)} AND " + envScope
	return "SELECT toString(back) AS " + periodColumn + ", " + hide("a") + " AS " + usersColumn + ", " + hide("r") + " AS " + retainedColumn +
		", " + hide("c") + " AS " + churnedColumn + ", " + hide("w") + " AS " + newColumn + "\n" +
		"FROM (\n" +
		"  SELECT back, countIf(has(ps, back)) AS a, countIf(has(ps, back) AND has(ps, back + 1)) AS r,\n" +
		"    countIf(has(ps, back + 1) AND NOT has(ps, back)) AS c, countIf(has(ps, back) AND NOT has(ps, back + 1)) AS w\n" +
		"  FROM (\n" +
		"    SELECT groupUniqArray(" + back + ") AS ps\n" +
		"    FROM product_events\n" +
		"    WHERE " + lookback + " AND " + people + "\n" +
		"    GROUP BY UserId\n" +
		"  )\n" +
		"  ARRAY JOIN range(" + strconv.Itoa(q.Periods()) + ") AS back\n" +
		"  GROUP BY back\n" +
		")"
}

// hide is count as an Int64, or hiddenValue when 1 or 2 people are in it:
// the threshold is applied in ClickHouse, so a small count never leaves it.
func hide(count string) string {
	k := strconv.Itoa(MinGroupPeople)
	return "if(" + count + " > 0 AND " + count + " < " + k + ", toInt64(" + strconv.Itoa(hiddenValue) + "), toInt64(" + count + "))"
}

// periodCounts are a period template's numeric columns, with the flag each
// sets when withheld.
func periodCounts(t gtm.AnalyticsTemplate) []struct {
	column string
	flag   gtm.HiddenCounts
	set    func(*gtm.AnalyticsRow, int64)
} {
	type c = struct {
		column string
		flag   gtm.HiddenCounts
		set    func(*gtm.AnalyticsRow, int64)
	}
	cols := []c{{usersColumn, gtm.HiddenCount, func(r *gtm.AnalyticsRow, v int64) { r.Count = v }}}
	if t == gtm.AnalyticsRetention {
		cols = append(cols,
			c{retainedColumn, gtm.HiddenRetained, func(r *gtm.AnalyticsRow, v int64) { r.Retained = v }},
			c{churnedColumn, gtm.HiddenChurned, func(r *gtm.AnalyticsRow, v int64) { r.Churned = v }},
			c{newColumn, gtm.HiddenNew, func(r *gtm.AnalyticsRow, v int64) { r.New = v }},
		)
	}
	return cols
}

// decodePeriods reads one read's answer as its periods' rows, oldest first,
// one per period (a period with no row had no one), and the number of
// counts withheld.
func decodePeriods(q gtm.AnalyticsQuery, resp *obsv1.QueryPanelResponse) ([]gtm.AnalyticsRow, int, error) {
	period, n := q.Period.Duration(), q.Periods()
	cols := periodCounts(q.Template)
	at := make(map[string]int, len(resp.GetColumns()))
	for i, c := range resp.GetColumns() {
		at[c] = i
	}
	for _, c := range cols {
		if _, ok := at[c.column]; !ok {
			return nil, 0, fmt.Errorf("%s: no %s column", q.Template, c.column)
		}
	}
	rows := make([]gtm.AnalyticsRow, n)
	for i := range rows {
		back := n - 1 - i
		rows[i].PeriodStart = q.To.Add(-time.Duration(back+1) * period).UTC()
		rows[i].PeriodEnd = q.To.Add(-time.Duration(back) * period).UTC()
	}
	seen := make(map[int]bool, n)
	hidden := 0
	for _, r := range resp.GetRows() {
		back, err := strconv.Atoi(r.GetGroup()[periodColumn])
		if err != nil || back < 0 || back >= n || seen[back] {
			return nil, 0, fmt.Errorf("%s: period %q", q.Template, r.GetGroup()[periodColumn])
		}
		seen[back] = true
		missing := make(map[int]bool, len(r.GetMissingValueIndexes()))
		for _, m := range r.GetMissingValueIndexes() {
			missing[int(m)] = true
		}
		row := &rows[n-1-back]
		for _, c := range cols {
			i := at[c.column]
			if i >= len(r.GetValues()) || missing[i] {
				return nil, 0, fmt.Errorf("%s: no %s value", q.Template, c.column)
			}
			v := r.GetValues()[i]
			switch {
			case v == hiddenValue:
				row.Hidden |= c.flag
				hidden++
			case v < 0 || v != float64(int64(v)):
				return nil, 0, fmt.Errorf("%s: %s = %v", q.Template, c.column, v)
			case v > 0 && v < MinGroupPeople:
				// The statement withholds these; a count that arrives
				// anyway is withheld here.
				row.Hidden |= c.flag
				hidden++
			default:
				c.set(row, int64(v))
			}
		}
	}
	return rows, hidden, nil
}

// suppressRetention withholds the related cohort series if any count is small.
// Both users = retained + new and previous users = retained + churned link
// cells across periods. Suppressing the whole connected series avoids disclosing
// a complement through another period, including across read boundaries.
// Run only after joining every read, never independently on chunks.
func suppressRetention(rows []gtm.AnalyticsRow) int {
	hasHidden := false
	for _, r := range rows {
		hasHidden = hasHidden || r.Hidden != 0
	}
	if !hasHidden {
		return 0
	}
	added := 0
	for i := range rows {
		r := &rows[i]
		for _, c := range periodCounts(gtm.AnalyticsRetention) {
			if !r.Hidden.Has(c.flag) {
				added++
			}
			r.Hidden |= c.flag
			c.set(r, 0)
		}
	}
	return added
}

// sortPeriods puts period rows oldest first.
func sortPeriods(rows []gtm.AnalyticsRow) {
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].PeriodStart.Before(rows[j].PeriodStart) })
}
