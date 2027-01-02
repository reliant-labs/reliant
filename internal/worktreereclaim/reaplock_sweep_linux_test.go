// Copyright (c) 2027 Reliant Labs
//go:build linux

package worktreereclaim

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// Another daemon's older reap locks a worktree after the sweep classified it
// and before the sweep parks it. The sweep leaves it and that lock alone, and
// reclaims it in the next pass.
func TestSweepHoldsAWorktreeTheReapLockedMeanwhile(t *testing.T) {
	requireOpenat2(t)
	t.Parallel()
	heavyUnderShort(t, "two sweeps of a real worktree")
	s := newSweepFixture(t)
	wt := s.plain(filepath.Join(s.tmp, "done"), "agent/done")

	// Admission is asked for after the capture, right before the park.
	acquire := s.r.Acquire
	var reap *ReapGuard
	s.r.Acquire = func(ctx context.Context, paths []string) (RecoveryLease, error) {
		if reap == nil {
			var err error
			if reap, err = GuardReap(s.project, ReapScope{ScratchRoot: s.tmp, StateDir: t.TempDir()}); err != nil {
				t.Error(err)
			}
		}
		return acquire(ctx, paths)
	}
	e := entryFor(t, s.r.SweepMachine(context.Background(), s.opts(SweepOn)), wt)
	if reap == nil || reap.Locked() != 1 {
		t.Fatal("the reap did not lock the worktree during the sweep")
	}
	if e.Outcome != OutcomeSweepHeld || e.Reason != ReasonInUse || !strings.Contains(e.Detail, ErrReapRunning.Error()) {
		t.Errorf("got %+v, want it held for the next pass", e)
	}
	if info, err := inspectLock(context.Background(), wt); err != nil || info.Reason != ReapLockReason {
		t.Errorf("the reap's lock is now %+v, %v", info, err)
	}
	if exists(filepath.Join(s.tmp, reclaimQuarantineDir)) {
		t.Error("the sweep wrote its markers")
	}
	if err := reap.Release(); err != nil {
		t.Fatal(err)
	}

	if e := entryFor(t, s.r.SweepMachine(context.Background(), s.opts(SweepOn)), wt); e.Outcome != OutcomeReclaimed {
		t.Errorf("the next pass: %+v, want reclaimed", e)
	}
}
