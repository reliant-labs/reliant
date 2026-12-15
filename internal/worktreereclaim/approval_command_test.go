// Copyright (c) 2026 Reliant Labs
//go:build linux

package worktreereclaim

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// approvalFixture is a sweep fixture with dirty worktrees, each proposed for
// approval by one dry-run-free pass in mode on.
type approvalFixture struct {
	*sweepFixture
	ctx context.Context
	// at is the one instant every pass and command of the test runs at.
	at time.Time
}

func newApprovalFixture(t *testing.T, names ...string) (*approvalFixture, map[string]SweepEntry) {
	t.Helper()
	s := newSweepFixture(t)
	// One fixed clock for the whole test, pinned after git wrote the
	// fixture: ten days past its last write, the same for every pass and
	// every command, so no assertion depends on when it runs. This is the
	// test's only wall-clock read, and it is boundary-free: git stamped the
	// fixture's files and reflogs with the real time, so the instant must be
	// taken from it, and every threshold compared against it (24h clean
	// idle, 5d approval idle, 1h staleness, 30d command age) is days or hours
	// away from the 10-day offset and the commands' issue times.
	at := s.r.now()
	s.r.Now = func() time.Time { return at }
	a := &approvalFixture{sweepFixture: s, ctx: context.Background(), at: at}
	var paths []string
	for _, n := range names {
		p := s.plain(filepath.Join(s.tmp, n), "agent/"+n)
		write(t, filepath.Join(p, "a.txt"), "uncommitted "+n+"\n")
		paths = append(paths, p)
	}
	rep := s.r.SweepMachine(a.ctx, a.opts(SweepOn))
	got := map[string]SweepEntry{}
	for i, p := range paths {
		e := entryFor(t, rep, p)
		if e.Class != ClassNeedsApproval || e.Outcome != OutcomeAwaiting || e.Fingerprint == "" {
			t.Fatalf("%s: %+v, want proposed for approval", p, e)
		}
		got[names[i]] = e
	}
	return a, got
}

// opts are the fixture's passes with auto-capture off: an approval command
// acts only on a proposal, and only such a pass proposes one.
func (a *approvalFixture) opts(mode SweepMode) SweepOptions {
	o := a.sweepFixture.opts(mode)
	o.CaptureIdle = -1
	return o
}

func (a *approvalFixture) commandFor(e SweepEntry) ApprovalCommand {
	return a.commandAt(e, "cmd-"+e.Key, approvalIssued)
}

// approvalIssued is when a fixture's first command for a worktree is issued,
// relative to the fixture's instant (approvalFixture.at): an hour before, well
// inside approvalCommandTTL. Later Inbox decisions are issued after it.
const approvalIssued = -time.Hour

// commandAt is an Inbox decision about e delivered as command id, issued at
// offset from the fixture's instant.
func (a *approvalFixture) commandAt(e SweepEntry, id string, offset time.Duration) ApprovalCommand {
	return ApprovalCommand{Key: e.Key, Fingerprint: e.Fingerprint, Path: e.Path, ApprovedBy: "inbox:u1", CommandID: id, IssuedAt: a.at.Add(offset)}
}

// approve runs the command the way the daemon does: answer, then remove.
func (a *approvalFixture) approve(t *testing.T, cmd ApprovalCommand) (ApprovalResult, ApprovalResult) {
	t.Helper()
	first, err := PrepareApprovalCommand(a.ctx, a.state, SweepOn, cmd, a.at)
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != ApprovalAccepted || first.Replayed {
		return first, first
	}
	return first, a.r.RunApprovalCommand(a.ctx, a.opts(SweepOn), cmd)
}

