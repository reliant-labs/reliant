package obsquery

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

// Every statement is a sql panel over the browser SDK's webvitals spans: it
// passes the read-only guard, binds the env and service scope the way every
// client statement does, and reads one row past the table's limit.
func TestVitalsStatementsAreScopedSQLPanels(t *testing.T) {
	for _, by := range []VitalsBy{"", VitalsByRoute, VitalsByRelease} {
		sts, err := VitalsQuery{By: by, Limit: 7, Range: 7 * 24 * time.Hour}.Statements()
		if err != nil {
			t.Fatalf("by %q: %v", by, err)
		}
		want := string(by)
		if by == "" {
			want = string(VitalsByRoute)
		}
		if len(sts) != 2 || sts[0].Purpose != "totals" || sts[1].Purpose != want {
			t.Fatalf("by %q: statements %+v, want totals then %s", by, sts, want)
		}
		for _, st := range sts {
			c := compileTraffic(t, st.SQL) // the guard and the scope binding
			if c.Params["env_ids"] != "['env-1']" {
				t.Errorf("%s: env_ids = %q", st.Purpose, c.Params["env_ids"])
			}
			for _, w := range []string{
				"FROM otel_traces", "SpanName = 'webvitals'", "ResourceAttributes['rum.sessionId'] != ''",
				"has({env_ids:Array(String)}, ResourceAttributes['reliant.env.id'])",
				"has({envs:Array(String)}, ResourceAttributes['deployment.environment.name'])",
				"has({services:Array(String)}, ServiceName)",
				"quantileIf(0.75)(toFloat64OrZero(SpanAttributes['lcp'])",
				"countIf(SpanAttributes['ttfb'] != '') AS ttfb_samples",
			} {
				if !strings.Contains(st.SQL, w) {
					t.Errorf("by %q %s: missing %q\n%s", by, st.Purpose, w, st.SQL)
				}
			}
		}
		if !strings.HasSuffix(sts[1].SQL, "LIMIT 8") {
			t.Errorf("by %q: the table reads limit+1 rows:\n%s", by, sts[1].SQL)
		}
	}
	route, _ := VitalsQuery{}.Statements()
	release, _ := VitalsQuery{By: VitalsByRelease}.Statements()
	if !strings.Contains(route[1].SQL, "path(SpanAttributes['location.href'])") || !strings.Contains(route[1].SQL, "ORDER BY count() DESC") {
		t.Errorf("route table groups by the page's path, busiest first:\n%s", route[1].SQL)
	}
	if !strings.Contains(release[1].SQL, "ResourceAttributes['service.version']") || !strings.Contains(release[1].SQL, "ORDER BY max(Timestamp) DESC") {
		t.Errorf("release table groups by service.version, last observed first:\n%s", release[1].SQL)
	}
	if !strings.HasSuffix(route[1].SQL, "LIMIT 21") {
		t.Errorf("the default limit is %d:\n%s", DefaultVitalsLimit, route[1].SQL)
	}
}

