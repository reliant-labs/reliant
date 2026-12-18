package releasehealth

// AI SCORE FINDINGS (llm-agent-observability §8, slice 7, decision 9). A
// release that makes an agent's answers worse is judged from the scores its
// answers were given (pkg/observe/genai scores.go: evaluation events, scores
// written through ScoresService.CreateScore, and the end users' ai_feedback
// product event, all one scores table), the window after the promotion
// against the window before it, per score name:
//
//   - A score is compared only with ai_min_scores (default 30) scored
//     samples in BOTH windows: online scores are sampled, and fewer than
//     that make a mean that one bad answer moves. A thinner one is named in
//     a not_evaluated entry ([NotEvaluatedAIScores]).
//   - ai_score: a numeric score's mean fell by more than ai_max_score_drop
//     (default 0.1) of its before mean, or a boolean score's pass rate fell
//     by more than ai_max_score_drop (ten points). A score is read as higher
//     is better. Categorical and text scores have no mean and are not
//     judged.
//   - ai_feedback: the same for the end users' feedback (source
//     user_feedback): the thumbs-up rate fell by more than
//     ai_max_feedback_drop (default 0.1, ten points), or a numeric feedback
//     (a star rating) by that share of its before mean.
//
// A score is about the env, not one service (the frontend that sent a thumbs
// up is not the agent that answered), and it is not version-scoped: a score
// names its trace, not the version that served it, and feedback arrives
// after the answer, so the after window's scores include some given to
// answers from before the promotion. That blurs a drop; it never invents
// one.
//
// WARN-ONLY. Both warn (release.DefaultReleaseHealth's fail_on names
// neither), and while the env's fail_on does not name one, nothing about it
// changes the verdict: its not_evaluated entries say "warn-only" and hold
// nothing ([AIHolds]), and scores that could not be read are not mentioned
// (an app that records none is told nothing). An env that trusts one lists
// it in fail_on; then a finding fails the release, and a score that exists
// but could not be judged, scores that could not be read, or no scores at
// all hold a PASS INCONCLUSIVE ([ReasonAINotEvaluated]).
//
// The thresholds are AI thresholds ([AIThresholds]): the defaults until a
// request overrides one (--threshold ai_min_scores=10), applied by
// [WithAIScores].

import (
	"fmt"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/pkg/observe/genai"
	"github.com/reliant-labs/forge/pkg/release"
)

// Defaults of the score thresholds (above).
const (
	DefaultAIMinScores       = 30
	DefaultAIMaxScoreDrop    = 0.1
	DefaultAIMaxFeedbackDrop = 0.1
)

// The score threshold names.
const (
	ThresholdAIMinScores       = "ai_min_scores"
	ThresholdAIMaxScoreDrop    = "ai_max_score_drop"
	ThresholdAIMaxFeedbackDrop = "ai_max_feedback_drop"
)

// NotEvaluatedAIScores prefixes the not_evaluated entries about the scores
// ai_score and ai_feedback judge.
const NotEvaluatedAIScores = "ai scores:"

// AIScoreWindow is one score's samples over one window.
type AIScoreWindow struct {
	// Samples is how many scored targets there were (an edited score counts
	// once, as its newest value).
	Samples int64 `json:"samples"`
	// Mean is their mean value: a boolean score's pass rate, 0 with none.
	Mean float64 `json:"mean"`
}

// AIScore is one score's samples in both windows.
type AIScore struct {
	// Name is the score's name ("helpfulness", "user_feedback").
	Name string `json:"name"`
	// Type is genai.ScoreNumeric or genai.ScoreBoolean.
	Type string `json:"type"`
	// Feedback is set on an end user's feedback (source user_feedback),
	// which ai_feedback judges; every other score is ai_score's.
	Feedback bool          `json:"feedback,omitempty"`
	Before   AIScoreWindow `json:"before"`
	After    AIScoreWindow `json:"after"`
}

// Code is the finding code that judges s: ai_feedback or ai_score.
func (s AIScore) Code() string {
	if s.Feedback {
		return release.HealthAIFeedback
	}
	return release.HealthAIScore
}

