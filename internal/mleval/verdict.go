package mleval

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// Verdict is the outcome of a scope or of the whole comparison.
type Verdict string

// The verdicts: every scope's, and the comparison's.
const (
	// Pass: nothing regressed beyond its interval and tolerance.
	Pass Verdict = "pass"
	// Regressed: a drop exceeded both its interval and max_regression.
	Regressed Verdict = "regressed"
	// NotProven: too few samples, or the results are not paired.
	NotProven Verdict = "not_proven"
)

// Method names the interval Judge computes.
const Method = "paired-t"

// Metric is one suite-wide metric and its tolerance.
type Metric struct {
	Name           string  `json:"name"`
	MaxRegression  float64 `json:"max_regression"`
	HigherIsBetter bool    `json:"higher_is_better"`
}

// SegmentMetric is a metric judged on a segment, with its direction.
type SegmentMetric struct {
	Name           string `json:"name"`
	HigherIsBetter bool   `json:"higher_is_better"`
}

// Segment is a slice of the eval set judged on its own.
type Segment struct {
	Name          string          `json:"name"`
	Metrics       []SegmentMetric `json:"metrics"`
	MaxRegression float64         `json:"max_regression"`
	MinSamples    int             `json:"min_samples"`
}

// Suite is the judging rule: rendered output.evals[] carries exactly this.
type Suite struct {
	Name          string    `json:"name"`
	EvalSetDigest string    `json:"eval_set_digest"`
	Metrics       []Metric  `json:"metrics"`
	Segments      []Segment `json:"segments"`
	Confidence    float64   `json:"confidence"`
}

// Scope is one (scope, metric) row of the verdict.
type Scope struct {
	Scope          string  `json:"scope"` // "aggregate" | "segment"
	Segment        string  `json:"segment"`
	Metric         string  `json:"metric"`
	HigherIsBetter bool    `json:"higher_is_better"`
	N              int     `json:"n"`
	CandidateMean  float64 `json:"candidate_mean"`
	BaselineMean   float64 `json:"baseline_mean"`
	Delta          float64 `json:"delta"`
	CILow          float64 `json:"ci_low"`
	CIHigh         float64 `json:"ci_high"`
	MaxRegression  float64 `json:"max_regression"`
	MinSamples     int     `json:"min_samples"`
	Verdict        Verdict `json:"verdict"`
	Reason         string  `json:"reason,omitempty"`
}

// Result is the whole comparison.
type Result struct {
	Verdict       Verdict  `json:"verdict"`
	Reason        string   `json:"reason"`
	Method        string   `json:"method"`
	Confidence    float64  `json:"confidence"`
	EvalSetDigest string   `json:"eval_set_digest"`
	CandidateOnly int      `json:"candidate_only"`
	BaselineOnly  int      `json:"baseline_only"`
	Scopes        []Scope  `json:"scopes"`
	Failing       []string `json:"failing,omitempty"`
}

// aggregateMinSamples is the smallest n a t interval exists for.
const aggregateMinSamples = 2

// Judge compares candidate against baseline under suite's rule.
func Judge(suite Suite, candidate, baseline Results) Result {
	conf := suite.Confidence
	if conf <= 0 || conf >= 1 {
		conf = 0.95
	}
	res := Result{Method: Method, Confidence: conf, EvalSetDigest: candidate.Header.EvalSetDigest}

	cand := index(candidate.Items)
	base := index(baseline.Items)
	var paired []string
	for _, it := range candidate.Items {
		if _, ok := base[it.ID]; ok {
			paired = append(paired, it.ID)
		} else {
			res.CandidateOnly++
		}
	}
	for _, it := range baseline.Items {
		if _, ok := cand[it.ID]; !ok {
			res.BaselineOnly++
		}
	}

	pr := pairing{conf: conf, ids: paired, cand: cand, base: base}
	for _, m := range suite.Metrics {
		res.Scopes = append(res.Scopes, pr.judge(Scope{Scope: "aggregate", Metric: m.Name, HigherIsBetter: m.HigherIsBetter,
			MaxRegression: m.MaxRegression, MinSamples: aggregateMinSamples}, nil))
	}
	for _, s := range suite.Segments {
		min := s.MinSamples
		if min < aggregateMinSamples {
			min = aggregateMinSamples
		}
		for _, m := range s.Metrics {
			res.Scopes = append(res.Scopes, pr.judge(Scope{Scope: "segment", Segment: s.Name, Metric: m.Name, HigherIsBetter: m.HigherIsBetter,
				MaxRegression: s.MaxRegression, MinSamples: min}, inSegment(s.Name)))
		}
	}

	var notProven []string
	for _, sc := range res.Scopes {
		switch sc.Verdict {
		case Regressed:
			res.Failing = append(res.Failing, sc.label())
		case NotProven:
			notProven = append(notProven, sc.label()+" ("+sc.Reason+")")
		}
	}

	// The whole-comparison preconditions. Checked after the scopes so the
	// document still shows every number, but they decide the verdict: a
	// comparison not paired on the same set proves nothing either way.
	var pre []string
	if suite.EvalSetDigest != "" && candidate.Header.EvalSetDigest != suite.EvalSetDigest {
		pre = append(pre, fmt.Sprintf("candidate was evaluated on %s, the suite declares %s", candidate.Header.EvalSetDigest, suite.EvalSetDigest))
	}
	if candidate.Header.EvalSetDigest != baseline.Header.EvalSetDigest {
		pre = append(pre, fmt.Sprintf("candidate (%s) and baseline (%s) were evaluated on different eval sets", candidate.Header.EvalSetDigest, baseline.Header.EvalSetDigest))
	}
	if res.CandidateOnly+res.BaselineOnly > 0 {
		pre = append(pre, fmt.Sprintf("%d item(s) only in the candidate, %d only in the baseline: the results are not paired", res.CandidateOnly, res.BaselineOnly))
	}
	if len(res.Scopes) == 0 {
		pre = append(pre, "the suite declares no metric or segment to judge")
	}

	switch {
	case len(pre) > 0:
		res.Verdict, res.Reason = NotProven, strings.Join(pre, "; ")
	case len(res.Failing) > 0:
		res.Verdict, res.Reason = Regressed, "regressed: "+strings.Join(res.Failing, ", ")
	case len(notProven) > 0:
		res.Verdict, res.Reason = NotProven, "not proven: "+strings.Join(notProven, ", ")
	default:
		res.Verdict, res.Reason = Pass, fmt.Sprintf("no metric regressed beyond its interval and tolerance over %d paired item(s)", len(paired))
	}
	return res
}

