package obsbackend

// What release health's AI outcome findings compare (pkg/releasehealth
// ai.go's ai_cost, ai_scores.go's ai_score and ai_feedback): a window's
// model-call cost by service, read over otel_traces on either backend, and
// the env's scores, read over the tenant's scores table where there is one.
//
// Both are sql panels: a structured panel has no trace id to count traces by
// and cannot read the scores table. Neither binds anything but the scope, so
// the one value spliced in, the judged release's version, is checked to be a
// plain version string first ([aiVersionRE]).

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/pkg/llmprice"
	"github.com/reliant-labs/forge/pkg/observe/genai"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

// aiOutcomeRowLimit is the most rows an AI outcome read takes. A full answer
// may have been cut, so it is refused rather than judged.
const aiOutcomeRowLimit = 5000

// aiVersionRE is the service.version a cost read may be scoped to: the
// release names forge writes (v1.4.0, a commit, a digest) and nothing that
// could close the string literal it is spliced into.
var aiVersionRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+:@/-]{0,127}$`)

// The scope and span predicates of the cost read, as the AI hub writes them
// (pkg/obsbuiltin ai.go).
const (
	aiSQLRange    = "Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}"
	aiSQLEnvScope = "(empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, ResourceAttributes['reliant.env.id']))"
)

func spanAttr(key string) string { return "SpanAttributes['" + key + "']" }

func eitherAttr(key, fallback string) string {
	return "if(" + spanAttr(key) + " != '', " + spanAttr(key) + ", " + spanAttr(fallback) + ")"
}

func sqlStrings(vs []string) string {
	q := make([]string, len(vs))
	for i, v := range vs {
		q[i] = "'" + v + "'"
	}
	return "(" + strings.Join(q, ", ") + ")"
}

// aiCostSQL is one window's model calls, by service and the provider and
// model that served them: how many, the reported cost and its calls, and,
// over the calls with no reported cost but token usage, the tokens a list
// price applies to (the input not read from or written to the cache, clamped
// per call as llmprice.Price.Cost clamps it), with the service's distinct
// traces on every row. version, when set, keeps only that service.version's
// calls.
func aiCostSQL(version string) (string, error) {
	where := aiSQLRange + " AND " + aiSQLEnvScope + " AND " + spanAttr(genai.AttrOperationName) + " IN " + sqlStrings(aiModelOps)
	if version != "" {
		if !aiVersionRE.MatchString(version) {
			return "", Wrong("release version %q is not a plain version string; its AI cost cannot be scoped to it", version)
		}
		where += " AND ResourceAttributes['service.version'] = '" + version + "'"
	}
	cacheRead := eitherAttr(genai.AttrUsageCacheReadInputTokens, genai.AttrUsageCacheReadInputTokensLegacy)
	cacheWrite := eitherAttr(genai.AttrUsageCacheCreationInputTokens, genai.AttrUsageCacheCreationInputTokensLegacy)
	const priceable = "isNull(reported) AND has_usage"
	return `WITH calls AS (
  SELECT ServiceName AS service, TraceId AS trace_id,
         ` + eitherAttr(genai.AttrProviderName, genai.AttrSystem) + ` AS provider,
         ` + eitherAttr(genai.AttrResponseModel, genai.AttrRequestModel) + ` AS model,
         toFloat64OrNull(` + eitherAttr(genai.AttrCostUSD, genai.AttrCostUSDReliant) + `) AS reported,
         toUInt64OrZero(` + spanAttr(genai.AttrUsageInputTokens) + `) AS in_tok,
         toUInt64OrZero(` + spanAttr(genai.AttrUsageOutputTokens) + `) AS out_tok,
         toUInt64OrZero(` + cacheRead + `) AS cr_tok,
         toUInt64OrZero(` + cacheWrite + `) AS cw_tok,
         isNotNull(coalesce(toUInt64OrNull(` + spanAttr(genai.AttrUsageInputTokens) + `), toUInt64OrNull(` + spanAttr(genai.AttrUsageOutputTokens) + `),
                            toUInt64OrNull(` + cacheRead + `), toUInt64OrNull(` + cacheWrite + `))) AS has_usage
  FROM otel_traces
  WHERE ` + where + `),
traces AS (SELECT service, uniqExact(trace_id) AS traces FROM calls GROUP BY service)
SELECT c.service, c.provider, c.model, c.calls, c.reported_calls, c.reported_usd, c.priceable_calls,
       c.uncached_sum, c.out_sum, c.cr_sum, c.cw_sum, t.traces
