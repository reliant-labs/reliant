package obsbuiltin

import (
	"strconv"

	"github.com/reliant-labs/forge/pkg/observe/genai"
)

// The AI hub's default alert rules (llm-agent-observability §12, slice 7):
// the statements of the AI error rate, tool error, latency regression and
// cost spike defaults the alert catalog declares (forge's obsdash alertDefs,
// ids ai-error-rate, ai-tool-errors, ai-latency and ai-cost-spike). Each is
// one read-only SELECT over otel_traces, in the alert-rule shape: one row per
// firing instance, its label columns first and `value`, only while the
// condition holds.
//
// They read GenAI spans, the same class predicates as the hub's dashboards
// (aiCall, aiTool, aiError), not metrics: no SDK emits a GenAI metric forge
// can count on. Unlike the RED defaults, a ratio of span counts is sound
// here: AI spans are never sampled (genai.KeepSampler), so every stored call
// stands for itself. Every statement also asks mapContains(SpanAttributes,
// 'gen_ai.operation.name'), which the tenant's bloom filter on the span
// attribute keys answers from the index: an env with no AI calls skips its
// granules instead of reading them, so the defaults cost an app that calls
// no model next to nothing.
//
// Every column but `value` is a label of the alert, and a label that moves
// between evaluations makes a new alert each time (and `for` never holds),
// so the counts a condition needs live in HAVING, never in a column.
//
// The env is the resource's deployment.environment.name, as the other span
// defaults read it. p holds the default's params by the names below, each
// filled in by the catalog.

// The params the AI alert statements read.
const (
	AIAlertWindowMinutes   = "window_minutes"
	AIAlertBaselineMinutes = "baseline_minutes"
	AIAlertBaselineHours   = "baseline_hours"
	AIAlertMinCalls        = "min_calls"
	AIAlertMinTokens       = "min_tokens"
	AIAlertThreshold       = "threshold"
	AIAlertRatio           = "ratio"
	AIAlertSpikeFactor     = "spike_factor"
)

// aiAlertSpans is the shared filter: the env's AI spans since `since`.
func aiAlertSpans(env, since string) string {
	return "Timestamp >= " + since + `
  AND ResourceAttributes['deployment.environment.name'] = ` + lit(env) + `
  AND mapContains(SpanAttributes, ` + lit(genai.AttrOperationName) + `)`
}

// minutesAgo is now() less n minutes.
func minutesAgo(n float64) string { return "now() - INTERVAL " + alertNum(n) + " MINUTE" }

func alertNum(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// AIErrorRateAlertSQL fires per service while the share of its model and
// tool calls that failed (error status, a cancellation excepted, as the hub
// counts failures) over the last window_minutes is above threshold, with at
// least min_calls calls in the window. value is the share.
func AIErrorRateAlertSQL(env string, p map[string]float64) string {
	return `SELECT ServiceName AS service,
       countIf(` + aiError + `) / count() AS value
FROM otel_traces
WHERE ` + aiAlertSpans(env, minutesAgo(p[AIAlertWindowMinutes])) + `
  AND (` + aiCall + ` OR ` + aiTool + `)
GROUP BY ServiceName
HAVING count() >= ` + alertNum(p[AIAlertMinCalls]) + ` AND value > ` + alertNum(p[AIAlertThreshold]) + `
ORDER BY service`
}

// AIToolErrorsAlertSQL fires per service and tool (gen_ai.tool.name) while
// the share of that tool's calls that failed over the last window_minutes is
// above threshold, with at least min_calls calls of it. value is the share.
func AIToolErrorsAlertSQL(env string, p map[string]float64) string {
	tool := attr(genai.AttrToolName)
	return `SELECT ServiceName AS service, ` + tool + ` AS tool,
       countIf(` + aiError + `) / count() AS value
FROM otel_traces
WHERE ` + aiAlertSpans(env, minutesAgo(p[AIAlertWindowMinutes])) + `
  AND ` + aiTool + `
  AND ` + tool + ` != ''
GROUP BY ServiceName, tool
HAVING count() >= ` + alertNum(p[AIAlertMinCalls]) + ` AND value > ` + alertNum(p[AIAlertThreshold]) + `
ORDER BY service, tool`
}

// AILatencyAlertSQL fires per service while the p95 duration of its model
// calls over the last window_minutes is more than ratio times their p95 over
// the baseline_minutes before it, with at least min_calls model calls in
// each. value is the ratio.
func AILatencyAlertSQL(env string, p map[string]float64) string {
	w := p[AIAlertWindowMinutes]
	inWindow := "Timestamp >= " + minutesAgo(w)
	return `SELECT ServiceName AS service,
       quantileIf(0.95)(` + aiMs + `, ` + inWindow + `) / quantileIf(0.95)(` + aiMs + `, NOT (` + inWindow + `)) AS value
FROM otel_traces
WHERE ` + aiAlertSpans(env, minutesAgo(w)+" - INTERVAL "+alertNum(p[AIAlertBaselineMinutes])+" MINUTE") + `
  AND ` + aiCall + `
GROUP BY ServiceName
HAVING countIf(` + inWindow + `) >= ` + alertNum(p[AIAlertMinCalls]) + ` AND countIf(NOT (` + inWindow + `)) >= ` + alertNum(p[AIAlertMinCalls]) + `
   AND isFinite(value) AND value > ` + alertNum(p[AIAlertRatio]) + `
ORDER BY service`
}

// AICostSpikeAlertSQL fires per service while the tokens its model calls
// spent over the last window_minutes (input, cache reads and writes included,
// plus output: what a provider bills by) are more than spike_factor times its
// mean spend per window over the baseline_hours before, with at least
// min_tokens in the window. value is the multiple.
//
// It counts tokens, not dollars: a rule runs on every backend, the local
// ClickStack included, which has no price table to read, and a reported cost
// is absent from every call made with the app's own provider key. Tokens are
// what both price, so a spike in one is a spike in the other; a move to a
// dearer model at the same tokens is release health's ai_cost.
func AICostSpikeAlertSQL(env string, p map[string]float64) string {
	w, hours := p[AIAlertWindowMinutes], p[AIAlertBaselineHours]
	inWindow := "Timestamp >= " + minutesAgo(w)
	tokens := "(" + aiIn + " + " + aiOut + ")"
	spent := "sumIf(" + tokens + ", " + inWindow + ")"
	usual := "(sumIf(" + tokens + ", NOT (" + inWindow + ")) * " + alertNum(w) + " / " + alertNum(hours*60) + ")"
	return `SELECT ServiceName AS service,
       ` + spent + ` / ` + usual + ` AS value
FROM otel_traces
WHERE ` + aiAlertSpans(env, minutesAgo(w)+" - INTERVAL "+alertNum(hours)+" HOUR") + `
  AND ` + aiCall + `
GROUP BY ServiceName
HAVING ` + spent + ` >= ` + alertNum(p[AIAlertMinTokens]) + ` AND ` + usual + ` > 0 AND value > ` + alertNum(p[AIAlertSpikeFactor]) + `
ORDER BY service`
}
