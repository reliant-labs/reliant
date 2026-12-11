// Copyright (c) 2026 Reliant Labs

package analytics

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/dashspec"

	obsv1 "github.com/reliant-labs/reliant/gen/controlplane/services/observability/v1"
	"github.com/reliant-labs/reliant/internal/gtm"
)

const day = 24 * time.Hour

// periodQuery is a resolved active_users or retention query of n periods
// ending at to.
func periodQuery(t gtm.AnalyticsTemplate, p gtm.AnalyticsPeriod, n int, events ...string) gtm.AnalyticsQuery {
	return gtm.AnalyticsQuery{Template: t, Period: p, Events: events, From: to.Add(-time.Duration(n) * p.Duration()), To: to, Limit: gtm.MaxAnalyticsRows}
}

// periodQueries are one read per period template, the golden SQL's inputs.
var periodQueries = map[string]gtm.AnalyticsQuery{
	"active_users_day":      periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodDay, 14),
	"active_users_week":     periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodWeek, 4, "chat.started", "project_created"),
	"active_users_month":    periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodMonth, 1),
	"retention_week":        periodQuery(gtm.AnalyticsRetention, gtm.PeriodWeek, 4),
	"retention_month_event": periodQuery(gtm.AnalyticsRetention, gtm.PeriodMonth, 1, "chat.started"),
}

func TestPeriodGoldenSQL(t *testing.T) {
	for name, q := range periodQueries {
		t.Run(name, func(t *testing.T) {
			if err := validate(tenantZero, q); err != nil {
				t.Fatalf("validate: %v", err)
			}
			if reads := periodReads(q); len(reads) != 1 {
				t.Fatalf("a golden query is one read, got %d", len(reads))
			}
			got := buildSQL(q) + "\n"
			path := filepath.Join("testdata", name+".sql")
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read golden (go test -update to write it): %v", err)
			}
			if got != string(want) {
				t.Errorf("SQL differs from %s:\n--- got\n%s--- want\n%s", path, got, want)
			}
		})
	}
}

