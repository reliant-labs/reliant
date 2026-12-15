// Copyright (c) 2026 Reliant Labs
//go:build linux

package worktreereclaim

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// In mode on, a worktree idle past CaptureIdle whose only work is a tool's
// output, or commits on no remote, is captured and reclaimed without asking,
// and its capture restores every byte of that work. One with a hand edit is
// still only proposed, with or without generated changes or commits beside it.
func TestSweepAutoCapturesGeneratedAndUnpushedWork(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "~200 git processes")
	s := newSweepFixture(t)
	ctx := context.Background()

	generated := s.plain(filepath.Join(s.tmp, "generated"), "agent/generated")
	write(t, filepath.Join(generated, ".forge", "hashes", "a.sha256"), "abc\n")
	write(t, filepath.Join(generated, "internal", "store", "user_gen.go"), "package store\n")
	write(t, filepath.Join(generated, "frontends", "web", "node_modules", "pkg", "index.js"), "built\n")

	unpushed := Worktree{Path: s.plain(filepath.Join(s.tmp, "unpushed"), "agent/unpushed")}
	s.commitIn(unpushed, "agent/unpushed", "feature.txt", "never pushed\n", false)
	write(t, filepath.Join(unpushed.Path, ".forge", "scaffolded", "x.json"), "{}\n")

	hand := s.plain(filepath.Join(s.tmp, "hand"), "agent/hand")
	write(t, filepath.Join(hand, "a.txt"), "a person's edit\n")
	write(t, filepath.Join(hand, "internal", "store", "user_gen.go"), "package store\n")

	handUnpushed := Worktree{Path: s.plain(filepath.Join(s.tmp, "hand-unpushed"), "agent/hand-unpushed")}
	s.commitIn(handUnpushed, "agent/hand-unpushed", "feature.txt", "never pushed\n", false)
	write(t, filepath.Join(handUnpushed.Path, "notes.md"), "a person's notes\n")

	dry := s.r.SweepMachine(ctx, s.opts(SweepDryRun))
	for _, p := range []string{generated, unpushed.Path} {
		if e := entryFor(t, dry, p); e.Class != ClassAutoCapture || e.Outcome != OutcomeWouldReclaim || e.Fingerprint == "" {
			t.Fatalf("dry-run %s: %+v, want auto-capture, would reclaim", p, e)
		}
	}
	if e := entryFor(t, dry, unpushed.Path); e.Reason != ReasonDirty || !strings.Contains(e.Detail, "only generated or rebuildable files") || !strings.Contains(e.Detail, "not on any remote") {
		t.Fatalf("unpushed with generated changes: %+v, want the detail to name both", e)
	}
	if dry.Totals.AutoCapture != 4 || dry.Totals.AutoCaptureBytes <= 0 || dry.Totals.NeedsApproval != 0 {
		t.Fatalf("dry-run totals %+v", dry.Totals)
	}
	if refs := captureRefs(t, s.project); refs != "" {
		t.Fatalf("dry-run captured: %s", refs)
	}

	// A hand edit waits the longer of CaptureIdle and ApprovalIdle (5 days),
	// then is captured and reclaimed like the rest: nobody is asked
	// (owner, 2026-12-10). The fixture is ten days idle.
	early := s.opts(SweepOn)
	early.ApprovalIdle = 11 * 24 * time.Hour
	pre := s.r.SweepMachine(ctx, early)
	if e := entryFor(t, pre, hand); e.Reason != ReasonRecentlyActive || !strings.Contains(e.Detail, "captured and reclaimed without asking once idle 264h") || !exists(hand) {
		t.Fatalf("hand edit before its wait: %+v, want held until then", e)
	}
	hands := s.r.SweepMachine(ctx, s.opts(SweepOn))
	for _, p := range []string{hand, handUnpushed.Path} {
		if e := entryFor(t, hands, p); e.Class != ClassAutoCapture || e.Outcome != OutcomeReclaimed || e.CaptureRef == "" || exists(p) {
			t.Fatalf("hand-edited %s: %+v, want captured and reclaimed", p, e)
		}
	}
	h := entryFor(t, hands, hand)
	if _, err := RestoreCapture(ctx, RestoreOptions{Repo: s.project, Ref: h.CaptureRef}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(hand, "a.txt")); got != "a person's edit\n" {
		t.Fatalf("restored hand edit = %q", got)
	}
	hu := entryFor(t, hands, handUnpushed.Path)
	if _, err := RestoreCapture(ctx, RestoreOptions{Repo: s.project, Ref: hu.CaptureRef}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(handUnpushed.Path, "notes.md")); got != "a person's notes\n" {
		t.Fatalf("restored untracked notes = %q", got)
	}
	rep := pre // the generated and unpushed ones went in the first pass
	g := entryFor(t, rep, generated)
	if g.Outcome != OutcomeReclaimed || g.CaptureRef == "" || exists(generated) {
		t.Fatalf("generated-only: %+v exists=%v, want reclaimed with a capture", g, exists(generated))
	}
	if c, err := ReadCapture(ctx, s.project, g.CaptureRef); err != nil || c.Meta.Class != string(ClassAutoCapture) {
		t.Fatalf("capture %+v, %v; want one recording the auto-capture class", c, err)
	}
	if _, err := RestoreCapture(ctx, RestoreOptions{Repo: s.project, Ref: g.CaptureRef}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(generated, "internal", "store", "user_gen.go")); got != "package store\n" {
		t.Fatalf("restored generated file = %q", got)
	}

	u := entryFor(t, rep, unpushed.Path)
	if u.Outcome != OutcomeReclaimed || u.CaptureRef == "" || exists(unpushed.Path) {
		t.Fatalf("unpushed: %+v, want reclaimed with a capture", u)
	}
	if _, err := RestoreCapture(ctx, RestoreOptions{Repo: s.project, Ref: u.CaptureRef}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(unpushed.Path, "feature.txt")); got != "never pushed\n" {
		t.Fatalf("restored unpushed commit's file = %q", got)
	}
	run(t, s.project, "rev-parse", "--verify", "refs/heads/agent/unpushed")
}