// WithAIScores judges the env's scores against a judged report, as [WithAI]
// judges its GenAI calls: it drops the report's ai_score and ai_feedback
// findings and its "ai scores:" not_evaluated entries and re-derives both
// from scores, so it is idempotent; nil scores (with no note) re-judge the
// report's own. note, when set, is why the scores could not be read: an
// entry for each score finding fail_on gates, and nothing otherwise. The
// thresholds are the report's AI rows, an override (by name) winning, else
// the defaults; every AI row is listed. Each finding's policy follows the
// report's fail_on and it is attributed; the verdict is recomputed.
func WithAIScores(r Report, scores []AIScore, note string, overrides map[string]string) Report {
	if scores == nil && note == "" {
		scores = r.AIScores
	}
	ths, l := aiThresholdsOf(r.Thresholds, overrides)
	out := r
	out.Thresholds = ths
	out.AIScores = scores
	isScore := func(f Finding) bool { return f.Code == release.HealthAIScore || f.Code == release.HealthAIFeedback }
	out.Findings = slices.DeleteFunc(slices.Clone(r.Findings), isScore)
	if out.Findings == nil {
		out.Findings = []Finding{}
	}
	out.NotEvaluated = slices.DeleteFunc(slices.Clone(r.NotEvaluated), func(e string) bool { return strings.HasPrefix(e, NotEvaluatedAIScores) })

	failOn := failOnOf(ths)
	gated := func(code string) bool { return slices.Contains(failOn, code) }
	var fs []Finding
	var entries []string
	if note != "" {
		for _, code := range []string{release.HealthAIScore, release.HealthAIFeedback} {
			if gated(code) {
				entries = append(entries, fmt.Sprintf("%s %s not evaluated; the scores could not be read: %s", NotEvaluatedAIScores, code, note))
			}
		}
	} else {
		fs, entries = aiScoreFindings(scores, l, gated)
	}
	for _, f := range fs {
		f.Policy = policyOf(f.Code, failOn)
		out.Findings = append(out.Findings, f)
		out.attribute(len(out.Findings) - 1)
	}
	out.NotEvaluated = withNotEvaluated(out.NotEvaluated, entries)
	if len(out.NotEvaluated) == 0 {
		out.NotEvaluated = nil
	}
	sortFindings(out.Findings)
	if slices.Equal(out.Findings, r.Findings) && slices.Equal(out.NotEvaluated, r.NotEvaluated) {
		return out // nothing the verdict rests on changed: the verdict as judged
	}
	out.Verdict = verdictOf(out.Findings, out.AfterComplete, out.Services, gaugeOf(out.Thresholds), out.unproven(), out.Runs)
	return out
}

// aiScoreFindings judges scores under l: the findings (no policy yet) and
// the not_evaluated entries of the scores too thin, or of a kind, to judge.
// gated reports whether the env's fail_on gates a score code; an entry about
// a code it does not gate is marked warn-only.
func aiScoreFindings(scores []AIScore, l aiLimits, gated func(code string) bool) ([]Finding, []string) {
	var out []Finding
	var entries []string
	entry := func(code, text string) {
		e := fmt.Sprintf("%s %s: %s", NotEvaluatedAIScores, code, text)
		if !gated(code) {
			e += aiNotGated(code)
		}
		entries = append(entries, e)
	}
	seen := map[string]bool{}
	floor := int64(l.minScores)
	for _, s := range scores {
		code := s.Code()
		seen[code] = true
		limit, what := l.maxScoreDrop, "score "+s.Name
		if s.Feedback {
			limit, what = l.maxFeedbackDrop, "end-user feedback "+s.Name
		}
		if s.Before.Samples < floor || s.After.Samples < floor {
			entry(code, fmt.Sprintf("%s below ai_min_scores (%d scored samples in each window): %d -> %d", what, l.minScores, s.Before.Samples, s.After.Samples))
			continue
		}
		switch s.Type {
		case string(genai.ScoreBoolean):
			drop := s.Before.Mean - s.After.Mean
			if drop > limit {
				rate := "pass rate"
				if s.Feedback {
					rate = "thumbs-up rate"
				}
				out = append(out, Finding{Code: code, Ref: s.Name, Value: drop, Threshold: limit,
					Message: fmt.Sprintf("%s: %s %s -> %s (-%s, limit -%s; %d scored samples after)",
						what, rate, pct(s.Before.Mean), pct(s.After.Mean), pct(drop), pct(limit), s.After.Samples)})
			}
		case string(genai.ScoreNumeric):
			if s.Before.Mean <= 0 {
				entry(code, fmt.Sprintf("%s has a before mean of %.4g; a drop is judged as a share of a positive mean", what, s.Before.Mean))
				continue
			}
			drop := (s.Before.Mean - s.After.Mean) / s.Before.Mean
			if drop > limit {
				out = append(out, Finding{Code: code, Ref: s.Name, Value: drop, Threshold: limit,
					Message: fmt.Sprintf("%s: mean %.4g -> %.4g (-%s, limit -%s; %d scored samples after)",
						what, s.Before.Mean, s.After.Mean, pct(drop), pct(limit), s.After.Samples)})
			}
		default:
			entry(code, fmt.Sprintf("%s is a %s score, which has no mean", what, s.Type))
		}
	}
	for _, code := range []string{release.HealthAIScore, release.HealthAIFeedback} {
		if !seen[code] && gated(code) {
			entries = append(entries, fmt.Sprintf("%s %s: no scores in either window", NotEvaluatedAIScores, code))
		}
	}
	return out, entries
}
