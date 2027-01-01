package obsquery

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/observe/genai"
)

func aiScope() Scope {
	return Scope{Database: "t_org_a", Start: t0, End: t0.Add(24 * time.Hour),
		EnvRestricted: true, EnvIDs: []string{"env-prod"}, Envs: []Env{{ID: "env-prod", Name: "prod"}}}
}

func TestAISessionsCompile(t *testing.T) {
	sc := aiScope()
	sc.Services = []string{rumHostile}
	sc.Filters = []AttrFilter{
		{Key: "gen_ai.request.model", Value: rumHostile},   // span-level: a HAVING term
		{Key: "k8s.workload.name", Value: rumHostile},      // resource-level: WHERE
		{Key: "span.attr.gen_ai.agent.name", Op: "exists"}, // open vocabulary
	}
	cur := &AISessionCursor{LastNano: t0.Add(time.Hour).UnixNano(), Key: rumHostile}
	q := AISessionsQuery{Scope: sc, Key: rumHostile, FailedOnly: true, Limit: 10, Cursor: cur}
	cur.Finger = q.Fingerprint()
	st, err := q.Compile()
	if err != nil {
		t.Fatal(err)
	}
	assertParameterized(t, st, rumHostile)
	for _, want := range []string{
		"WITH SpanAttributes['gen_ai.conversation.id'] AS group_key",
		"FROM t_org_a.otel_traces",
		"Timestamp >= fromUnixTimestamp64Nano({", "ResourceAttributes['reliant.env.id'] = {", "ServiceName IN ({",
		// the AI span predicate, and spans without the key are no group's
		"(ai_op != '' OR SpanAttributes['forge.ai.node.id'] != '' OR SpanAttributes['forge.ai.run.id'] != '')",
		"group_key != ''", "group_key = {",
		// a cancellation is never a failure; cost is reported, else NULL
		"SpanAttributes['error.type'] != 'canceled') AS ai_failed",
		"toFloat64OrNull(if(SpanAttributes['forge.ai.cost.usd'] != '', SpanAttributes['forge.ai.cost.usd'], SpanAttributes['reliant.cost_usd'])) AS ai_cost",
		"sumIf(ai_cost, ai_is_call) AS cost_usd", "countIf(ai_is_call AND ai_cost IS NOT NULL) AS cost_calls",
		"ai_op IN ('chat', 'text_completion', 'generate_content', 'embeddings') AS ai_is_call",
		"countIf(ai_op = 'execute_tool') AS tool_calls", "countIf(ai_op = 'invoke_agent') AS agent_turns",
		"uniqExact(TraceId) AS traces", "groupUniqArrayIf(5)(ai_model",
		"GROUP BY group_key",
		"HAVING countIf(", "failed > 0", "(last_seen, group_key) < (fromUnixTimestamp64Nano({",
		"ORDER BY last_seen DESC, group_key DESC", "LIMIT 11",
	} {
		if !strings.Contains(st.SQL, want) {
			t.Errorf("SQL lacks %q:\n%s", want, st.SQL)
		}
	}
	// The resource filter stays in WHERE; the span filter is per group.
	whereSQL, havingSQL, _ := strings.Cut(st.SQL, "GROUP BY")
	if !strings.Contains(whereSQL, "k8s.workload.name") || strings.Contains(havingSQL, "k8s.workload.name") {
		t.Errorf("resource filter not in WHERE:\n%s", st.SQL)
	}
	if !strings.Contains(havingSQL, "HAVING countIf(if(mapContains(SpanAttributes, {") || !strings.Contains(havingSQL, "countIf(mapContains(SpanAttributes, {") {
		t.Errorf("span filters not per group:\n%s", st.SQL)
	}
}

