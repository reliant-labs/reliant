package mleval

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

const digest = "sha256:" + "ab12"

// build makes paired results: n items; base(i), cand(i) give metric values;
// seg tags item i with segments.
func build(n int, metric string, base, cand func(i int) float64, seg func(i int) []string) (Results, Results) {
	c := Results{Header: Header{Schema: ResultsSchema, EvalSetDigest: digest, ModelDigest: "sha256:cand"}}
	b := Results{Header: Header{Schema: ResultsSchema, EvalSetDigest: digest, ModelDigest: "sha256:base"}}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("q-%05d", i)
		var s []string
		if seg != nil {
			s = seg(i)
		}
		c.Items = append(c.Items, Item{ID: id, Segments: s, Metrics: map[string]float64{metric: cand(i)}})
		b.Items = append(b.Items, Item{ID: id, Segments: s, Metrics: map[string]float64{metric: base(i)}})
	}
	return c, b
}

func bit(ok bool) float64 {
	if ok {
		return 1
	}
	return 0
}

// TestJudgeMLMVPCase is ml-mvp §2.5's table: aggregate accuracy flat over
// 5,120 items, segment billing-disputes recall 0.91 → 0.78 over 412.
func TestJudgeMLMVPCase(t *testing.T) {
	const n, segN = 5120, 412
	c, b := Results{}, Results{}
	c.Header = Header{Schema: ResultsSchema, EvalSetDigest: digest}
	b.Header = c.Header
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("q-%05d", i)
		// accuracy: baseline right on 4475 (0.874); the candidate loses 100
		// of those and gains 110 of the wrong ones: 4485 (0.876).
		bAcc := i < 4475
		cAcc := (bAcc && i >= 100) || (!bAcc && i < 4475+110)
		ci := Item{ID: id, Metrics: map[string]float64{"accuracy": bit(cAcc)}}
		bi := Item{ID: id, Metrics: map[string]float64{"accuracy": bit(bAcc)}}
		if j := i - (n - segN); j >= 0 {
			// recall on the segment: baseline 375/412 (0.91), candidate
			// 321/412 (0.78), every candidate hit also a baseline hit.
			ci.Segments, bi.Segments = []string{"billing-disputes"}, []string{"billing-disputes"}
			ci.Metrics["recall"], bi.Metrics["recall"] = bit(j < 321), bit(j < 375)
		}
		c.Items, b.Items = append(c.Items, ci), append(b.Items, bi)
	}
	suite := Suite{
		Name: "support-regression", EvalSetDigest: digest, Confidence: 0.95,
		Metrics:  []Metric{{Name: "accuracy", MaxRegression: 0.01, HigherIsBetter: true}},
		Segments: []Segment{{Name: "billing-disputes", Metrics: []SegmentMetric{{Name: "recall", HigherIsBetter: true}}, MaxRegression: 0.03, MinSamples: 200}},
	}
	r := Judge(suite, c, b)
	if r.Verdict != Regressed {
		t.Fatalf("verdict %s (%s), want regressed", r.Verdict, r.Reason)
	}
	agg, seg := r.Scopes[0], r.Scopes[1]
	if agg.Verdict != Pass || agg.N != n || math.Abs(agg.Delta-10.0/n) > 1e-9 {
		t.Errorf("aggregate = %+v, want pass, n=%d, Δ≈+0.002", agg, n)
	}
	if !(agg.CILow < 0 && agg.CIHigh > 0) {
		t.Errorf("aggregate CI [%f, %f] should straddle 0", agg.CILow, agg.CIHigh)
	}
	if seg.Verdict != Regressed || seg.N != segN || math.Abs(seg.Delta-(-54.0/412)) > 1e-9 {
		t.Errorf("segment = %+v, want regressed, n=%d, Δ=−0.131", seg, segN)
	}
	if !(seg.CIHigh < -0.08 && seg.CILow > -0.18) {
		t.Errorf("segment CI [%f, %f], want inside [−0.18, −0.08]", seg.CILow, seg.CIHigh)
	}
	if len(r.Failing) != 1 || r.Failing[0] != "billing-disputes/recall" {
		t.Errorf("failing = %v", r.Failing)
	}
}