// TestPeriodTemplatesPassTheControlPlaneGuard: every read of every shape
// passes QueryPanel's statement guard.
func TestPeriodTemplatesPassTheControlPlaneGuard(t *testing.T) {
	for name, q := range periodQueries {
		if err := dashspec.CheckSQL(buildSQL(q)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestPeriodTemplatesReturnOnlyCounts: the outermost SELECT returns the
// period index and counts, each through the k threshold, and nothing else;
// every read of product_events is narrowed by environment, and every count
// of people drops anonymous and internal users.
func TestPeriodTemplatesReturnOnlyCounts(t *testing.T) {
	for name, q := range periodQueries {
		sql := buildSQL(q)
		outer := sql[:strings.Index(sql, "\n")]
		cols := []string{usersColumn}
		if q.Template == gtm.AnalyticsRetention {
			cols = append(cols, retainedColumn, churnedColumn, newColumn)
		}
		want := "SELECT toString(back) AS " + periodColumn
		for _, c := range cols {
			if !strings.Contains(outer, ", if(") || !strings.Contains(outer, "AS "+c) {
				t.Errorf("%s: %s not returned through the threshold: %s", name, c, outer)
			}
		}
		if !strings.HasPrefix(outer, want) {
			t.Errorf("%s: returns %q", name, outer)
		}
		// Each returned count is hide(x): every "AS <col>" follows a
		// threshold, and no column name hints at an identifier.
		as := regexp.MustCompile(`AS ([A-Za-z_]+)`).FindAllStringSubmatch(outer, -1)
		if len(as) != 1+len(cols) {
			t.Errorf("%s: returns %d columns, want %d: %s", name, len(as), 1+len(cols), outer)
		}
		if n := strings.Count(outer, "> 0 AND "); n != len(cols) || strings.Count(outer, "< 3, toInt64(-1)") != len(cols) {
			t.Errorf("%s: %d thresholds for %d counts: %s", name, n, len(cols), outer)
		}
		if strings.Contains(outer, "UserId") || strings.Contains(outer, "ps") {
			t.Errorf("%s: the outer SELECT names a user or their periods: %s", name, outer)
		}
		reads := strings.Count(sql, "FROM product_events")
		if reads != 2 { // the activity read and the internal-user exclusion
			t.Errorf("%s: %d product_events reads:\n%s", name, reads, sql)
		}
		if strings.Count(sql, envScope) != reads {
			t.Errorf("%s: every read must be narrowed by environment:\n%s", name, sql)
		}
		if !strings.Contains(sql, "UserId != '' AND "+internalUsers) {
			t.Errorf("%s: counts anonymous or internal users:\n%s", name, sql)
		}
		if len(q.Events) == 0 && !strings.Contains(sql, "EventName NOT IN ('billing_subscription_state'") {
			t.Errorf("%s: counts billing events as activity:\n%s", name, sql)
		}
		if len(q.Events) > 0 && !strings.Contains(sql, "EventName IN ("+lits(q.Events)+")") {
			t.Errorf("%s: does not filter by events:\n%s", name, sql)
		}
		for _, banned := range []string{"SessionId", "VisitorId", "DayVisitor", "OrgId", "TraceId", "Props"} {
			if strings.Contains(sql, banned) {
				t.Errorf("%s: mentions %s:\n%s", name, banned, sql)
			}
		}
	}
}

func TestDaysWindowResolution(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 123456789, time.UTC)
	for _, tc := range []struct {
		period gtm.AnalyticsPeriod
		days   int
		want   int
	}{
		{gtm.PeriodDay, 30, 30},
		{gtm.PeriodWeek, 7, 1},
		{gtm.PeriodMonth, 90, 3},
	} {
		for _, template := range []gtm.AnalyticsTemplate{gtm.AnalyticsActiveUsers, gtm.AnalyticsRetention} {
			if template == gtm.AnalyticsRetention && tc.period == gtm.PeriodDay {
				continue // retention supports week and month only
			}
			t.Run(string(template)+"/"+string(tc.period), func(t *testing.T) {
				q := gtm.AnalyticsQuery{
					Template: template, Period: tc.period,
					From: now.Add(-time.Duration(tc.days) * day), To: now,
				}.Resolve(now)
				if err := q.Validate(); err != nil {
					t.Fatal(err)
				}
				if q.Periods() != tc.want || !q.To.Equal(now.Truncate(time.Second)) ||
					!q.From.Equal(q.To.Add(-time.Duration(tc.days)*day)) {
					t.Fatalf("resolved [%v, %v): %d periods, want %d", q.From, q.To, q.Periods(), tc.want)
				}
			})
		}
	}
}

func TestPeriodReads(t *testing.T) {
	for name, tc := range map[string]struct {
		q     gtm.AnalyticsQuery
		reads []int // periods per read, newest first
	}{
		"90 days":    {periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodDay, 90), []int{30, 30, 30}},
		"31 days":    {periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodDay, 31), []int{30, 1}},
		"1 day":      {periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodDay, 1), []int{1}},
		"52 weeks":   {periodQuery(gtm.AnalyticsRetention, gtm.PeriodWeek, 52), []int{4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4}},
		"6 weeks":    {periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodWeek, 6), []int{4, 2}},
		"13 months":  {periodQuery(gtm.AnalyticsRetention, gtm.PeriodMonth, 13), []int{1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1}},
		"one month":  {periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodMonth, 1), []int{1}},
		"two months": {periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodMonth, 2), []int{1, 1}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validate(tenantZero, tc.q); err != nil {
				t.Fatal(err)
			}
			reads := periodReads(tc.q)
			if len(reads) != len(tc.reads) {
				t.Fatalf("%d reads, want %d", len(reads), len(tc.reads))
			}
			end := tc.q.To
			for i, r := range reads {
				if !r.To.Equal(end) || r.Periods() != tc.reads[i] {
					t.Errorf("read %d: [%v, %v) of %d periods; want to %v, %d periods", i, r.From, r.To, r.Periods(), end, tc.reads[i])
				}
				if r.To.Sub(r.From) > MaxSQLWindow {
					t.Errorf("read %d is %v, over the control plane's cap", i, r.To.Sub(r.From))
				}
				if err := validate(tenantZero, r); err != nil {
					t.Errorf("read %d: %v", i, err)
				}
				end = r.From
			}
			if !end.Equal(tc.q.From) {
				t.Errorf("the reads end at %v, want the window's start %v", end, tc.q.From)
			}
		})
	}
}

