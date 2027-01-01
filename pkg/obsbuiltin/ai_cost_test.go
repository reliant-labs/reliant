package obsbuiltin

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/dashspec"
	"github.com/reliant-labs/forge/pkg/llmprice"
	"github.com/reliant-labs/forge/pkg/observe/genai"
	"github.com/reliant-labs/forge/pkg/obsquery"
)

func TestAICostGolden(t *testing.T) {
	d := AICost(Input{Project: "shop"})
	b := marshal(t, d)
	golden(t, d.ID+".json", b)
	if _, err := dashspec.ParseDashboard(d.ID+".json", b); err != nil {
		t.Errorf("%s does not validate as a spec dashboard:\n%v", d.ID, err)
	}
}

// The cost dashboard is in the AI group but is not one of AIDashboards: it
// reads llmprice.TenantTable, which an older tenant lacks, so it never goes
// into a project's spec and the platform serves it where the table exists.
func TestAICostIsServedNotSpecced(t *testing.T) {
	if IsAIDashboard(AICostID) || IsDashboard(AICostID) {
		t.Errorf("IsAIDashboard(%q) %v, IsDashboard %v: it must stay out of every project spec", AICostID, IsAIDashboard(AICostID), IsDashboard(AICostID))
	}
	for _, d := range AIDashboards(Input{Project: "shop"}) {
		if d.ID == AICostID {
			t.Errorf("AIDashboards includes %s", AICostID)
		}
	}
	d := AICost(Input{Project: "shop"})
	if d.Group != dashspec.GroupAI || dashspec.GroupOf(d) != dashspec.GroupAI {
		t.Errorf("group %q", d.Group)
	}
}

// Every cost statement passes the guard, compiles against the console's
// binding, binds only what the console binds, reads otel_traces scoped to
// the environments, and prices from the tenant price table and nothing else.
func TestEveryAICostStatementIsAGuardedScopedRead(t *testing.T) {
	bound := map[string]bool{dashspec.SQLParamFrom: true, dashspec.SQLParamTo: true, dashspec.SQLParamStep: true,
		dashspec.SQLParamEnvIDs: true, dashspec.SQLParamEnvs: true, dashspec.SQLParamServices: true}
	end := time.Date(2026, 3, 16, 12, 0, 0, 0, time.UTC)
	sc := obsquery.Scope{Database: "t_org_a", Start: end.Add(-24 * time.Hour), End: end, EnvRestricted: true, EnvIDs: []string{"e1"}}
	for _, in := range []Input{{Project: "shop"}, {Project: "shop", LLMPriceVerified: true}} {
		checkAICostStatements(t, AICost(in), sc, bound)
	}
}

func checkAICostStatements(t *testing.T, d dashspec.Dashboard, sc obsquery.Scope, bound map[string]bool) {
	t.Helper()
	for _, p := range d.Panels {
		for name, sql := range map[string]string{p.ID: p.SQL, p.ID + " trend": p.TrendSQL, p.ID + " subtitle": p.SubtitleSQL} {
			if sql == "" {
				continue
			}
			if p.Kind != dashspec.KindSQL {
				t.Errorf("%s: kind %s, want sql", name, p.Kind)
			}
			if err := dashspec.CheckSQL(sql); err != nil {
				t.Errorf("%s: refused by the SQL guard: %v", name, err)
			}
			if _, err := (obsquery.SQLPanel{Scope: sc, SQL: sql, StepSeconds: 3600}).Compile(); err != nil {
				t.Errorf("%s: does not compile: %v", name, err)
			}
			for _, m := range param.FindAllStringSubmatch(sql, -1) {
				if !bound[m[1]] {
					t.Errorf("%s: uses {%s}, which the console does not bind", name, m[1])
				}
			}
			if strings.Count(sql, "FROM otel_traces") != 1 || strings.Count(sql, aiEnvScope) < 1 {
				t.Errorf("%s: must read otel_traces once, scoped to the environments", name)
			}
			if strings.Contains(sql, "dictGet") || strings.Contains(sql, "product_events") {
				t.Errorf("%s: reads something besides otel_traces and %s", name, llmprice.TenantTable)
			}
			if !strings.Contains(sql, "joinGet('"+llmprice.TenantTable+"'") {
				t.Errorf("%s: does not price from %s", name, llmprice.TenantTable)
			}
		}
	}
}

