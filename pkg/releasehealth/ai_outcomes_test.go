package releasehealth

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// costWin is a window of calls model calls over traces traces, the reported
// and estimated parts priced, the rest unpriced.
func costWin(calls, traces, reported int64, reportedUSD float64, estimated int64, estimatedUSD float64) AIWindow {
	return AIWindow{Model: AICalls{Calls: calls}, ModelP95Ms: 800, Cost: &AICost{Traces: traces,
		ReportedCalls: reported, ReportedUSD: reportedUSD, EstimatedCalls: estimated, EstimatedUSD: estimatedUSD,
		UnpricedCalls: calls - reported - estimated}}
}

// costEntries are r's not_evaluated entries about ai_cost.
func costEntries(r Report) []string {
	var out []string
	for _, e := range r.NotEvaluated {
		if strings.Contains(e, "ai_cost not evaluated") {
			out = append(out, e)
		}
	}
	return out
}

func TestAICostRule(t *testing.T) {
	unavailable := costWin(100, 50, 100, 1, 0, 0)
	unavailable.Cost, unavailable.CostUnavailable = nil, "the read timed out"
	unread := costWin(100, 50, 100, 1, 0, 0)
	unread.Cost = nil
	toolHeavy := costWin(10, 10, 10, 1, 0, 0)
	toolHeavy.Tool = AICalls{Calls: 100}
	for _, tc := range []struct {
		name          string
		before, after AIWindow
		finding       bool
		// entry is a substring of the one ai_cost not_evaluated entry; ""
		// for none.
		entry string
	}{
		{"no change", costWin(100, 50, 100, 1, 0, 0), costWin(100, 50, 100, 1, 0, 0), false, ""},
		{"cost per trace doubled", costWin(100, 50, 100, 1, 0, 0), costWin(100, 50, 100, 2, 0, 0), true, ""},
		{"more calls per trace at the same price per call", costWin(100, 50, 100, 1, 0, 0), costWin(200, 50, 200, 2, 0, 0), true, ""},
		{"more traces, the same cost per trace", costWin(100, 50, 100, 1, 0, 0), costWin(200, 100, 200, 2, 0, 0), false, ""},
		{"a rise under the ratio", costWin(100, 50, 100, 1, 0, 0), costWin(100, 50, 100, 1.4, 0, 0), false, ""},
		{"estimated at list price", costWin(100, 50, 0, 0, 100, 1), costWin(100, 50, 0, 0, 100, 3), true, ""},
		{"a tenth unpriced is judged", costWin(100, 50, 90, 1, 0, 0), costWin(100, 50, 90, 1, 0, 0), false, ""},
		{"too much unpriced after", costWin(100, 50, 100, 1, 0, 0), costWin(100, 50, 50, 1, 0, 0), false, "50 of 100 after-window model calls have no reported cost and no list price"},
		{"cost unavailable", costWin(100, 50, 100, 1, 0, 0), unavailable, false, "after-window cost unavailable: the read timed out"},
		{"cost not read", unread, costWin(100, 50, 100, 1, 0, 0), false, "no before-window cost was read"},
		{"no before cost", costWin(100, 50, 100, 0, 0, 0), costWin(100, 50, 100, 1, 0, 0), false, "no before-window cost to compare against"},
		{"thin model calls", toolHeavy, toolHeavy, false, "fewer than ai_min_calls (50) model calls"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := judged(t, nil, aiSvc(tc.before, tc.after))
			if got := slices.Contains(codes(r.Findings), release.HealthAICost); got != tc.finding {
				t.Errorf("ai_cost finding %v, want %v: %v", got, tc.finding, r.Findings)
			}
			for _, f := range r.Findings {
				if f.Policy != PolicyWarn {
					t.Errorf("%s: policy %s, want warn by default", f.Code, f.Policy)
				}
			}
			entries := costEntries(r)
			switch {
			case tc.entry == "" && len(entries) != 0:
				t.Errorf("unexpected entries %v", entries)
			case tc.entry != "" && (len(entries) != 1 || !strings.Contains(entries[0], tc.entry)):
				t.Errorf("entries %v, want one naming %q", entries, tc.entry)
			case tc.entry != "" && !strings.HasSuffix(entries[0], " (warn-only: fail_on does not gate ai_cost)"):
				t.Errorf("entry %q is not marked warn-only", entries[0])
			}
			// Warn-only: neither a finding nor an unjudged cost moves the verdict.
			if r.Verdict != Pass {
				t.Errorf("verdict %s, want PASS while fail_on does not name ai_cost: %v", r.Verdict, r.NotEvaluated)
			}
		})
	}
}

