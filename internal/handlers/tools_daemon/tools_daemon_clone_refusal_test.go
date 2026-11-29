// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/toolexec"
)

// refusal is the daemon's words for a clone it refused while finalizing a
// worktree's recovery, as connCloneRunner returns them.
var refusal = cloneRefusal(toolexec.ErrRecoveryFinalizing.Error())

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
	if !errors.Is(refusal, toolexec.ErrRecoveryFinalizing) {
		t.Fatal("a refused clone must match toolexec.ErrRecoveryFinalizing")
	}
	if refusal.Error() != toolexec.ErrRecoveryFinalizing.Error() {
		t.Fatalf("text = %q, want the daemon's words unchanged", refusal.Error())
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
			return refusal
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
			return refusal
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

// A pass whose connection goes while it waits stops with the refusal.
func TestPatientClone_StopsWhenTheContextEnds(t *testing.T) {
	cloneWaitsNoTime(t)
	ctx, cancel := context.WithCancel(context.Background())
	sent := 0
	err := patientClone(func(context.Context, cloneStep) error { sent++; cancel(); return refusal })(ctx, cloneStep{})
	if !errors.Is(err, toolexec.ErrRecoveryFinalizing) || sent != 1 {
		t.Fatalf("err = %v after %d sends, want the refusal after 1", err, sent)
	}
}