// An Inbox approval, delivered as a command, removes exactly the worktree it
// names, its work captured first and restorable; a second proposal, approved
// only by an entry written into approvals.json, is untouched. Who approved is
// recorded in the journal and the command results.
func TestApprovalCommandRemovesExactlyTheApprovedWorktree(t *testing.T) {
	requireOpenat2(t)
	t.Parallel()
	heavyUnderShort(t, "~120 git processes")
	a, e := newApprovalFixture(t, "approved", "forged")
	// Anything running as the user can write this file; it is not authority.
	if _, err := RecordDecisions(a.ctx, a.state, DecisionApprove, []string{e["forged"].Key}, "agent"); err != nil {
		t.Fatal(err)
	}

	first, done := a.approve(t, a.commandFor(e["approved"]))
	if first.Status != ApprovalAccepted || done.Status != ApprovalReclaimed || done.CaptureRef == "" {
		t.Fatalf("answer %+v, then %+v; want accepted, then reclaimed with its capture", first, done)
	}
	if exists(e["approved"].Path) {
		t.Fatal("the approved worktree is still there")
	}
	if !exists(filepath.Join(e["forged"].Path, "a.txt")) {
		t.Fatal("the worktree approved only in approvals.json was removed")
	}
	if refs := strings.Fields(captureRefs(t, a.project)); len(refs) != 1 || refs[0] != done.CaptureRef {
		t.Fatalf("capture refs %v, want only %s", refs, done.CaptureRef)
	}
	if _, err := RestoreCapture(a.ctx, RestoreOptions{Repo: a.project, Ref: done.CaptureRef}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(e["approved"].Path, "a.txt")); got != "uncommitted approved\n" {
		t.Fatalf("restored a.txt = %q", got)
	}

	lines, err := ReadJournal(a.state)
	if err != nil {
		t.Fatal(err)
	}
	var audited bool
	for _, l := range lines {
		if l.Key == e["approved"].Key && l.Outcome == OutcomeReclaimed {
			audited = l.ApprovedBy == "inbox:u1" && l.CommandID == "cmd-"+e["approved"].Key
		}
		if l.Key == e["forged"].Key && l.Outcome == OutcomeReclaimed {
			t.Fatalf("journal: the forged approval was acted on: %+v", l)
		}
	}
	if !audited {
		t.Fatal("the journal does not record who approved the removal")
	}
	results, err := ApprovalCommandResults(a.state)
	if err != nil || len(results) != 1 || results[0].Status != ApprovalReclaimed || results[0].ApprovedBy != "inbox:u1" {
		t.Fatalf("command results %+v, %v", results, err)
	}
	// The forged one is still only proposed, and reported as approved but
	// not acted on.
	rep := a.r.SweepMachine(a.ctx, a.opts(SweepOn))
	if f := entryFor(t, rep, e["forged"].Path); f.Outcome != OutcomeAwaiting || !strings.Contains(f.Detail, "did not come from the server") {
		t.Fatalf("forged approval: %+v, want awaiting, not acted on", f)
	}
}

// An approval only in approvals.json deletes nothing, on a scheduled pass or
// an approved-only one, and captures nothing.
func TestForgedApprovalsFileDeletesNothing(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "~80 git processes")
	a, e := newApprovalFixture(t, "wip")
	w := e["wip"]
	if err := func() error {
		unlock, err := approvalsLock(a.ctx, a.state)
		if err != nil {
			return err
		}
		defer unlock()
		return storeApprovalsLocked(a.state, []Approval{{Key: w.Key, Path: w.Path, Fingerprint: w.Fingerprint,
			Decision: DecisionApprove, DecidedAt: a.at, DecidedBy: "inbox:u1"}})
	}(); err != nil {
		t.Fatal(err)
	}
	opts := a.opts(SweepOn)
	for _, approvedOnly := range []bool{false, true} {
		opts.ApprovedOnly = approvedOnly
		rep := a.r.SweepMachine(a.ctx, opts)
		if got := entryFor(t, rep, w.Path); got.Outcome != OutcomeAwaiting {
			t.Fatalf("approved-only=%t: %+v, want awaiting", approvedOnly, got)
		}
	}
	if !exists(filepath.Join(w.Path, "a.txt")) {
		t.Fatal("a forged approval removed the worktree")
	}
	if refs := captureRefs(t, a.project); refs != "" {
		t.Fatalf("a forged approval captured: %s", refs)
	}
}

