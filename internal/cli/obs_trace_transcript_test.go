package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/observe/genai"
)

// transcriptShape is a step tree as "kind:label" lines, two spaces per level.
func transcriptShape(steps []*obsTranscriptStep, indent string) []string {
	var out []string
	for _, s := range steps {
		out = append(out, indent+s.Kind+":"+s.Label)
		out = append(out, transcriptShape(s.Children, indent+"  ")...)
	}
	return out
}

func TestBuildTranscript(t *testing.T) {
	t0 := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	span := func(id, parent, name string, startMs, durMs int, attrs map[string]string) obsbackend.Span {
		return obsbackend.Span{SpanID: id, ParentID: parent, Name: name, Service: "agent", Start: at(startMs), DurationNs: int64(durMs) * 1e6, StatusCode: "unset", Attributes: attrs}
	}
	chat := func(id, parent string, startMs int, attrs map[string]string) obsbackend.Span {
		a := map[string]string{genai.AttrOperationName: genai.OpChat, genai.AttrRequestModel: "claude-sonnet-5"}
		for k, v := range attrs {
			a[k] = v
		}
		return span(id, parent, "chat claude-sonnet-5", startMs, 100, a)
	}
	step := func(doc *obsTraceTranscriptDoc, id string) *obsTranscriptStep {
		var find func([]*obsTranscriptStep) *obsTranscriptStep
		find = func(ss []*obsTranscriptStep) *obsTranscriptStep {
			for _, s := range ss {
				if s.SpanID == id {
					return s
				}
				if f := find(s.Children); f != nil {
					return f
				}
			}
			return nil
		}
		return find(doc.Steps)
	}

	for _, tc := range []struct {
		name  string
		spans []obsbackend.Span
		check func(t *testing.T, doc *obsTraceTranscriptDoc)
	}{
		{
			name: "nests workflow, node, agent, model and tool, lifting AI steps out of non-AI spans",
			spans: []obsbackend.Span{
				span("http", "", "POST /run", 0, 1000, nil),
				span("wf", "http", "invoke_workflow triage", 1, 900, map[string]string{genai.AttrOperationName: genai.OpInvokeWorkflow, genai.AttrWorkflowName: "triage"}),
				span("node", "wf", "workflow.node classify", 2, 800, map[string]string{genai.AttrNodeID: "classify"}),
				span("agent", "node", "invoke_agent triager", 3, 700, map[string]string{genai.AttrOperationName: genai.OpInvokeAgent, genai.AttrAgentName: "triager"}),
				chat("m1", "agent", 4, nil),
				span("client", "m1", "POST api.anthropic.com", 5, 90, map[string]string{"http.request.method": "POST"}),
				chat("m-nested", "client", 6, map[string]string{genai.AttrResponseModel: "claude-haiku-4-5"}),
				span("db", "agent", "SELECT tools", 200, 5, nil),
				span("tool", "db", "execute_tool grep", 201, 20, map[string]string{genai.AttrOperationName: genai.OpExecuteTool, genai.AttrToolName: "grep"}),
			},
			check: func(t *testing.T, doc *obsTraceTranscriptDoc) {
				want := []string{
					"workflow:triage",
					"  node:classify",
					"    agent:triager",
					"      model:claude-sonnet-5",
					"        model:claude-haiku-4-5",
					"      tool:grep",
				}
				if got := transcriptShape(doc.Steps, ""); strings.Join(got, "\n") != strings.Join(want, "\n") {
					t.Errorf("steps:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
				}
				if doc.Totals.ModelCalls != 2 || doc.Totals.ToolCalls != 1 || doc.Totals.AgentTurns != 1 {
					t.Errorf("totals %+v", doc.Totals)
				}
				if s := step(doc, "tool"); s.OffsetMs != 201 || s.DurationMs != 20 || s.Model != "" || s.Tokens != nil {
					t.Errorf("tool step %+v", s)
				}
			},
		},
		{
			name: "a cancellation is not a failure; an error status is",
			spans: []obsbackend.Span{
				func() obsbackend.Span {
					s := chat("canceled", "", 0, map[string]string{genai.AttrErrorType: genai.ErrorTypeCanceled})
					s.StatusCode = "STATUS_CODE_ERROR"
					return s
				}(),
				func() obsbackend.Span {
					s := chat("failed", "", 10, map[string]string{genai.AttrErrorType: "rate_limit"})
					s.StatusCode = "Error"
					return s
				}(),
				func() obsbackend.Span {
					// An exception recorded on a call whose status stayed unset
					// (it was retried) is no failed step.
					s := chat("retried", "", 20, map[string]string{genai.AttrRetries: "2"})
					s.Events = []obsbackend.SpanEvent{{Name: "exception", Time: at(21)}}
					return s
				}(),
			},
			check: func(t *testing.T, doc *obsTraceTranscriptDoc) {
				if s := step(doc, "canceled"); s.Failed || s.ErrorType != "canceled" {
					t.Errorf("canceled step %+v", s)
				}
				if s := step(doc, "failed"); !s.Failed || s.ErrorType != "rate_limit" {
					t.Errorf("failed step %+v", s)
				}
				if s := step(doc, "retried"); s.Failed || s.Retries != 2 {
					t.Errorf("retried step %+v", s)
				}
				if doc.Totals.Failed != 1 {
					t.Errorf("failed total %d, want 1", doc.Totals.Failed)
				}
			},
		},
		{
			name: "no reported cost is no figure, never $0",
			spans: []obsbackend.Span{
				chat("a", "", 0, nil),
				chat("b", "", 10, map[string]string{genai.AttrCostUSD: ""}),
				chat("c", "", 20, map[string]string{genai.AttrCostUSD: "not-a-number"}),
			},
			check: func(t *testing.T, doc *obsTraceTranscriptDoc) {
				for _, s := range doc.Steps {
					if s.CostUSD != nil || s.CostSource != "" {
						t.Errorf("step %s has cost %v %q", s.SpanID, s.CostUSD, s.CostSource)
					}
				}
				if doc.Totals.CostUSD != nil || doc.Totals.CostSource != "" {
					t.Errorf("totals cost %v %q, want none", doc.Totals.CostUSD, doc.Totals.CostSource)
				}
				raw, _ := json.Marshal(doc)
				if strings.Contains(string(raw), "cost_usd") {
					t.Errorf("an unreported cost reached the JSON: %s", raw)
				}
			},
		},
		{
			name: "a reported cost is summed, under either name",
			spans: []obsbackend.Span{
				chat("a", "", 0, map[string]string{genai.AttrCostUSD: "0.0125"}),
				chat("b", "", 10, map[string]string{genai.AttrCostUSDReliant: "0.5"}),
				// The forge name wins when both are present.
				chat("c", "", 20, map[string]string{genai.AttrCostUSD: "0.25", genai.AttrCostUSDReliant: "9"}),
				chat("d", "", 30, nil),
			},
			check: func(t *testing.T, doc *obsTraceTranscriptDoc) {
				if s := step(doc, "a"); s.CostUSD == nil || *s.CostUSD != 0.0125 || s.CostSource != "reported" {
					t.Errorf("step a cost %+v", s)
				}
				if s := step(doc, "c"); *s.CostUSD != 0.25 {
					t.Errorf("step c cost %v, want the forge name's 0.25", *s.CostUSD)
				}
				if c := doc.Totals.CostUSD; c == nil || *c != 0.7625 || doc.Totals.CostSource != "reported" {
					t.Errorf("totals cost %v %q", c, doc.Totals.CostSource)
				}
			},
		},
		{
			name: "tokens: the cache-read draft name, then the legacy one",
			spans: []obsbackend.Span{
				chat("legacy", "", 0, map[string]string{
					genai.AttrUsageInputTokens: "1200", genai.AttrUsageOutputTokens: "300",
					genai.AttrUsageCacheReadInputTokensLegacy: "800", genai.AttrUsageCacheCreationInputTokens: "50",
					genai.AttrUsageReasoningOutputTokens: "40",
				}),
				chat("current", "", 10, map[string]string{
					genai.AttrUsageInputTokens: "100", genai.AttrUsageCacheReadInputTokens: "70",
					genai.AttrUsageCacheReadInputTokensLegacy: "999", genai.AttrUsageOutputTokens: "-5",
				}),
			},
			check: func(t *testing.T, doc *obsTraceTranscriptDoc) {
				if s := step(doc, "legacy"); *s.Tokens != (obsTranscriptTokens{Input: 1200, Output: 300, CacheRead: 800, CacheWrite: 50, Reasoning: 40}) {
					t.Errorf("legacy tokens %+v", *s.Tokens)
				}
				if s := step(doc, "current"); s.Tokens.CacheRead != 70 || s.Tokens.Output != 0 {
					t.Errorf("current tokens %+v (cache read must prefer the draft name; a negative count is 0)", *s.Tokens)
				}
				if tok := doc.Totals.Tokens; tok.Input != 1300 || tok.CacheRead != 870 {
					t.Errorf("totals tokens %+v", tok)
				}
			},
		},
		{
			name: "time to first token, model and provider",
			spans: []obsbackend.Span{
				func() obsbackend.Span {
					s := chat("streamed", "", 100, map[string]string{
						genai.AttrResponseModel: "claude-sonnet-5-20261101", genai.AttrSystem: "anthropic",
						genai.AttrResponseFinishReasons: `["end_turn"]`,
					})
					s.Events = []obsbackend.SpanEvent{{Name: genai.EventFirstToken, Time: at(400)}}
					return s
				}(),
				chat("whole", "", 200, map[string]string{genai.AttrProviderName: "openai", genai.AttrSystem: "ignored"}),
			},
			check: func(t *testing.T, doc *obsTraceTranscriptDoc) {
				s := step(doc, "streamed")
				if s.TTFTMs == nil || *s.TTFTMs != 300 {
					t.Errorf("ttft %v, want 300", s.TTFTMs)
				}
				if s.Model != "claude-sonnet-5-20261101" || s.Label != s.Model || s.Provider != "anthropic" || s.FinishReasons != `["end_turn"]` || s.OffsetMs != 100 {
					t.Errorf("streamed step %+v", s)
				}
				if w := step(doc, "whole"); w.TTFTMs != nil || w.Provider != "openai" {
					t.Errorf("whole step %+v", w)
				}
			},
		},
		{
			name: "session ids, conventions, and no content",
			spans: []obsbackend.Span{
				span("agent", "", "invoke_agent a", 0, 10, map[string]string{
					genai.AttrOperationName: genai.OpInvokeAgent, genai.AttrConversationID: "chat-1", genai.AttrConvention: "openinference",
					"gen_ai.input.messages": "SECRET PROMPT",
				}),
				chat("m", "agent", 1, map[string]string{genai.AttrUserID: "u-7", genai.AttrConvention: "genai", "gen_ai.output.messages": "SECRET REPLY"}),
				chat("m2", "agent", 2, map[string]string{genai.AttrConvention: "genai"}),
			},
			check: func(t *testing.T, doc *obsTraceTranscriptDoc) {
				if doc.ConversationID != "chat-1" || doc.UserID != "u-7" || strings.Join(doc.Conventions, ",") != "genai,openinference" {
					t.Errorf("session %q user %q conventions %v", doc.ConversationID, doc.UserID, doc.Conventions)
				}
				raw, _ := json.Marshal(doc)
				if strings.Contains(string(raw), "SECRET") || doc.Content != "not_captured" {
					t.Errorf("content reached the transcript: %s", raw)
				}
			},
		},
		{
			name:  "no GenAI spans: empty steps, never nil",
			spans: []obsbackend.Span{span("r", "", "GET /x", 0, 10, nil)},
			check: func(t *testing.T, doc *obsTraceTranscriptDoc) {
				raw, _ := json.Marshal(doc)
				if !strings.Contains(string(raw), `"steps":[]`) || !strings.Contains(string(raw), `"conventions":[]`) {
					t.Errorf("empty transcript %s", raw)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.check(t, buildTranscript(tc.spans, t0))
		})
	}
}

// genaiTraceBackend answers Trace with an agent turn under an HTTP handler:
// a streamed model call with a reported cost, and a failed tool call.
type genaiTraceBackend struct {
	obsbackend.Backend
	start time.Time
	plain bool
}

func (b genaiTraceBackend) Info() obsbackend.Info {
	return obsbackend.Info{Env: "dev", Backend: obsbackend.BackendLocal}
}

func (b genaiTraceBackend) Trace(_ context.Context, req obsbackend.TraceRequest) (obsbackend.TraceResult, error) {
	at := func(ms int) time.Time { return b.start.Add(time.Duration(ms) * time.Millisecond) }
	spans := []obsbackend.Span{{SpanID: "r", Name: "POST /chat", Kind: "server", Service: "api", Start: at(0), DurationNs: 2_000 * 1e6, StatusCode: "unset"}}
	if !b.plain {
		spans = append(spans,
			obsbackend.Span{SpanID: "a", ParentID: "r", Name: "invoke_agent helper", Service: "api", Start: at(5), DurationNs: 1_900 * 1e6, StatusCode: "unset",
				Attributes: map[string]string{genai.AttrOperationName: genai.OpInvokeAgent, genai.AttrAgentName: "helper", genai.AttrConversationID: "conv-1", genai.AttrUserID: "u-1"}},
			obsbackend.Span{SpanID: "m", ParentID: "a", Name: "chat claude-sonnet-5", Service: "api", Start: at(10), DurationNs: 1_200 * 1e6, StatusCode: "unset",
				Attributes: map[string]string{genai.AttrOperationName: genai.OpChat, genai.AttrProviderName: "anthropic", genai.AttrResponseModel: "claude-sonnet-5",
					genai.AttrUsageInputTokens: "1200", genai.AttrUsageOutputTokens: "300", genai.AttrCostUSD: "0.0123"},
				Events: []obsbackend.SpanEvent{{Name: genai.EventFirstToken, Time: at(310)}}},
			obsbackend.Span{SpanID: "t", ParentID: "a", Name: "execute_tool grep", Service: "api", Start: at(1_300), DurationNs: 20 * 1e6, StatusCode: "error", StatusMessage: "exit 2",
				Attributes: map[string]string{genai.AttrOperationName: genai.OpExecuteTool, genai.AttrToolName: "grep", genai.AttrErrorType: "exit_status"}},
		)
	}
	return obsbackend.TraceResult{TraceID: req.TraceID, Spans: spans}, nil
}

func TestObsTraceTranscript(t *testing.T) {
	start := obsNow.Add(-10 * time.Minute)
	run := func(plain bool, args ...string) string {
		var out, errb bytes.Buffer
		old := obsDepsOverride
		t.Cleanup(func() { obsDepsOverride = old })
		obsDepsOverride = &obsDeps{
			Facts:   func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return devFacts(), nil },
			Local:   func(string) obsbackend.Backend { return genaiTraceBackend{start: start, plain: plain} },
			Now:     func() time.Time { return obsNow },
			Release: func(context.Context, string, time.Time) (*liveRelease, error) { return nil, nil },
		}
		cmd := newTestRootCmd(t)
		cmd.SetOut(&out)
		cmd.SetErr(&errb)
		cmd.SetArgs(append([]string{"obs", "trace", "0af7651916cd43dd8448eb211c80319c", "dev"}, args...))
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("%v\n%s", err, errb.String())
		}
		return out.String()
	}

	if _, ok := decode(t, run(false, "--json"))["transcript"]; ok {
		t.Error("transcript without --transcript: the flag is additive")
	}

	doc := decode(t, run(false, "--transcript", "--json"))
	if _, ok := doc["tree"]; !ok {
		t.Error("--transcript --json dropped the tree; the transcript is additive")
	}
	tr := doc["transcript"].(map[string]any)
	if tr["conversation_id"] != "conv-1" || tr["user_id"] != "u-1" || tr["content"] != "not_captured" || !strings.Contains(tr["note"].(string), "metadata only") {
		t.Errorf("transcript head %v", tr)
	}
	totals := tr["totals"].(map[string]any)
	if totals["model_calls"] != float64(1) || totals["tool_calls"] != float64(1) || totals["agent_turns"] != float64(1) || totals["failed"] != float64(1) ||
		totals["cost_usd"] != 0.0123 || totals["cost_source"] != "reported" || totals["tokens"].(map[string]any)["input"] != float64(1200) {
		t.Errorf("totals %v", totals)
	}
	steps := tr["steps"].([]any)
	if len(steps) != 1 {
		t.Fatalf("steps %v: the HTTP handler is no step, its agent is the root", steps)
	}
	agent := steps[0].(map[string]any)
	if agent["kind"] != "agent" || agent["label"] != "helper" || agent["offset_ms"] != float64(5) {
		t.Errorf("agent step %v", agent)
	}
	children := agent["children"].([]any)
	model, tool := children[0].(map[string]any), children[1].(map[string]any)
	if model["kind"] != "model" || model["model"] != "claude-sonnet-5" || model["provider"] != "anthropic" || model["ttft_ms"] != float64(300) ||
		model["duration_ms"] != float64(1200) || model["cost_usd"] != 0.0123 {
		t.Errorf("model step %v", model)
	}
	if tool["kind"] != "tool" || tool["label"] != "grep" || tool["failed"] != true || tool["error_type"] != "exit_status" {
		t.Errorf("tool step %v", tool)
	}

	// --fields selects the transcript alone.
	only := decode(t, run(false, "--transcript", "--json", "--fields", "transcript.totals"))
	if _, ok := only["tree"]; ok {
		t.Errorf("--fields transcript.totals kept the tree: %v", only)
	}

	text := run(false, "--transcript")
	for _, want := range []string{
		"conversation conv-1  user u-1",
		"\nagent helper  +5.0ms  1.90s\n",
		"\n└─ model claude-sonnet-5 (anthropic)  +10ms  1.20s  ttft 300ms  in 1,200 out 300  $0.0123 reported\n",
		"\n└─ tool grep  +1.30s  20ms  FAILED exit_status\n",
		"totals: 1 model call, 1 tool call, 1 agent turn, 1 failed; tokens in 1,200 out 300; cost $0.0123 (reported)",
		"content is not captured",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "POST /chat") {
		t.Errorf("--transcript printed the span tree:\n%s", text)
	}

	// A trace with no GenAI spans says so, and points at the span tree.
	plain := decode(t, run(true, "--transcript", "--json"))
	ptr := plain["transcript"].(map[string]any)
	if s := ptr["steps"].([]any); len(s) != 0 || !strings.Contains(ptr["note"].(string), "no span of this trace carries gen_ai.operation.name") {
		t.Errorf("no-GenAI transcript %v", ptr)
	}
	if sug := plain["suggested"].([]any); len(sug) == 0 || sug[0] != "forge obs trace 0af7651916cd43dd8448eb211c80319c dev" {
		t.Errorf("suggested %v", sug)
	}
	if text := run(true, "--transcript"); !strings.Contains(text, "has no GenAI steps") {
		t.Errorf("no-GenAI text:\n%s", text)
	}
}