func TestAICostFindingMessage(t *testing.T) {
	r := judged(t, nil, aiSvc(costWin(100, 50, 50, 0.5, 50, 0.5), costWin(100, 40, 50, 1, 50, 1)))
	want := "agent: model-call cost per trace $0.02 -> $0.05 (2.50x, limit 1.5x; $2 over 40 traces after, 50.0% of it estimated at list price)"
	if len(r.Findings) != 1 || r.Findings[0].Message != want || r.Findings[0].Value != 2.5 || r.Findings[0].Threshold != 1.5 {
		t.Errorf("findings %+v\nwant message %q", r.Findings, want)
	}
}

// An env that lists ai_cost in fail_on gates it: a finding fails the
// release, and a cost that exists but was not judged holds a PASS.
func TestAICostGatedByFailOn(t *testing.T) {
	r := judged(t, []string{release.HealthAICost}, aiSvc(costWin(100, 50, 100, 1, 0, 0), costWin(100, 50, 100, 2, 0, 0)))
	if r.Verdict != Fail || len(r.Findings) != 1 || r.Findings[0].Policy != PolicyFail {
		t.Errorf("verdict %s, findings %+v: want a failing ai_cost", r.Verdict, r.Findings)
	}
	r = judged(t, []string{release.HealthAICost}, aiSvc(costWin(100, 50, 100, 1, 0, 0), costWin(100, 50, 10, 1, 0, 0)))
	if r.Verdict != Inconclusive || len(r.AIHeld()) != 1 || InconclusiveCode(r) != ReasonAINotEvaluated {
		t.Errorf("verdict %s, held %v: want INCONCLUSIVE held by the unpriced cost", r.Verdict, r.AIHeld())
	}
	if why := InconclusiveWhy(r); !strings.Contains(why, "agent: ai_cost not evaluated; 90 of 100 after-window model calls") {
		t.Errorf("reason %q", why)
	}
	// A service the env skips ai_cost for is not gated by it.
	in := input(t, true, svc("agent", 1000, 1000, 0, 0, 100, 100))
	in.Thresholds.FailOn = []string{release.HealthAICost}
	in.Thresholds.Skip = map[string][]string{"agent": {release.HealthAICost}}
	r = WithAI(Evaluate(in), []AIHealth{aiSvc(costWin(100, 50, 100, 1, 0, 0), costWin(100, 50, 10, 2, 0, 0))}, nil)
	if r.Verdict != Pass || len(r.Findings) != 0 {
		t.Errorf("verdict %s, findings %v: a skipped ai_cost neither fails nor holds", r.Verdict, r.Findings)
	}
}

func TestAICostOverride(t *testing.T) {
	hs := []AIHealth{aiSvc(costWin(100, 50, 100, 1, 0, 0), costWin(100, 50, 100, 1.4, 0, 0))}
	r := WithAI(judged(t, nil, hs...), hs, map[string]string{ThresholdAIMaxCostRatio: "1.2"})
	if got := codes(r.Findings); !slices.Equal(got, []string{release.HealthAICost}) {
		t.Errorf("with ai_max_cost_ratio=1.2: %v", got)
	}
	for _, bad := range []map[string]string{{ThresholdAIMaxCostRatio: "1"}, {ThresholdAIMinScores: "0"}, {ThresholdAIMaxScoreDrop: "1.5"}, {ThresholdAIMaxFeedbackDrop: "0"}} {
		if _, err := Resolve(Options{Overrides: bad}); err == nil {
			t.Errorf("Resolve accepted %v", bad)
		}
	}
	if _, err := Resolve(Options{Overrides: map[string]string{ThresholdAIMaxCostRatio: "2", ThresholdAIMinScores: "10", ThresholdAIMaxScoreDrop: "0.2"}}); err != nil {
		t.Errorf("Resolve: %v", err)
	}
}

// judgedScores is a passing report with the score rule applied.
func judgedScores(t *testing.T, failOn []string, scores []AIScore, note string) Report {
	t.Helper()
	in := input(t, true, svc("agent", 1000, 1000, 0, 0, 100, 100))
	if failOn != nil {
		in.Thresholds.FailOn = normalizeCodes(failOn)
	}
	return WithAIScores(Evaluate(in), scores, note, nil)
}

func aiScore(name, typ string, feedback bool, nb int64, mb float64, na int64, ma float64) AIScore {
	return AIScore{Name: name, Type: typ, Feedback: feedback, Before: AIScoreWindow{Samples: nb, Mean: mb}, After: AIScoreWindow{Samples: na, Mean: ma}}
}