func TestAISessionsByUser(t *testing.T) {
	st, err := AISessionsQuery{Scope: aiScope(), By: AISessionByUser}.Compile()
	if err != nil {
		t.Fatal(err)
	}
	assertParameterized(t, st)
	if !strings.Contains(st.SQL, "WITH SpanAttributes['user.id'] AS group_key") || !strings.Contains(st.SQL, "LIMIT 26") {
		t.Errorf("user grouping / default limit:\n%s", st.SQL)
	}
	if strings.Contains(st.SQL, "HAVING") {
		t.Errorf("no filter, no cursor: no HAVING\n%s", st.SQL)
	}
	// The zero grouping is the conversation one, with the same cursors.
	zero, conv := AISessionsQuery{Scope: aiScope()}, AISessionsQuery{Scope: aiScope(), By: AISessionByConversation}
	if zero.Fingerprint() != conv.Fingerprint() {
		t.Error("the zero grouping's cursor does not continue the conversation grouping's")
	}
	if zero.Fingerprint() == (AISessionsQuery{Scope: aiScope(), By: AISessionByUser}).Fingerprint() {
		t.Error("a conversation cursor continues a user list")
	}
}

func TestAISessionsRefusals(t *testing.T) {
	long := aiScope()
	long.End = long.Start.Add(MaxRangeAISessions + time.Hour)
	for name, q := range map[string]AISessionsQuery{
		"unknown grouping": {Scope: aiScope(), By: "chat"},
		"limit too big":    {Scope: aiScope(), Limit: MaxAISessionLimit + 1},
		"negative limit":   {Scope: aiScope(), Limit: -1},
		"long key":         {Scope: aiScope(), Key: strings.Repeat("k", maxPanelValueLen+1)},
		"control key":      {Scope: aiScope(), Key: "a\x00b"},
		"bad utf-8 key":    {Scope: aiScope(), Key: "\xff"},
		"range too long":   {Scope: long},
		"no range":         {Scope: Scope{Database: "t_org_a"}},
		"bad database":     {Scope: Scope{Database: "t;drop", Start: t0, End: t0.Add(time.Hour)}},
		"local default":    {Scope: Scope{Database: LocalDatabase, Start: t0, End: t0.Add(time.Hour)}},
		"unknown filter":   {Scope: Scope{Database: "t_org_a", Start: t0, End: t0.Add(time.Hour), Filters: []AttrFilter{{Key: "nope", Value: "x"}}}},
		"foreign cursor":   {Scope: aiScope(), Cursor: &AISessionCursor{LastNano: 1, Key: "c", Finger: "other"}},
		"user cursor": {Scope: aiScope(), Cursor: &AISessionCursor{LastNano: 1, Key: "c",
			Finger: AISessionsQuery{Scope: aiScope(), By: AISessionByUser}.Fingerprint()}},
	} {
		if _, err := q.Compile(); !isInvalid(err) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	local := Scope{Database: LocalDatabase, Local: true, Start: t0, End: t0.Add(time.Hour)}
	if st, err := (AISessionsQuery{Scope: local}).Compile(); err != nil || !strings.Contains(st.SQL, "FROM default.otel_traces") {
		t.Errorf("local scope: %v\n%s", err, st.SQL)
	}
	for _, bad := range []string{"", "x\ny", strings.Repeat("é", maxPanelValueLen)} {
		if CheckAISessionKey(bad) == nil {
			t.Errorf("CheckAISessionKey(%q) accepted", bad)
		}
	}
	for _, ok := range []string{"0b6f1c2e-5a8d-4c4e-9a1f-3f6b2c7d8e9a", "sess-1", "user@example.org", "会話 1"} {
		if err := CheckAISessionKey(ok); err != nil {
			t.Errorf("CheckAISessionKey(%q): %v", ok, err)
		}
	}
}

func TestDecodeAISessionCursor(t *testing.T) {
	q := AISessionsQuery{Scope: aiScope(), By: AISessionByUser}
	at := t0.Add(90 * time.Minute).Add(123 * time.Nanosecond)
	c, err := DecodeAISessionCursor(q.NextCursor(at, "u-1"))
	if err != nil {
		t.Fatal(err)
	}
	if c.LastNano != at.UnixNano() || c.Key != "u-1" || c.Finger != q.Fingerprint() {
		t.Errorf("cursor = %+v", c)
	}
	if c, err := DecodeAISessionCursor(""); c != nil || err != nil {
		t.Errorf("empty token: %v %v", c, err)
	}
	for _, tok := range []string{"!!", encodeCursor(map[string]any{"t": 1, "k": "x"}), encodeCursor(map[string]any{"t": 1, "f": "x"})} {
		if _, err := DecodeAISessionCursor(tok); !isInvalid(err) {
			t.Errorf("%q: err = %v, want ErrInvalid", tok, err)
		}
	}
}

func TestAISessionsParse(t *testing.T) {
	first, last := t0.Add(time.Hour), t0.Add(2*time.Hour)
	cost := 0.042
	row := func(key string, last time.Time, cost *float64, models []string) []any {
		return []any{key, "u-1", uint64(1), uint64(1), first, last, uint64(3),
			uint64(7), uint64(4), uint64(2), uint64(1),
			uint64(1200), uint64(300), uint64(900), uint64(50), uint64(20),
			cost, uint64(6), models, uint64(len(models))}
	}
	q := AISessionsQuery{Scope: aiScope(), Limit: 2}
	run := func(_ context.Context, st Stmt) (Rows, error) {
		return &anyRows{rows: [][]any{
			row("c-3", last, &cost, []string{"claude-sonnet-5", "gpt-5"}),
			row("c-2", last.Add(-time.Minute), nil, nil),
			row("c-1", last.Add(-2*time.Minute), nil, nil),
		}}, nil
	}
	page, err := ListAISessions(context.Background(), run, q)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Sessions) != 2 {
		t.Fatalf("got %d rows, want the page of 2", len(page.Sessions))
	}
	want := AISession{
		Key: "c-3", UserID: "u-1", Users: 1, Conversations: 1, FirstSeen: first, LastSeen: last, Traces: 3,
		ModelCalls: 7, ToolCalls: 4, AgentTurns: 2, Failed: 1,
		InputTokens: 1200, OutputTokens: 300, CacheReadTokens: 900, CacheWriteTokens: 50, ReasoningTokens: 20,
		CostUSD: &cost, CostCalls: 6, Models: []string{"claude-sonnet-5", "gpt-5"}, ModelCount: 2,
	}
	if !reflect.DeepEqual(page.Sessions[0], want) {
		t.Errorf("row 0 = %+v\nwant %+v", page.Sessions[0], want)
	}
	if s := page.Sessions[1]; s.CostUSD != nil || s.Models == nil {
		t.Errorf("unreported cost must stay nil and no models an empty list: %+v", s)
	}
	if page.Sessions[0].Duration() != time.Hour {
		t.Errorf("duration = %v", page.Sessions[0].Duration())
	}
	c, err := DecodeAISessionCursor(page.NextCursor)
	if err != nil || c.Key != "c-2" || c.LastNano != last.Add(-time.Minute).UnixNano() {
		t.Fatalf("next cursor = %+v, %v", c, err)
	}
	q.Cursor = c
	if _, err := q.Compile(); err != nil {
		t.Errorf("the next page's cursor does not fit its query: %v", err)
	}
}