func TestAICostLayout(t *testing.T) {
	d := AICost(Input{Project: "shop"})
	row := 0
	for _, p := range d.Panels {
		if p.Width%6 != 0 || p.Description == "" {
			t.Errorf("%s: width %d, description %q", p.ID, p.Width, p.Description)
		}
		row = (row + p.Width) % dashspec.GridColumns
	}
	if row != 0 {
		t.Errorf("the last row is not full (%d of %d)", row, dashspec.GridColumns)
	}
	if !strings.Contains(d.Description, "estimate") || !strings.Contains(d.Description, "never $0") {
		t.Errorf("the description must say what is estimated and that unpriced is never $0: %q", d.Description)
	}
}

// pricesSeedSQL creates db's price table the way the platform does (one row
// per llmprice.Price, every rate Nullable) and fills it from prices.
func pricesSeedSQL(db string, prices []llmprice.Price) string {
	var b strings.Builder
	fmt.Fprintf(&b, "CREATE TABLE %s.%s (%s String, %s Nullable(Float64), %s Nullable(Float64), %s Nullable(Float64), %s Nullable(Float64), %s String) ENGINE = Join(ANY, LEFT, %s);\n",
		db, llmprice.TenantTable, llmprice.ColModel, llmprice.ColInputPerToken, llmprice.ColOutputPerToken,
		llmprice.ColCacheReadPerToken, llmprice.ColCacheWritePerToken, llmprice.ColSource, llmprice.ColModel)
	fmt.Fprintf(&b, "INSERT INTO %s.%s VALUES\n", db, llmprice.TenantTable)
	for i, p := range prices {
		if i > 0 {
			b.WriteString(",\n")
		}
		fmt.Fprintf(&b, "(%s, %g, %g, %g, %g, %s)", lit(p.Model), p.InputPerToken, p.OutputPerToken, p.CacheReadPerToken, p.CacheWritePerToken, lit(p.Source))
	}
	b.WriteString(";\n")
	return b.String()
}