func TestAIScoreRule(t *testing.T) {
	for _, tc := range []struct {
		name  string
		s     AIScore
		want  []string
		entry string
	}{
		{"pass rate dropped", aiScore("cites_source", "boolean", false, 100, 0.9, 100, 0.7), []string{release.HealthAIScore}, ""},
		{"pass rate dipped under the limit", aiScore("cites_source", "boolean", false, 100, 0.9, 100, 0.85), nil, ""},
		{"pass rate rose", aiScore("cites_source", "boolean", false, 100, 0.7, 100, 0.9), nil, ""},
		{"mean dropped by more than a tenth", aiScore("helpfulness", "numeric", false, 40, 4, 40, 3.4), []string{release.HealthAIScore}, ""},
		{"mean dipped under a tenth", aiScore("helpfulness", "numeric", false, 40, 4, 40, 3.8), nil, ""},
		{"thumbs-up rate dropped", aiScore("user_feedback", "boolean", true, 50, 0.8, 50, 0.6), []string{release.HealthAIFeedback}, ""},
		{"star rating dropped", aiScore("stars", "numeric", true, 50, 4.5, 50, 3.5), []string{release.HealthAIFeedback}, ""},
		{"thin after", aiScore("helpfulness", "numeric", false, 100, 4, 12, 1), nil,
			"ai scores: ai_score: score helpfulness below ai_min_scores (30 scored samples in each window): 100 -> 12 (warn-only: fail_on does not gate ai_score)"},
		{"thin feedback", aiScore("user_feedback", "boolean", true, 5, 1, 3, 0), nil,
			"ai scores: ai_feedback: end-user feedback user_feedback below ai_min_scores (30 scored samples in each window): 5 -> 3 (warn-only: fail_on does not gate ai_feedback)"},
		{"no positive before mean", aiScore("delta", "numeric", false, 40, -1, 40, -3), nil,
			"ai scores: ai_score: score delta has a before mean of -1; a drop is judged as a share of a positive mean (warn-only: fail_on does not gate ai_score)"},
		{"categorical", aiScore("tone", "categorical", false, 40, 0, 40, 0), nil,
			"ai scores: ai_score: score tone is a categorical score, which has no mean (warn-only: fail_on does not gate ai_score)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := judgedScores(t, nil, []AIScore{tc.s}, "")
			if got := codes(r.Findings); !slices.Equal(got, tc.want) {
				t.Errorf("findings %v, want %v", got, tc.want)
			}
			for _, f := range r.Findings {
				if f.Policy != PolicyWarn || f.Service != "" || f.Ref != tc.s.Name {
					t.Errorf("finding %+v: want a warn about the env, naming the score", f)
				}
			}
			var want []string
			if tc.entry != "" {
				want = []string{tc.entry}
			}
			if !slices.Equal(r.NotEvaluated, want) {
				t.Errorf("not_evaluated %q, want %q", r.NotEvaluated, want)
			}
			if r.Verdict != Pass {
				t.Errorf("verdict %s, want PASS while fail_on names no score finding", r.Verdict)
			}
			if !reflect.DeepEqual(r.AIScores, []AIScore{tc.s}) {
				t.Errorf("ai_scores = %+v", r.AIScores)
			}
		})
	}
}

func TestAIScoreFindingMessages(t *testing.T) {
	r := judgedScores(t, nil, []AIScore{
		aiScore("cites_source", "boolean", false, 100, 0.9, 80, 0.7),
		aiScore("helpfulness", "numeric", false, 40, 4, 40, 3),
		aiScore("user_feedback", "boolean", true, 50, 0.8, 50, 0.6),
	}, "")
	var got []string
	for _, f := range r.Findings {
		got = append(got, f.Message)
	}
	want := []string{
		"score cites_source: pass rate 90.0% -> 70.0% (-20.0%, limit -10.0%; 80 scored samples after)",
		"score helpfulness: mean 4 -> 3 (-25.0%, limit -10.0%; 40 scored samples after)",
		"end-user feedback user_feedback: thumbs-up rate 80.0% -> 60.0% (-20.0%, limit -10.0%; 50 scored samples after)",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("messages\n got %q\nwant %q", got, want)
	}
}