// Every check the dry-run made is made again before anything is removed,
// and any failure refuses, keeps the worktree as it was, and puts the
// proposal back in front of the person with the reason.
func TestApprovalCommandRefuses(t *testing.T) {
	requireOpenat2(t)
	t.Parallel()
	cases := []struct {
		name   string
		before func(t *testing.T, a *approvalFixture, e SweepEntry)
		reason string
		kept   string // a.txt's content afterwards
	}{
		{
			name: "fingerprint_mismatch",
			before: func(t *testing.T, a *approvalFixture, e SweepEntry) {
				write(t, filepath.Join(e.Path, "a.txt"), "edited after it was proposed\n")
			},
			reason: RefusedChanged,
			kept:   "edited after it was proposed\n",
		},
		{
			name: "process_in_use",
			before: func(t *testing.T, a *approvalFixture, e SweepEntry) {
				a.r.ProcessUse = func(context.Context, []string) error { return errors.New("open by process 4242 (vim)") }
			},
			reason: string(ReasonInUse),
			kept:   "uncommitted wip\n",
		},
		{
			name: "missing_capture",
			before: func(t *testing.T, a *approvalFixture, e SweepEntry) {
				a.r.verifyHook = func(string) {
					for _, ref := range strings.Fields(captureRefs(t, a.project)) {
						run(t, a.project, "update-ref", "-d", ref)
					}
				}
			},
			reason: string(ReasonCaptureMissing),
			kept:   "uncommitted wip\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			heavyUnderShort(t, "~100 git processes")
			a, es := newApprovalFixture(t, "wip")
			e := es["wip"]
			tc.before(t, a, e)
			first, done := a.approve(t, a.commandFor(e))
			if first.Status != ApprovalAccepted || done.Status != ApprovalRefused || done.Reason != tc.reason {
				t.Fatalf("answer %+v, then %+v; want accepted, then refused (%s)", first, done, tc.reason)
			}
			if got := readFile(t, filepath.Join(e.Path, "a.txt")); got != tc.kept {
				t.Fatalf("a.txt = %q, want %q kept", got, tc.kept)
			}
			info, err := inspectLock(a.ctx, e.Path)
			if err != nil || !info.Registered {
				t.Fatalf("after the refusal: %+v, %v; want registered at its path", info, err)
			}
			set, err := PendingProposals(a.state)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range set.Proposals {
				if p.Key == e.Key && p.Fingerprint == e.Fingerprint && (p.Decision != "" || !strings.Contains(p.Detail, "not carried out ("+tc.reason+")")) {
					t.Fatalf("proposal after the refusal: %+v, want undecided with the reason", p)
				}
			}
		})
	}
}

// What the command can tell without a walk it refuses at once, removing
// nothing: a state that is not the one proposed, a path that is not the
// proposal's, a request that names no approver, and a machine whose reclaim
// is not on (the approval is recorded there, and nothing is removed).
func TestPrepareApprovalCommandRefusesAtOnce(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "~60 git processes")
	a, es := newApprovalFixture(t, "wip")
	e := es["wip"]
	now := a.at
	for i, tc := range []struct {
		mut    func(*ApprovalCommand)
		mode   SweepMode
		reason string
	}{
		{func(c *ApprovalCommand) { c.Fingerprint = "fp2-stale" }, SweepOn, RefusedChanged},
		{func(c *ApprovalCommand) { c.Path = a.project }, SweepOn, RefusedPath},
		{func(c *ApprovalCommand) { c.Key = "p-nope" }, SweepOn, RefusedUnknown},
		{func(c *ApprovalCommand) { c.ApprovedBy = " " }, SweepOn, RefusedInvalid},
		{func(*ApprovalCommand) {}, SweepDryRun, RefusedModeOff},
	} {
		// Each case is its own Inbox decision, issued after the one before.
		cmd := a.commandAt(e, fmt.Sprintf("cmd-%d", i), time.Duration(i)*time.Minute-time.Hour)
		tc.mut(&cmd)
		res, err := PrepareApprovalCommand(a.ctx, a.state, tc.mode, cmd, now)
		if err != nil || res.Status != ApprovalRefused || res.Reason != tc.reason {
			t.Fatalf("%+v in %s: %+v, %v; want refused (%s)", cmd, tc.mode, res, err, tc.reason)
		}
	}
	if !exists(filepath.Join(e.Path, "a.txt")) || captureRefs(t, a.project) != "" {
		t.Fatal("a refused command removed or captured something")
	}
}

