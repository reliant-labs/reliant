package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/observe/genai"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

// aiRow is one row of the AI panel (obsbackend.AIPanelID): a service's calls
// of one operation, and of one tool for execute_tool.
func aiRow(svc, op, tool string, calls, errs, p95 float64) string {
	return fmt.Sprintf(`{"group":{"service.name":%q,"span.attr.gen_ai.operation.name":%q,"span.attr.gen_ai.tool.name":%q},"values":[%g,%g,%g]}`,
		svc, op, tool, calls, errs, p95)
}

// sqlReply is a control plane's answer to a sql panel: its columns (a name
// ending "#" is numeric) and rows of values in column order.
func sqlReply(cols []string, rows ...[]any) string {
	type col struct {
		Name    string `json:"name"`
		Type    string `json:"type"`
		Numeric bool   `json:"numeric"`
	}
	type row struct {
		Group  map[string]string `json:"group"`
		Values []float64         `json:"values"`
	}
	var cs []col
	for _, c := range cols {
		name, numeric := strings.CutSuffix(c, "#")
		cs = append(cs, col{Name: name, Type: map[bool]string{true: "Float64", false: "String"}[numeric], Numeric: numeric})
	}
	var rs []row
	for _, r := range rows {
		out := row{Group: map[string]string{}}
		for i, v := range r {
			if cs[i].Numeric {
				out.Values = append(out.Values, v.(float64))
			} else {
				out.Group[cs[i].Name] = v.(string)
			}
		}
		rs = append(rs, out)
	}
	b, _ := json.Marshal(map[string]any{"sqlColumns": cs, "rows": rs, "draw": "table"})
	return string(b)
}

// costReply is the AI cost read's answer: one service's model calls of one
// model, all with a reported cost.
func costReply(svc string, calls, usd, traces float64) string {
	return sqlReply([]string{"service", "provider", "model", "calls#", "reported_calls#", "reported_usd#", "priceable_calls#",
		"uncached_sum#", "out_sum#", "cr_sum#", "cw_sum#", "traces#"},
		[]any{svc, "openai", "gpt-4o", calls, calls, usd, 0.0, 0.0, 0.0, 0.0, 0.0, traces})
}

// scoresReply is the scores read's answer: one numeric score.
func scoresReply(name string, samples, mean float64) string {
	return sqlReply([]string{"name", "type", "feedback#", "samples#", "mean#"}, []any{name, "numeric", 0.0, samples, mean})
}