// TestAICostOnClickHouse prices the AI fixture (ai_clickhouse_test.go) with a
// two-model price table: gpt-5 at 1e-6 in, 1e-5 out, 1e-7 cache read, and
// claude-sonnet-5 at 2e-6 in, 1e-5 out. The anthropic call r1 made was
// served by claude-sonnet-5-20261001, which the table does not price, and
// reported $0.01: reported cost wins, so it is not unpriced.
//
//	r1 gpt-5      500 in (100 cache read), 100 out  400e-6 + 100e-7 + 100e-5 = 0.00141
//	r2 sonnet-5   300 in                            300 * 2e-6            = 0.0006
//	r3 gpt-5 x2   100 in, 50 out each               2 * (1e-4 + 5e-4)     = 0.0012
//	r4 gpt-5      50 in (cancelled, still billed)   5e-5                  = 0.00005
//	t5 gpt-5      10 in, 5 out                      1e-5 + 5e-5           = 0.00006
//
// Estimated 0.00332, reported 0.01, cost 0.01332.
func TestAICostOnClickHouse(t *testing.T) {
	tb, err := llmprice.Parse([]byte(`{"source":"litellm","version":"vtest","models":{
		"gpt-5":{"provider":"openai","mode":"chat","input":1e-6,"output":1e-5,"cache_read":1e-7},
		"claude-sonnet-5":{"provider":"anthropic","mode":"chat","input":2e-6,"output":1e-5}}}`))
	if err != nil {
		t.Fatal(err)
	}
	db := "forge_obsbuiltin_ai_cost"
	ch := newClickHouse(t, db, aiSeedSQL(db, aiFixture())+pricesSeedSQL(db, tb.Prices()))
	end := time.Date(2026, 3, 16, 12, 0, 0, 0, time.UTC)
	start := end.Add(-7 * 24 * time.Hour)
	rows := func(r ...string) string { return strings.Join(r, "\n") }
	d := AICost(Input{Project: "shop"})
	for _, p := range d.Panels {
		for _, sql := range []string{p.SQL, p.TrendSQL, p.SubtitleSQL} {
			if sql == "" {
				continue
			}
			if _, err := ch.try(sql, start, end, "e1"); err != nil {
				t.Errorf("%s: %v", p.ID, err)
			}
		}
	}
	check := func(id string, trend bool, want string) {
		t.Helper()
		p := panel(t, d, id)
		sql := p.SQL
		if trend {
			sql = p.TrendSQL
		}
		if got := ch.run(sql, start, end, "e1"); got != want {
			t.Errorf("%s (trend %v) =\n%s\nwant\n%s", id, trend, got, want)
		}
	}
	check("cost", false, "0.0133")
	// The vendored rates behind the estimate are unverified (the table has no
	// Verified column), so both figures holding it say so.
	for _, id := range []string{"cost", "estimated"} {
		if got := ch.run(panel(t, d, id).SubtitleSQL, start, end, "e1"); got != llmprice.UnverifiedEstimate {
			t.Errorf("%s subtitle = %q, want %q", id, got, llmprice.UnverifiedEstimate)
		}
	}
	// 03-14's 0.00125 is 0.0012499... in binary floating point.
	check("cost", true, rows("2026-03-13\t0.0001", "2026-03-14\t0.0012", "2026-03-15\t0.012"))
	check("estimated", false, "0.0033")
	check("reported", false, "0.01")
	check("unpriced", false, "0")
	// A model with nothing estimated shows no estimate (NULL), not 0.
	check("by-model", false, rows(
		"anthropic\tclaude-sonnet-5-20261001\t1\t1000\t200\t0.01\t\\N\t0.01\t0\t\t\\N\t\\N\t",
		"openai\tgpt-5\t5\t760\t205\t\\N\t0.0027\t0.0027\t0\tgpt-5\t1\t10\tlitellm@vtest",
		"anthropic\tclaude-sonnet-5\t1\t300\t0\t\\N\t0.0006\t0.0006\t0\tclaude-sonnet-5\t2\t10\tlitellm@vtest"))
	check("by-workflow", false, rows(
		"triage\t2\t3\t0.012\t0.006\t0",
		"digest\t2\t3\t0.0012\t0.0006\t0",
		"(none)\t0\t1\t0.0001\t\\N\t0"))
}