// periodRows is a period template's answer: one row per (index, counts).
func periodRows(t gtm.AnalyticsTemplate, rows map[string][]float64) *obsv1.QueryPanelResponse {
	resp := &obsv1.QueryPanelResponse{Kind: "sql", Columns: []string{usersColumn}}
	if t == gtm.AnalyticsRetention {
		resp.Columns = append(resp.Columns, retainedColumn, churnedColumn, newColumn)
	}
	for back, v := range rows {
		resp.Rows = append(resp.Rows, &obsv1.PanelTableRow{Group: map[string]string{periodColumn: back}, Values: v})
	}
	return resp
}

func TestDecodePeriods(t *testing.T) {
	q := periodQuery(gtm.AnalyticsRetention, gtm.PeriodWeek, 3)
	rows, hidden, err := decodePeriods(q, periodRows(q.Template, map[string][]float64{
		"0": {10, 6, -1, 4},
		"2": {5, 0, 0, 5},
	}))
	if err != nil {
		t.Fatal(err)
	}
	week := 7 * day
	want := []gtm.AnalyticsRow{
		{PeriodStart: to.Add(-3 * week), PeriodEnd: to.Add(-2 * week), Count: 5, New: 5},
		{PeriodStart: to.Add(-2 * week), PeriodEnd: to.Add(-week)}, // no one: no row
		{PeriodStart: to.Add(-week), PeriodEnd: to, Count: 10, Retained: 6, New: 4, Hidden: gtm.HiddenChurned},
	}
	if len(rows) != len(want) || hidden != 1 {
		t.Fatalf("rows = %+v, hidden = %d", rows, hidden)
	}
	for i := range want {
		if rows[i] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, rows[i], want[i])
		}
	}

	t.Run("a small count that arrives anyway is withheld", func(t *testing.T) {
		q := periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodDay, 1)
		rows, hidden, err := decodePeriods(q, periodRows(q.Template, map[string][]float64{"0": {2}}))
		if err != nil || hidden != 1 || rows[0].Count != 0 || !rows[0].Hidden.Has(gtm.HiddenCount) {
			t.Fatalf("rows = %+v, hidden = %d, err = %v", rows, hidden, err)
		}
	})
	for name, resp := range map[string]*obsv1.QueryPanelResponse{
		"index past the read":   periodRows(gtm.AnalyticsActiveUsers, map[string][]float64{"3": {5}}),
		"negative index":        periodRows(gtm.AnalyticsActiveUsers, map[string][]float64{"-1": {5}}),
		"index not a number":    periodRows(gtm.AnalyticsActiveUsers, map[string][]float64{"u-1": {5}}),
		"negative count":        periodRows(gtm.AnalyticsActiveUsers, map[string][]float64{"0": {-7}}),
		"fractional count":      periodRows(gtm.AnalyticsActiveUsers, map[string][]float64{"0": {4.5}}),
		"missing value":         periodRows(gtm.AnalyticsActiveUsers, map[string][]float64{"0": {}}),
		"no users column":       {Kind: "sql", Columns: []string{"events"}},
		"retention short a col": periodRows(gtm.AnalyticsActiveUsers, nil),
	} {
		t.Run(name, func(t *testing.T) {
			q := periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodDay, 3)
			if name == "retention short a col" {
				q = periodQuery(gtm.AnalyticsRetention, gtm.PeriodWeek, 3)
			}
			if _, _, err := decodePeriods(q, resp); err == nil {
				t.Fatal("decoded")
			}
		})
	}
	t.Run("duplicate index", func(t *testing.T) {
		resp := periodRows(gtm.AnalyticsActiveUsers, map[string][]float64{"0": {5}})
		resp.Rows = append(resp.Rows, resp.Rows[0])
		if _, _, err := decodePeriods(periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodDay, 3), resp); err == nil {
			t.Fatal("decoded")
		}
	})
}

// answerCP answers each QueryPanel request with answer(request).
type answerCP struct {
	reqs   []*obsv1.QueryPanelRequest
	answer func(*obsv1.QueryPanelRequest) (*obsv1.QueryPanelResponse, error)
}

