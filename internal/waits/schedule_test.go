// Copyright (c) 2026 Reliant Labs

package waits_test

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/waits"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
)

func TestNextCheck(t *testing.T) {
	t.Parallel()
	s := waits.DefaultSchedule()
	mid := func() float64 { return 0.5 } // no jitter
	pr := &reliantv1.WaitCondition{Kind: &reliantv1.WaitCondition_GithubPullRequest{GithubPullRequest: &reliantv1.GitHubPullRequestCondition{}}}
	release := &reliantv1.WaitCondition{Kind: &reliantv1.WaitCondition_ReleaseContains{ReleaseContains: &reliantv1.ReleaseContainsCondition{}}}
	at := func(d time.Duration) *reliantv1.WaitCondition {
		return &reliantv1.WaitCondition{Kind: &reliantv1.WaitCondition_TimeAt{TimeAt: &reliantv1.TimeAtCondition{At: timestamppb.New(now.Add(d))}}}
	}
	deadline := now.Add(72 * time.Hour)
	for _, tc := range []struct {
		name   string
		plan   waits.CheckPlan
		want   time.Duration // after now
		within [2]time.Duration
	}{
		{name: "event-backed: the backstop", plan: waits.CheckPlan{Conditions: []*reliantv1.WaitCondition{pr}}, want: 15 * time.Minute},
		{name: "a time before the backstop", plan: waits.CheckPlan{Conditions: []*reliantv1.WaitCondition{pr, at(5 * time.Minute)}}, want: 5 * time.Minute},
		{name: "time only: the time, no poll", plan: waits.CheckPlan{Conditions: []*reliantv1.WaitCondition{at(6 * time.Hour)}}, want: 6 * time.Hour},
		{name: "a passed time adds nothing", plan: waits.CheckPlan{Conditions: []*reliantv1.WaitCondition{at(-time.Hour)}}, want: 72 * time.Hour},
		{name: "poll-only: from the minimum", plan: waits.CheckPlan{Conditions: []*reliantv1.WaitCondition{release}}, want: 2 * time.Minute},
		{name: "poll-only: doubles while quiet", plan: waits.CheckPlan{Conditions: []*reliantv1.WaitCondition{release}, Quiet: 2}, want: 8 * time.Minute},
		{name: "poll-only: capped", plan: waits.CheckPlan{Conditions: []*reliantv1.WaitCondition{release}, Quiet: 10}, want: 20 * time.Minute},
		{name: "a failing read retries sooner", plan: waits.CheckPlan{Conditions: []*reliantv1.WaitCondition{pr},
			States: []conditions.LeafState{{Errors: 2}}}, want: 4 * time.Minute},
		{name: "never before a rate limit's reset", plan: waits.CheckPlan{Conditions: []*reliantv1.WaitCondition{pr},
			NotBefore: now.Add(time.Hour)}, want: time.Hour},
		{name: "never after the deadline", plan: waits.CheckPlan{Conditions: []*reliantv1.WaitCondition{pr},
			NotBefore: now.Add(100 * time.Hour)}, want: 72 * time.Hour},
		{name: "the deadline close", plan: waits.CheckPlan{Conditions: []*reliantv1.WaitCondition{pr},
			Deadline: now.Add(time.Minute)}, want: time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := tc.plan
			p.Now, p.Rand = now, mid
			if p.Deadline.IsZero() {
				p.Deadline = deadline
			}
			if got := s.NextCheck(p).Sub(now); got != tc.want {
				t.Fatalf("next check in %s, want %s", got, tc.want)
			}
		})
	}

	t.Run("jitter is ±20 %", func(t *testing.T) {
		t.Parallel()
		p := waits.CheckPlan{Now: now, Deadline: deadline, Conditions: []*reliantv1.WaitCondition{pr}}
		p.Rand = func() float64 { return 0 }
		if got := s.NextCheck(p).Sub(now); got != 12*time.Minute {
			t.Fatalf("low = %s", got)
		}
		p.Rand = func() float64 { return 0.999999 }
		if got := s.NextCheck(p).Sub(now); got < 17*time.Minute+59*time.Second || got > 18*time.Minute {
			t.Fatalf("high = %s", got)
		}
		// Exact times are never jittered.
		p.Conditions = []*reliantv1.WaitCondition{at(5 * time.Minute)}
		if got := s.NextCheck(p).Sub(now); got != 5*time.Minute {
			t.Fatalf("time = %s", got)
		}
	})
}

func TestDeliveryRetryAt(t *testing.T) {
	t.Parallel()
	s := waits.DefaultSchedule()
	mid := func() float64 { return 0.5 }
	for attempts, want := range map[int]time.Duration{
		1: 15 * time.Second, 2: 30 * time.Second, 3: time.Minute, 6: 8 * time.Minute, 7: 10 * time.Minute, 50: 10 * time.Minute,
	} {
		if got := s.DeliveryRetryAt(now, attempts, mid).Sub(now); got != want {
			t.Errorf("attempt %d: retry in %s, want %s", attempts, got, want)
		}
	}
}
