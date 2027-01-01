package obsbackend

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/dashspec"
	"github.com/reliant-labs/forge/pkg/llmprice"
	"github.com/reliant-labs/forge/pkg/observe/genai"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

// Both outcome reads are one guarded read-only SELECT that compiles bound to
// a scope, as every sql panel must be on either backend.
func TestAIOutcomeStatementsAreGuardedScopedReads(t *testing.T) {
	cost, err := aiCostSQL("v1.4.0+build.7")
	if err != nil {
		t.Fatal(err)
	}
	end := time.Date(2026, 3, 16, 12, 0, 0, 0, time.UTC)
	sc := obsquery.Scope{Database: "t_org_a", Start: end.Add(-15 * time.Minute), End: end, EnvRestricted: true, EnvIDs: []string{"e1"}}
	for name, sql := range map[string]string{"cost": cost, "scores": aiScoresSQL} {
		if err := dashspec.CheckSQL(sql); err != nil {
			t.Errorf("%s: refused by the SQL guard: %v", name, err)
		}
		if _, err := (obsquery.SQLPanel{Scope: sc, SQL: sql, StepSeconds: 60}).Compile(); err != nil {
			t.Errorf("%s: does not compile: %v", name, err)
		}
	}
	if !strings.Contains(cost, "ResourceAttributes['service.version'] = 'v1.4.0+build.7'") {
		t.Errorf("the cost read is not scoped to the version:\n%s", cost)
	}
	if unscoped, _ := aiCostSQL(""); strings.Contains(unscoped, "service.version") {
		t.Errorf("an unscoped cost read names a version:\n%s", unscoped)
	}
	for _, bad := range []string{"v1' OR 1=1 --", "v1\\", "-v1", strings.Repeat("v", 200)} {
		if _, err := aiCostSQL(bad); err == nil {
			t.Errorf("version %q was spliced in", bad)
		}
	}
}

func TestPriceAICost(t *testing.T) {
	table := llmprice.Default()
	p, ok := table.Lookup("openai", "gpt-4o")
	if !ok {
		t.Fatal("the vendored table does not price gpt-4o")
	}
	got := priceAICost([]aiCostRow{
		// Three reported calls, five with usage, two with none.
		{service: "agent", provider: "openai", model: "gpt-4o", calls: 10, reportedCalls: 3, reportedUSD: 0.3, priceableCalls: 5,
			uncached: 4000, out: 500, cacheRead: 1000, traces: 4},
		// A model the table lacks: its unreported calls are unpriced.
		{service: "agent", provider: "acme", model: "house-model-1", calls: 4, reportedCalls: 1, reportedUSD: 0.1, priceableCalls: 3,
			uncached: 100, traces: 4},
		{service: "other", model: "gpt-4o", calls: 2, priceableCalls: 2, uncached: 10, out: 10, traces: 1},
	}, table)
	estimated := p.Cost(llmprice.Usage{InputTokens: 5000, OutputTokens: 500, CacheReadInputTokens: 1000})
	agent := got["agent"]
	if agent == nil || agent.Traces != 4 || agent.ReportedCalls != 4 || math.Abs(agent.ReportedUSD-0.4) > 1e-12 || agent.EstimatedCalls != 5 ||
		math.Abs(agent.EstimatedUSD-estimated) > 1e-12 || agent.UnpricedCalls != 5 || agent.PriceTable != table.Version() ||
		!reflect.DeepEqual(agent.UnpricedModels, []string{"acme/house-model-1", "openai/gpt-4o"}) {
		t.Errorf("agent = %+v, want $0.4 reported over 4 calls, $%v estimated over 5, 5 unpriced", agent, estimated)
	}
	if o := got["other"]; o == nil || o.EstimatedCalls != 2 || o.UnpricedCalls != 0 || o.UnpricedModels != nil || o.EstimatedUSD <= 0 {
		t.Errorf("other = %+v: a bare model id is priced", o)
	}
}

// fakeSQL answers every statement with rows, or fails.
func fakeSQL(rows [][]any, truncated bool, err error) sqlRun {
	return func(_ context.Context, req QueryRequest) (QueryResult, error) {
		st := []Statement{{Purpose: "sql", SQL: req.SQL}}
		if err != nil {
			return QueryResult{Statements: st}, err
		}
		return QueryResult{Rows: rows, Truncated: truncated, Statements: st}, nil
	}
}

