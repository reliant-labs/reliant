// Copyright (c) 2026 Reliant Labs
//go:build linux

package worktreereclaim

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ownDescriptors fails, as the daemon's admission does, when this process
// holds a descriptor in paths that ctx does not exempt.
func ownDescriptors(ctx context.Context, paths []string) error {
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return err
	}
	for _, fd := range fds {
		n, _ := strconv.ParseUint(fd.Name(), 10, 64)
		if inspectionFile(ctx, uintptr(n)) {
			continue
		}
		if target, err := os.Readlink("/proc/self/fd/" + fd.Name()); err == nil && processPathUses(target, paths) {
			return fmt.Errorf("workspace open by process %d", os.Getpid())
		}
	}
	return nil
}

// interrupted is a sweep fixture with one deletion stopped part-way in a
// checkout of 40 files, the daemon's own descriptors counted as use, and the
// full check run before every entry. during runs in each check.
func interrupted(t *testing.T, during func(s *sweepFixture, q string, n int)) (s *sweepFixture, orig, q string, capt Capture, opts SweepOptions) {
	t.Helper()
	s = newSweepFixture(t)
	manyFiles(t, s.fixture, 40)
	orig = s.plain(filepath.Join(s.tmp, "half"), "agent/half")
	q, capt = parkMidDeletion(t, s, orig)
	s.r.DisposalCheckEvery = 1
	s.r.Acquire = func(ctx context.Context, paths []string) (RecoveryLease, error) {
		return finalizeTestLease{}, ownDescriptors(ctx, paths)
	}
	n := 0
	s.r.ProcessUse = func(ctx context.Context, paths []string) error {
		if n++; during != nil {
			during(s, q, n)
		}
		return ownDescriptors(ctx, paths)
	}
	opts = s.opts(SweepOn)
	opts.Anchors = []string{s.project}
	return s, orig, q, capt, opts
}

// The stuck state of 2026-12-22: a deletion stopped part-way in a repository
// whose branches, remotes and captures move all the while (other checkouts
// commit, fetch and are captured), and which outlives its admission lease. It
// finishes, and the capture restores every file.
func TestSweepFinishesADeletionWhileSharedRefsMove(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "~200 git processes")
	moves := 0
	s, orig, q, capt, opts := interrupted(t, func(s *sweepFixture, _ string, n int) {
		if n > 12 {
			return
		}
		moves++
		tip := run(t, s.project, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", fmt.Sprint("elsewhere ", n))
		for _, ref := range []string{"refs/heads/busy", "refs/remotes/origin/busy", captureRefDir("p-sibling") + strconv.Itoa(n)} {
			run(t, s.project, "update-ref", ref, tip)
		}
	})
	s.r.leaseRenewEvery = 1 // every check renews

	rep := s.r.SweepMachine(context.Background(), opts)
	if e := entryFor(t, rep, orig); e.Outcome != OutcomeReclaimed || e.CaptureRef != capt.Ref {
		t.Fatalf("got %+v, want the interrupted deletion finished", e)
	}
	if moves < 12 {
		t.Fatalf("the refs moved %d times, want 12", moves)
	}
	if exists(q) || strings.Contains(run(t, s.project, "worktree", "list", "--porcelain"), q) {
		t.Fatal("the remains or their registration are still there")
	}
	if _, err := RestoreCapture(context.Background(), RestoreOptions{Repo: s.project, Ref: capt.Ref}); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"a.txt", "files/f000.txt", "files/f039.txt"} {
		if !exists(filepath.Join(orig, file)) {
			t.Fatalf("%s was not restored", file)
		}
	}
}