// A checkout whose branch moved underneath it (here a soft reset; a merge
// made elsewhere leaves the same) shows a staged change for every file the
// move touched, each one already a commit its HEAD was at: auto-captured,
// and the capture keeps that commit. An edit on top of it is a person's.
func TestSweepAutoCapturesFilesThatAreACommit(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "~120 git processes")
	s := newSweepFixture(t)
	ctx := context.Background()
	moved := Worktree{Path: s.plain(filepath.Join(s.tmp, "moved"), "agent/moved")}
	s.commitIn(moved, "agent/moved", "feature.txt", "committed\n", false)
	committed := run(t, moved.Path, "rev-parse", "HEAD")
	run(t, moved.Path, "reset", "-q", "--soft", "HEAD~1")
	edited := Worktree{Path: s.plain(filepath.Join(s.tmp, "edited"), "agent/edited")}
	s.commitIn(edited, "agent/edited", "feature.txt", "committed\n", false)
	run(t, edited.Path, "reset", "-q", "--soft", "HEAD~1")
	write(t, filepath.Join(edited.Path, "feature.txt"), "then edited by hand\n")

	rep := s.r.SweepMachine(ctx, s.opts(SweepOn))
	if e := entryFor(t, rep, edited.Path); e.Class != ClassAutoCapture || e.Outcome != OutcomeReclaimed || e.CaptureRef == "" {
		t.Fatalf("an edit on top of the moved files: %+v, want captured and reclaimed", e)
	}
	e := entryFor(t, rep, moved.Path)
	if e.Class != ClassAutoCapture || e.Outcome != OutcomeReclaimed || e.CaptureRef == "" || exists(moved.Path) {
		t.Fatalf("files that are a commit: %+v, want auto-captured and reclaimed", e)
	}
	run(t, s.project, "merge-base", "--is-ancestor", committed, e.CaptureRef)
}

// parkGone leaves a captured checkout the way an interrupted reclaim whose
// files then went some other way does: its registration parked under
// .reliant-reclaim and locked as the reclaim's, its directory gone. It
// returns the parked path and the capture ref (none when capture is false).
func parkGone(t *testing.T, s *sweepFixture, orig string, capture bool) (string, string) {
	t.Helper()
	ctx := context.Background()
	key := CaptureKey(orig)
	ref := ""
	if capture {
		c, err := captureCheckout(ctx, orig, key, CaptureMeta{Path: orig, Class: string(ClassAutoCapture)}, CaptureLimits{})
		if err != nil {
			t.Fatal(err)
		}
		ref = c.Ref
	}
	q := sweepQuarantinePath(orig, key)
	if err := os.MkdirAll(filepath.Dir(q), 0o700); err != nil {
		t.Fatal(err)
	}
	marker, _ := json.Marshal(reclaimMarker{Key: key, Ref: ref, CommonDir: filepath.Join(s.project, ".git"), Orig: orig})
	write(t, q+".capture", string(marker))
	write(t, q+".disposing", "1")
	run(t, s.project, "worktree", "move", orig, q)
	run(t, s.project, "worktree", "lock", "--reason", reclaimingLock(key, "1"), q)
	if err := os.RemoveAll(q); err != nil {
		t.Fatal(err)
	}
	return q, ref
}