// Sending the same approval again does nothing again: while its removal
// runs, and after it, the command answers what it answered before.
func TestApprovalCommandReplayIsIdempotent(t *testing.T) {
	requireOpenat2(t)
	t.Parallel()
	heavyUnderShort(t, "~90 git processes")
	a, es := newApprovalFixture(t, "wip")
	cmd := a.commandFor(es["wip"])
	first, err := PrepareApprovalCommand(a.ctx, a.state, SweepOn, cmd, a.at)
	if err != nil || first.Status != ApprovalAccepted {
		t.Fatalf("%+v, %v", first, err)
	}
	inflight, err := PrepareApprovalCommand(a.ctx, a.state, SweepOn, cmd, a.at)
	if err != nil || inflight.Status != ApprovalAccepted || !inflight.Replayed {
		t.Fatalf("a replay while it runs: %+v, %v; want the accepted answer, replayed", inflight, err)
	}
	done := a.r.RunApprovalCommand(a.ctx, a.opts(SweepOn), cmd)
	if done.Status != ApprovalReclaimed {
		t.Fatalf("%+v, want reclaimed", done)
	}
	refs := captureRefs(t, a.project)
	again, err := PrepareApprovalCommand(a.ctx, a.state, SweepOn, cmd, a.at)
	if err != nil || again.Status != ApprovalReclaimed || !again.Replayed || again.CaptureRef != done.CaptureRef {
		t.Fatalf("a replay after it: %+v, %v; want the reclaimed answer, replayed", again, err)
	}
	if got := captureRefs(t, a.project); got != refs {
		t.Fatalf("a replay captured again: %q, was %q", got, refs)
	}
}

// The command authorizes the state the person approved, not the key: an
// agent that edits the worktree after the command arrived and writes an
// approval of the new state into approvals.json gets nothing removed.
func TestApprovalCommandAuthorizesTheStateNotTheKey(t *testing.T) {
	t.Parallel()
	heavyUnderShort(t, "~90 git processes")
	a, es := newApprovalFixture(t, "wip")
	e := es["wip"]
	cmd := a.commandFor(e)
	first, err := PrepareApprovalCommand(a.ctx, a.state, SweepOn, cmd, a.at)
	if err != nil || first.Status != ApprovalAccepted {
		t.Fatalf("%+v, %v", first, err)
	}
	write(t, filepath.Join(e.Path, "a.txt"), "edited, then approved by hand\n")
	fp, err := fingerprint(a.ctx, e.Path, e.Path, scanCheckout(a.ctx, e.Path).Newest)
	if err != nil {
		t.Fatal(err)
	}
	func() {
		unlock, err := approvalsLock(a.ctx, a.state)
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		if err := storeApprovalsLocked(a.state, []Approval{{Key: e.Key, Path: e.Path, Fingerprint: fp,
			Decision: DecisionApprove, DecidedAt: a.at, DecidedBy: "inbox:u1"}}); err != nil {
			t.Fatal(err)
		}
	}()
	done := a.r.RunApprovalCommand(a.ctx, a.opts(SweepOn), cmd)
	if done.Status != ApprovalRefused || done.Reason != RefusedChanged {
		t.Fatalf("%+v, want refused (changed)", done)
	}
	if got := readFile(t, filepath.Join(e.Path, "a.txt")); got != "edited, then approved by hand\n" {
		t.Fatalf("a.txt = %q", got)
	}
	if refs := captureRefs(t, a.project); refs != "" {
		t.Fatalf("captured: %s", refs)
	}
}