// A transcript is metadata only: the arguments a tool call's span recorded
// (the span tree's forensics) never reach it, as text or as transcript{}.
func TestObsTraceTranscriptLeavesOutRecordedArguments(t *testing.T) {
	res, err := genaiTraceBackend{start: obsNow}.Trace(context.Background(), obsbackend.TraceRequest{TraceID: "t"})
	if err != nil {
		t.Fatal(err)
	}
	encode := func() string {
		b, err := json.Marshal(buildTranscript(res.Spans, obsNow))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	before := encode()
	for i := range res.Spans {
		res.Spans[i].Events = append(res.Spans[i].Events, obsbackend.SpanEvent{Name: "forge.forensics",
			Attributes: map[string]string{"forensics.reason": "error", "forensics.arg.orderID": "ord_1042"}})
	}
	if obsbackend.SpanForensics(res.Spans[0]) == nil {
		t.Fatal("the spans carry no forensics; the case exercises nothing")
	}
	if after := encode(); after != before {
		t.Errorf("recorded arguments changed the transcript:\n%s\nwas\n%s", after, before)
	}
}

// A transcript of a truncated read says so: steps past the read are missing.
func TestObsTraceTranscriptSaysWhenTheReadWasTruncated(t *testing.T) {
	start := obsNow.Add(-10 * time.Minute)
	var out, errb bytes.Buffer
	old := obsDepsOverride
	t.Cleanup(func() { obsDepsOverride = old })
	obsDepsOverride = &obsDeps{
		Facts:   func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return devFacts(), nil },
		Local:   func(string) obsbackend.Backend { return truncatedTraceBackend{start: start, counted: true} },
		Now:     func() time.Time { return obsNow },
		Release: func(context.Context, string, time.Time) (*liveRelease, error) { return nil, nil },
	}
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs([]string{"obs", "trace", "6cdcc2b8d409e05528b82b2687a58af2", "dev", "--transcript"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, errb.String())
	}
	if text := out.String(); !strings.Contains(text, "read the first 10,000 spans by start time, up to +2.00s: steps that start after it are not in the transcript") {
		t.Errorf("text does not say the read was truncated:\n%s", text)
	}
}

