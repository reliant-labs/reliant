//go:build integration

package obsquery_test

// The AI Sessions and Users lists against a real ClickHouse holding the
// exporter's otel_traces (testdata/rum/hosted_schema.sql), over a handful of
// GenAI spans whose totals are worked out by hand: tokens summed over model
// calls only, a cancellation that is no failure, a cost that is reported or
// absent (never $0), spans that belong to no group, and the drill-down to a
// session's traces.
//
//	go test -tags integration -run AISessions ./pkg/obsquery/

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

type aiSpan struct {
	trace     int
	at        time.Duration // after aiBase
	dur       time.Duration
	env       string
	status    string
	name      string
	attrs     map[string]string
	spanIndex int
}

var aiBase = time.Date(2026, 10, 19, 10, 0, 0, 0, time.UTC)

func aiTraceID(n int) string { return fmt.Sprintf("%032x", 0xa1000+n) }

func aiSpansFixture(t *testing.T, spans []aiSpan) string {
	t.Helper()
	var lines []string
	for i, s := range spans {
		env := s.env
		if env == "" {
			env = "env-prod"
		}
		raw, err := json.Marshal(map[string]any{
			"Timestamp": aiBase.Add(s.at).Format("2006-01-02 15:04:05.000000000"), "TraceId": aiTraceID(s.trace),
			"SpanId": fmt.Sprintf("%016x", i+1), "SpanName": s.name, "SpanKind": "Internal", "ServiceName": "agent",
			"ResourceAttributes": map[string]string{"reliant.env.id": env}, "SpanAttributes": s.attrs,
			"Duration": s.dur.Nanoseconds(), "StatusCode": s.status,
		})
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(raw))
	}
	return strings.Join(lines, "\n")
}

func aiAttrs(kv ...string) map[string]string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