// A hosted check reads each window's AI calls itself (the after window at
// the judged release's version), judges them by the AI rule, and warns: a
// release whose agent got slower and whose search tool broke still passes
// under the default policy, and the JSON names both.
func TestObsCheckHostedJudgesTheAICalls(t *testing.T) {
	reply := strings.ReplaceAll(healthReply("RELEASE_VERDICT_PASS", true, "", ""), `"service":"api"`, `"service":"agent"`)
	before := rowsReply(aiRow("agent", genai.OpChat, "", 400, 4, 900), aiRow("agent", genai.OpExecuteTool, "search", 200, 2, 50))
	after := rowsReply(aiRow("agent", genai.OpChat, "", 400, 4, 2700), aiRow("agent", genai.OpExecuteTool, "search", 200, 80, 50))
	run := func(t *testing.T, args ...string) (int, map[string]any, *seqCaller) {
		caller := &seqCaller{replies: map[string][]string{procHealth: {reply}, procAIPanel: {before, after},
			procAICost:   {costReply("agent", 400, 4, 100), costReply("agent", 400, 12, 100)},
			procAIScores: {scoresReply("helpfulness", 40, 4), scoresReply("helpfulness", 40, 3)}}}
		caller.replies[procPanel+"#ai-model-latency"] = []string{
			rowsReply(`{"group":{"service.name":"agent"},"values":[900]}`),
			rowsReply(`{"group":{"service.name":"agent"},"values":[2700]}`),
		}
		out, _, err := newObsCheckHarness().run(t, cloudFacts(), caller, nil, append([]string{"check", "prod", "--json"}, args...)...)
		return exitCodeForError(err), decode(t, out), caller
	}

	code, doc, caller := run(t)
	if code != 0 || doc["verdict"] != "PASS" {
		t.Fatalf("default policy: exit %d, verdict %v: AI findings warn", code, doc["verdict"])
	}
	lat := findingOf(doc, release.HealthAILatency)
	if lat == nil || lat["policy"] != releasehealth.PolicyWarn || lat["value"] != 3.0 || lat["service"] != "agent" {
		t.Errorf("ai_latency = %v", lat)
	}
	tool := findingOf(doc, release.HealthAIToolErrors)
	if tool == nil || tool["ref"] != "search" || !strings.Contains(fmt.Sprint(tool["message"]), "tool search (agent)") {
		t.Errorf("ai_tool_errors = %v", tool)
	}
	if e := findingOf(doc, release.HealthAIErrorRate); e == nil {
		t.Errorf("ai_error_rate: 84 of 600 calls failed after, 6 before: %v", doc["findings"])
	}
	if ai, _ := doc["ai"].([]any); len(ai) != 1 {
		t.Errorf("ai = %v", doc["ai"])
	}
	// What the calls cost, per trace, tripled; the helpfulness score fell
	// by a quarter: both warn, about the agent and about the env.
	if c := findingOf(doc, release.HealthAICost); c == nil || c["policy"] != releasehealth.PolicyWarn || c["value"] != 3.0 || c["service"] != "agent" {
		t.Errorf("ai_cost = %v", c)
	}
	if sc := findingOf(doc, release.HealthAIScore); sc == nil || sc["policy"] != releasehealth.PolicyWarn || sc["ref"] != "helpfulness" || sc["value"] != 0.25 {
		t.Errorf("ai_score = %v", sc)
	}
	if scores, _ := doc["ai_scores"].([]any); len(scores) != 1 {
		t.Errorf("ai_scores = %v", doc["ai_scores"])
	}
	if len(caller.outcomeCalls) != 4 {
		t.Fatalf("the AI cost and scores reads ran %d times, want each once per window", len(caller.outcomeCalls))
	}
	var costs []string
	for _, c := range caller.outcomeCalls {
		if !strings.Contains(c.body, "FROM scores") {
			costs = append(costs, c.body)
		}
	}
	if len(costs) != 2 || strings.Contains(costs[0], "service.version") || !strings.Contains(costs[1], `ResourceAttributes['service.version'] = 'v2'`) {
		t.Errorf("the before window's cost is read whole, the after window's at the release: %q", costs)
	}
	if len(caller.aiCalls) != 2 {
		t.Fatalf("the AI panel ran %d times, want once per window", len(caller.aiCalls))
	}
	if b := caller.aiCalls[0].body; strings.Contains(b, "service.version") {
		t.Errorf("the before window is read whole: %s", b)
	}
	if a := caller.aiCalls[1].body; !strings.Contains(a, `"field":"resource.attr.service.version","op":"eq","value":"v2"`) ||
		!strings.Contains(a, `"op":"neq","value":"canceled"`) || !strings.Contains(a, genai.OpExecuteTool) {
		t.Errorf("the after window is the release's own calls, cancellations no failure: %s", a)
	}
	// The AI thresholds never reach the control plane, which may predate them.
	if strings.Contains(caller.calls[0].body, "ai_min_calls") {
		t.Errorf("an AI threshold was sent: %s", caller.calls[0].body)
	}

	code, doc, caller = run(t, "--fail-on", "ai_tool_errors", "--threshold", "ai_min_calls=10")
	if code != 1 || doc["verdict"] != "FAIL" {
		t.Errorf("--fail-on ai_tool_errors: exit %d, verdict %v", code, doc["verdict"])
	}
	if f := findingOf(doc, release.HealthAIToolErrors); f == nil || f["policy"] != releasehealth.PolicyFail {
		t.Errorf("ai_tool_errors = %v", f)
	}

	// An env that gates ai_cost fails the release on it.
	code, doc, _ = run(t, "--fail-on", "ai_cost")
	if f := findingOf(doc, release.HealthAICost); code != 1 || f == nil || f["policy"] != releasehealth.PolicyFail {
		t.Errorf("--fail-on ai_cost: exit %d, ai_cost %v", code, f)
	}
	if strings.Contains(caller.calls[0].body, "ai_min_calls") {
		t.Errorf("an AI threshold override was sent: %s", caller.calls[0].body)
	}
}

