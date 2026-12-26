// Copyright (c) 2026 Reliant Labs

package waits

import (
	"math/rand/v2"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
)

// Schedule is when the scanner acts on a wait next (waits.next_check_at):
// the next check of an open wait, and the next delivery attempt of a
// resolved one whose delivery failed. One column serves both, because a
// wait is never both open and resolved.
type Schedule struct {
	// Backstop is how often a condition GitHub sends events for is read
	// anyway, so a missed webhook only adds latency.
	Backstop time.Duration
	// PollMin and PollMax bound a poll-only condition's interval: it starts
	// at PollMin and doubles for every check in a row that saw no change.
	// A failed read retries on the same curve.
	PollMin, PollMax time.Duration
	// DeliverMin and DeliverMax bound the delivery retry backoff.
	DeliverMin, DeliverMax time.Duration
	// Jitter spreads every interval by ±Jitter of itself (0.2 is ±20 %), so
	// waits registered together do not check together.
	Jitter float64
}

// DefaultSchedule is the design's: a 15-minute backstop, polls from 2 to
// 20 minutes, deliveries retried from 15 seconds to 10 minutes, ±20 %.
func DefaultSchedule() Schedule {
	return Schedule{
		Backstop:   15 * time.Minute,
		PollMin:    2 * time.Minute,
		PollMax:    20 * time.Minute,
		DeliverMin: 15 * time.Second,
		DeliverMax: 10 * time.Minute,
		Jitter:     0.2,
	}
}

// CheckPlan is what NextCheck decides from.
type CheckPlan struct {
	Now      time.Time
	Deadline time.Time
	// Conditions and States are the wait's, after the check just made.
	Conditions []*reliantv1.WaitCondition
	States     []conditions.LeafState
	// Quiet counts the checks in a row that changed nothing (no condition
	// met or unmet, no new evidence); it slows poll-only conditions, as
	// each one's own LeafState.Quiet does.
	Quiet int
	// NotBefore is a rate limit's reset: no read before it. Zero for none.
	NotBefore time.Time
	// Rand is the jitter's source, in [0, 1); nil is math/rand/v2.
	Rand func() float64
}

// NextCheck is when to check an open wait next: the earliest of its next
// poll, its earliest time condition still ahead, and its deadline; never
// before a rate limit's reset, and never after the deadline, where the
// scanner checks once more before it times the wait out.
func (s Schedule) NextCheck(p CheckPlan) time.Time {
	next := p.Deadline
	earlier := func(t time.Time) {
		if t.Before(next) {
			next = t
		}
	}
	var poll time.Duration
	for i, l := range p.Conditions {
		var st conditions.LeafState
		if i < len(p.States) {
			st = p.States[i]
		}
		var every time.Duration
		switch k := l.GetKind().(type) {
		case *reliantv1.WaitCondition_TimeAt:
			if st.Errors == 0 {
				// One already passed (mode all, waiting on the others)
				// needs no check of its own.
				if at := k.TimeAt.GetAt().AsTime(); at.After(p.Now) {
					earlier(at)
				}
				continue
			}
			every = s.backoff(s.PollMin, s.PollMax, st.Errors-1)
		case *reliantv1.WaitCondition_ReleaseContains:
			// Poll-only (no event says a release was promoted): from
			// PollMin, doubling while its checks change nothing.
			every = s.backoff(s.PollMin, s.PollMax, max(p.Quiet, st.Quiet, st.Errors-1))
		default:
			every = s.Backstop
			if st.Errors > 0 {
				every = min(every, s.backoff(s.PollMin, s.Backstop, st.Errors-1))
			}
		}
		if poll == 0 || every < poll {
			poll = every
		}
	}
	if poll > 0 {
		earlier(p.Now.Add(s.jitter(poll, p.Rand)))
	}
	if p.NotBefore.After(next) {
		next = p.NotBefore
	}
	if next.After(p.Deadline) {
		next = p.Deadline
	}
	if next.Before(p.Now) {
		next = p.Now
	}
	return next
}

// DeliveryRetryAt is when to try delivering a resolved wait again after
// attempts failed deliveries (1 for the first failure): DeliverMin
// doubling to DeliverMax, jittered.
func (s Schedule) DeliveryRetryAt(now time.Time, attempts int, rnd func() float64) time.Time {
	return now.Add(s.jitter(s.backoff(s.DeliverMin, s.DeliverMax, attempts-1), rnd))
}

// backoff is lo doubled n times, at most hi.
func (s Schedule) backoff(lo, hi time.Duration, n int) time.Duration {
	d := lo
	for i := 0; i < n && d < hi; i++ {
		d *= 2
	}
	return min(d, hi)
}

// jitter spreads d by ±Jitter of itself.
func (s Schedule) jitter(d time.Duration, rnd func() float64) time.Duration {
	if s.Jitter <= 0 {
		return d
	}
	if rnd == nil {
		rnd = rand.Float64
	}
	return time.Duration(float64(d) * (1 + s.Jitter*(2*rnd()-1)))
}