// A resumed deletion still stops, keeping what is left, for a process in the
// directory, for new work in the checkout's own git state, and for a capture
// that goes away under it.
func TestSweepStopsAResumedDeletionForUseOrNewWork(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "~300 git processes")
	const at = 8 // a check well inside the unlink loop
	for name, tc := range map[string]struct {
		during func(s *sweepFixture, q string)
		use    error
		want   string
	}{
		"process": {use: errors.New("workspace open by process 4242"), want: "process 4242"},
		"staged": {during: func(s *sweepFixture, q string) {
			src := filepath.Join(s.tmp, "new-work")
			write(t, src, "staged after the capture")
			run(t, q, "update-index", "--add", "--cacheinfo", "100644,"+run(t, q, "hash-object", "-w", src)+",new.txt")
		}, want: "its git state changed"},
		"commit": {during: func(s *sweepFixture, q string) {
			run(t, q, "update-ref", "HEAD", run(t, q, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "new"))
		}, want: "its git state changed"},
		"capture gone": {during: func(s *sweepFixture, _ string) {
			run(t, s.project, "update-ref", "-d", captureRefs(t, s.project))
		}, want: "its capture is missing"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, orig, q, _, opts := interrupted(t, func(s *sweepFixture, q string, n int) {
				if n == at && tc.during != nil {
					tc.during(s, q)
				}
			})
			inner, n := s.r.ProcessUse, 0
			s.r.ProcessUse = func(ctx context.Context, paths []string) error {
				if n++; n == at && tc.use != nil {
					return tc.use
				}
				return inner(ctx, paths)
			}
			before := disposalTried(q)
			rep := s.r.SweepMachine(context.Background(), opts)
			e := entryFor(t, rep, orig)
			if e.Outcome != OutcomeSweepHeld || e.Reason != ReasonQuarantined || !strings.Contains(e.Detail, tc.want) {
				t.Fatalf("got %+v, want held: %s", e, tc.want)
			}
			if !exists(filepath.Join(q, "files", "f039.txt")) || !exists(filepath.Join(q, ".git")) || !exists(q+".disposing") {
				t.Fatal("what was left is gone")
			}
			if e.Bytes <= 0 || rep.Totals.HeldBytes < e.Bytes || rep.Totals.HeldBytesByReason[ReasonQuarantined] != e.Bytes {
				t.Fatalf("held bytes: entry %d, totals %+v", e.Bytes, rep.Totals)
			}
			if !disposalTried(q).After(before) {
				t.Fatal("a failed try did not send it to the back of the queue")
			}
		})
	}
}

// A commit only the checkout's reflog and a branch name keeps a name: when
// that branch is deleted while the files go, the registration, and the
// reflog with it, stays.
func TestSweepKeepsTheReflogOfACommitThatLostItsBranch(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "~80 git processes")
	s := newSweepFixture(t)
	orig := s.plain(filepath.Join(s.tmp, "half"), "agent/half")
	s.commitIn(Worktree{Path: orig}, "agent/half", "side.txt", "side\n", false)
	side := run(t, orig, "rev-parse", "HEAD")
	run(t, s.project, "branch", "side", side)
	run(t, orig, "reset", "-q", "--hard", "HEAD~1")
	q, _ := parkMidDeletion(t, s, orig)
	admin := adminDir(q)
	s.r.DisposalCheckEvery = 1
	n := 0
	s.r.ProcessUse = func(context.Context, []string) error {
		if n++; n == 2 {
			run(t, s.project, "branch", "-D", "side")
		}
		return nil
	}
	opts := s.opts(SweepOn)
	opts.Anchors = []string{s.project}
	e := entryFor(t, s.r.SweepMachine(context.Background(), opts), orig)
	if exists(q) || !strings.Contains(e.Detail, "registration was kept") || !strings.Contains(e.Detail, short(side)) {
		t.Fatalf("got %+v, want the files gone and the registration kept for %s", e, short(side))
	}
	if !strings.Contains(readFile(t, filepath.Join(admin, "logs", "HEAD")), side) || !exists(filepath.Join(admin, "locked")) {
		t.Fatal("the reflog naming the commit, or its lock, is gone")
	}
}

// The interrupted deletion longest untried goes first.
func TestInterruptedOrderIsLongestUntriedFirst(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	var entries []SweepEntry
	for i, age := range []time.Duration{time.Hour, 3 * time.Hour, 2 * time.Hour} {
		q := filepath.Join(dir, strconv.Itoa(i))
		write(t, q+".disposing", "1")
		if err := os.Chtimes(q+".disposing", now, now.Add(-age)); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, SweepEntry{Path: q, Lock: reclaimingLock("p-x", "1")})
	}
	entries = append(entries, SweepEntry{Path: filepath.Join(dir, "home")})
	if got := fmt.Sprint(interruptedOrder(entries)); got != "[1 2 0]" {
		t.Fatalf("order %s, want [1 2 0]", got)
	}
}