func TestJudgeTable(t *testing.T) {
	acc := Suite{Name: "s", EvalSetDigest: digest, Confidence: 0.95, Metrics: []Metric{{Name: "acc", MaxRegression: 0.05, HigherIsBetter: true}}}
	one := func(int) float64 { return 1 }
	lat := Suite{Name: "s", Confidence: 0.95, Metrics: []Metric{{Name: "lat", MaxRegression: 10, HigherIsBetter: false}}}
	cases := []struct {
		name   string
		suite  Suite
		mk     func() (Results, Results)
		want   Verdict
		reason string
	}{
		{"identical passes", acc, func() (Results, Results) {
			f := func(i int) float64 { return bit(i%3 != 0) }
			return build(300, "acc", f, f, nil)
		}, Pass, "no metric regressed"},
		{"real drop inside tolerance passes", acc, func() (Results, Results) {
			// 3% of 1000 items flip right→wrong: real, but under 0.05.
			return build(1000, "acc", one, func(i int) float64 { return bit(i >= 30) }, nil)
		}, Pass, ""},
		{"big drop regresses", acc, func() (Results, Results) {
			return build(1000, "acc", one, func(i int) float64 { return bit(i >= 100) }, nil)
		}, Regressed, "regressed: acc"},
		{"a drop inside its interval passes", Suite{Name: "s", Confidence: 0.95, Metrics: []Metric{{Name: "acc", HigherIsBetter: true}}}, func() (Results, Results) {
			// One down, one up, one unchanged: the interval spans 0.
			return build(3, "acc", func(i int) float64 { return []float64{1, 0, 1}[i] }, func(i int) float64 { return []float64{0, 1, 0}[i] }, nil)
		}, Pass, ""},
		{"lower is better regresses on a rise", lat, func() (Results, Results) {
			return build(100, "lat", func(i int) float64 { return 100 + float64(i%5) }, func(i int) float64 { return 150 + float64(i%7) }, nil)
		}, Regressed, "lat"},
		{"lower is better passes on a fall", lat, func() (Results, Results) {
			return build(100, "lat", func(i int) float64 { return 150 + float64(i%7) }, func(i int) float64 { return 100 + float64(i%5) }, nil)
		}, Pass, ""},
		{"under-sampled segment is not proven", Suite{Name: "s", Confidence: 0.95, Segments: []Segment{{Name: "rare", MinSamples: 50, Metrics: []SegmentMetric{{Name: "acc", HigherIsBetter: true}}}}}, func() (Results, Results) {
			return build(100, "acc", one, one, func(i int) []string {
				if i < 10 {
					return []string{"rare"}
				}
				return nil
			})
		}, NotProven, "rare/acc"},
		{"regression beats not proven", Suite{Name: "s", Confidence: 0.95,
			Metrics:  []Metric{{Name: "acc", HigherIsBetter: true}},
			Segments: []Segment{{Name: "rare", MinSamples: 50, Metrics: []SegmentMetric{{Name: "acc", HigherIsBetter: true}}}}}, func() (Results, Results) {
			return build(500, "acc", one, func(i int) float64 { return bit(i >= 200) }, func(i int) []string {
				if i >= 490 {
					return []string{"rare"}
				}
				return nil
			})
		}, Regressed, "regressed: acc"},
		{"mismatched eval set is not proven", acc, func() (Results, Results) {
			c, b := build(100, "acc", one, one, nil)
			b.Header.EvalSetDigest = "sha256:other"
			return c, b
		}, NotProven, "different eval sets"},
		{"suite digest mismatch is not proven", acc, func() (Results, Results) {
			c, b := build(100, "acc", one, one, nil)
			c.Header.EvalSetDigest, b.Header.EvalSetDigest = "sha256:x", "sha256:x"
			return c, b
		}, NotProven, "the suite declares"},
		{"unpaired items are not proven even when regressed", acc, func() (Results, Results) {
			c, b := build(1000, "acc", one, func(i int) float64 { return bit(i >= 300) }, nil)
			b.Items = b.Items[:990]
			return c, b
		}, NotProven, "not paired"},
		{"a metric on one side only is not proven", acc, func() (Results, Results) {
			c, b := build(100, "acc", one, one, nil)
			delete(c.Items[3].Metrics, "acc")
			return c, b
		}, NotProven, "one side only"},
		{"no rule is not proven", Suite{Name: "s"}, func() (Results, Results) {
			return build(10, "acc", one, one, nil)
		}, NotProven, "declares no metric"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, b := tc.mk()
			r := Judge(tc.suite, c, b)
			if r.Verdict != tc.want {
				t.Fatalf("verdict %s (%s), want %s; scopes %+v", r.Verdict, r.Reason, tc.want, r.Scopes)
			}
			if !strings.Contains(r.Reason, tc.reason) {
				t.Errorf("reason %q does not contain %q", r.Reason, tc.reason)
			}
		})
	}
}

