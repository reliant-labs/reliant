// Copyright (c) 2026 Reliant Labs
//go:build linux

package worktreereclaim

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// newScratchFixture is a sweep fixture whose temp dir is the scratch root.
func newScratchFixture(t *testing.T) *sweepFixture {
	t.Helper()
	s := newSweepFixture(t)
	s.r.ScratchRoot = s.tmp
	return s
}

// A clean, pushed worktree an agent made in its chat's scratch directory stays
// when that directory has a .keep file at its top: the system prompt promises
// that .keep keeps the directory and everything in it.
func TestSweepLeavesAWorktreeInAKeptScratchDirectory(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "~60 git processes")
	s := newScratchFixture(t)
	kept := s.plain(filepath.Join(s.tmp, "chat-1", "wt"), "agent/kept")
	write(t, filepath.Join(s.tmp, "chat-1", KeepFile), "")
	other := s.plain(filepath.Join(s.tmp, "chat-2", "wt"), "agent/other")

	rep := s.r.SweepMachine(context.Background(), s.opts(SweepOn))
	if e := entryFor(t, rep, kept); e.Outcome != OutcomeSweepHeld || e.Reason != ReasonKeepFile || !exists(filepath.Join(kept, "a.txt")) {
		t.Fatalf("worktree in a kept scratch directory: %+v, want it held and in place", e)
	}
	if refs := captureRefs(t, s.project); refs == "" || exists(other) {
		t.Fatalf("the worktree with no .keep was not captured and reclaimed (refs %q)", refs)
	}
}

// A .keep written while the sweep is already reclaiming the worktree still
// keeps it: before it is parked, and once it is parked but not deleted.
func TestSweepHonoursAKeepFileWrittenDuringTheReclaim(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "~120 git processes")
	for name, arrange := range map[string]func(s *sweepFixture, keep func()){
		"before it is parked": func(s *sweepFixture, keep func()) {
			acquire := s.r.Acquire
			s.r.Acquire = func(ctx context.Context, paths []string) (RecoveryLease, error) {
				keep()
				return acquire(ctx, paths)
			}
		},
		"while it is parked": func(s *sweepFixture, keep func()) { s.r.verifyHook = func(string) { keep() } },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newScratchFixture(t)
			wt := s.plain(filepath.Join(s.tmp, "chat-1", "wt"), "agent/late")
			arrange(s, func() { write(t, filepath.Join(s.tmp, "chat-1", KeepFile), "") })

			e := entryFor(t, s.r.SweepMachine(context.Background(), s.opts(SweepOn)), wt)
			if e.Reason != ReasonKeepFile || !exists(filepath.Join(wt, "a.txt")) {
				t.Fatalf("got %+v, want it held at its own path", e)
			}
		})
	}
}

// What an interrupted deletion left in a scratch directory that has a .keep
// now is not deleted further.
func TestSweepDoesNotFinishADeletionInAKeptScratchDirectory(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "~50 git processes")
	s := newScratchFixture(t)
	orig := s.plain(filepath.Join(s.tmp, "chat-1", "half"), "agent/half")
	write(t, filepath.Join(orig, "notes.txt"), "untracked, captured\n")
	q, _ := parkMidDeletion(t, s, orig)
	write(t, filepath.Join(s.tmp, "chat-1", KeepFile), "")
	opts := s.opts(SweepOn)
	opts.Anchors = []string{s.project}

	e := entryFor(t, s.r.SweepMachine(context.Background(), opts), orig)
	if e.Outcome != OutcomeSweepHeld || !exists(filepath.Join(q, "notes.txt")) {
		t.Fatalf("got %+v, want what remains kept", e)
	}
}

// A worktree in scratch waits the time the system prompt names, one elsewhere
// CleanIdle.
func TestSweepWaitsThePromisedTimeInScratch(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "~90 git processes")
	s := newScratchFixture(t)
	scratch := s.plain(filepath.Join(s.tmp, "chat-1", "wt"), "agent/scratch")
	elsewhere := s.plain(filepath.Join(s.root, "elsewhere"), "agent/elsewhere")
	sweepAfter := func(idle time.Duration) SweepReport {
		s.r.Now = func() time.Time { return time.Now().Add(idle) }
		return s.r.SweepMachine(context.Background(), s.opts(SweepDryRun))
	}

	rep := sweepAfter(DefaultScratchStripIdle - time.Hour)
	if e := entryFor(t, rep, scratch); e.Reason != ReasonRecentlyActive {
		t.Fatalf("scratch worktree before the promised time: %+v, want it held", e)
	}
	if e := entryFor(t, rep, elsewhere); e.Outcome != OutcomeWouldReclaim {
		t.Fatalf("worktree outside scratch after CleanIdle: %+v, want it reclaimed as before", e)
	}
	if e := entryFor(t, sweepAfter(DefaultScratchStripIdle+time.Hour), scratch); e.Outcome != OutcomeWouldReclaim {
		t.Fatalf("scratch worktree after the promised time: %+v, want it reclaimed", e)
	}
}
