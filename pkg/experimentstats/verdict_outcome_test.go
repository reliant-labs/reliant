package experimentstats

import (
	"errors"
	"reflect"
	"testing"
)

// split is a 50/50 control/treatment run of 500 window-complete units an arm.
func split(controlConv, treatmentConv int64) Input {
	return Input{
		Arms: []Arm{
			{Variant: "control", Assigned: 500, Units: 500, Conversions: controlConv},
			{Variant: "treatment", Assigned: 500, Units: 500, Conversions: treatmentConv},
		},
		Control: "control", WeightsBP: even("control", "treatment"), MinSamplePerArm: 100,
	}
}

func analyzed(t *testing.T, in Input) Result {
	t.Helper()
	res, err := Analyze(in)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// Zero conversions because no goal event names a unit is a gap in the
// instrumentation, never "no difference".
func TestAnalyzeOutcomeEventsWithoutAUnitAreUnmeasurable(t *testing.T) {
	cases := map[string]func(*Input){
		"at the planned sample":    func(*Input) {},
		"below the minimum sample": func(in *Input) { in.MinSamplePerArm = 1000 },
		"windows still open":       func(in *Input) { in.Arms[0].Units, in.Arms[1].Units = 10, 10 },
		"one event":                func(in *Input) { in.OutcomeEvents, in.OutcomeEventsWithoutUnit = 1, 1 },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			in := split(0, 0)
			in.OutcomeEvents, in.OutcomeEventsWithoutUnit = 40, 40
			change(&in)
			res := analyzed(t, in)
			if res.Verdict != VerdictInconclusive || res.Reason != ReasonOutcomeMissingUnit || res.Best != "" {
				t.Fatalf("verdict = %s (%s, best %q), want inconclusive (%s)", res.Verdict, res.Reason, res.Best, ReasonOutcomeMissingUnit)
			}
			// No difference, interval or p-value is claimed.
			if len(res.Comparisons) != 0 {
				t.Errorf("comparisons = %+v, want none", res.Comparisons)
			}
			for _, a := range res.Arms {
				if a.RateCI != (Interval{0, 1}) || a.Rate != 0 || a.Assigned != 500 {
					t.Errorf("arm = %+v, want its counts and no interval", a)
				}
			}
		})
	}
}

// Every other run is analyzed exactly as it was before the counts existed.
func TestAnalyzeOutcomeCountsLeaveMeasurableRunsUnchanged(t *testing.T) {
	cases := []struct {
		name            string
		in              Input
		events, without int64
		verdict         Verdict
		reason          Reason
	}{
		{name: "better, every event named", in: split(50, 120), events: 170, verdict: VerdictTreatmentBetter},
		{name: "worse, some events unnamed", in: split(120, 50), events: 400, without: 230, verdict: VerdictTreatmentWorse},
		{name: "no difference, all but one unnamed", in: split(0, 0), events: 40, without: 39,
			verdict: VerdictInconclusive, reason: ReasonIntervalSpansZero},
		// A true zero and a misspelled event look the same: not unmeasurable.
		{name: "no matching event", in: split(0, 0), verdict: VerdictInconclusive, reason: ReasonIntervalSpansZero},
		// The counts are read apart from the arms: a conversion proves that
		// events do name units.
		{name: "converted although every counted event is unnamed", in: split(50, 120), events: 5, without: 5, verdict: VerdictTreatmentBetter},
		{name: "nothing assigned", in: Input{Arms: []Arm{{Variant: "control"}, {Variant: "treatment"}}, Control: "control",
			WeightsBP: even("control", "treatment"), MinSamplePerArm: 100}, events: 9, without: 9, verdict: VerdictNoData},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := analyzed(t, tc.in)
			in := tc.in
			in.OutcomeEvents, in.OutcomeEventsWithoutUnit = tc.events, tc.without
			after := analyzed(t, in)
			if !reflect.DeepEqual(after, before) {
				t.Errorf("the outcome counts changed the result\n got %+v\nwant %+v", after, before)
			}
			if after.Verdict != tc.verdict || after.Reason != tc.reason {
				t.Errorf("verdict = %s (%s), want %s (%s)", after.Verdict, after.Reason, tc.verdict, tc.reason)
			}
		})
	}
}

func TestAnalyzeSampleRatioMismatchOverridesUnmeasurable(t *testing.T) {
	in := split(0, 0)
	in.Arms[1].Assigned, in.Arms[1].Units = 800, 800
	in.OutcomeEvents, in.OutcomeEventsWithoutUnit = 40, 40
	res := analyzed(t, in)
	if res.Verdict != VerdictSRMFailed || res.Reason != "" || len(res.Comparisons) != 0 {
		t.Fatalf("verdict = %s (%s), comparisons %+v; want srm_failed with none", res.Verdict, res.Reason, res.Comparisons)
	}
}

func TestAnalyzeRefusesImpossibleOutcomeCounts(t *testing.T) {
	for _, c := range [][2]int64{{0, 1}, {3, 4}, {3, -1}, {-1, -1}} {
		in := split(0, 0)
		in.OutcomeEvents, in.OutcomeEventsWithoutUnit = c[0], c[1]
		if _, err := Analyze(in); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("events %d, without %d: err = %v, want ErrInvalidInput", c[0], c[1], err)
		}
	}
}