func TestAICostUsageAndPrecedenceOnClickHouse(t *testing.T) {
	cases := []struct {
		name  string
		usage map[string]string
		want  string
	}{
		{"absent", nil, "\\N\t\\N\t1"},
		{"invalid", map[string]string{genai.AttrUsageInputTokens: "unknown", genai.AttrUsageOutputTokens: ""}, "\\N\t\\N\t1"},
		{"zero", map[string]string{genai.AttrUsageInputTokens: "0", genai.AttrUsageOutputTokens: "0"}, "0\t0\t0"},
		// (100 - 20 - 10)*1 + 20*0.1 + 10*2 + 5*10 = 142 microdollars.
		{"cached", map[string]string{genai.AttrUsageInputTokens: "100", genai.AttrUsageOutputTokens: "5", genai.AttrUsageCacheReadInputTokens: "20", genai.AttrUsageCacheCreationInputTokens: "10"}, "0.000142\t0.000142\t0"},
		// Cache counts exceeding input are excluded from the SDK's input count.
		{"excluded-cache", map[string]string{genai.AttrUsageInputTokens: "10", genai.AttrUsageCacheReadInputTokensLegacy: "20", genai.AttrUsageCacheCreationInputTokensLegacy: "10"}, "0.000032\t0.000032\t0"},
		{"reported", map[string]string{genai.AttrUsageInputTokens: "100", genai.AttrCostUSD: "0.25"}, "0.0001\t0.25\t0"},
		{"reported-zero", map[string]string{genai.AttrUsageInputTokens: "100", genai.AttrCostUSD: "0"}, "0.0001\t0\t0"},
		{"reported-no-usage", map[string]string{genai.AttrCostUSD: "0.25"}, "\\N\t0.25\t0"},
	}
	spans := make([]fixtureSpan, 0, len(cases))
	for _, tc := range cases {
		spans = append(spans, fixtureSpan{at: "2026-03-16 10:00:00.000", trace: tc.name,
			attrs: attrs(map[string]string{genai.AttrOperationName: genai.OpChat, genai.AttrProviderName: "openai", genai.AttrRequestModel: "gpt-5", genai.AttrRunID: tc.name}, tc.usage)})
	}
	// Two unpriced calls outside the range, one of them exactly at its end:
	// neither may be counted.
	for _, at := range []string{"2026-03-15 11:59:59.999", "2026-03-16 12:00:00.000"} {
		spans = append(spans, fixtureSpan{at: at, trace: "outside",
			attrs: map[string]string{genai.AttrOperationName: genai.OpChat, genai.AttrProviderName: "openai", genai.AttrRequestModel: "gpt-5", genai.AttrRunID: "outside"}})
	}
	db := "forge_obsbuiltin_ai_cost_usage"
	ch := newClickHouse(t, db, aiSeedSQL(db, spans)+pricesSeedSQL(db, []llmprice.Price{{
		Model: "gpt-5", InputPerToken: 1e-6, OutputPerToken: 1e-5, CacheReadPerToken: 1e-7, CacheWritePerToken: 2e-6, Source: "test",
	}}))
	end := time.Date(2026, 3, 16, 12, 0, 0, 0, time.UTC)
	for _, tc := range cases {
		sql := with(aiPricedCTEs) + " SELECT round(estimated, 6), round(cost, 6), " + aiCostUnpriced + " FROM priced WHERE run_id = " + lit(tc.name) + " GROUP BY estimated, cost"
		if got := ch.run(sql, end.Add(-24*time.Hour), end, "e1"); got != tc.want {
			t.Errorf("%s = %s, want %s", tc.name, got, tc.want)
		}
	}
	if got := ch.run(with(aiPricedCTEs)+" SELECT "+aiCostUnpriced+" FROM priced", end.Add(-24*time.Hour), end, "e1"); got != "2" {
		t.Errorf("unpriced calls = %s, want 2", got)
	}
}