// Three proposals: one approved and removed, one whose approval is refused
// while it is carried out, one nobody decided. The command's passes amend the
// last report with exactly the approved worktrees: the removed one as
// reclaimed, the refused one as the same proposal, undecided again with why;
// the third is unchanged in the report and in what the Inbox lists.
func TestApprovalCommandAmendsOnlyItsOwnProposals(t *testing.T) {
	requireOpenat2(t)
	t.Parallel()
	heavyUnderShort(t, "~150 git processes")
	a, e := newApprovalFixture(t, "removed", "refused", "untouched")
	before, err := ReadSweepReport(a.state)
	if err != nil {
		t.Fatal(err)
	}
	entryByKey := func(rep SweepReport, key string) SweepEntry {
		t.Helper()
		for _, x := range rep.Entries {
			if x.Key == key {
				return x
			}
		}
		t.Fatalf("no entry %s in the report", key)
		return SweepEntry{}
	}
	proposalByKey := func(key string) (Proposal, bool) {
		t.Helper()
		set, err := PendingProposals(a.state)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range set.Proposals {
			if p.Key == key {
				return p, true
			}
		}
		return Proposal{}, false
	}
	untouchedBefore, _ := proposalByKey(e["untouched"].Key)

	if _, done := a.approve(t, a.commandFor(e["removed"])); done.Status != ApprovalReclaimed {
		t.Fatalf("approved: %+v, want reclaimed", done)
	}
	refusedPath := e["refused"].Path
	a.r.ProcessUse = func(_ context.Context, paths []string) error {
		for _, p := range paths {
			if strings.Contains(p, filepath.Base(refusedPath)) {
				return errors.New("open by process 4242 (vim)")
			}
		}
		return nil
	}
	if _, done := a.approve(t, a.commandFor(e["refused"])); done.Status != ApprovalRefused || done.Reason != string(ReasonInUse) {
		t.Fatalf("refused: %+v, want refused (in_use)", done)
	}

	after, err := ReadSweepReport(a.state)
	if err != nil {
		t.Fatal(err)
	}
	if got := entryByKey(after, e["removed"].Key); got.Outcome != OutcomeReclaimed || got.CaptureRef == "" {
		t.Fatalf("report: removed entry %+v, want reclaimed with its capture", got)
	}
	got := entryByKey(after, e["refused"].Key)
	if got.Class != ClassNeedsApproval || got.Outcome != OutcomeAwaiting || got.Fingerprint != e["refused"].Fingerprint ||
		!strings.Contains(got.Detail, "not carried out (in_use)") || !strings.Contains(got.Detail, "process 4242") {
		t.Fatalf("report: refused entry %+v, want the same proposal, awaiting, with why", got)
	}
	if b, a2 := entryByKey(before, e["untouched"].Key), entryByKey(after, e["untouched"].Key); b != a2 {
		t.Fatalf("report: the untouched entry changed:\nbefore %+v\nafter  %+v", b, a2)
	}
	if len(after.Entries) != len(before.Entries) {
		t.Fatalf("report has %d entries, had %d", len(after.Entries), len(before.Entries))
	}

	if _, ok := proposalByKey(e["removed"].Key); ok {
		t.Fatal("the Inbox still lists the removed worktree")
	}
	p, ok := proposalByKey(e["refused"].Key)
	if !ok || p.Decision != "" || p.Fingerprint != e["refused"].Fingerprint || !strings.Contains(p.Detail, "not carried out (in_use)") {
		t.Fatalf("Inbox: refused proposal %+v (listed %t), want undecided with why", p, ok)
	}
	if strings.Count(p.Detail, "not carried out") != 1 {
		t.Fatalf("the reason is given more than once: %q", p.Detail)
	}
	if u, ok := proposalByKey(e["untouched"].Key); !ok || u.Decision != untouchedBefore.Decision || u.Detail != untouchedBefore.Detail || u.Fingerprint != untouchedBefore.Fingerprint {
		t.Fatalf("Inbox: untouched proposal %+v, was %+v", u, untouchedBefore)
	}
	if !exists(filepath.Join(refusedPath, "a.txt")) || !exists(filepath.Join(e["untouched"].Path, "a.txt")) {
		t.Fatal("a worktree that was not removed lost its files")
	}
}

// A command acts at most once. Refused while it was carried out, it is
// answered with that refusal however often it is delivered again, even once
// the cause has gone; the authority it carried is spent. A new Inbox decision,
// a new command issued after it, is what removes the worktree.
func TestApprovalCommandRefusalIsFinalForItsCommand(t *testing.T) {
	requireOpenat2(t)
	t.Parallel()
	heavyUnderShort(t, "~110 git processes")
	a, es := newApprovalFixture(t, "wip")
	e := es["wip"]
	a.r.ProcessUse = func(context.Context, []string) error { return errors.New("open by process 4242 (vim)") }
	first := a.commandFor(e)
	if _, done := a.approve(t, first); done.Status != ApprovalRefused || done.Reason != string(ReasonInUse) {
		t.Fatalf("%+v, want refused (in_use)", done)
	}
	// The refused pass captured before it found the process (a capture is
	// kept, never removed); a replay must add nothing to it.
	refs := captureRefs(t, a.project)
	a.r.ProcessUse = func(context.Context, []string) error { return nil } // the cause clears
	for range 2 {
		again, err := PrepareApprovalCommand(a.ctx, a.state, SweepOn, first, a.at)
		if err != nil || !again.Replayed || again.Status != ApprovalRefused || again.Reason != string(ReasonInUse) {
			t.Fatalf("the refused command again: %+v, %v; want its refusal, replayed, and no removal started", again, err)
		}
	}
	if !exists(filepath.Join(e.Path, "a.txt")) || captureRefs(t, a.project) != refs {
		t.Fatal("a replayed refused command removed or captured the worktree")
	}

	fresh := a.commandAt(e, "cmd-fresh", -time.Minute)
	accepted, done := a.approve(t, fresh)
	if accepted.Status != ApprovalAccepted || accepted.Replayed || done.Status != ApprovalReclaimed {
		t.Fatalf("a new decision: %+v, then %+v; want accepted, then reclaimed", accepted, done)
	}
	if exists(e.Path) {
		t.Fatal("the newly approved worktree is still there")
	}
}