// A check slower than its interval waits as long as it took, within a bound;
// a configured interval is kept as it is.
func TestDisposalCheckScalesWithItsCost(t *testing.T) {
	p := newDisposalCheck(0, nil)
	for cost, want := range map[time.Duration]time.Duration{
		time.Millisecond: DefaultDisposalCheckEvery, 2 * time.Second: 2 * time.Second, time.Minute: maxDisposalCheckGap,
	} {
		if p.cost = cost; p.interval() != want {
			t.Fatalf("a %s check runs every %s, want %s", cost, p.interval(), want)
		}
	}
	fixed := newDisposalCheck(time.Millisecond, nil)
	if fixed.cost = time.Second; fixed.interval() != time.Millisecond {
		t.Fatalf("a configured interval became %s", fixed.interval())
	}
}

// A process reaped while its exit is being read is gone, not uninspectable;
// one still there and not exiting is.
func TestProcessReapedWhileItsExitIsReadIsDone(t *testing.T) {
	base := filepath.Join(t.TempDir(), "4242")
	if err := os.Mkdir(base, 0o755); err != nil {
		t.Fatal(err)
	}
	if processDoneWith(base, func(string) bool { return false }) {
		t.Fatal("a live process read as done")
	}
	if !processDoneWith(base, func(string) bool { _ = os.Remove(base); return false }) {
		t.Fatal("a process reaped mid-check read as live")
	}
}

// A clean checkout whose reflog names a rewritten commit already in main is
// reclaimed (its capture keeps the commit), and one the inventory refuses is
// held without leaving a capture behind.
func TestSweepReclaimsRewrittenHistoryAndCapturesNothingItRefuses(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "~150 git processes")
	s := newSweepFixture(t)
	ctx := context.Background()
	orig := s.plain(filepath.Join(s.tmp, "rewritten"), "agent/rewritten")
	s.commitIn(Worktree{Path: orig}, "agent/rewritten", "feature.txt", "work\n", false)
	old := run(t, orig, "rev-parse", "HEAD")
	run(t, orig, "commit", "-q", "--amend", "-m", "reworded")
	run(t, orig, "push", "-q", "origin", "HEAD:refs/heads/agent/rewritten")

	e := entryFor(t, s.r.SweepMachine(ctx, s.opts(SweepOn)), orig)
	if e.Class != ClassAutoSafe || e.Outcome != OutcomeReclaimed {
		t.Fatalf("got %+v, want auto-safe and reclaimed", e)
	}
	run(t, s.project, "merge-base", "--is-ancestor", old, e.CaptureRef)

	refused := s.plain(filepath.Join(s.tmp, "refused"), "agent/refused")
	had := captureRefs(t, s.project)
	entry := SweepEntry{Key: CaptureKey(refused), Path: refused, CommonDir: filepath.Join(s.project, ".git"), Repo: s.project}
	opts := s.opts(SweepOn).withDefaults()
	s.r.evaluate(ctx, &entry, opts)
	if entry.Class != ClassAutoSafe {
		t.Fatalf("got %+v, want auto-safe", entry)
	}
	// An ignored, rebuildable directory the classifier passes and the
	// inventory does not: a package's data in a node_modules no install
	// recorded.
	write(t, filepath.Join(s.project, ".git", "info", "exclude"), "node_modules/\n")
	write(t, filepath.Join(refused, "node_modules", "pkg", "data", "x.json"), "{}")
	s.r.reclaimEntry(ctx, &entry, opts, s.state, "")
	if entry.Outcome != OutcomeSweepHeld || !strings.Contains(entry.Detail, "cannot be inventoried") {
		t.Fatalf("got %+v, want held by the inventory", entry)
	}
	if got := captureRefs(t, s.project); got != had {
		t.Fatalf("a refused checkout left a capture:\n%s", got)
	}
}