func TestAICostRead(t *testing.T) {
	row := []any{"agent", "openai", "gpt-4o", json.Number("10"), json.Number("10"), 1.5, json.Number("0"), json.Number("0"), json.Number("0"), json.Number("0"), json.Number("0"), json.Number("5")}
	cost, st, err := aiCost(context.Background(), AIRequest{Version: "v2"}, fakeSQL([][]any{row}, false, nil))
	if err != nil || len(st) != 1 || cost["agent"] == nil || cost["agent"].ReportedUSD != 1.5 || cost["agent"].Traces != 5 {
		t.Fatalf("cost %+v, statements %d, err %v", cost, len(st), err)
	}
	for name, run := range map[string]sqlRun{
		"truncated":   fakeSQL([][]any{row}, true, nil),
		"short rows":  fakeSQL([][]any{row[:5]}, false, nil),
		"query error": fakeSQL(nil, false, errors.New("boom")),
	} {
		if _, _, err := aiCost(context.Background(), AIRequest{}, run); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// A failed cost read leaves the counts standing and says why on every
// service's window; a service the read did not see costs nothing.
func TestWithCostKeepsTheCountsWhenTheCostReadFails(t *testing.T) {
	calls := func(_ context.Context, _ string, p obsquery.Panel) ([]panelRow, []Statement, error) {
		if p.ID == AIPanelID {
			return []panelRow{{group: []string{"agent", genai.OpChat, ""}, values: []float64{100, 1}}, {group: []string{"tools", genai.OpExecuteTool, "grep"}, values: []float64{9, 0}}}, nil, nil
		}
		return []panelRow{{group: []string{"agent"}, values: []float64{250}}}, nil, nil
	}
	read := func(run sqlRun) AIResult {
		t.Helper()
		res, err := withCost(context.Background(), AIRequest{}, run)(aiCalls(context.Background(), AIRequest{}, calls))
		if err != nil || len(res.Services) != 2 || res.Services[0].Window.Model.Calls != 100 {
			t.Fatalf("counts lost: %+v, %v", res, err)
		}
		return res
	}
	res := read(fakeSQL(nil, false, errors.New("cost query failed")))
	for _, s := range res.Services {
		if s.Window.Cost != nil || s.Window.CostUnavailable != "cost query failed" {
			t.Errorf("%s: cost %+v, unavailable %q", s.Service, s.Window.Cost, s.Window.CostUnavailable)
		}
	}
	row := []any{"agent", "", "m", json.Number("100"), json.Number("100"), 2.0, json.Number("0"), json.Number("0"), json.Number("0"), json.Number("0"), json.Number("0"), json.Number("40")}
	res = read(fakeSQL([][]any{row}, false, nil))
	if c := res.Services[0].Window.Cost; c == nil || c.ReportedUSD != 2 || c.Traces != 40 {
		t.Errorf("agent cost = %+v", c)
	}
	if c := res.Services[1].Window.Cost; c == nil || c.USD() != 0 || c.Calls() != 0 {
		t.Errorf("tools cost = %+v, want an empty cost", c)
	}
}

func TestAIScoresRead(t *testing.T) {
	rows := [][]any{{"helpfulness", "numeric", json.Number("0"), json.Number("40"), 4.2}, {"user_feedback", "boolean", true, json.Number("12"), 0.75}}
	res, err := aiScores(context.Background(), AIScoresRequest{}, fakeSQL(rows, false, nil))
	want := []AIScoreSamples{
		{Name: "helpfulness", Type: "numeric", Window: releasehealth.AIScoreWindow{Samples: 40, Mean: 4.2}},
		{Name: "user_feedback", Type: "boolean", Feedback: true, Window: releasehealth.AIScoreWindow{Samples: 12, Mean: 0.75}},
	}
	if err != nil || !reflect.DeepEqual(res.Scores, want) || len(res.Statements) != 1 {
		t.Fatalf("scores %+v, err %v", res, err)
	}
	if _, err := aiScores(context.Background(), AIScoresRequest{}, fakeSQL(rows, true, nil)); err == nil {
		t.Error("a truncated read was judged")
	}
	if _, err := aiScores(context.Background(), AIScoresRequest{}, fakeSQL([][]any{{"x"}}, false, nil)); err == nil {
		t.Error("a short row was read")
	}
}

func TestJoinAIScores(t *testing.T) {
	w := func(n int64, m float64) releasehealth.AIScoreWindow {
		return releasehealth.AIScoreWindow{Samples: n, Mean: m}
	}
	got := JoinAIScores(
		[]AIScoreSamples{{Name: "user_feedback", Type: "boolean", Feedback: true, Window: w(10, 0.8)}, {Name: "helpfulness", Type: "numeric", Window: w(40, 4)}},
		[]AIScoreSamples{{Name: "helpfulness", Type: "numeric", Window: w(30, 3.5)}, {Name: "new", Type: "boolean", Window: w(5, 1)}},
	)
	want := []releasehealth.AIScore{
		{Name: "helpfulness", Type: "numeric", Before: w(40, 4), After: w(30, 3.5)},
		{Name: "new", Type: "boolean", After: w(5, 1)},
		{Name: "user_feedback", Type: "boolean", Feedback: true, Before: w(10, 0.8)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("joined\n got %+v\nwant %+v", got, want)
	}
}