// An older decision delivered after a newer one never acts: not after the
// newer one was refused, and not while it is being carried out.
func TestApprovalCommandOlderThanTheNewestIsSuperseded(t *testing.T) {
	requireOpenat2(t)
	t.Parallel()
	heavyUnderShort(t, "~110 git processes")
	a, es := newApprovalFixture(t, "refused", "running")

	// The newer decision is refused; the older one arrives after the cause
	// cleared.
	r := es["refused"]
	older, newer := a.commandAt(r, "cmd-older", -2*time.Minute), a.commandAt(r, "cmd-newer", -time.Minute)
	a.r.ProcessUse = func(context.Context, []string) error { return errors.New("open by process 4242 (vim)") }
	if _, done := a.approve(t, newer); done.Status != ApprovalRefused {
		t.Fatalf("newer: %+v, want refused", done)
	}
	a.r.ProcessUse = func(context.Context, []string) error { return nil }
	late, err := PrepareApprovalCommand(a.ctx, a.state, SweepOn, older, a.at)
	if err != nil || late.Status != ApprovalRefused || late.Reason != RefusedSuperseded {
		t.Fatalf("older after a refused newer: %+v, %v; want refused (superseded)", late, err)
	}
	if again, _ := PrepareApprovalCommand(a.ctx, a.state, SweepOn, older, a.at); !again.Replayed || again.Reason != RefusedSuperseded {
		t.Fatalf("the older one again: %+v, want its refusal, replayed", again)
	}
	if !exists(filepath.Join(r.Path, "a.txt")) {
		t.Fatal("a superseded decision removed the worktree")
	}

	// The newer decision is accepted and not yet carried out; the older one
	// arrives meanwhile.
	w := es["running"]
	older, newer = a.commandAt(w, "cmd-older-2", -2*time.Minute), a.commandAt(w, "cmd-newer-2", -time.Minute)
	if got, err := PrepareApprovalCommand(a.ctx, a.state, SweepOn, newer, a.at); err != nil || got.Status != ApprovalAccepted {
		t.Fatalf("newer: %+v, %v; want accepted", got, err)
	}
	if late, err := PrepareApprovalCommand(a.ctx, a.state, SweepOn, older, a.at); err != nil || late.Status != ApprovalRefused || late.Reason != RefusedSuperseded {
		t.Fatalf("older while the newer runs: %+v, %v; want refused (superseded)", late, err)
	}
	// What the Inbox shows follows the newest decision, not the late one.
	set, err := PendingProposals(a.state)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range set.Proposals {
		if p.Key == w.Key && p.Decision != DecisionApprove {
			t.Fatalf("Inbox after a late older decision: %+v, want still approved (removing)", p)
		}
	}
	if done := a.r.RunApprovalCommand(a.ctx, a.opts(SweepOn), newer); done.Status != ApprovalReclaimed {
		t.Fatalf("newer carried out: %+v, want reclaimed", done)
	}
	if exists(w.Path) {
		t.Fatal("the newer decision's worktree is still there")
	}
	var mine []string
	for _, ref := range strings.Fields(captureRefs(t, a.project)) {
		if strings.Contains(ref, "/"+sanitizeRefComponent(w.Key)+"/") {
			mine = append(mine, ref)
		}
	}
	if len(mine) != 1 {
		t.Fatalf("capture refs of %s: %v, want exactly one (the newer decision's)", w.Key, mine)
	}
}
