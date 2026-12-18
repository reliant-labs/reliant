package release

// The health gate's soak and "ran there" proof (forge.HealthGate.min_soak,
// require = "ran"), judged over what one env of After says about a release:
// the periods it ran there. Every judge reads one rule — a control plane at
// its promote over its own tables, forge for an env it promotes itself over
// the machine ledger — so the two agree on when a release has soaked.

import "time"

// Stint is one period a release ran in an env: from when an apply of
// its promotion shipped it (Start) until the env was promoted to another
// release (End; zero while it still runs there).
type Stint struct {
	Start time.Time
	End   time.Time
	// Failed is a FAIL release-health verdict recorded for the release
	// there, during this stint.
	Failed bool
}

// Live is how long the stint has run by now.
func (s Stint) Live(now time.Time) time.Duration {
	end := s.End
	if end.IsZero() || end.After(now) {
		end = now
	}
	if end.Before(s.Start) {
		return 0
	}
	return end.Sub(s.Start)
}

// The outcomes of [ShapeHealthGate.JudgeSoak] for one env of After.
const (
	// SoakMet: the release ran there, was not judged FAIL, and one stint
	// lasted at least min_soak.
	SoakMet = "met"
	// SoakNotRan: no apply of the release shipped there.
	SoakNotRan = "not_ran"
	// SoakFailed: the release was judged FAIL there.
	SoakFailed = "failed"
	// SoakPending: it runs there now and has not soaked yet; waiting until
	// EligibleAt fixes it.
	SoakPending = "pending"
	// SoakCutShort: it ran there, and was replaced before it soaked: only
	// another stint there can prove it.
	SoakCutShort = "cut_short"
)

// SoakVerdict is the judgement of one env of a health gate's After.
type SoakVerdict struct {
	Env     string
	Outcome string
	// Longest is the longest stint's run so far.
	Longest time.Duration
	// EligibleAt is when the running stint will have soaked
	// ([SoakPending] only).
	EligibleAt time.Time
}

// JudgeSoak judges env, one env of g.After, from the stints the release ran
// there: judged FAIL in any is [SoakFailed]; none is [SoakNotRan]; one that
// lasted [ShapeHealthGate.Soak] (any, with no min_soak) is [SoakMet]; the
// running one, short of it, is [SoakPending]; else [SoakCutShort].
//
// It judges what "ran" asks, and the soak. A PASS verdict (require =
// "healthy") is judged where release-health verdicts are, by a control plane.
func (g ShapeHealthGate) JudgeSoak(env string, stints []Stint, now time.Time) SoakVerdict {
	v := SoakVerdict{Env: env, Outcome: SoakNotRan}
	soak := g.Soak()
	var running *Stint
	for i, s := range stints {
		if s.Failed {
			v.Outcome = SoakFailed
			return v
		}
		if live := s.Live(now); live > v.Longest || v.Outcome == SoakNotRan {
			v.Longest = live
		}
		v.Outcome = SoakCutShort
		if s.End.IsZero() || s.End.After(now) {
			running = &stints[i]
		}
	}
	switch {
	case v.Outcome == SoakNotRan:
	case v.Longest >= soak:
		v.Outcome = SoakMet
	case running != nil:
		v.Outcome, v.EligibleAt = SoakPending, running.Start.Add(soak)
	}
	return v
}