func TestVitalsQueryRefusesWhatItCannotRead(t *testing.T) {
	for name, q := range map[string]VitalsQuery{
		"by":    {By: "page"},
		"limit": {Limit: MaxVitalsLimit + 1},
		"neg":   {Limit: -1},
		"range": {Range: MaxRangeVitals + time.Hour},
	} {
		if _, err := q.Statements(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

// The grades are web.dev's: good at or below the first bound, poor above the
// second, needs-improvement between them, inclusive of the second.
func TestVitalGrades(t *testing.T) {
	by := map[string]Vital{}
	for _, v := range Vitals {
		by[v.Name] = v
	}
	for _, c := range []struct {
		metric string
		p75    float64
		want   string
	}{
		{"lcp", 2500, VitalGood}, {"lcp", 2501, VitalNeedsImprovement}, {"lcp", 4000, VitalNeedsImprovement}, {"lcp", 4001, VitalPoor},
		{"inp", 200, VitalGood}, {"inp", 500, VitalNeedsImprovement}, {"inp", 501, VitalPoor},
		{"cls", 0.1, VitalGood}, {"cls", 0.25, VitalNeedsImprovement}, {"cls", 0.26, VitalPoor},
		{"fcp", 1800, VitalGood}, {"fcp", 3001, VitalPoor},
		{"ttfb", 800, VitalGood}, {"ttfb", 1000, VitalNeedsImprovement}, {"ttfb", 1801, VitalPoor},
	} {
		if got := by[c.metric].Grade(c.p75); got != c.want {
			t.Errorf("%s %v = %s, want %s", c.metric, c.p75, got, c.want)
		}
	}
	if len(Vitals) != 5 || Vitals[0].Name != "lcp" || Vitals[2].Name != "cls" || Vitals[2].Unit != "" {
		t.Errorf("Vitals = %+v", Vitals)
	}
}

// A metric with no measurement has no p75 and no grade; one with some is
// graded before its display value is rounded.
func TestParseVitals(t *testing.T) {
	// samples then p75, in Vitals' order: lcp, inp, cls, fcp, ttfb.
	vals := []any{uint64(120), 2500.4, uint64(0), 0.0, uint64(118), 0.10049, uint64(121), 3200.6, uint64(121), math.NaN()}
	totals, err := ParseVitalsTotals(&fakeRows{rows: [][]any{append([]any{"shop-web"}, vals...)}})
	if err != nil {
		t.Fatal(err)
	}
	table, err := ParseVitalsTable(&fakeRows{rows: [][]any{append([]any{"shop-web", "/pricing"}, vals...)}})
	if err != nil {
		t.Fatal(err)
	}
	if len(totals) != 1 || totals[0].Key != "" || len(table) != 1 || table[0].Key != "/pricing" {
		t.Fatalf("totals %+v, table %+v", totals, table)
	}
	r := table[0]
	if r.Service != "shop-web" || r.LCP.P75 == nil || *r.LCP.P75 != 2500 || r.LCP.Grade != VitalNeedsImprovement || r.LCP.Samples != 120 {
		t.Errorf("lcp = %+v", r.LCP)
	}
	if r.INP.P75 != nil || r.INP.Grade != "" || r.INP.Samples != 0 {
		t.Errorf("inp with no sample = %+v, want no p75 and no grade", r.INP)
	}
	if r.CLS.P75 == nil || *r.CLS.P75 != 0.1 || r.CLS.Grade != VitalNeedsImprovement {
		t.Errorf("cls = %+v, want 0.1 needs-improvement (rounded display)", r.CLS)
	}
	if r.FCP.P75 == nil || *r.FCP.P75 != 3201 || r.FCP.Grade != VitalPoor {
		t.Errorf("fcp = %+v, want 3201 poor", r.FCP)
	}
	if r.TTFB.P75 != nil || r.TTFB.Samples != 121 {
		t.Errorf("ttfb with a nan p75 = %+v, want no p75", r.TTFB)
	}
}

// Fractional p75s just above either threshold must not be promoted by
// rounding, for every metric (including unitless CLS).
func TestVitalReadingGradesBeforeRounding(t *testing.T) {
	for _, v := range Vitals {
		t.Run(v.Name, func(t *testing.T) {
			delta := 0.4
			if v.Unit == "" {
				delta = 0.00049
			}
			for _, c := range []struct {
				bound float64
				grade string
			}{
				{v.Good, VitalNeedsImprovement},
				{v.Poor, VitalPoor},
			} {
				r := v.reading(1, c.bound+delta)
				if r.P75 == nil || *r.P75 != c.bound || r.Grade != c.grade {
					t.Errorf("p75 %v: reading %+v, want display %v and grade %s", c.bound+delta, r, c.bound, c.grade)
				}
			}
		})
	}
}

func TestVitalsColumnGettersReturnFreshSlices(t *testing.T) {
	for _, c := range []struct {
		name   string
		get    func() []string
		legacy []string
	}{
		{"totals", GetVitalsTotalsColumns, VitalsTotalsColumns},
		{"table", GetVitalsTableColumns, VitalsTableColumns},
	} {
		t.Run(c.name, func(t *testing.T) {
			cols := c.get()
			if !slices.Equal(cols, c.legacy) {
				t.Fatalf("columns %v, want legacy columns %v", cols, c.legacy)
			}
			cols[0] = "changed"
			if c.legacy[0] != "service" || !slices.Equal(c.get(), c.legacy) {
				t.Fatal("mutating a getter's result changed shared columns")
			}
		})
	}
}

// The column lists name what the statements select, in order.
func TestVitalsColumnsMatchTheStatements(t *testing.T) {
	for _, c := range []struct {
		sql  string
		cols []string
	}{
		{VitalsTotalsSQL(), GetVitalsTotalsColumns()},
		{VitalsByRouteSQL(), GetVitalsTableColumns()},
		{VitalsTotalsSQL(), VitalsTotalsColumns},
		{VitalsByRouteSQL(), VitalsTableColumns},
	} {
		at := 0
		for _, col := range c.cols {
			i := strings.Index(c.sql[at:], "AS "+col)
			if i < 0 {
				t.Fatalf("column %s missing or out of order in\n%s", col, c.sql)
			}
			at += i
		}
	}
}