func TestAISessionTraceFilters(t *testing.T) {
	for by, key := range map[AISessionBy]string{"": genai.AttrConversationID, AISessionByConversation: genai.AttrConversationID, AISessionByUser: genai.AttrUserID} {
		fs := by.TraceFilters(rumHostile)
		if !reflect.DeepEqual(fs[0], AttrFilter{Key: "span.attr." + key, Op: "eq", Value: rumHostile}) || fs[1].Op != "exists" {
			t.Errorf("%q: %+v", by, fs)
		}
		// The drill-down compiles on the trace list, binding the key.
		sc := aiScope()
		sc.Filters = fs
		st, err := TraceQuery{Scope: sc, Limit: 5}.Compile()
		if err != nil {
			t.Fatalf("%q: %v", by, err)
		}
		assertParameterized(t, st, rumHostile)
	}
	if AISessionBy("chat").Key() != "" {
		t.Error("an unknown grouping has a key")
	}
}

// The GenAI keys a trace list filters and groups by are the attribute names
// pkg/observe/genai emits.
func TestGenAIKeysAreAllowlisted(t *testing.T) {
	for _, k := range []string{genai.AttrOperationName, genai.AttrRequestModel, genai.AttrAgentName, genai.AttrConversationID, genai.AttrUserID} {
		if attrClasses[k] != classSpan {
			t.Errorf("%s is not an allowlisted span key", k)
		}
	}
}