// Empty AI windows are listed and hold no verdict: a service that makes no
// AI call has no AI evidence to judge (forge bug 8f41ab95). A failed read is
// uncertainty, never a finding, and says so in its reason_code.
func TestObsCheckAIReadsNothingOrFails(t *testing.T) {
	reply := healthReply("RELEASE_VERDICT_PASS", true, "", "")
	caller := &seqCaller{replies: map[string][]string{procHealth: {reply}, procAIPanel: {`{"rows":[]}`}}}
	out, _, err := newObsCheckHarness().run(t, cloudFacts(), caller, nil, "check", "prod", "--json")
	doc := decode(t, out)
	if exitCodeForError(err) != 0 || doc["verdict"] != "PASS" || doc["ai"] != nil {
		t.Errorf("no AI calls: exit %d, verdict %v, ai %v", exitCodeForError(err), doc["verdict"], doc["ai"])
	}
	if !strings.Contains(fmt.Sprint(doc["not_evaluated"]), releasehealth.NotEvaluatedAI+" 1 service(s) have no AI calls in either window: api") {
		t.Errorf("empty windows must name missing AI evidence: %v", doc["not_evaluated"])
	}

	caller = &seqCaller{replies: map[string][]string{procHealth: {reply}, procAIPanel: {`not json`}}}
	out, _, err = newObsCheckHarness().run(t, cloudFacts(), caller, nil, "check", "prod", "--json")
	doc = decode(t, out)
	if exitCodeForError(err) != 2 || doc["verdict"] != "INCONCLUSIVE" || !strings.Contains(fmt.Sprint(doc["not_evaluated"]), releasehealth.NotEvaluatedAI+" the AI calls could not be read") {
		t.Errorf("a failed read: exit %d, verdict %v, not_evaluated %v", exitCodeForError(err), doc["verdict"], doc["not_evaluated"])
	}
	if doc["reason_code"] != releasehealth.ReasonAINotEvaluated {
		t.Errorf("a failed read: reason_code %v, want %s", doc["reason_code"], releasehealth.ReasonAINotEvaluated)
	}
}

// An unread AI panel must not end --early-pass while the service/window
// evidence alone would pass. Keep polling until the window closes.
func TestObsCheckEarlyPassWaitsWhenAIReadFails(t *testing.T) {
	open := healthReply("RELEASE_VERDICT_INCONCLUSIVE", false, "", "")
	closed := healthReply("RELEASE_VERDICT_PASS", true, "", "")
	caller := &seqCaller{replies: map[string][]string{
		procHealth:  {open, open, closed},
		procAIPanel: {`not json`},
	}}
	h := newObsCheckHarness()
	out, _, err := h.run(t, cloudFacts(), caller, nil,
		"check", "prod", "--wait", "--early-pass", "1m", "--json")
	doc := decode(t, out)
	if exitCodeForError(err) != 2 || doc["verdict"] != "INCONCLUSIVE" {
		t.Fatalf("failed AI read: exit %d, verdict %v", exitCodeForError(err), doc["verdict"])
	}
	if h.sleeps != 2 || caller.n[procHealth] != 3 {
		t.Errorf("stopped before window completion: sleeps %d, health reads %d", h.sleeps, caller.n[procHealth])
	}
	if doc["early_pass"] != nil {
		t.Errorf("unread AI evidence passed early: %v", doc["early_pass"])
	}
	if !strings.Contains(fmt.Sprint(doc["not_evaluated"]), releasehealth.NotEvaluatedAI+" the AI calls could not be read") {
		t.Errorf("missing AI uncertainty: %v", doc["not_evaluated"])
	}
}

// The local backend runs the same panel over the ClickStack.
func TestAIPanelIsOneTableReadPerWindow(t *testing.T) {
	if obsbackend.AIPanelID != "ai-calls" {
		t.Errorf("AIPanelID = %q", obsbackend.AIPanelID)
	}
	j := obsbackend.JoinAIHealth(
		[]obsbackend.AIServiceCalls{{Service: "b", Window: releasehealth.AIWindow{Model: releasehealth.AICalls{Calls: 1}}, Tools: map[string]releasehealth.AICalls{"t": {Calls: 2}}}},
		[]obsbackend.AIServiceCalls{{Service: "a"}, {Service: "b", Tools: map[string]releasehealth.AICalls{"u": {Calls: 3}}}}, "v2")
	if len(j) != 2 || j[0].Service != "a" || j[1].Service != "b" || len(j[1].Tools) != 2 || j[1].Tools[0].Tool != "t" || j[1].Tools[1].After.Calls != 3 || j[1].AfterVersion != "v2" {
		t.Errorf("JoinAIHealth = %+v", j)
	}
}