func (s Scope) label() string {
	if s.Scope == "aggregate" {
		return s.Metric
	}
	return s.Segment + "/" + s.Metric
}

func index(items []Item) map[string]Item {
	m := make(map[string]Item, len(items))
	for _, it := range items {
		m[it.ID] = it
	}
	return m
}

func inSegment(name string) func(Item) bool {
	return func(it Item) bool {
		for _, s := range it.Segments {
			if s == name {
				return true
			}
		}
		return false
	}
}

// pairing is the paired items a comparison judges each scope over.
type pairing struct {
	conf       float64
	ids        []string
	cand, base map[string]Item
}

// judge fills sc (its scope, metric, direction and thresholds already set)
// from the paired items member admits (nil admits every item).
func (p pairing) judge(sc Scope, member func(Item) bool) Scope {
	conf, paired, cand, base := p.conf, p.ids, p.cand, p.base
	metric, hib, maxReg, minSamples := sc.Metric, sc.HigherIsBetter, sc.MaxRegression, sc.MinSamples
	var deltas []float64
	var cSum, bSum float64
	missing := 0
	for _, id := range paired {
		c, b := cand[id], base[id]
		if member != nil && !(member(c) || member(b)) {
			continue
		}
		cv, cok := c.Metrics[metric]
		bv, bok := b.Metrics[metric]
		switch {
		case cok && bok:
			deltas = append(deltas, cv-bv)
			cSum += cv
			bSum += bv
		case cok != bok:
			missing++
		}
	}
	sc.N = len(deltas)
	if sc.N > 0 {
		sc.CandidateMean = cSum / float64(sc.N)
		sc.BaselineMean = bSum / float64(sc.N)
	}
	if sc.N < minSamples {
		sc.Verdict = NotProven
		sc.Reason = fmt.Sprintf("%d paired item(s), fewer than min_samples %d", sc.N, minSamples)
		if sc.N > 0 {
			sc.Delta = sc.CandidateMean - sc.BaselineMean
			sc.CILow, sc.CIHigh = sc.Delta, sc.Delta
		}
		return sc
	}
	mean, lo, hi := pairedT(deltas, conf)
	sc.Delta, sc.CILow, sc.CIHigh = mean, lo, hi
	if missing > 0 {
		sc.Verdict = NotProven
		sc.Reason = fmt.Sprintf("%d item(s) carry %s on one side only", missing, metric)
		return sc
	}
	drop, beyondCI := -mean, hi < 0
	if !hib {
		drop, beyondCI = mean, lo > 0
	}
	switch {
	case beyondCI && drop > maxReg:
		sc.Verdict = Regressed
		sc.Reason = fmt.Sprintf("Δ %+.4f, %.0f%% CI [%+.4f, %+.4f] excludes 0 and exceeds max_regression %g", mean, conf*100, lo, hi, maxReg)
	case beyondCI:
		sc.Verdict = Pass
		sc.Reason = fmt.Sprintf("a real drop of %.4f within max_regression %g", drop, maxReg)
	default:
		sc.Verdict = Pass
	}
	return sc
}

// pairedT is mean(d) with its two-sided t interval at conf.
func pairedT(d []float64, conf float64) (mean, lo, hi float64) {
	n := float64(len(d))
	for _, x := range d {
		mean += x
	}
	mean /= n
	var ss float64
	for _, x := range d {
		ss += (x - mean) * (x - mean)
	}
	se := math.Sqrt(ss/(n-1)) / math.Sqrt(n)
	if se == 0 {
		return mean, mean, mean
	}
	half := tQuantile((1+conf)/2, len(d)-1) * se
	return mean, mean - half, mean + half
}

// SegmentsOf lists the segment names any item carries, sorted, for a reader
// that wants to warn about results tagged with a segment the suite never
// declared.
func SegmentsOf(items []Item) []string {
	seen := map[string]bool{}
	for _, it := range items {
		for _, s := range it.Segments {
			seen[s] = true
		}
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