// contentTraceBackend is genaiTraceBackend on a hosted env that serves
// content reads.
type contentTraceBackend struct {
	genaiTraceBackend
	res  obsbackend.GenAIContentResult
	err  error
	reqs *[]obsbackend.GenAIContentRequest
}

func (b contentTraceBackend) Info() obsbackend.Info {
	return obsbackend.Info{Env: "dev", Backend: obsbackend.BackendCloud}
}

func (b contentTraceBackend) GenAIContent(_ context.Context, req obsbackend.GenAIContentRequest) (obsbackend.GenAIContentResult, error) {
	*b.reqs = append(*b.reqs, req)
	return b.res, b.err
}

func TestObsTraceTranscriptContent(t *testing.T) {
	start := obsNow.Add(-10 * time.Minute)
	run := func(be contentTraceBackend, args ...string) string {
		var out, errb bytes.Buffer
		old := obsDepsOverride
		t.Cleanup(func() { obsDepsOverride = old })
		obsDepsOverride = &obsDeps{
			Facts:   func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return devFacts(), nil },
			Local:   func(string) obsbackend.Backend { return be },
			Now:     func() time.Time { return obsNow },
			Release: func(context.Context, string, time.Time) (*liveRelease, error) { return nil, nil },
		}
		cmd := newTestRootCmd(t)
		cmd.SetOut(&out)
		cmd.SetErr(&errb)
		cmd.SetArgs(append([]string{"obs", "trace", "0af7651916cd43dd8448eb211c80319c", "dev", "--transcript"}, args...))
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("%v\n%s", err, errb.String())
		}
		return out.String()
	}
	const secret = "the user's secret prompt"
	captured := obsbackend.GenAIContentResult{State: obsbackend.GenAIContentCaptured, Truncated: true, Items: []obsbackend.GenAIContentItem{
		{SpanID: "m", Kind: "message", Role: "assistant", Index: 1, Body: "answer"},
		{SpanID: "m", Kind: "message", Role: "user", Index: 0, Body: secret + "\nline two"},
		{SpanID: "t", Kind: "tool_call_arguments", Index: 0, Body: `{"q":"x"}`, Truncated: true},
		{SpanID: "nope", Kind: "message", Body: "a span no step is"},
	}}

	var reqs []obsbackend.GenAIContentRequest
	be := contentTraceBackend{genaiTraceBackend: genaiTraceBackend{start: start}, res: captured, reqs: &reqs}
	doc := decode(t, run(be, "--json"))
	if len(reqs) != 1 || strings.Join(reqs[0].SpanIDs, ",") != "a,m,t" || reqs[0].TraceID != "0af7651916cd43dd8448eb211c80319c" {
		t.Fatalf("content requests %+v", reqs)
	}
	tr := doc["transcript"].(map[string]any)
	if tr["content"] != "captured" || tr["content_truncated"] != true || !strings.Contains(tr["note"].(string), "audited") {
		t.Errorf("transcript head %v", tr)
	}
	agent := tr["steps"].([]any)[0].(map[string]any)
	if _, ok := agent["messages"]; ok {
		t.Errorf("the agent step got messages: %v", agent)
	}
	kids := agent["children"].([]any)
	model, tool := kids[0].(map[string]any), kids[1].(map[string]any)
	// Existing keys are unchanged beside the new one.
	if model["kind"] != "model" || model["model"] != "claude-sonnet-5" || tool["label"] != "grep" {
		t.Errorf("steps changed: %v %v", model, tool)
	}
	msgs, _ := json.Marshal(model["messages"])
	if string(msgs) != `[{"body":"`+secret+`\nline two","index":0,"kind":"message","role":"user"},{"body":"answer","index":1,"kind":"message","role":"assistant"}]` {
		t.Errorf("model messages %s", msgs)
	}
	tmsgs, _ := json.Marshal(tool["messages"])
	if string(tmsgs) != `[{"body":"{\"q\":\"x\"}","index":0,"kind":"tool_call_arguments","truncated":true}]` {
		t.Errorf("tool messages %s", tmsgs)
	}

	text := run(be)
	for _, want := range []string{
		"every content read is audited",
		"│ message user:\n",
		"│   " + secret + "\n",
		"│   line two\n",
		"│ tool_call_arguments (truncated):\n",
		"capped the messages",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}

	for _, tc := range []struct {
		state obsbackend.GenAIContentState
		err   error
		note  string
	}{
		{state: obsbackend.GenAIContentNotCaptured, note: "metadata only"},
		{state: obsbackend.GenAIContentCaptureOff, note: "content capture is off"},
		{state: obsbackend.GenAIContentNoPermission, note: "obs:content:read grant"},
		{state: obsbackend.GenAIContentUnavailable, note: "could not be read"},
		{err: errors.New("boom"), note: "could not be read"},
	} {
		want := string(tc.state)
		if tc.err != nil {
			want = "unavailable"
		}
		t.Run(want, func(t *testing.T) {
			// Items beside a state that is not captured are never shown.
			res := captured
			res.State = tc.state
			be := contentTraceBackend{genaiTraceBackend: genaiTraceBackend{start: start}, res: res, err: tc.err, reqs: &[]obsbackend.GenAIContentRequest{}}
			tr := decode(t, run(be, "--json"))["transcript"].(map[string]any)
			if tr["content"] != want || !strings.Contains(tr["note"].(string), tc.note) {
				t.Errorf("transcript head %v", tr)
			}
			if _, ok := tr["content_truncated"]; ok {
				t.Errorf("content_truncated when not captured: %v", tr)
			}
			for _, out := range []string{run(be, "--json"), run(be)} {
				if strings.Contains(out, secret) || strings.Contains(out, "messages") || strings.Contains(out, "audited") {
					t.Errorf("content shown when %s:\n%s", want, out)
				}
			}
		})
	}

	// No GenAI steps: nothing to read, so no audited read is made.
	var none []obsbackend.GenAIContentRequest
	run(contentTraceBackend{genaiTraceBackend: genaiTraceBackend{start: start, plain: true}, res: captured, reqs: &none}, "--json")
	if len(none) != 0 {
		t.Errorf("content read for a trace with no GenAI steps: %+v", none)
	}
}