FROM (
  SELECT service, provider, model, count() AS calls,
         countIf(isNotNull(reported)) AS reported_calls, sumIf(reported, isNotNull(reported)) AS reported_usd,
         countIf(` + priceable + `) AS priceable_calls,
         sumIf(toUInt64(if(in_tok >= cr_tok + cw_tok, in_tok - cr_tok - cw_tok, in_tok)), ` + priceable + `) AS uncached_sum,
         sumIf(out_tok, ` + priceable + `) AS out_sum, sumIf(cr_tok, ` + priceable + `) AS cr_sum, sumIf(cw_tok, ` + priceable + `) AS cw_sum
  FROM calls GROUP BY service, provider, model) AS c
INNER JOIN traces AS t ON t.service = c.service
ORDER BY c.service, c.provider, c.model`, nil
}

// aiCostRow is one row of aiCostSQL.
type aiCostRow struct {
	service, provider, model             string
	calls, reportedCalls, priceableCalls int64
	reportedUSD                          float64
	uncached, out, cacheRead, cacheWrite int64
	traces                               int64
}

// priceAICost folds rows into each service's cost, pricing the calls with
// no reported cost at table's list prices: a call whose model the table
// lacks, or with no usage reported, is unpriced.
func priceAICost(rows []aiCostRow, table *llmprice.Table) map[string]*releasehealth.AICost {
	out := map[string]*releasehealth.AICost{}
	unpriced := map[string]map[string]bool{}
	for _, r := range rows {
		c := out[r.service]
		if c == nil {
			c = &releasehealth.AICost{PriceTable: table.Version()}
			out[r.service] = c
		}
		c.Traces = r.traces
		c.ReportedCalls += r.reportedCalls
		c.ReportedUSD += r.reportedUSD
		rest := r.calls - r.reportedCalls
		if p, ok := table.Lookup(r.provider, r.model); ok && r.priceableCalls > 0 {
			c.EstimatedCalls += r.priceableCalls
			c.EstimatedUSD += p.Cost(llmprice.Usage{InputTokens: r.uncached + r.cacheRead + r.cacheWrite, OutputTokens: r.out,
				CacheReadInputTokens: r.cacheRead, CacheCreationInputTokens: r.cacheWrite})
			rest -= r.priceableCalls
		}
		if rest > 0 {
			c.UnpricedCalls += rest
			if unpriced[r.service] == nil {
				unpriced[r.service] = map[string]bool{}
			}
			name := r.model
			if name == "" {
				name = "(no model)"
			}
			if r.provider != "" {
				name = r.provider + "/" + name
			}
			unpriced[r.service][name] = true
		}
	}
	for service, models := range unpriced {
		names := slices.Sorted(maps.Keys(models))
		if len(names) > 3 {
			names = append(names[:3], fmt.Sprintf("%d more", len(names)-3))
		}
		out[service].UnpricedModels = names
	}
	return out
}

// sqlRun runs one raw statement over a backend's scope, narrowed by n.
type sqlRun func(ctx context.Context, req QueryRequest) (QueryResult, error)

// aiCost reads one window's model-call cost by service through run.
func aiCost(ctx context.Context, req AIRequest, run sqlRun) (map[string]*releasehealth.AICost, []Statement, error) {
	q, err := aiCostSQL(req.Version)
	if err != nil {
		return nil, nil, err
	}
	res, err := run(ctx, QueryRequest{Narrow: req.Narrow, SQL: q, Limit: aiOutcomeRowLimit})
	if err != nil || req.Explain {
		return nil, res.Statements, err
	}
	if res.Truncated || len(res.Rows) >= aiOutcomeRowLimit {
		return nil, res.Statements, Undetermined("ai cost reached its row limit (%d); an incomplete cost cannot be evaluated", aiOutcomeRowLimit)
	}
	rows := make([]aiCostRow, 0, len(res.Rows))
	for _, r := range res.Rows {
		if len(r) < 12 {
			return nil, res.Statements, Undetermined("ai cost returned %d columns, want 12", len(r))
		}
		rows = append(rows, aiCostRow{service: AsString(r[0]), provider: AsString(r[1]), model: AsString(r[2]),
			calls: AsInt(r[3]), reportedCalls: AsInt(r[4]), reportedUSD: finite(AsFloat(r[5])), priceableCalls: AsInt(r[6]),
			uncached: AsInt(r[7]), out: AsInt(r[8]), cacheRead: AsInt(r[9]), cacheWrite: AsInt(r[10]), traces: AsInt(r[11])})
	}
	return priceAICost(rows, llmprice.Default()), res.Statements, nil
}

// withAICost sets each service's window cost from a cost read, or, when it
// failed, why it is unavailable. A service the cost read did not see (its
// calls are all tool calls) has a zero cost.
func withAICost(services []AIServiceCalls, cost map[string]*releasehealth.AICost, err error) {
	for i := range services {
		w := &services[i].Window
		switch {
		case err != nil:
			w.CostUnavailable = err.Error()
		case cost[services[i].Service] != nil:
			w.Cost = cost[services[i].Service]
		default:
			w.Cost = &releasehealth.AICost{PriceTable: llmprice.Default().Version()}
		}
	}
}

// AIScoresReader reads the env's scores: what release health's ai_score and
// ai_feedback compare. Only a backend with the tenant's scores table (the
// control plane's) has them.
type AIScoresReader interface {
	AIScores(ctx context.Context, req AIScoresRequest) (AIScoresResult, error)
}

// AIScoresRequest reads one window's scores.
type AIScoresRequest struct {
	Narrow
}

// AIScoresResult is one window's numeric and boolean scores, by name, with
// the statements run.
type AIScoresResult struct {
	Scores     []AIScoreSamples
	Statements []Statement
}

// AIScoreSamples is one score's samples over one window.
type AIScoreSamples struct {
	Name     string
	Type     string
	Feedback bool
	Window   releasehealth.AIScoreWindow
}

// aiScoresSQL is one window's scores by name, type and whether they are an
// end user's feedback: how many scored targets and their mean. A score is
// its newest row per (EnvId, ScoreId), the table being append-only (an edit
// is a newer row), read with argMax rather than FINAL. Resolve the complete
// newest row before assigning its timestamp to a window; a tuple preserves
// NULL values when an edit changes a score to categorical.
const aiScoresSQL = `SELECT latest.1 AS name, latest.2 AS type,
       latest.3 = '` + string(genai.SourceUserFeedback) + `' AS feedback,
       count() AS samples, avg(latest.4) AS mean