func TestAISessionsOverGenAISpans(t *testing.T) {
	c := startClickHouse(t)
	const db = "t_ai"
	rumHostedDB(t, c, db)
	conv := func(id, user string, kv ...string) map[string]string {
		m := aiAttrs(kv...)
		if id != "" {
			m["gen_ai.conversation.id"] = id
		}
		if user != "" {
			m["user.id"] = user
		}
		return m
	}
	rumInsert(t, c, db, "otel_traces", aiSpansFixture(t, []aiSpan{
		// c-1, user u-1, two traces.
		// Trace 1: an agent turn that repeats its calls' tokens (not counted
		// twice), a reported-cost call, and a cancelled tool call (no failure).
		{trace: 1, at: 0, dur: 4 * time.Second, status: "Unset", name: "invoke_agent coder",
			attrs: conv("c-1", "u-1", "gen_ai.operation.name", "invoke_agent", "gen_ai.usage.input_tokens", "999")},
		{trace: 1, at: time.Second, dur: time.Second, status: "Unset", name: "chat claude-sonnet-5",
			attrs: conv("c-1", "u-1", "gen_ai.operation.name", "chat", "gen_ai.request.model", "claude-sonnet-5",
				"gen_ai.usage.input_tokens", "100", "gen_ai.usage.output_tokens", "20",
				"gen_ai.usage.cache_read.input_tokens", "50", "gen_ai.usage.reasoning.output_tokens", "7",
				"forge.ai.cost.usd", "0.01")},
		{trace: 1, at: 2 * time.Second, dur: time.Second, status: "Error", name: "execute_tool grep",
			attrs: conv("c-1", "u-1", "gen_ai.operation.name", "execute_tool", "error.type", "canceled")},
		// Trace 2: a failed call with no reported cost, served by a fallback
		// model (the response model is the one counted), Reliant's cost name.
		{trace: 2, at: time.Minute, dur: 2 * time.Second, status: "Error", name: "chat gpt-5",
			attrs: conv("c-1", "u-1", "gen_ai.operation.name", "chat", "gen_ai.request.model", "gpt-5-mini",
				"gen_ai.response.model", "gpt-5", "gen_ai.usage.input_tokens", "10", "gen_ai.usage.output_tokens", "5",
				"gen_ai.usage.cache_read_input_tokens", "3", "error.type", "rate_limit")},
		{trace: 2, at: time.Minute + 3*time.Second, dur: time.Second, status: "Unset", name: "chat gpt-5",
			attrs: conv("c-1", "u-1", "gen_ai.operation.name", "chat", "gen_ai.response.model", "gpt-5",
				"gen_ai.usage.input_tokens", "1", "reliant.cost_usd", "0.002")},
		// c-2, user u-2: seen last; no call reported a cost.
		{trace: 3, at: time.Hour, dur: time.Second, status: "Unset", name: "chat claude-sonnet-5",
			attrs: conv("c-2", "u-2", "gen_ai.operation.name", "chat", "gen_ai.request.model", "claude-sonnet-5",
				"gen_ai.usage.input_tokens", "40")},
		// u-1 again, outside any conversation: in u-1's row, in no session.
		{trace: 4, at: 30 * time.Minute, dur: time.Second, status: "Unset", name: "embeddings",
			attrs: conv("", "u-1", "gen_ai.operation.name", "embeddings", "gen_ai.request.model", "embed-3",
				"gen_ai.usage.input_tokens", "8")},
		// In no row: a non-AI span carrying a conversation id, another
		// environment, outside the range, and an un-normalised OpenInference
		// session.id (mapped onto gen_ai.conversation.id at ingest, never here).
		{trace: 5, at: 2 * time.Hour, dur: time.Second, status: "Unset", name: "GET /chat",
			attrs: conv("c-9", "u-9", "http.route", "/chat")},
		{trace: 6, at: 2 * time.Hour, dur: time.Second, status: "Unset", name: "chat x", env: "env-staging",
			attrs: conv("c-3", "u-3", "gen_ai.operation.name", "chat")},
		{trace: 7, at: -11 * time.Hour, dur: time.Second, status: "Unset", name: "chat x",
			attrs: conv("c-4", "u-4", "gen_ai.operation.name", "chat")},
		{trace: 8, at: 2 * time.Hour, dur: time.Second, status: "Unset", name: "llm",
			attrs: aiAttrs("gen_ai.operation.name", "chat", "session.id", "oi-1")},
	}))

	sc := rumScopeOf(db, "env-prod")
	ctx := context.Background()
	list := func(q obsquery.AISessionsQuery) []obsquery.AISession {
		t.Helper()
		page, err := obsquery.ListAISessions(ctx, rumRunner(c), q)
		if err != nil {
			st, _ := q.Compile()
			t.Fatalf("%v\n%s", err, st.SQL)
		}
		return page.Sessions
	}
	keys := func(ss []obsquery.AISession) []string {
		out := []string{}
		for _, s := range ss {
			out = append(out, s.Key)
		}
		return out
	}
	f := func(v float64) *float64 { return &v }

	sessions := list(obsquery.AISessionsQuery{Scope: sc})
	if got := keys(sessions); !reflect.DeepEqual(got, []string{"c-2", "c-1"}) {
		t.Fatalf("sessions = %v, want [c-2 c-1] (seen last first; nothing without a key, off scope or non-AI)", got)
	}
	want1 := obsquery.AISession{
		Key: "c-1", UserID: "u-1", Users: 1, Conversations: 1,
		FirstSeen: aiBase, LastSeen: aiBase.Add(time.Minute + 4*time.Second), Traces: 2,
		ModelCalls: 3, ToolCalls: 1, AgentTurns: 1, Failed: 1,
		InputTokens: 111, OutputTokens: 25, CacheReadTokens: 53, ReasoningTokens: 7,
		CostUSD: f(0.012), CostCalls: 2, Models: []string{"claude-sonnet-5", "gpt-5"}, ModelCount: 2,
	}
	got1 := sessions[1]
	if got1.CostUSD == nil || fmt.Sprintf("%.6f", *got1.CostUSD) != "0.012000" {
		t.Errorf("c-1 cost = %v, want the reported 0.012", got1.CostUSD)
	}
	got1.CostUSD = want1.CostUSD
	if !got1.FirstSeen.Equal(want1.FirstSeen) || !got1.LastSeen.Equal(want1.LastSeen) {
		t.Errorf("c-1 seen %v - %v, want %v - %v", got1.FirstSeen, got1.LastSeen, want1.FirstSeen, want1.LastSeen)
	}
	got1.FirstSeen, got1.LastSeen = want1.FirstSeen, want1.LastSeen // the driver's time zone is not compared
	if !reflect.DeepEqual(got1, want1) {
		t.Errorf("c-1 =\n %+v\nwant\n %+v", got1, want1)
	}
	if s := sessions[0]; s.CostUSD != nil || s.CostCalls != 0 || s.ModelCalls != 1 || s.InputTokens != 40 || s.UserID != "u-2" {
		t.Errorf("c-2 (no reported cost: nil, never $0) = %+v", s)
	}

	users := list(obsquery.AISessionsQuery{Scope: sc, By: obsquery.AISessionByUser})
	if got := keys(users); !reflect.DeepEqual(got, []string{"u-2", "u-1"}) {
		t.Fatalf("users = %v, want [u-2 u-1]", got)
	}
	if u := users[1]; u.ModelCalls != 4 || u.Conversations != 1 || u.Traces != 3 || u.InputTokens != 119 ||
		!reflect.DeepEqual(u.Models, []string{"claude-sonnet-5", "embed-3", "gpt-5"}) || u.UserID != "u-1" {
		t.Errorf("u-1 (its conversation and its call outside one) = %+v", u)
	}

	// One group, failed only, and a span filter that keeps a group whole.
	if got := keys(list(obsquery.AISessionsQuery{Scope: sc, Key: "c-1"})); !reflect.DeepEqual(got, []string{"c-1"}) {
		t.Errorf("Key c-1 = %v", got)
	}
	if got := keys(list(obsquery.AISessionsQuery{Scope: sc, FailedOnly: true})); !reflect.DeepEqual(got, []string{"c-1"}) {
		t.Errorf("FailedOnly = %v", got)
	}
	gpt := sc
	gpt.Filters = []obsquery.AttrFilter{{Key: "gen_ai.request.model", Value: "gpt-5-mini"}}
	if got := list(obsquery.AISessionsQuery{Scope: gpt}); len(got) != 1 || got[0].Key != "c-1" || got[0].ModelCalls != 3 {
		t.Errorf("span filter: %+v, want c-1 with all of its calls", got)
	}

	// The cursor walks every row once.
	var walked []string
	q := obsquery.AISessionsQuery{Scope: sc, Limit: 1}
	for i := 0; ; i++ {
		if i > 5 {
			t.Fatal("the cursor walk did not end")
		}
		page, err := obsquery.ListAISessions(ctx, rumRunner(c), q)
		if err != nil {
			t.Fatal(err)
		}
		walked = append(walked, keys(page.Sessions)...)
		if page.NextCursor == "" {
			break
		}
		if q.Cursor, err = obsquery.DecodeAISessionCursor(page.NextCursor); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(walked, []string{"c-2", "c-1"}) {
		t.Errorf("walk = %v", walked)
	}

	// The drill-down: the trace list narrowed to c-1's traces, and to u-1's.
	for key, want := range map[string][]string{"c-1": {aiTraceID(1), aiTraceID(2)}} {
		tq := sc
		tq.Filters = obsquery.AISessionByConversation.TraceFilters(key)
		st, err := obsquery.TraceQuery{Scope: tq, Limit: 10}.Compile()
		if err != nil {
			t.Fatal(err)
		}
		_, rows := tracePageRows(ctx, t, c, st)
		var ids []string
		for _, r := range rows {
			ids = append(ids, r.id)
		}
		sort.Strings(ids)
		if !reflect.DeepEqual(ids, want) {
			t.Errorf("%s traces = %v, want %v", key, ids, want)
		}
	}
	tq := sc
	tq.Filters = obsquery.AISessionByUser.TraceFilters("u-1")
	st, err := obsquery.TraceQuery{Scope: tq, Limit: 10}.Compile()
	if err != nil {
		t.Fatal(err)
	}
	_, rows := tracePageRows(ctx, t, c, st)
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.id)
	}
	sort.Strings(ids)
	want := []string{aiTraceID(1), aiTraceID(2), aiTraceID(4)}
	if !reflect.DeepEqual(ids, want) {
		t.Errorf("u-1 traces = %v, want %v", ids, want)
	}
}