// An env that lists a score finding in fail_on gates it: a finding fails,
// and a thin score, scores that could not be read or no scores at all hold
// a PASS. The finding fail_on does not name stays warn-only.
func TestAIScoresGatedByFailOn(t *testing.T) {
	r := judgedScores(t, []string{release.HealthAIScore}, []AIScore{aiScore("helpfulness", "numeric", false, 40, 4, 40, 3)}, "")
	if r.Verdict != Fail || len(r.Findings) != 1 || r.Findings[0].Policy != PolicyFail {
		t.Errorf("verdict %s, findings %+v: want a failing ai_score", r.Verdict, r.Findings)
	}
	for _, tc := range []struct {
		name   string
		scores []AIScore
		note   string
		held   string
	}{
		{"thin", []AIScore{aiScore("helpfulness", "numeric", false, 40, 4, 10, 4)}, "",
			"ai scores: ai_score: score helpfulness below ai_min_scores (30 scored samples in each window): 40 -> 10"},
		{"unread", nil, "the backend keeps no scores table", "ai scores: ai_score not evaluated; the scores could not be read: the backend keeps no scores table"},
		{"none", []AIScore{}, "", "ai scores: ai_score: no scores in either window"},
		{"only feedback", []AIScore{aiScore("user_feedback", "boolean", true, 50, 0.8, 50, 0.8)}, "", "ai scores: ai_score: no scores in either window"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := judgedScores(t, []string{release.HealthAIScore}, tc.scores, tc.note)
			if r.Verdict != Inconclusive || !slices.Equal(r.AIHeld(), []string{tc.held}) || InconclusiveCode(r) != ReasonAINotEvaluated {
				t.Errorf("verdict %s, held %q, code %s: want INCONCLUSIVE held by %q", r.Verdict, r.AIHeld(), InconclusiveCode(r), tc.held)
			}
			if why := InconclusiveWhy(r); !strings.HasPrefix(why, "the requests would pass the release, but its AI calls could not be judged: ai_score") {
				t.Errorf("reason %q", why)
			}
		})
	}
	// Unread scores tell a warn-only env nothing.
	if r := judgedScores(t, nil, nil, "the backend keeps no scores table"); r.Verdict != Pass || len(r.NotEvaluated) != 0 {
		t.Errorf("warn-only env told %v (verdict %s)", r.NotEvaluated, r.Verdict)
	}
	// A thin feedback is warn-only while fail_on names only ai_score.
	r = judgedScores(t, []string{release.HealthAIScore}, []AIScore{aiScore("helpfulness", "numeric", false, 40, 4, 40, 4), aiScore("user_feedback", "boolean", true, 3, 1, 3, 1)}, "")
	if r.Verdict != Pass || len(r.AIHeld()) != 0 {
		t.Errorf("verdict %s, held %v: an ungated thin feedback holds nothing", r.Verdict, r.AIHeld())
	}
}

func TestWithAIScoresIsIdempotent(t *testing.T) {
	scores := []AIScore{aiScore("helpfulness", "numeric", false, 40, 4, 40, 3), aiScore("user_feedback", "boolean", true, 3, 1, 3, 1)}
	got := judgedScores(t, nil, scores, "")
	if again := WithAIScores(got, scores, "", nil); !reflect.DeepEqual(again, got) {
		t.Errorf("not idempotent:\n got %+v\nwant %+v", again, got)
	}
	if own := WithAIScores(got, nil, "", nil); !reflect.DeepEqual(own, got) {
		t.Errorf("nil re-judges the report's own:\n got %+v\nwant %+v", own, got)
	}
	// WithAI leaves the score findings and entries alone, and WithAIScores
	// the call findings.
	hs := []AIHealth{aiSvc(costWin(100, 50, 100, 1, 0, 0), costWin(100, 50, 100, 3, 0, 0))}
	both := WithAI(got, hs, nil)
	if c := codes(both.Findings); !slices.Contains(c, release.HealthAIScore) || !slices.Contains(c, release.HealthAICost) {
		t.Errorf("findings %v: want both ai_score and ai_cost", c)
	}
	if again := WithAIScores(both, scores, "", nil); !reflect.DeepEqual(again, both) {
		t.Errorf("WithAIScores moved WithAI's judgment:\n got %+v\nwant %+v", again, both)
	}
	if !slices.ContainsFunc(both.NotEvaluated, func(e string) bool { return strings.HasPrefix(e, NotEvaluatedAIScores) }) {
		t.Errorf("WithAI dropped the score entries: %v", both.NotEvaluated)
	}
}

// The new figures are additive to `forge obs check --json`: a window with no
// cost read encodes as before, and the score figures are their own key.
func TestAIOutcomesJSON(t *testing.T) {
	raw, err := json.Marshal(costWin(10, 4, 6, 0.5, 3, 0.25))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"model":{"calls":10,"errors":0},"tool":{"calls":0,"errors":0},"model_p95_ms":800,` +
		`"cost":{"traces":4,"reported_calls":6,"reported_usd":0.5,"estimated_calls":3,"estimated_usd":0.25,"unpriced_calls":1}}`
	if string(raw) != want {
		t.Errorf("json\n got %s\nwant %s", raw, want)
	}
	raw, _ = json.Marshal(aiScore("user_feedback", "boolean", true, 5, 1, 3, 0.5))
	want = `{"name":"user_feedback","type":"boolean","feedback":true,"before":{"samples":5,"mean":1},"after":{"samples":3,"mean":0.5}}`
	if string(raw) != want {
		t.Errorf("json\n got %s\nwant %s", raw, want)
	}
	raw, _ = json.Marshal(judgedScores(t, nil, nil, ""))
	if strings.Contains(string(raw), "ai_scores") {
		t.Errorf("a report with no scores encodes ai_scores: %s", raw)
	}
}
