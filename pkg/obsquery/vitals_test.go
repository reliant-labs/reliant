package obsquery

import (
	"errors"
	"math"
	"os"
	"regexp"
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
	// then each metric's bot samples.
	vals := []any{uint64(120), 2500.4, uint64(0), 0.0, uint64(118), 0.10049, uint64(121), 3200.6, uint64(121), math.NaN(),
		uint64(162), uint64(0), uint64(3), uint64(0), uint64(7)}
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
	if r.LCP.BotSamples != 162 || r.INP.BotSamples != 0 || r.CLS.BotSamples != 3 || r.TTFB.BotSamples != 7 || totals[0].LCP.BotSamples != 162 {
		t.Errorf("bot samples = %+v, want each metric's own count", r)
	}
}

// The default read is what every vitals read was before there was a class
// (testdata/vitals_default_v1.golden.sql, written by that code): the same
// scope, samples, p75s, rows and order. It only counts the bots beside them.
func TestVitalsDefaultStatementsAreUnchanged(t *testing.T) {
	golden, err := os.ReadFile("testdata/vitals_default_v1.golden.sql")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, part := range strings.Split(string(golden), "-- ")[1:] {
		purpose, sql, _ := strings.Cut(part, "\n")
		want[purpose] = strings.TrimSuffix(sql, "\n")
	}
	botColumn := regexp.MustCompile(`,\n +countIf\([^\n]*\) AS [a-z]+_bot_samples`)
	unchanged := func(name, purpose, sql string) {
		t.Helper()
		if n := len(botColumn.FindAllString(sql, -1)); n != len(Vitals) {
			t.Errorf("%s: %d bot columns, want one per metric:\n%s", name, n, sql)
		}
		if got := botColumn.ReplaceAllString(sql, ""); want[purpose] == "" || got != want[purpose] {
			t.Errorf("%s changed for a caller that names no class:\n%s\nwant\n%s", name, got, want[purpose])
		}
	}
	for _, by := range VitalsBys {
		for _, class := range []VitalsClass{"", VitalsAll} {
			sts, err := VitalsQuery{By: by, Class: class}.Statements()
			if err != nil {
				t.Fatal(err)
			}
			for _, st := range sts {
				unchanged(st.Purpose, st.Purpose, st.SQL)
			}
		}
	}
	unchanged("VitalsTotalsSQL", "totals", VitalsTotalsSQL())
	unchanged("VitalsByRouteSQL", "route", VitalsByRouteSQL())
}

// A class narrows every sample count and p75, and the order of the rows, to
// its own measurements (human keeps a client of no known type), while each
// metric's bot count is read whatever the class. The scope never names bots,
// so a frontend only bots measured keeps its totals row.
func TestVitalsClasses(t *testing.T) {
	bot := BotClientSQL()
	for _, w := range []string{"ResourceAttributes['reliant.device.type'] = 'bot'", "ResourceAttributes['user_agent.original']", "headless"} {
		if !strings.Contains(bot, w) {
			t.Errorf("BotClientSQL lacks %q: %s", w, bot)
		}
	}
	for class, cond := range map[VitalsClass]string{VitalsAll: "", VitalsHuman: "NOT " + bot, VitalsBot: bot} {
		for _, by := range VitalsBys {
			sts, err := VitalsQuery{By: by, Class: class}.Statements()
			if err != nil {
				t.Fatalf("class %q: %v", class, err)
			}
			for _, st := range sts {
				compileTraffic(t, st.SQL) // still a guarded, scoped sql panel
				lcp := "countIf(SpanAttributes['lcp'] != ''"
				wants := []string{lcp + " AND " + bot + ") AS lcp_bot_samples"}
				if cond == "" {
					wants = append(wants, lcp+") AS lcp_samples")
				} else {
					wants = append(wants, lcp+" AND "+cond+") AS lcp_samples")
					switch st.Purpose {
					case "totals":
						wants = append(wants, "ORDER BY countIf("+cond+") DESC, count() DESC")
					case string(VitalsByRoute):
						wants = append(wants, "HAVING countIf("+cond+") > 0 ORDER BY countIf("+cond+") DESC")
					case string(VitalsByRelease):
						wants = append(wants, "HAVING countIf("+cond+") > 0 ORDER BY maxIf(Timestamp, "+cond+") DESC")
					}
				}
				for _, want := range wants {
					if !strings.Contains(st.SQL, want) {
						t.Errorf("class %q %s: missing %q:\n%s", class, st.Purpose, want, st.SQL)
					}
				}
				where := st.SQL[strings.Index(st.SQL, "WHERE"):strings.Index(st.SQL, "GROUP BY")]
				if strings.Contains(where, "reliant.device.type") {
					t.Errorf("class %q %s: the scope drops bot rows, so a frontend only bots measured vanishes:\n%s", class, st.Purpose, where)
				}
			}
		}
	}
	if _, err := (VitalsQuery{Class: "crawler"}).Statements(); !errors.Is(err, ErrInvalid) {
		t.Errorf("class crawler: err = %v, want ErrInvalid", err)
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

// A User-Agent is a bot's only when it names itself one: every crawler here
// matches, and a phone whose brand ends in "bot" (CUBOT) or a plain Linux
// desktop does not.
func TestBotUserAgentPattern(t *testing.T) {
	re := regexp.MustCompile(botUserAgentPattern)
	for ua, bot := range map[string]bool{
		"Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)":                                                                     true,
		"Mozilla/5.0 (compatible; bingbot/2.0; +http://www.bing.com/bingbot.htm)":                                                                      true,
		"AdsBot-Google (+http://www.google.com/adsbot.html)":                                                                                           true,
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko); compatible; OAI-SearchBot/1.0; +https://openai.com/searchbot":                             true,
		"Mozilla/5.0 (compatible; ExaSearchBot)":                                                                                                       true,
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko); compatible; GPTBot/1.1; +https://openai.com/gptbot":                                       true,
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_5) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/13.1.1 Safari/605.1.15 (Applebot/0.1)":       true,
		"Mozilla/5.0 (Linux; Android 5.0) AppleWebKit/537.36 (KHTML, like Gecko) Mobile Safari/537.36 (compatible; Bytespider)":                        true,
		"Mozilla/5.0 (compatible; Baiduspider-render/2.0; +http://www.baidu.com/search/spider.html)":                                                   true,
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/120.0.0.0 Safari/537.36":                                true,
		"Mozilla/5.0 (Linux; Android 13; CUBOT X70) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36":                      false,
		"Chrome Mobile Mozilla/5.0 (Linux; Android 13; CUBOT KINGKONG 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36": false,
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36":                                        false,
	} {
		if got := re.MatchString(ua); got != bot {
			t.Errorf("bot = %v, want %v: %s", got, bot, ua)
		}
	}
	if !strings.Contains(BotClientSQL(), "'"+botUserAgentPattern+"'") {
		t.Errorf("BotClientSQL does not use the pattern: %s", BotClientSQL())
	}
}