func (a *answerCP) QueryPanel(_ context.Context, req *connect.Request[obsv1.QueryPanelRequest]) (*connect.Response[obsv1.QueryPanelResponse], error) {
	a.reqs = append(a.reqs, req.Msg)
	resp, err := a.answer(req.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

func TestPeriodQueryJoinsReads(t *testing.T) {
	q := periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodMonth, 3)
	cp := &answerCP{answer: func(req *obsv1.QueryPanelRequest) (*obsv1.QueryPanelResponse, error) {
		// Each month's users are its end's day of the year, so a row says
		// which read it came from.
		n := float64(req.GetScope().GetTimeRange().GetEnd().AsTime().YearDay())
		return periodRows(gtm.AnalyticsActiveUsers, map[string][]float64{"0": {n}}), nil
	}}
	res, err := newTestClient(cp, testToken, nil).Query(context.Background(), testUser, tenantZero, q)
	if err != nil {
		t.Fatal(err)
	}
	if len(cp.reqs) != 3 {
		t.Fatalf("%d reads, want one a month", len(cp.reqs))
	}
	for i, req := range cp.reqs {
		tr := req.GetScope().GetTimeRange()
		if d := tr.GetEnd().AsTime().Sub(tr.GetStart().AsTime()); d != 30*day {
			t.Errorf("read %d spans %v", i, d)
		}
		if req.GetPanel().GetKind() != "sql" || req.GetScope().GetOrgId() != tenantZero {
			t.Errorf("read %d: %+v", i, req)
		}
	}
	if len(res.Rows) != 3 || res.Template != gtm.AnalyticsActiveUsers || !res.From.Equal(q.From) || !res.To.Equal(q.To) {
		t.Fatalf("result = %+v", res)
	}
	for i, r := range res.Rows {
		if r.PeriodEnd.Sub(r.PeriodStart) != 30*day || r.Count != int64(r.PeriodEnd.YearDay()) {
			t.Errorf("row %d = %+v", i, r)
		}
		if i > 0 && !r.PeriodStart.Equal(res.Rows[i-1].PeriodEnd) {
			t.Errorf("row %d does not follow row %d", i, i-1)
		}
	}
	if !res.Rows[0].PeriodStart.Equal(q.From) || !res.Rows[2].PeriodEnd.Equal(q.To) {
		t.Errorf("rows span [%v, %v), want the window", res.Rows[0].PeriodStart, res.Rows[2].PeriodEnd)
	}
}

func TestPeriodQueryFailsWhole(t *testing.T) {
	q := periodQuery(gtm.AnalyticsRetention, gtm.PeriodWeek, 8)
	calls := 0
	cp := &answerCP{answer: func(*obsv1.QueryPanelRequest) (*obsv1.QueryPanelResponse, error) {
		calls++
		if calls == 2 {
			return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("quota for 10.0.0.9"))
		}
		return periodRows(gtm.AnalyticsRetention, map[string][]float64{"0": {9, 3, 3, 6}}), nil
	}}
	var log bytes.Buffer
	res, err := newTestClient(cp, testToken, &log).Query(context.Background(), testUser, tenantZero, q)
	if !errors.Is(err, errQuotaExhausted) || len(res.Rows) != 0 {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if strings.Contains(err.Error(), "10.0.0.9") {
		t.Fatalf("err = %v", err)
	}

	cp = &answerCP{answer: func(*obsv1.QueryPanelRequest) (*obsv1.QueryPanelResponse, error) {
		return periodRows(gtm.AnalyticsRetention, map[string][]float64{"9": {9, 3, 3, 6}}), nil
	}}
	if _, err := newTestClient(cp, testToken, &log).Query(context.Background(), testUser, tenantZero, q); !errors.Is(err, errBadResponse) {
		t.Fatalf("err = %v", err)
	}
}

func TestPeriodHiddenCountsAddUp(t *testing.T) {
	q := periodQuery(gtm.AnalyticsRetention, gtm.PeriodWeek, 8)
	cp := &answerCP{answer: func(*obsv1.QueryPanelRequest) (*obsv1.QueryPanelResponse, error) {
		return periodRows(gtm.AnalyticsRetention, map[string][]float64{"0": {4, -1, 0, -1}, "1": {-1, 0, 0, -1}}), nil
	}}
	res, err := newTestClient(cp, testToken, nil).Query(context.Background(), testUser, tenantZero, q)
	if err != nil {
		t.Fatal(err)
	}
	if res.HiddenGroups != 32 || len(res.Rows) != 8 {
		t.Fatalf("hidden = %d, rows = %d", res.HiddenGroups, len(res.Rows))
	}
	for _, r := range res.Rows {
		if r.Count == 1 || r.Count == 2 || r.Retained == 1 || r.Retained == 2 || r.New == 1 || r.New == 2 || r.Churned == 1 || r.Churned == 2 {
			t.Errorf("a small count reached a row: %+v", r)
		}
	}
}

func TestRetentionComplementarySuppression(t *testing.T) {
	for _, tc := range []struct {
		name   string
		counts []float64
	}{
		{"small new", []float64{10, 9, 3, -1}},
		{"small retained", []float64{10, -1, 9, 9}},
		{"small churned", []float64{10, 9, -1, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Five weeks requires two reads. Put the small cohort next to
			// their boundary, with otherwise visible counts on both sides.
			q := periodQuery(gtm.AnalyticsRetention, gtm.PeriodWeek, 5)
			calls := 0
			cp := &answerCP{answer: func(*obsv1.QueryPanelRequest) (*obsv1.QueryPanelResponse, error) {
				calls++
				if calls == 1 {
					return periodRows(q.Template, map[string][]float64{
						"0": {12, 9, 3, 3}, "1": {12, 9, 3, 3},
						"2": {12, 9, 3, 3}, "3": tc.counts,
					}), nil
				}
				return periodRows(q.Template, map[string][]float64{"0": {12, 9, 3, 3}}), nil
			}}
			res, err := newTestClient(cp, testToken, nil).Query(context.Background(), testUser, tenantZero, q)
			if err != nil {
				t.Fatal(err)
			}
			if calls != 2 || len(res.Rows) != 5 || res.HiddenGroups != 20 {
				t.Fatalf("calls=%d, result=%+v", calls, res)
			}
			for _, r := range res.Rows {
				if r.Hidden != gtm.HiddenCount|gtm.HiddenRetained|gtm.HiddenChurned|gtm.HiddenNew ||
					r.Count != 0 || r.Retained != 0 || r.Churned != 0 || r.New != 0 {
					t.Fatalf("reconstructing count escaped: %+v", r)
				}
			}
		})
	}
	t.Run("visible series stays visible", func(t *testing.T) {
		rows := []gtm.AnalyticsRow{{Count: 12, Retained: 9, Churned: 3, New: 3}}
		if added := suppressRetention(rows); added != 0 || rows[0].Count != 12 || rows[0].Hidden != 0 {
			t.Fatalf("added=%d rows=%+v", added, rows)
		}
	})
}

func TestPeriodWindowCaps(t *testing.T) {
	for name, tc := range map[string]struct {
		q     gtm.AnalyticsQuery
		field string
	}{
		"91 days":             {periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodDay, 91), "window"},
		"53 weeks":            {periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodWeek, 53), "window"},
		"14 months":           {periodQuery(gtm.AnalyticsRetention, gtm.PeriodMonth, 14), "window"},
		"no period":           {periodQuery(gtm.AnalyticsActiveUsers, "", 1), "period"},
		"retention by day":    {periodQuery(gtm.AnalyticsRetention, gtm.PeriodDay, 3), "period"},
		"a year period":       {periodQuery(gtm.AnalyticsActiveUsers, "year", 1), "period"},
		"period on counts":    {gtm.AnalyticsQuery{Template: gtm.AnalyticsEventCounts, Period: gtm.PeriodDay, From: from, To: to, Limit: 5}, "period"},
		"a property":          {with(periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodDay, 2), func(q *gtm.AnalyticsQuery) { q.Property = "plan" }), "property"},
		"limit under periods": {with(periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodDay, 20), func(q *gtm.AnalyticsQuery) { q.Limit = 10 }), "limit"},
		"eleven events":       {periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodDay, 2, "a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"), "events"},
		"under one period": {with(periodQuery(gtm.AnalyticsActiveUsers, gtm.PeriodWeek, 1), func(q *gtm.AnalyticsQuery) {
			q.From = q.To.Add(-6 * day)
		}), "window"},
	} {
		t.Run(name, func(t *testing.T) {
			cp := &fakeCP{}
			_, err := newTestClient(cp, testToken, nil).Query(context.Background(), testUser, tenantZero, tc.q)
			var ve *gtm.ValidationError
			if !errors.As(err, &ve) || ve.Field != tc.field {
				t.Fatalf("err = %v, want a %s ValidationError", err, tc.field)
			}
			if len(cp.reqs) != 0 {
				t.Fatal("called the control plane")
			}
		})
	}
}

// with is q changed by f, its events copied.
func with(q gtm.AnalyticsQuery, f func(*gtm.AnalyticsQuery)) gtm.AnalyticsQuery {
	q.Events = append([]string(nil), q.Events...)
	f(&q)
	return q
}