// A parked checkout whose files are gone is only a registration: retired in
// mode on when its capture covers its HEAD and nothing its reflog names
// would be left unnamed; kept otherwise, and in dry-run.
func TestSweepRetiresTheRegistrationOfAGoneParkedCheckout(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "~80 git processes")
	s := newSweepFixture(t)
	ctx := context.Background()
	covered := Worktree{Path: s.plain(filepath.Join(s.tmp, "covered"), "agent/covered")}
	s.commitIn(covered, "agent/covered", "feature.txt", "only here\n", false)
	coveredQ, ref := parkGone(t, s, covered.Path, true)
	uncaptured := s.plain(filepath.Join(s.tmp, "uncaptured"), "agent/uncaptured")
	uncapturedQ, _ := parkGone(t, s, uncaptured, false)
	orphan := Worktree{Path: s.plain(filepath.Join(s.tmp, "orphan"), "agent/orphan")}
	s.commitIn(orphan, "agent/orphan", "feature.txt", "dropped\n", false)
	dropped := run(t, orphan.Path, "rev-parse", "HEAD")
	run(t, orphan.Path, "reset", "-q", "--hard", "HEAD~1")
	orphanQ, _ := parkGone(t, s, orphan.Path, false)
	// A capture of the orphan's HEAD that predates the dropped commit's loss
	// is not enough: the reflog still names a commit nothing else does.
	if _, err := captureCheckout(ctx, s.plain(filepath.Join(s.tmp, "unrelated"), "agent/unrelated"), CaptureKey(orphan.Path), CaptureMeta{}, CaptureLimits{}); err != nil {
		t.Fatal(err)
	}

	opts := s.opts(SweepDryRun)
	opts.Anchors = []string{s.project}
	if e := entryFor(t, s.r.SweepMachine(ctx, opts), coveredQ); e.Reason != ReasonQuarantined || !strings.Contains(e.Detail, "mode on retires") {
		t.Fatalf("dry-run: %+v, want reported and kept", e)
	}
	opts.Mode = SweepOn
	rep := s.r.SweepMachine(ctx, opts)
	if e := entryFor(t, rep, coveredQ); e.Outcome != OutcomeReclaimed || e.CaptureRef != ref || exists(coveredQ+".capture") {
		t.Fatalf("covered: %+v, want its registration retired", e)
	}
	if out := run(t, s.project, "worktree", "list", "--porcelain"); strings.Contains(out, coveredQ) {
		t.Fatalf("registration kept:\n%s", out)
	}
	if e := entryFor(t, rep, uncapturedQ); e.Reason != ReasonQuarantined || !strings.Contains(e.Detail, "no capture") {
		t.Fatalf("no capture: %+v, want kept", e)
	}
	if e := entryFor(t, rep, orphanQ); e.Reason != ReasonQuarantined || !strings.Contains(e.Detail, "reflog reaches 1 commit") {
		t.Fatalf("orphan: %+v, want kept for the commit only its reflog names", e)
	}
	if lost, err := adminOnlyCommits(ctx, filepath.Join(s.project, ".git"), mustAdmin(t, s, orphanQ), CaptureKey(orphan.Path)); err != nil || len(lost) != 1 || lost[0] != dropped {
		t.Fatalf("adminOnlyCommits = %v, %v; want the dropped commit %s", lost, err, dropped)
	}
}

func mustAdmin(t *testing.T, s *sweepFixture, q string) string {
	t.Helper()
	admin, err := registrationAdminDir(filepath.Join(s.project, ".git"), q)
	if err != nil {
		t.Fatal(err)
	}
	return admin
}

// The auto-capture class waits CaptureIdle, and is off when CaptureIdle is
// negative: such a worktree is then proposed for approval, as before.
func TestSweepAutoCaptureIdleAndOff(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "~60 git processes")
	s := newSweepFixture(t)
	ctx := context.Background()
	unpushed := Worktree{Path: s.plain(filepath.Join(s.tmp, "unpushed"), "agent/unpushed")}
	s.commitIn(unpushed, "agent/unpushed", "feature.txt", "never pushed\n", false)

	// The fixture is ten days idle.
	opts := s.opts(SweepOn)
	opts.CaptureIdle = 11 * 24 * time.Hour
	if e := entryFor(t, s.r.SweepMachine(ctx, opts), unpushed.Path); e.Reason != ReasonRecentlyActive ||
		!strings.Contains(e.Detail, "captured and reclaimed without asking once idle") || !exists(unpushed.Path) {
		t.Fatalf("before its capture idle: %+v, want held until then", e)
	}
	opts.CaptureIdle = -1
	if e := entryFor(t, s.r.SweepMachine(ctx, opts), unpushed.Path); e.Class != ClassNeedsApproval || e.Outcome != OutcomeAwaiting || !exists(unpushed.Path) {
		t.Fatalf("auto-capture off: %+v, want proposed for approval", e)
	}
}

// A state a person declined is kept, even when it would be auto-captured.
func TestSweepAutoCaptureRespectsADecline(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "~60 git processes")
	s := newSweepFixture(t)
	ctx := context.Background()
	unpushed := Worktree{Path: s.plain(filepath.Join(s.tmp, "unpushed"), "agent/unpushed")}
	s.commitIn(unpushed, "agent/unpushed", "feature.txt", "never pushed\n", false)

	e := entryFor(t, s.r.SweepMachine(ctx, s.opts(SweepDryRun)), unpushed.Path)
	if e.Class != ClassAutoCapture {
		t.Fatalf("got %+v, want auto-capture", e)
	}
	if err := storeApprovalsLocked(s.state, []Approval{{Key: e.Key, Path: e.Path, Fingerprint: e.Fingerprint, Decision: DecisionDecline, DecidedAt: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	if got := entryFor(t, s.r.SweepMachine(ctx, s.opts(SweepOn)), unpushed.Path); got.Outcome != OutcomeDeclined || !exists(unpushed.Path) {
		t.Fatalf("declined: %+v, want kept", got)
	}
}
