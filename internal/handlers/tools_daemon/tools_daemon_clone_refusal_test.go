// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/reliant-labs/reliant/internal/toolexec"
)

// refusal is the daemon's words for a clone it refused while finalizing a
// worktree's recovery, as connCloneRunner returns them.
var cloneTestRefusal = cloneRefusal(toolexec.ErrRecoveryFinalizing.Error())

// cloneWaitsNoTime replaces the wait between sends with one that advances a
// fake clock and returns at once, so no test sleeps.
func cloneWaitsNoTime(t *testing.T) *[]time.Duration {
	t.Helper()
	var waits []time.Duration
	prevNow, prevSleep := cloneRefusalNow, cloneRefusalSleep
	now := time.Now()
	cloneRefusalNow = func() time.Time { return now }
	cloneRefusalSleep = func(ctx context.Context, d time.Duration) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		waits = append(waits, d)
		now = now.Add(d)
		return nil
	}
	t.Cleanup(func() { cloneRefusalNow, cloneRefusalSleep = prevNow, prevSleep })
	return &waits
}

func TestCloneRefusalIsTheRecoveryRefusal(t *testing.T) {
	if !errors.Is(cloneTestRefusal, toolexec.ErrRecoveryFinalizing) {
		t.Fatal("a refused clone must match toolexec.ErrRecoveryFinalizing")
	}
	if cloneTestRefusal.Error() != toolexec.ErrRecoveryFinalizing.Error() {
		t.Fatalf("text = %q, want the daemon's words unchanged", cloneTestRefusal.Error())
	}
}

// A clone the machine refuses for a moment is sent again once the
// finalization is over, and the restore records the checkout installed.
func TestPatientClone_SendsAgainAfterARefusal(t *testing.T) {
	waits := cloneWaitsNoTime(t)
	sent := 0
	run := patientClone(func(context.Context, cloneStep) error {
		sent++
		if sent <= 2 {
			return cloneTestRefusal
		}
		return nil
	})
	if err := run(context.Background(), cloneStep{Path: "/p"}); err != nil {
		t.Fatalf("clone = %v, want it to run once the refusal cleared", err)
	}
	if sent != 3 {
		t.Fatalf("sent %d times, want 3", sent)
	}
	if want := []time.Duration{2 * time.Second, 4 * time.Second}; !reflect.DeepEqual(*waits, want) {
		t.Fatalf("waits = %v, want %v", *waits, want)
	}
}

// Any other failure is the clone's own and is returned at once.
func TestPatientClone_OtherFailuresAreNotRetried(t *testing.T) {
	cloneWaitsNoTime(t)
	sent := 0
	want := errors.New("git clone failed: authentication failed")
	err := patientClone(func(context.Context, cloneStep) error { sent++; return want })(context.Background(), cloneStep{})
	if !errors.Is(err, want) || sent != 1 {
		t.Fatalf("err = %v after %d sends, want the clone's error after 1", err, sent)
	}
}

// A refusal that outlasts the budget fails the restore, and the recorded
// reason says what happened without the daemon's "retry this operation":
// the chat's tools read that reason beside "retrying will not help"
// (prod 2026-11-28, obs 53175624).
func TestRestorePoolMemberCheckouts_RefusalOutlastingTheBudgetIsAClearFailure(t *testing.T) {
	waits := cloneWaitsNoTime(t)
	s, missing := newRestoreWorld()
	run := patientClone(func(_ context.Context, step cloneStep) error {
		if strings.Contains(step.Repo, "acme/app") {
			return cloneTestRefusal
		}
		return nil
	})

	restorePoolMemberCheckouts(context.Background(), s, s, run, "d-1", "user-1", nil, missing)

	got := s.failed["p-single"]
	if !strings.Contains(got, "busy finalizing another workspace's removal") {
		t.Fatalf("p-single failure = %q, want it to name the finalization", got)
	}
	if strings.Contains(got, "retry this operation") {
		t.Fatalf("p-single failure = %q tells the user to retry, but the row is failed and only cloning again retries", got)
	}
	var total time.Duration
	for _, w := range *waits {
		if w > cloneRefusalMax {
			t.Fatalf("waited %s at once, over the %s cap", w, cloneRefusalMax)
		}
		total += w
	}
	if total != cloneRefusalBudget {
		t.Fatalf("waited %s in total, want the %s budget", total, cloneRefusalBudget)
	}
	if !reflect.DeepEqual(s.installed, []string{"p-multi"}) {
		t.Fatalf("installed = %v, want p-multi restored", s.installed)
	}
}

// A pass whose connection goes while it waits returns the interruption,
// not a persistent clone failure.
func TestPatientClone_StopsWhenTheContextEnds(t *testing.T) {
	cloneWaitsNoTime(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sent := 0
	err := patientClone(func(context.Context, cloneStep) error { sent++; cancel(); return cloneTestRefusal })(ctx, cloneStep{})
	if !errors.Is(err, context.Canceled) || sent != 1 {
		t.Fatalf("err = %v after %d sends, want cancellation after 1", err, sent)
	}
}

func TestRestorePoolMemberCheckouts_OverallDeadlineDuringEarlierRefusal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, missing := newRestoreWorld()
		var waits []time.Duration
		sleep := cloneRefusalSleep
		cloneRefusalSleep = func(ctx context.Context, d time.Duration) error {
			waits = append(waits, d)
			return sleep(ctx, d)
		}
		t.Cleanup(func() { cloneRefusalSleep = sleep })
		started := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
		defer cancel()
		var sent []string
		run := patientClone(func(_ context.Context, step cloneStep) error {
			sent = append(sent, step.Repo)
			// The first repository recovers after one refusal. The next
			// repository consumes the rest of the overall pass deadline.
			if strings.Contains(step.Repo, "control-plane") && len(sent) == 2 {
				return nil
			}
			return cloneTestRefusal
		})

		restorePoolMemberCheckouts(ctx, s, s, run, "d-1", "user-1", nil, missing)
		synctest.Wait()

		if ctx.Err() != context.DeadlineExceeded || time.Since(started) != 7*time.Second {
			t.Fatalf("pass ended after %s with %v, want the overall deadline", time.Since(started), ctx.Err())
		}
		want := []string{
			"https://github.com/reliant-labs/control-plane.git",
			"https://github.com/reliant-labs/control-plane.git",
			"https://github.com/reliant-labs/reliant.git",
			"https://github.com/reliant-labs/reliant.git",
		}
		if !reflect.DeepEqual(sent, want) {
			t.Fatalf("sent = %v, want %v (no clone after the deadline)", sent, want)
		}
		if want := []time.Duration{2 * time.Second, 2 * time.Second, 3 * time.Second}; !reflect.DeepEqual(waits, want) {
			t.Fatalf("waits = %v, want %v (last wait bounded by the overall deadline)", waits, want)
		}
		if len(s.failed) != 0 || len(s.installed) != 0 {
			t.Fatalf("failed = %v, verified = %v; interrupted and later rows must remain unverified", s.failed, s.installed)
		}

		// The next connection can restore both rows once the refusal clears.
		restorePoolMemberCheckouts(context.Background(), s, s, patientClone(func(context.Context, cloneStep) error {
			return nil
		}), "d-1", "user-1", nil, missing)
		if !reflect.DeepEqual(s.installed, []string{"p-multi", "p-single"}) || len(s.failed) != 0 {
			t.Fatalf("verified = %v, failed = %v after reconnect", s.installed, s.failed)
		}
	})
}
