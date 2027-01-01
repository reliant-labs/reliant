package obsbackend_test

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsbackend/obstest"
	"github.com/reliant-labs/forge/pkg/llmprice"
	"github.com/reliant-labs/forge/pkg/releasehealth"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestAIAgainstClickHouse runs the AI panel through the real
// clickhouse-client invocation over recorded GenAI spans: model calls of two
// operations, a cancelled call that is no failure, tool calls by name, a
// version filter, and spans that are not AI calls; and the cost read over
// them: a reported cost, calls priced at list price from their usage, and
// calls priced by neither.
func TestAIAgainstClickHouse(t *testing.T) {
	testkit.Slow(t, "boots a ClickHouse container and runs the AI panel against it")
	runner, write := obstest.Start(t)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	i := 0
	span := func(svc, version, status string, dur time.Duration, attrs string) string {
		i++
		return fmt.Sprintf(`INSERT INTO otel_traces (Timestamp, TraceId, SpanId, SpanName, SpanKind, ServiceName, ResourceAttributes, SpanAttributes, Duration, StatusCode)
SELECT toDateTime64('%s', 9), 't%d', 's%d', 'x', 'Internal', '%s', map('deployment.environment.name','dev','service.version','%s'), map(%s), %d, '%s'`,
			now.Add(-time.Duration(i)*time.Second).Format("2006-01-02 15:04:05.000000000"), i, i, svc, version, attrs, dur.Nanoseconds(), status)
	}
	chat := `'gen_ai.operation.name','chat'`
	priced := chat + `,'gen_ai.provider.name','openai','gen_ai.request.model','gpt-4o','gen_ai.usage.input_tokens','1000','gen_ai.usage.output_tokens','100'`
	var stmts []string
	for range 8 {
		stmts = append(stmts, span("agent", "v2", "Unset", 100*time.Millisecond, priced))
	}
	stmts = append(stmts,
		span("agent", "v2", "Error", 100*time.Millisecond, chat+`,'forge.ai.cost.usd','0.5'`),
		span("agent", "v2", "Error", 100*time.Millisecond, chat+`,'error.type','canceled'`),
		span("agent", "v2", "Unset", 10*time.Millisecond, `'gen_ai.operation.name','embeddings'`),
		span("agent", "v2", "Error", 5*time.Millisecond, `'gen_ai.operation.name','execute_tool','gen_ai.tool.name','search'`),
		span("agent", "v2", "Unset", 5*time.Millisecond, `'gen_ai.operation.name','execute_tool','gen_ai.tool.name','search'`),
		span("agent", "v2", "Unset", 5*time.Millisecond, `'gen_ai.operation.name','execute_tool','gen_ai.tool.name','grep'`),
		span("agent", "v1", "Error", 100*time.Millisecond, chat),                // an older version
		span("agent", "v2", "Error", 100*time.Millisecond, `'http.route','/x'`), // not an AI call
	)
	write(t, strings.Join(stmts, ";\n")+";")

	l := obsbackend.Local{Env: "dev", Runner: runner}
	n := obsbackend.Narrow{Range: obsbackend.Range{From: now.Add(-time.Hour), To: now.Add(time.Minute)}}
	res, err := l.AI(context.Background(), obsbackend.AIRequest{Narrow: n, Version: "v2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Services) != 1 {
		t.Fatalf("services = %+v", res.Services)
	}
	s := res.Services[0]
	// Eleven model calls of v2 (ten chat, one embeddings), one failure (the
	// cancellation is none); the chat p95, the bigger operation's, is 100ms.
	want := releasehealth.AIWindow{Model: releasehealth.AICalls{Calls: 11, Errors: 1}, Tool: releasehealth.AICalls{Calls: 3, Errors: 1}, ModelP95Ms: 100}
	cost := s.Window.Cost
	s.Window.Cost = nil
	if s.Service != "agent" || s.Window != want {
		t.Errorf("window = %+v, want %+v", s.Window, want)
	}
	// One reported cost; eight calls of gpt-4o priced at its list price;
	// the cancelled chat and the embeddings carry neither. Every span is
	// its own trace.
	p, ok := llmprice.Default().Lookup("openai", "gpt-4o")
	if !ok {
		t.Fatal("the vendored table does not price gpt-4o")
	}
	estimated := 8 * p.Cost(llmprice.Usage{InputTokens: 1000, OutputTokens: 100})
	if cost == nil || cost.Traces != 11 || cost.ReportedCalls != 1 || cost.ReportedUSD != 0.5 || cost.EstimatedCalls != 8 ||
		math.Abs(cost.EstimatedUSD-estimated) > 1e-9 || cost.UnpricedCalls != 2 || !slices.Equal(cost.UnpricedModels, []string{"(no model)"}) {
		t.Errorf("cost = %+v, want 11 traces, $0.5 reported, $%v estimated over 8 calls, 2 unpriced", cost, estimated)
	}
	if s.Tools["search"] != (releasehealth.AICalls{Calls: 2, Errors: 1}) || s.Tools["grep"] != (releasehealth.AICalls{Calls: 1}) {
		t.Errorf("tools = %+v", s.Tools)
	}

	all, err := l.AI(context.Background(), obsbackend.AIRequest{Narrow: n})
	if err != nil {
		t.Fatal(err)
	}
	if got := all.Services[0].Window.Model; got != (releasehealth.AICalls{Calls: 12, Errors: 2}) {
		t.Errorf("every version: model = %+v", got)
	}
}

// TestAIScoresAgainstClickHouse runs the scores read over the hosted
// tenant's scores table (control-plane obstenant 0037_scores.sql, the
// columns it reads): an edit is a newer row with the same id and counts once
// as its newest value, feedback is told apart by its source, a categorical
// score has no value to average, and rows of another env or outside the
// window are not read.
func TestAIScoresAgainstClickHouse(t *testing.T) {
	testkit.Slow(t, "boots a ClickHouse container and runs the scores read against it")
	runner, write := obstest.Start(t)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	at := func(d time.Duration) string { return now.Add(-d).Format("2006-01-02 15:04:05.000000000") }
	row := func(id, env string, ts time.Duration, name, typ, value, source string) string {
		return fmt.Sprintf("('%s', toDateTime64('%s', 9), '%s', '%s', '%s', %s, '%s')", id, at(ts), env, name, typ, value, source)
	}
	write(t, `CREATE TABLE scores (
    ScoreId String, Timestamp DateTime64(9), EnvId LowCardinality(String), Name LowCardinality(String),
    DataType LowCardinality(String), Value Nullable(Float64), Source LowCardinality(String)
) ENGINE = ReplacingMergeTree(Timestamp) ORDER BY (EnvId, ScoreId);
INSERT INTO scores VALUES `+strings.Join([]string{
		row("a", "", 10*time.Minute, "helpfulness", "numeric", "2", "llm_judge"),
		row("a", "", 5*time.Minute, "helpfulness", "numeric", "4", "llm_judge"), // an edit of a
		row("b", "", 9*time.Minute, "helpfulness", "numeric", "5", "llm_judge"),
		row("c", "", 8*time.Minute, "user_feedback", "boolean", "1", "user_feedback"),
		row("d", "", 7*time.Minute, "user_feedback", "boolean", "0", "user_feedback"),
		row("e", "", 6*time.Minute, "tone", "categorical", "NULL", "llm_judge"),
		row("f", "e-other", 6*time.Minute, "helpfulness", "numeric", "1", "llm_judge"), // another env
		row("g", "", 3*time.Hour, "helpfulness", "numeric", "1", "llm_judge"),          // before the window
	}, ", ")+";")

	l := obsbackend.Local{Env: "dev", Runner: runner}
	n := obsbackend.Narrow{Range: obsbackend.Range{From: now.Add(-time.Hour), To: now.Add(time.Minute)}}
	res, err := obsbackend.LocalAIScores(context.Background(), l, obsbackend.AIScoresRequest{Narrow: n})
	if err != nil {
		t.Fatal(err)
	}
	want := []obsbackend.AIScoreSamples{
		{Name: "helpfulness", Type: "numeric", Window: releasehealth.AIScoreWindow{Samples: 2, Mean: 4.5}},
		{Name: "user_feedback", Type: "boolean", Feedback: true, Window: releasehealth.AIScoreWindow{Samples: 2, Mean: 0.5}},
	}
	if !reflect.DeepEqual(res.Scores, want) {
		t.Errorf("scores\n got %+v\nwant %+v", res.Scores, want)
	}
}

func TestAIScoresCrossWindowEditAgainstClickHouse(t *testing.T) {
	testkit.Slow(t, "boots a ClickHouse container and checks cross-window score edits")
	runner, write := obstest.Start(t)
	write(t, `CREATE TABLE scores (
    ScoreId String, Timestamp DateTime64(9), EnvId LowCardinality(String), Name LowCardinality(String),
    DataType LowCardinality(String), Value Nullable(Float64), Source LowCardinality(String)
) ENGINE = ReplacingMergeTree(Timestamp) ORDER BY (EnvId, ScoreId);
SYSTEM STOP MERGES scores;
INSERT INTO scores VALUES
    ('edited', '2026-01-02 02:30:00', '', 'helpfulness', 'numeric', 4, 'llm_judge'),
    ('categorical', '2026-01-02 02:30:00', '', 'helpfulness', 'numeric', 5, 'llm_judge');
INSERT INTO scores VALUES
    ('edited', '2026-01-02 03:30:00', '', 'helpfulness', 'numeric', 1, 'llm_judge'),
    ('categorical', '2026-01-02 03:30:00', '', 'tone', 'categorical', NULL, 'user_feedback');`)

	l := obsbackend.Local{Env: "dev", Runner: runner}
	boundary := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	read := func() []releasehealth.AIScore {
		t.Helper()
		var windows [2][]obsbackend.AIScoreSamples
		for i := range windows {
			from := boundary.Add(time.Duration(i-1) * time.Hour)
			n := obsbackend.Narrow{Range: obsbackend.Range{From: from, To: from.Add(time.Hour)}}
			res, err := obsbackend.LocalAIScores(context.Background(), l, obsbackend.AIScoresRequest{Narrow: n})
			if err != nil {
				t.Fatal(err)
			}
			windows[i] = res.Scores
		}
		return obsbackend.JoinAIScores(windows[0], windows[1])
	}
	want := []releasehealth.AIScore{{Name: "helpfulness", Type: "numeric", After: releasehealth.AIScoreWindow{Samples: 1, Mean: 1}}}
	beforeMerge := read()
	if !reflect.DeepEqual(beforeMerge, want) {
		t.Fatalf("unmerged scores = %+v, want %+v", beforeMerge, want)
	}
	write(t, "SYSTEM START MERGES scores; OPTIMIZE TABLE scores FINAL;")
	afterMerge := read()
	if !reflect.DeepEqual(afterMerge, beforeMerge) {
		t.Errorf("merged scores = %+v, unmerged scores = %+v", afterMerge, beforeMerge)
	}
}