func TestJudgeIsDeterministic(t *testing.T) {
	c, b := build(777, "acc", func(i int) float64 { return bit(i%4 != 0) }, func(i int) float64 { return bit(i%5 != 0) }, nil)
	s := Suite{Name: "s", Confidence: 0.9, Metrics: []Metric{{Name: "acc", HigherIsBetter: true}}}
	first := fmt.Sprint(Judge(s, c, b))
	for i := 0; i < 5; i++ {
		if got := fmt.Sprint(Judge(s, c, b)); got != first {
			t.Fatalf("run %d differs: %s vs %s", i, got, first)
		}
	}
}

func TestTQuantile(t *testing.T) {
	// Reference values from standard t tables.
	for _, tc := range []struct {
		p    float64
		df   int
		want float64
	}{
		{0.975, 1, 12.7062}, {0.975, 2, 4.3027}, {0.975, 10, 2.2281},
		{0.975, 30, 2.0423}, {0.95, 5, 2.0150}, {0.995, 20, 2.8453},
		{0.975, 100000, 1.9600}, {0.025, 10, -2.2281}, {0.5, 7, 0},
	} {
		if got := tQuantile(tc.p, tc.df); math.Abs(got-tc.want) > 5e-4 {
			t.Errorf("tQuantile(%v, %d) = %.5f, want %.4f", tc.p, tc.df, got, tc.want)
		}
	}
}

func TestParseResults(t *testing.T) {
	ok := `{"schema":"forge.eval-results/v1","suite":"s","eval_set_digest":"sha256:a","model_digest":"sha256:m"}

{"item_id":"a","segments":["x"],"metrics":{"acc":1},"output":"hi"}
{"item_id":"b","metrics":{"acc":0}}
`
	r, err := ParseResults(strings.NewReader(ok))
	if err != nil {
		t.Fatal(err)
	}
	if r.Header.ModelDigest != "sha256:m" || len(r.Items) != 2 || r.Items[0].Segments[0] != "x" {
		t.Fatalf("parsed %+v", r)
	}
	if got := SegmentsOf(r.Items); len(got) != 1 || got[0] != "x" {
		t.Errorf("SegmentsOf = %v", got)
	}
	h := "{\"schema\":\"forge.eval-results/v1\",\"eval_set_digest\":\"d\"}\n"
	for name, in := range map[string]string{
		"empty":         "",
		"no schema":     `{"eval_set_digest":"sha256:a"}`,
		"no digest":     `{"schema":"forge.eval-results/v1"}`,
		"no id":         h + `{"metrics":{}}`,
		"dup id":        h + "{\"item_id\":\"a\"}\n{\"item_id\":\"a\"}",
		"bad item":      h + "nope",
		"null metric":   h + `{"item_id":"a","metrics":{"acc":null}}`,
		"string metric": h + `{"item_id":"a","metrics":{"acc":"0"}}`,
		"bool metric":   h + `{"item_id":"a","metrics":{"acc":false}}`,
		"object metric": h + `{"item_id":"a","metrics":{"acc":{}}}`,
		"array metric":  h + `{"item_id":"a","metrics":{"acc":[]}}`,
	} {
		if _, err := ParseResults(strings.NewReader(in)); err == nil {
			t.Errorf("%s: parsed, want an error", name)
		}
	}
}

func TestExtractResults(t *testing.T) {
	log := "starting\n" + BeginMarker + "\nold\n" + EndMarker + "\nretry\n" + BeginMarker + "\n{\"a\":1}\n" + EndMarker + "\nbye\n"
	got, ok := ExtractResults(log)
	if !ok || got != `{"a":1}` {
		t.Fatalf("got %q %v", got, ok)
	}
	if _, ok := ExtractResults("no markers"); ok {
		t.Error("extracted from a log with no block")
	}
	if _, ok := ExtractResults(BeginMarker + " partial"); ok {
		t.Error("extracted an unterminated block")
	}
}