FROM (
  SELECT argMax(tuple(Name, DataType, Source, Value, Timestamp), Timestamp) AS latest
  FROM scores
  WHERE empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, EnvId)
  GROUP BY EnvId, ScoreId)
WHERE latest.5 >= {from:DateTime64(9)} AND latest.5 < {to:DateTime64(9)}
  AND isNotNull(latest.4)
GROUP BY name, type, feedback
ORDER BY name, type, feedback`

// aiScores reads one window's scores through run.
func aiScores(ctx context.Context, req AIScoresRequest, run sqlRun) (AIScoresResult, error) {
	res, err := run(ctx, QueryRequest{Narrow: req.Narrow, SQL: aiScoresSQL, Limit: aiOutcomeRowLimit})
	out := AIScoresResult{Statements: res.Statements}
	if err != nil || req.Explain {
		return out, err
	}
	if res.Truncated || len(res.Rows) >= aiOutcomeRowLimit {
		return out, Undetermined("ai scores reached their row limit (%d); incomplete scores cannot be evaluated", aiOutcomeRowLimit)
	}
	for _, r := range res.Rows {
		if len(r) < 5 {
			return out, Undetermined("ai scores returned %d columns, want 5", len(r))
		}
		out.Scores = append(out.Scores, AIScoreSamples{Name: AsString(r[0]), Type: AsString(r[1]), Feedback: AsFloat(r[2]) != 0 || AsString(r[2]) == "true",
			Window: releasehealth.AIScoreWindow{Samples: AsInt(r[3]), Mean: finite(AsFloat(r[4]))}})
	}
	return out, nil
}

// AIScores implements AIScoresReader over the tenant's scores table.
func (c Cloud) AIScores(ctx context.Context, req AIScoresRequest) (AIScoresResult, error) {
	return aiScores(ctx, req, c.Query)
}

// JoinAIScores pairs each score across the two windows, ordered by name,
// type and feedback.
func JoinAIScores(before, after []AIScoreSamples) []releasehealth.AIScore {
	type key struct {
		name, typ string
		feedback  bool
	}
	by := map[key]*releasehealth.AIScore{}
	get := func(s AIScoreSamples) *releasehealth.AIScore {
		k := key{s.Name, s.Type, s.Feedback}
		if by[k] == nil {
			by[k] = &releasehealth.AIScore{Name: s.Name, Type: s.Type, Feedback: s.Feedback}
		}
		return by[k]
	}
	for _, s := range before {
		get(s).Before = s.Window
	}
	for _, s := range after {
		get(s).After = s.Window
	}
	out := make([]releasehealth.AIScore, 0, len(by))
	for _, s := range by {
		out = append(out, *s)
	}
	slices.SortFunc(out, func(a, b releasehealth.AIScore) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		if c := strings.Compare(a.Type, b.Type); c != 0 {
			return c
		}
		switch {
		case a.Feedback == b.Feedback:
			return 0
		case a.Feedback:
			return 1
		}
		return -1
	})
	return out
}