// With the platform's Verified column (Input.LLMPriceVerified) a headline
// cost figure says "estimated, unverified" only while an estimate in it is at
// a list price not marked verified; an override is the customer's own rate
// and never needs the caveat. A reported cost never does.
func TestAICostUnverifiedSubtitleOnClickHouse(t *testing.T) {
	d := AICost(Input{Project: "shop", LLMPriceVerified: true})
	end := time.Date(2026, 3, 16, 12, 0, 0, 0, time.UTC)
	start := end.Add(-7 * 24 * time.Hour)
	gpt := llmprice.Price{Model: "gpt-5", InputPerToken: 1e-6, OutputPerToken: 1e-5, CacheReadPerToken: 1e-7, CacheWritePerToken: 1e-6, Source: "litellm@vtest", Verified: true}
	sonnet := llmprice.Price{Model: "claude-sonnet-5", InputPerToken: 2e-6, OutputPerToken: 1e-5, CacheReadPerToken: 2e-6, CacheWritePerToken: 2e-6, Source: "litellm@vtest"}
	override := sonnet
	override.Source = llmprice.SourceOverride
	for _, c := range []struct {
		name   string
		prices []llmprice.Price
		want   string
	}{
		{"one_unverified", []llmprice.Price{gpt, sonnet}, llmprice.UnverifiedEstimate},
		{"verified_and_override", []llmprice.Price{gpt, override}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			db := "forge_obsbuiltin_ai_cost_verified_" + c.name
			ch := newClickHouse(t, db, aiSeedSQL(db, aiFixture())+pricesSeedSQLVerified(db, c.prices))
			for _, p := range d.Panels {
				for _, sql := range []string{p.SQL, p.TrendSQL, p.SubtitleSQL} {
					if sql == "" {
						continue
					}
					if _, err := ch.try(sql, start, end, "e1"); err != nil {
						t.Errorf("%s: %s: %v", c.name, p.ID, err)
					}
				}
			}
			for _, id := range []string{"cost", "estimated"} {
				if got := ch.run(panel(t, d, id).SubtitleSQL, start, end, "e1"); got != c.want {
					t.Errorf("%s: %s subtitle = %q, want %q", c.name, id, got, c.want)
				}
			}
			if got := ch.run(panel(t, d, "estimated").SQL, start, end, "e1"); got != "0.0033" {
				t.Errorf("%s: the Verified column changed the estimate: %s", c.name, got)
			}
		})
	}
}

// pricesSeedSQLVerified is pricesSeedSQL with the platform's optional
// llmprice.ColVerified column, filled from Price.Verified.
func pricesSeedSQLVerified(db string, prices []llmprice.Price) string {
	var b strings.Builder
	fmt.Fprintf(&b, "CREATE TABLE %s.%s (%s String, %s Nullable(Float64), %s Nullable(Float64), %s Nullable(Float64), %s Nullable(Float64), %s String, %s Bool) ENGINE = Join(ANY, LEFT, %s);\n",
		db, llmprice.TenantTable, llmprice.ColModel, llmprice.ColInputPerToken, llmprice.ColOutputPerToken,
		llmprice.ColCacheReadPerToken, llmprice.ColCacheWritePerToken, llmprice.ColSource, llmprice.ColVerified, llmprice.ColModel)
	fmt.Fprintf(&b, "INSERT INTO %s.%s VALUES\n", db, llmprice.TenantTable)
	for i, p := range prices {
		if i > 0 {
			b.WriteString(",\n")
		}
		fmt.Fprintf(&b, "(%s, %g, %g, %g, %g, %s, %t)", lit(p.Model), p.InputPerToken, p.OutputPerToken, p.CacheReadPerToken, p.CacheWritePerToken, lit(p.Source), p.Verified)
	}
	b.WriteString(";\n")
	return b.String()
}

// The two headline figures that can hold an estimate carry the caveat; the
// reported figure and the unpriced count never do.
func TestAICostSubtitlesOnlyTheFiguresThatHoldAnEstimate(t *testing.T) {
	for _, in := range []Input{{Project: "shop"}, {Project: "shop", LLMPriceVerified: true}} {
		d := AICost(in)
		for _, p := range d.Panels {
			want := p.ID == "cost" || p.ID == "estimated"
			if got := p.SubtitleSQL != ""; got != want {
				t.Errorf("verified %v: %s has a subtitle %v, want %v", in.LLMPriceVerified, p.ID, got, want)
			}
			if want && !strings.Contains(p.SubtitleSQL, "'"+llmprice.UnverifiedEstimate+"'") {
				t.Errorf("%s: the subtitle does not say %q", p.ID, llmprice.UnverifiedEstimate)
			}
			reads := strings.Contains(p.SQL+p.SubtitleSQL, "'"+llmprice.ColVerified+"'")
			if reads != in.LLMPriceVerified {
				t.Errorf("verified %v: %s reads the Verified column: %v", in.LLMPriceVerified, p.ID, reads)
			}
		}
	}
}
