// Copyright (c) 2026 Reliant Labs
package worktreereclaim

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The machine sweep reclaims every linked git worktree on this machine that
// nobody is using, whoever made it (design: worktree-reclaim-all; owner
// decisions 2026-11-08, question bccdb4da):
//
//   - Discovery is from git, not the database (sweep_discover.go): Reliant
//     workspaces whose chats are still open and checkouts agents made by hand
//     alike. Main checkouts are never candidates; full clones are reported,
//     never touched.
//   - Every deletion is non-destructive: the checkout is captured into a local
//     ref of its own repository first (capture.go), and the capture is
//     verified against the files immediately before they are deleted.
//   - Three classes. A checkout that is clean, has its HEAD on a remote and has
//     been idle CleanIdle (24h) is AUTO-SAFE and reclaimed without asking. One
//     whose only work is commits on no remote (or reflog-only tips) and
//     changes that are a tool's output (regenerable_changes.go: .forge/,
//     gen/, *_gen.go, an untracked node_modules or build output), idle
//     CaptureIdle (72h), is AUTO-CAPTURE: reclaimed without asking, through
//     the same capture and verification as an approved one, so `reliant
//     worktree restore` puts back every byte git saw (owner decision,
//     2026-11-28). One with any other uncommitted work (a hand edit) that has
//     been idle ApprovalIdle (about 5 days: no commit, no file change) NEEDS
//     APPROVAL: it is only ever proposed, and reclaimed only when a person's approval of
//     that exact state reaches the daemon as a command from the server
//     (worktree.reclaim_approve; SweepOptions.Authorized, approval_command.go).
//     An approval found only in approvals.json, a file any process running as
//     the user can write, is recorded and never acted on. A checkout with index entries
//     marked skip-worktree or assume-unchanged is held, never proposed: git
//     cannot see the edits those flags hide, so no capture could keep them.
//     Everything else is held, with a reason.
//   - A Reliant workspace's checkout is restored automatically, capture
//     included, the next time its chat runs a tool (worktree.ensure).
//
// Never touched: main checkouts, bare repositories, a worktree in a scratch
// directory with a .keep file (scratch.go), a worktree locked by anything but
// Reliant, one Reliant's archive protocol owns, one with a
// nested repository, one holding ignored files that are not rebuildable
// output, one a process or daemon work is using, and the daemon's own.
//
// Mode off does nothing; dry-run reports what it would reclaim, and the
// bytes, and captures and deletes nothing (a capture-only dry-run captures
// and verifies what it would reclaim, and still deletes nothing); on
// reclaims.

// SweepMode is worktree_reclaim.mode (RELIANT_WORKTREE_RECLAIM).
type SweepMode string

const (
	SweepOff    SweepMode = "off"
	SweepDryRun SweepMode = "dry-run"
	SweepOn     SweepMode = "on"
)

// ParseSweepMode reads a mode; ok is false for anything but off, dry-run or
// on (case and surrounding space ignored; "dryrun" and "dry_run" accepted).
func ParseSweepMode(s string) (SweepMode, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "off":
		return SweepOff, true
	case "dry-run", "dryrun", "dry_run":
		return SweepDryRun, true
	case "on":
		return SweepOn, true
	}
	return "", false
}

const (
	// DefaultCleanIdle is how long an auto-safe checkout must have been
	// untouched (no commit, no file change, build output included).
	DefaultCleanIdle = 24 * time.Hour
	// DefaultApprovalIdle is how long a checkout with work only it holds must
	// have been untouched before it is proposed for approval.
	DefaultApprovalIdle = 5 * 24 * time.Hour
	// DefaultCaptureIdle is how long an auto-capture checkout (unpushed
	// commits, or changes that are only a tool's output) must have been
	// untouched before it is captured and reclaimed without asking.
	DefaultCaptureIdle = 72 * time.Hour
	// DefaultSweepBudget bounds one pass; what it does not reach is deferred
	// to the next.
	DefaultSweepBudget = 30 * time.Minute
)

// SweepOptions configures one pass.
type SweepOptions struct {
	Mode SweepMode
	// Roots are walked for repositories; nil means DefaultSweepRoots.
	Roots []SweepRoot
	// Anchors are repositories (main checkouts or git dirs) known otherwise.
	Anchors      []string
	CleanIdle    time.Duration
	ApprovalIdle time.Duration
	// CaptureIdle is how long an auto-capture checkout must be idle; zero
	// means DefaultCaptureIdle, and a negative value turns the class off
	// (such a checkout needs approval, as before 2026-11-28).
	CaptureIdle time.Duration
	Capture     CaptureLimits
	Budget      time.Duration
	// StateDir holds the report, journal and approvals; "" means
	// DefaultStateDir.
	StateDir string
	Trigger  string
	// Pressure orders candidates largest first instead of oldest first.
	Pressure bool
	// ApprovedOnly evaluates only the worktrees with a pending approval:
	// the daemon's prompt response to a decision, between scheduled passes.
	ApprovedOnly bool
	// Authorized are the approvals this pass may act on: each one a person
	// made in the Inbox and the server delivered to the daemon as an
	// authenticated command (RunApprovalCommand). A pass with any evaluates
	// only their worktrees. An approval in approvals.json that is not here
	// is never acted on: that file is one any process running as the user
	// can write, an agent's shell included, so it is reported (awaiting,
	// "approved, not delivered by the server") and nothing is deleted.
	Authorized []AuthorizedApproval
	// Version is the daemon's, recorded in captures and the journal.
	Version string
	// CaptureOnly, in dry-run, captures each worktree the pass would reclaim
	// (auto-safe) into its refs/reliant/reclaimed/ ref and verifies the
	// capture against the files, as a reclaim does before it deletes
	// anything, and deletes nothing (captureOnlyEntry). It is how a person
	// tries a restore: `reliant worktree reclaim scan --capture`.
	CaptureOnly bool
}

func (o SweepOptions) withDefaults() SweepOptions {
	if o.Roots == nil {
		o.Roots = DefaultSweepRoots()
	}
	if o.CleanIdle <= 0 {
		o.CleanIdle = DefaultCleanIdle
	}
	if o.ApprovalIdle <= 0 {
		o.ApprovalIdle = DefaultApprovalIdle
	}
	if o.ApprovalIdle < o.CleanIdle {
		o.ApprovalIdle = o.CleanIdle
	}
	if o.CaptureIdle == 0 {
		o.CaptureIdle = DefaultCaptureIdle
	}
	if o.CaptureIdle > 0 && o.CaptureIdle < o.CleanIdle {
		o.CaptureIdle = o.CleanIdle
	}
	if o.Budget <= 0 {
		o.Budget = DefaultSweepBudget
	}
	o.Capture = o.Capture.withDefaults()
	if len(o.Authorized) > 0 {
		// A command's pass looks only at what it authorizes, and amends the
		// last report rather than replacing it.
		o.ApprovedOnly = true
	}
	return o
}

// SweepClass is what a worktree is, for the sweep.
type SweepClass string

const (
	// ClassAutoSafe: clean, HEAD on a remote, idle CleanIdle. Reclaimed in
	// mode on without asking, after capture.
	ClassAutoSafe SweepClass = "auto_safe"
	// ClassAutoCapture: its work is commits on no remote, reflog-only tips
	// or uncommitted changes, all of which its capture keeps (tracked and
	// untracked files, the index, orphan history). Changes that are only a
	// tool's output (regenerableChange) wait CaptureIdle; any other change
	// (a hand edit) waits the longer of CaptureIdle and ApprovalIdle.
	// Reclaimed in mode on without asking (owner, 2026-12-10: a worktree
	// whose work is fully archived is safe to remove; reclaim never waits on
	// a person), through the capture and fingerprint verification of an
	// approved reclaim; Reason says what the capture keeps (dirty, unpushed
	// or unreachable_history). A state a person declined is never reclaimed.
	ClassAutoCapture SweepClass = "auto_capture"
	// ClassNeedsApproval: holds work only it has, idle ApprovalIdle. Never
	// reclaimed without a person's approval of this exact state. Only a pass
	// whose auto-capture class is off (CaptureIdle negative,
	// RELIANT_WORKTREE_RECLAIM_CAPTURE_IDLE=off) proposes any.
	ClassNeedsApproval SweepClass = "needs_approval"
	// ClassHeld: not a candidate; Reason says why.
	ClassHeld SweepClass = "held"
)

// SweepOutcome is what a pass did with one worktree.
type SweepOutcome string

const (
	OutcomeWouldReclaim  SweepOutcome = "would_reclaim"
	OutcomeReclaimed     SweepOutcome = "reclaimed"
	OutcomeAwaiting      SweepOutcome = "awaiting_approval"
	OutcomeDeclined      SweepOutcome = "declined"
	OutcomeSweepHeld     SweepOutcome = "held"
	OutcomeSweepDeferred SweepOutcome = "deferred"
	// OutcomeMovedBack: an interrupted reclaim's checkout was put back at its
	// path.
	OutcomeMovedBack  SweepOutcome = "moved_back"
	OutcomeSweepError SweepOutcome = "error"
)

// Held reasons the machine sweep adds.
const (
	// ReasonLocked: `git worktree lock`ed by something other than Reliant.
	// Git's explicit keep contract; never reclaimed.
	ReasonLocked HeldReason = "locked"
	// ReasonArchiveProtocol: an archived Reliant workspace, which the
	// server's archive protocol removes; the sweep leaves it to that.
	ReasonArchiveProtocol HeldReason = "archive_protocol"
	// ReasonGitOperation: a merge, rebase, cherry-pick, revert or bisect is
	// in progress; that state is not something a capture records.
	ReasonGitOperation HeldReason = "git_operation_in_progress"
	// ReasonSpecialFile: a socket, FIFO or device in the checkout.
	ReasonSpecialFile HeldReason = "special_file"
	// ReasonCaptureMissing: the capture a reclaim made is gone (or no longer
	// the commit it made) before the files were deleted, so nothing was.
	ReasonCaptureMissing HeldReason = "capture_missing"
	// ReasonKeepFile: its scratch directory has a KeepFile at its top.
	ReasonKeepFile HeldReason = "keep_file"
)

// SweepEntry is one worktree in a report.
type SweepEntry struct {
	Key       string `json:"key"`
	Path      string `json:"path"`
	CommonDir string `json:"common_dir"`
	// Repo is the repository's main checkout ("" for a bare repository).
	Repo   string `json:"repo,omitempty"`
	Branch string `json:"branch,omitempty"`
	Head   string `json:"head,omitempty"`
	// Base is the branch its work counts as landed in: the remote's default
	// branch (origin/HEAD), "" when the repository names none.
	Base string `json:"base,omitempty"`
	// Owner is "reliant" for a Reliant workspace's checkout, "unregistered"
	// for any other.
	Owner        string       `json:"owner"`
	RowID        string       `json:"row_id,omitempty"`
	Lock         string       `json:"lock,omitempty"`
	Class        SweepClass   `json:"class"`
	Outcome      SweepOutcome `json:"outcome"`
	Reason       HeldReason   `json:"reason,omitempty"`
	Detail       string       `json:"detail,omitempty"`
	LastActivity time.Time    `json:"last_activity,omitempty"`
	IdleSeconds  int64        `json:"idle_seconds,omitempty"`
	Bytes        int64        `json:"bytes,omitempty"`
	// Fingerprint binds an approval to this exact state (needs approval).
	Fingerprint string `json:"fingerprint,omitempty"`
	// ProposedAt is when this exact state (Fingerprint) was first proposed;
	// carried from pass to pass while it stays the same.
	ProposedAt time.Time `json:"proposed_at,omitempty"`
	// Work summarizes what only this worktree holds (needs approval): the
	// changed files and the commits on no remote.
	Work          string `json:"work,omitempty"`
	UnpushedCount int    `json:"unpushed_commits,omitempty"`
	CaptureRef    string `json:"capture_ref,omitempty"`
	FreedBytes    int64  `json:"freed_bytes,omitempty"`
}

// SweepTotals sums a report.
type SweepTotals struct {
	Seen               int   `json:"seen"`
	AutoSafe           int   `json:"auto_safe"`
	AutoSafeBytes      int64 `json:"auto_safe_bytes"`
	AutoCapture        int   `json:"auto_capture"`
	AutoCaptureBytes   int64 `json:"auto_capture_bytes"`
	NeedsApproval      int   `json:"needs_approval"`
	NeedsApprovalBytes int64 `json:"needs_approval_bytes"`
	Held               int   `json:"held"`
	Deferred           int   `json:"deferred"`
	Reclaimed          int   `json:"reclaimed"`
	ReclaimedBytes     int64 `json:"reclaimed_bytes"`
	Errors             int   `json:"errors"`
	// HeldByReason counts the holds.
	HeldByReason map[HeldReason]int `json:"held_by_reason,omitempty"`
	// HeldBytes is the size of the files the held worktrees keep (DirSize), for
	// those the pass measured; HeldUnmeasured counts the rest, held by a check that never
	// reads their files (recently active, most of all).
	HeldBytes         int64                `json:"held_bytes"`
	HeldBytesByReason map[HeldReason]int64 `json:"held_bytes_by_reason,omitempty"`
	HeldUnmeasured    int                  `json:"held_unmeasured"`
}

// SweepClone is a main checkout found under a root: reported, never managed.
type SweepClone struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes,omitempty"`
}

// SweepReport is one pass.
type SweepReport struct {
	Version      int       `json:"version"`
	Mode         SweepMode `json:"mode"`
	Trigger      string    `json:"trigger,omitempty"`
	ApprovedOnly bool      `json:"approved_only,omitempty"`
	// CaptureOnly: a dry-run that captured what it would reclaim
	// (SweepOptions.CaptureOnly); entries it captured name their CaptureRef.
	CaptureOnly   bool         `json:"capture_only,omitempty"`
	StartedAt     time.Time    `json:"started_at"`
	FinishedAt    time.Time    `json:"finished_at"`
	DaemonVersion string       `json:"daemon_version,omitempty"`
	Anchors       []string     `json:"anchors"`
	Totals        SweepTotals  `json:"totals"`
	Entries       []SweepEntry `json:"entries"`
	Clones        []SweepClone `json:"clones,omitempty"`
	// Blockers are the processes of this user that held reclaim because they
	// cannot be inspected (undumpable), one per process. Each holds every
	// worktree it meets until it ends; ending it is a person's call.
	Blockers []ReclaimBlocker `json:"blockers,omitempty"`
}

// SweepMachine runs one pass over every linked worktree on the machine and
// returns its report, which it also writes to the state directory with one
// journal line per worktree. Mode off returns at once.
func (r *Reclaimer) SweepMachine(ctx context.Context, opts SweepOptions) SweepReport {
	opts = opts.withDefaults()
	rep := SweepReport{Version: 1, Mode: opts.Mode, Trigger: opts.Trigger, ApprovedOnly: opts.ApprovedOnly, StartedAt: r.now().UTC(), DaemonVersion: opts.Version,
		CaptureOnly: opts.CaptureOnly && opts.Mode == SweepDryRun}
	if opts.Mode != SweepDryRun && opts.Mode != SweepOn {
		return rep
	}
	dir, err := stateDirOr(opts.StateDir)
	if err != nil {
		return rep
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Budget)
	defer cancel()

	commons, mains := walkRoots(ctx, opts.Roots)
	commons = append(commons, DiscoverCommonDirs(r.Root)...)
	for _, a := range opts.Anchors {
		if c := repoCommonDir(ctx, a); c != "" {
			commons = append(commons, resolvePath(c))
		} else if fi, err := os.Stat(filepath.Join(a, "objects")); err == nil && fi.IsDir() {
			commons = append(commons, resolvePath(a))
		}
	}
	found, anchors := discoverWorktrees(ctx, dedupe(commons))
	rep.Anchors = anchors

	approvals := Approvals{}
	if a, err := readApprovals(dir); err == nil {
		approvals = a
	}
	approvedKeys := map[string]bool{}
	for _, d := range approvals.Approvals {
		if d.Decision == DecisionApprove {
			approvedKeys[d.Key] = true
		}
	}

	entries := make([]SweepEntry, 0, len(found))
	for _, d := range found {
		e := newEntry(d)
		if opts.ApprovedOnly && !approvedKeys[e.Key] {
			continue
		}
		if len(opts.Authorized) > 0 && !opts.authorizesKey(e.Key) {
			continue
		}
		entries = append(entries, e)
	}
	// Interrupted reclaims first: a checkout parked by a crash goes home
	// before anything else looks at its repository. In mode on, an
	// interrupted deletion is finished (finishDisposal), but only in the
	// first half of the pass's budget: the rest is the new candidates'.
	r.recoverInterrupted(ctx, entries, opts, dir, time.Now().Add(opts.Budget/2))
	// Cheapest-to-decide first is not the order that matters: what matters
	// is reaching the worktrees worth reclaiming before the budget ends.
	order := make([]int, len(entries))
	for i := range order {
		order[i] = i
	}
	activity := make([]time.Time, len(entries))
	for i := range entries {
		activity[i] = quickActivity(entries[i].Path)
	}
	sort.SliceStable(order, func(a, b int) bool { return activity[order[a]].Before(activity[order[b]]) })

	// The cheap checks (lock, quarantine, a git operation, the reflog) for
	// every worktree first: most of a busy machine's worktrees are held by
	// one of them in milliseconds, and a budget spent on the expensive ones
	// must never leave those unreported.
	var deep []int
	for _, i := range order {
		if entries[i].Outcome == "" && !r.precheck(ctx, &entries[i], opts) {
			deep = append(deep, i)
		}
	}
	// The verdicts of earlier passes, and the order that reaches every
	// worktree within two passes (sweep_verdicts.go). A pass acting on
	// approvals looks afresh at the few it was asked about.
	var verdicts *verdictCache
	if !opts.ApprovedOnly {
		verdicts = loadVerdicts(dir)
		orderDeep(deep, entries, activity, lastByKey(dir), verdicts, opts.Pressure)
	}
	consumed := map[string]bool{}
	var consumedMu sync.Mutex
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range sweepWorkerCount(opts.Pressure) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				e := &entries[i]
				if ctx.Err() != nil {
					e.Class, e.Outcome, e.Detail = ClassHeld, OutcomeSweepDeferred, DetailNotReached
					continue
				}
				r.evaluateDeepWith(ctx, e, opts, verdicts)
				if ctx.Err() != nil && e.Class == ClassHeld && e.Reason == ReasonUnverified {
					e.Outcome, e.Detail = OutcomeSweepDeferred, DetailTimedOut
					continue
				}
				done := map[string]bool{}
				r.decide(ctx, e, opts, approvals, dir, done)
				consumedMu.Lock()
				for k := range done {
					consumed[k] = true
				}
				consumedMu.Unlock()
			}
		}()
	}
	for _, i := range deep {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	verdicts.keepUnvisited(r.now())
	verdicts.save()
	if opts.Pressure {
		// Largest first under pressure, for the report's reader too.
		sort.SliceStable(entries, func(a, b int) bool { return entries[a].Bytes > entries[b].Bytes })
	}

	if !opts.ApprovedOnly {
		known := map[string]bool{}
		for _, e := range entries {
			if e.Repo != "" {
				known[e.Repo] = true
			}
		}
		for _, m := range mains {
			clone := SweepClone{Path: m}
			if !known[m] && ctx.Err() == nil {
				clone.Bytes = r.cachedSize(ctx, m)
			}
			rep.Clones = append(rep.Clones, clone)
		}
	}
	rep.Entries = entries
	rep.Totals = totals(entries)
	rep.Blockers = Blockers()
	rep.FinishedAt = r.now().UTC()

	// The report is rewritten under the approvals lock, which a decision or
	// note also holds from reading the report to storing itself: one checked
	// against an entry this pass replaces is checked again, against the new
	// entry, after it.
	if unlock, err := approvalsLock(context.WithoutCancel(ctx), dir); err == nil {
		carryProposedAt(dir, entries, rep.FinishedAt)
		if len(consumed) > 0 || !opts.ApprovedOnly {
			settleApprovalsLocked(dir, consumed, r.now())
		}
		amend := rep
		if len(opts.Authorized) > 0 {
			amend.Entries = authorizedAmendments(dir, rep.Entries, opts)
		}
		if b, err := json.MarshalIndent(rep, "", "  "); err == nil && (!opts.ApprovedOnly || len(amend.Entries) != 0) {
			if opts.ApprovedOnly {
				// An approved-only pass amends the last full report rather than
				// replacing it: what it did not look at is still true.
				b = r.mergeIntoLastReport(dir, amend)
			}
			_ = writeFileAtomic(filepath.Join(dir, reportFile), b)
		}
		unlock()
	}
	lines := make([]JournalLine, 0, len(entries))
	for _, e := range entries {
		line := JournalLine{At: rep.FinishedAt, Mode: string(opts.Mode), Trigger: opts.Trigger, SweepEntry: e, DaemonVersion: opts.Version}
		if a, ok := opts.authorized(e.Key, e.Fingerprint, e.Path); ok {
			line.ApprovedBy, line.CommandID = a.ApprovedBy, a.CommandID
		}
		lines = append(lines, line)
	}
	_ = appendJournal(dir, lines)
	return rep
}

// mergeIntoLastReport is the last full report with the entries of an
// approved-only pass replacing their earlier versions.
func (r *Reclaimer) mergeIntoLastReport(dir string, pass SweepReport) []byte {
	last, err := ReadSweepReport(dir)
	if err != nil {
		b, _ := json.MarshalIndent(pass, "", "  ")
		return b
	}
	byKey := map[string]SweepEntry{}
	for _, e := range pass.Entries {
		byKey[e.Key] = e
	}
	for i, e := range last.Entries {
		if n, ok := byKey[e.Key]; ok {
			last.Entries[i] = n
		}
	}
	last.Totals = totals(last.Entries)
	b, _ := json.MarshalIndent(last, "", "  ")
	return b
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	out := in[:0:0]
	for _, s := range in {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// newEntry classifies a discovered worktree's owner from its lock alone.
func newEntry(d discovered) SweepEntry {
	e := SweepEntry{Path: d.Path, CommonDir: d.CommonDir, Repo: d.Main, Branch: strings.TrimPrefix(d.Branch, "refs/heads/"), Head: d.Head, Owner: "unregistered"}
	if d.Locked {
		e.Lock = d.Reason
		if e.Lock == "" {
			e.Lock = "(no reason given)"
		}
	}
	if p, ok := parseLock(d.Reason); ok && d.Locked {
		e.Owner, e.RowID, e.Key = "reliant", p.ID, p.ID
	} else if k, ok := parseReclaimingLock(d.Reason); ok && d.Locked {
		e.Key = k.Key
		if !strings.HasPrefix(k.Key, "p-") {
			e.Owner, e.RowID = "reliant", k.Key
		}
	} else {
		e.Key = CaptureKey(d.Path)
	}
	return e
}

// quickActivity is a cheap ordering key: the checkout's and its admin HEAD's
// mtimes.
func quickActivity(path string) time.Time {
	var t time.Time
	for _, p := range []string{path, filepath.Join(adminDir(path), "HEAD")} {
		if fi, err := os.Stat(p); err == nil && fi.ModTime().After(t) {
			t = fi.ModTime()
		}
	}
	return t
}

func (e *SweepEntry) hold(reason HeldReason, detail string) {
	e.Class, e.Outcome, e.Reason, e.Detail = ClassHeld, OutcomeSweepHeld, reason, detail
}

// gitOperationFiles name a git operation in progress in a worktree's admin
// directory.
var gitOperationFiles = []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG", "rebase-merge", "rebase-apply"}

// sweepWorkers bounds how many worktrees a pass inspects at once: each is a
// dozen git processes and a walk of its files, and a pass shares the machine
// with the agents working on it.
const sweepWorkers = 4

// evaluate decides a worktree's class, cheapest checks first; it never
// writes anything. Anything it cannot establish holds the worktree.
func (r *Reclaimer) evaluate(ctx context.Context, e *SweepEntry, opts SweepOptions) {
	if !r.precheck(ctx, e, opts) {
		r.evaluateDeep(ctx, e, opts)
	}
}

// precheck runs the checks that cost no walk and at most a reflog read. It
// reports whether they settled the entry (always as held).
func (r *Reclaimer) precheck(ctx context.Context, e *SweepEntry, opts SweepOptions) bool {
	r.precheckInto(ctx, e, opts)
	return e.Outcome != ""
}

func (r *Reclaimer) precheckInto(ctx context.Context, e *SweepEntry, opts SweepOptions) {
	now := r.now()
	switch {
	case isReclaimingLock(e.Lock):
		e.hold(ReasonQuarantined, "an interrupted reclaim holds it; see the journal")
		return
	case e.Lock != "" && e.RowID == "":
		e.hold(ReasonLocked, fmt.Sprintf("locked by something other than Reliant (%q)", e.Lock))
		return
	case e.Lock != "":
		if p, _ := parseLock(e.Lock); p.Archived && archiveProtocolOwns(p.Fence, now) {
			e.hold(ReasonArchiveProtocol, "an archived Reliant workspace; its own clean-up removes it")
			return
		}
	}
	if inQuarantine(r.Root, e.Path) {
		e.hold(ReasonQuarantined, "parked by a clean-up")
		e.Bytes = r.cachedSize(ctx, e.Path)
		return
	}
	if why := r.scratchKeep(e.Path); why != "" {
		e.hold(ReasonKeepFile, why)
		return
	}
	if _, err := os.Lstat(e.Path); err != nil {
		e.hold(ReasonUnverified, "its directory cannot be read: "+err.Error())
		return
	}
	if !isLinkedWorktree(e.Path) {
		e.hold(ReasonUnmanaged, "not a linked worktree")
		return
	}
	if selfWithin(e.Path) {
		e.hold(ReasonInUse, "the daemon itself runs from here")
		return
	}
	admin := adminDir(e.Path)
	for _, f := range gitOperationFiles {
		if _, err := os.Lstat(filepath.Join(admin, f)); err == nil {
			e.hold(ReasonGitOperation, f+" is present")
			return
		}
	}
	// Commits and checkouts (the reflog), before any walk of the files.
	last, err := idleSince(ctx, e.Path, []string{e.Path})
	if err != nil {
		e.hold(ReasonUnverified, "could not read its reflog: "+err.Error())
		return
	}
	e.LastActivity = last
	if now.Sub(last) < r.cleanIdleFor(e.Path, opts) {
		e.hold(ReasonRecentlyActive, fmt.Sprintf("committed or checked out %s ago", now.Sub(last).Round(time.Minute)))
		return
	}
	if h := r.inUse(ctx, Worktree{ID: e.Key, Path: e.Path}, false); h != nil {
		e.hold(h.Reason, h.Detail)
	}
}

// ArchiveProtocolGrace is how long the machine sweep leaves an archived
// Reliant workspace to the server's archive protocol (worktreesweep), which
// retires it whole within hours when it can. Past it, the sweep judges each
// of its checkouts like any other: clean, pushed and idle is captured and
// reclaimed (worktree.ensure restores it if the row is revived), work only it
// holds is proposed for approval. Before, an archived checkout was left to the
// protocol for good, and a protocol hold that never cleared (used after its
// archive, a stopped retirement) kept it on disk forever: 197 of 1223
// checkouts on one machine, 2026-11-25.
const ArchiveProtocolGrace = 6 * time.Hour

// archiveProtocolOwns reports whether an archive fence is recent enough that
// the server's protocol still owns the workspace. A fence that carries no
// time is the protocol's for good: nothing says how long it has had it.
func archiveProtocolOwns(fence string, now time.Time) bool {
	at, ok := archiveTime(fence)
	return !ok || now.Sub(at) < ArchiveProtocolGrace
}

// evaluateDeep is evaluate after a precheck that settled nothing: the walk
// of the files, the ignored data, the capture envelope and the git verdict.
func (r *Reclaimer) evaluateDeep(ctx context.Context, e *SweepEntry, opts SweepOptions) {
	r.evaluateDeepWith(ctx, e, opts, nil)
}

// evaluateDeepWith is evaluateDeep reusing, and recording, the verdicts that
// keep a checkout (verdictCache). The walk and the idle check always run.
func (r *Reclaimer) evaluateDeepWith(ctx context.Context, e *SweepEntry, opts SweepOptions, cache *verdictCache) {
	now := r.now()
	last := e.LastActivity
	sc := scanCheckout(ctx, e.Path)
	switch {
	case sc.Truncated:
		e.hold(ReasonUnverified, "the checkout is too large to inspect completely")
		return
	case len(sc.Nested) > 0:
		e.hold(ReasonNestedRepo, relDetail(e.Path, sc.Nested[0], "a git repository of its own lives here"))
		return
	case sc.Special != "":
		e.hold(ReasonSpecialFile, relDetail(e.Path, sc.Special, "not a file, directory or symlink"))
		return
	}
	if sc.Newest.After(last) {
		last = sc.Newest
	}
	e.LastActivity = last
	idle := now.Sub(last)
	e.IdleSeconds = int64(idle / time.Second)
	if idle < r.cleanIdleFor(e.Path, opts) {
		e.hold(ReasonRecentlyActive, fmt.Sprintf("a file changed %s ago", idle.Round(time.Minute)))
		return
	}
	stamp := verdictStamp(ctx, e, sc.Newest)
	if c, ok := cache.get(e, stamp, now); ok {
		r.applyVerdict(ctx, e, opts, idle, c, sc.Newest, cache)
		return
	}
	v := r.judge(ctx, e, opts)
	v.Stamp, v.At = stamp, now
	r.applyVerdict(ctx, e, opts, idle, v, sc.Newest, cache)
}

// judge runs the checks of evaluateDeep that read the checkout's state
// (ignored data, the capture envelope, hidden index flags, git), and returns
// the verdict: Reason "" is clean and pushed.
func (r *Reclaimer) judge(ctx context.Context, e *SweepEntry, opts SweepOptions) cachedVerdict {
	if v := dataHold(ctx, e.Path, nil); !v.safe() {
		return cachedVerdict{Reason: v.Reason, Detail: v.Detail}
	}
	if _, _, err := untrackedEnvelope(ctx, e.Path, opts.Capture); err != nil {
		if strings.Contains(err.Error(), errCaptureEnvelope.Error()) {
			return cachedVerdict{Reason: ReasonTooLarge, Detail: err.Error()}
		}
		return cachedVerdict{Reason: ReasonUnverified, Detail: err.Error()}
	}
	// Edits behind skip-worktree or assume-unchanged are invisible to git
	// status and git add, so neither the fingerprint nor a capture could
	// hold them: such a checkout is held, whatever else it holds.
	if hidden := hiddenFlags(ctx, e.Path); hidden != "" {
		return cachedVerdict{Reason: ReasonDirty, Detail: hidden + "; never proposed, a capture cannot see edits behind these flags", Fingerprint: hiddenHold}
	}
	base := defaultBase(ctx, e.Path)
	probe := r.sweepProbe(opts)
	v := classifyCheckout(ctx, e.Path, base, nil, e.RowID, probe)
	cv := cachedVerdict{Reason: v.Reason, Detail: v.Detail, Base: base}
	if v.Reason == ReasonDirty {
		cv.AutoCapture, cv.Detail = r.regenerableOnly(ctx, e, base, probe, v.Detail)
	}
	return cv
}

// regenerableOnly judges a dirty checkout for ClassAutoCapture: every change
// is a tool's output (regenerableChange) or its files are a commit its HEAD
// was at (committedChanges), and its history is pushed, merged or only
// unpushed (what a capture keeps). It returns the verdict's detail, saying so
// when it is.
func (r *Reclaimer) regenerableOnly(ctx context.Context, e *SweepEntry, base string, probe mergeProbe, detail string) (bool, string) {
	changes, err := changedEntries(ctx, e.Path)
	if err != nil {
		return false, detail
	}
	var what string
	switch {
	case onlyRegenerableChanges(e.Path, changes):
		what = "only generated or rebuildable files differ from HEAD"
	case committedChanges(ctx, e.Path, changes):
		what = "its files are a commit its HEAD was at (the branch moved underneath it) and generated output"
	default:
		return false, detail
	}
	h := classifyHistory(ctx, e.Path, base, e.RowID, probe)
	switch h.Reason {
	case "":
		return true, what + ": " + detail
	case ReasonUnpushed, ReasonUnreachable:
		return true, what + " (" + detail + "), and " + h.Detail
	}
	return false, detail
}

// autoCapturable reports whether a verdict that keeps a checkout is captured
// and reclaimed after CaptureIdle alone: commits a capture keeps, or changes
// that are only a tool's output. Any other kept work is captured too, after
// captureIdle's longer wait.
func autoCapturable(v cachedVerdict) bool {
	switch v.Reason {
	case ReasonUnpushed, ReasonUnreachable:
		return true
	case ReasonDirty:
		return v.AutoCapture
	}
	return false
}

// captureIdle is how long a checkout v keeps must be idle before it is
// captured and reclaimed: CaptureIdle for work a capture keeps without
// judgement (autoCapturable), the longer of CaptureIdle and ApprovalIdle for
// a hand edit, which the capture keeps just as well but whose author may
// still come back to it.
func captureIdle(v cachedVerdict, opts SweepOptions) time.Duration {
	if autoCapturable(v) {
		return opts.CaptureIdle
	}
	return max(opts.CaptureIdle, opts.ApprovalIdle)
}

// hiddenHold marks a cached dirty verdict that came from hidden index flags:
// held, never proposed.
const hiddenHold = "hidden"

// applyVerdict sets e from a verdict, measuring what a proposal needs (its
// work, its fingerprint, its size) when the verdict is fresh, and records a
// fresh one that keeps the checkout in cache.
func (r *Reclaimer) applyVerdict(ctx context.Context, e *SweepEntry, opts SweepOptions, idle time.Duration, v cachedVerdict, newest time.Time, cache *verdictCache) {
	e.Base = v.Base
	switch v.Reason {
	case "":
		e.Class, e.Reason, e.Detail = ClassAutoSafe, "", "clean, HEAD on a remote, idle "+idle.Round(time.Hour).String()
		e.Bytes = r.cachedSize(ctx, e.Path)
		return
	case ReasonDirty, ReasonUnpushed, ReasonUnreachable:
		if v.Fingerprint == hiddenHold {
			e.hold(v.Reason, v.Detail)
			cache.put(e, v)
			return
		}
		capture := opts.CaptureIdle > 0
		wait := captureIdle(v, opts)
		switch {
		case capture && idle < wait:
			e.hold(ReasonRecentlyActive, fmt.Sprintf("%s; captured and reclaimed without asking once idle %s (idle %s)", v.Detail, wait.Round(time.Hour), idle.Round(time.Hour)))
			cache.put(e, v)
			return
		case !capture && idle < opts.ApprovalIdle:
			e.hold(ReasonRecentlyActive, fmt.Sprintf("%s; proposed for approval once idle %s (idle %s)", v.Detail, opts.ApprovalIdle.Round(time.Hour), idle.Round(time.Hour)))
			cache.put(e, v)
			return
		}
		if v.Fingerprint == "" {
			fp, err := fingerprint(ctx, e.Path, e.Path, newest)
			if err != nil {
				e.hold(ReasonUnverified, err.Error())
				return
			}
			v.Fingerprint = fp
			v.Work = workSummary(ctx, e.Path)
			v.UnpushedCount = unpushedCount(ctx, e.Path)
			v.Bytes = r.cachedSize(ctx, e.Path)
		}
		e.Class, e.Reason, e.Detail = ClassNeedsApproval, v.Reason, v.Detail
		if capture {
			e.Class = ClassAutoCapture
		}
		e.Work, e.UnpushedCount, e.Fingerprint, e.Bytes = v.Work, v.UnpushedCount, v.Fingerprint, v.Bytes
		cache.put(e, v)
	default:
		e.hold(v.Reason, v.Detail)
		if cacheable(v.Reason) && v.Bytes == 0 {
			v.Bytes = r.cachedSize(ctx, e.Path)
		}
		cache.put(e, v)
	}
}

// decide acts on an evaluated entry according to the mode and the
// approvals.
func (r *Reclaimer) decide(ctx context.Context, e *SweepEntry, opts SweepOptions, approvals Approvals, dir string, consumed map[string]bool) {
	switch e.Class {
	case ClassHeld:
		if e.Outcome == "" {
			e.Outcome = OutcomeSweepHeld
		}
		return
	case ClassAutoSafe:
		if opts.Mode != SweepOn {
			e.Outcome = OutcomeWouldReclaim
			if opts.CaptureOnly && opts.Mode == SweepDryRun {
				r.captureOnlyEntry(ctx, e, opts, dir)
			}
			return
		}
		r.reclaimEntry(ctx, e, opts, dir, "")
	case ClassAutoCapture:
		// A person who declined this exact state keeps it; nothing else is
		// asked. The fingerprint is the approval: reclaimEntry reclaims only
		// the state it was judged in, verified again on the parked copy.
		switch d, ok := approvals.find(e.Key, e.Fingerprint); {
		case ok && d.Decision == DecisionDecline:
			e.Outcome = OutcomeDeclined
		case opts.Mode != SweepOn:
			e.Outcome = OutcomeWouldReclaim
		default:
			r.reclaimEntry(ctx, e, opts, dir, e.Fingerprint)
		}
	case ClassNeedsApproval:
		d, ok := approvals.find(e.Key, e.Fingerprint)
		switch {
		case !ok:
			e.Outcome = OutcomeAwaiting
		case d.Decision == DecisionDecline:
			e.Outcome = OutcomeDeclined
		case !opts.authorizes(e.Key, e.Fingerprint, e.Path):
			e.Outcome, e.Detail = OutcomeAwaiting, "approved, but the approval did not come from the server (only an Inbox approval it delivers is acted on), so it is not reclaimed; "+e.Detail
		case opts.Mode != SweepOn:
			e.Outcome, e.Detail = OutcomeWouldReclaim, "approved; "+e.Detail
		default:
			r.reclaimEntry(ctx, e, opts, dir, e.Fingerprint)
		}
	}
	if e.Outcome == OutcomeReclaimed {
		consumed[e.Key] = true
	}
}

// sweepProbe is the merge probe for a pass. A dry-run never fetches: it is
// a report, and writes nothing to any repository.
func (r *Reclaimer) sweepProbe(opts SweepOptions) mergeProbe {
	p := r.probe()
	if opts.Mode != SweepOn {
		p.fetchBase = nil
	}
	return p
}

// defaultBase is the branch origin/HEAD names, without "origin/".
func defaultBase(ctx context.Context, checkout string) string {
	out, err := git(ctx, checkout, nil, "symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(out, "origin/")
}

// workSummary names what only this checkout holds, for the person asked to
// approve it: `git status --short` (at most 20 lines) and the commits on no
// remote (at most 10).
func workSummary(ctx context.Context, checkout string) string {
	var b strings.Builder
	if out, err := git(ctx, checkout, nil, "status", "--short", "--untracked-files=all"); err == nil && out != "" {
		lines := strings.Split(out, "\n")
		if len(lines) > 20 {
			lines = append(lines[:20], fmt.Sprintf("… and %d more", len(lines)-20))
		}
		b.WriteString(strings.Join(lines, "\n"))
	}
	if out, err := git(ctx, checkout, nil, "log", "--oneline", "-n", "10", "HEAD", "--not", "--remotes"); err == nil && out != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("commits on no remote:\n" + out)
	}
	return b.String()
}

func unpushedCount(ctx context.Context, checkout string) int {
	out, err := git(ctx, checkout, nil, "rev-list", "--count", "HEAD", "--not", "--remotes")
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(out)
	return n
}

// fingerprint binds an approval to one state of a checkout: its HEAD and
// branch, every index entry (mode, blob and stage of each path: the staged
// content itself), every path `git status` reports (untracked included) with
// a hash of what is on disk at it, the commits only it reaches, and the
// newest change to any file. A commit, a staging, an edit (even one to a file
// already dirty, keeping its status and every mtime) or a new file changes
// it. It writes nothing to the repository. origPath is the checkout's path
// for the person (it is computed again on the parked copy, under another
// path).
func fingerprint(ctx context.Context, checkout, origPath string, newest time.Time) (string, error) {
	head, err := git(ctx, checkout, nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", err
	}
	branch, _ := git(ctx, checkout, nil, "symbolic-ref", "-q", "HEAD")
	index, err := gitRaw(ctx, checkout, nil, "ls-files", "-s", "-z")
	if err != nil {
		return "", err
	}
	status, err := gitRaw(ctx, checkout, nil, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames")
	if err != nil {
		return "", err
	}
	contents, err := statusContents(checkout, status)
	if err != nil {
		return "", err
	}
	tips, err := orphanTips(ctx, checkout, "")
	if err != nil {
		return "", err
	}
	sort.Strings(tips)
	h := sha256.New()
	for _, part := range []string{resolvePath(origPath), head, branch, string(index), string(status), contents, strings.Join(tips, ","), strconv.FormatInt(newest.UnixNano(), 10)} {
		fmt.Fprintf(h, "%d:%s\n", len(part), part)
	}
	return "fp2-" + hex.EncodeToString(h.Sum(nil))[:32], nil
}

// statusContents hashes what is on disk at every path a `git status
// --porcelain=v1 -z --no-renames` output names: a file's bytes, a symlink's
// target, or that it is absent or a directory. One line per path, in status
// order.
func statusContents(checkout string, status []byte) (string, error) {
	var b strings.Builder
	for _, rec := range strings.Split(string(status), "\x00") {
		if len(rec) <= 3 {
			continue
		}
		rel := rec[3:]
		p := filepath.Join(checkout, filepath.FromSlash(rel))
		var sum string
		fi, err := os.Lstat(p)
		switch {
		case errors.Is(err, os.ErrNotExist):
			sum = "absent"
		case err != nil:
			return "", err
		case fi.Mode()&os.ModeSymlink != 0:
			t, err := os.Readlink(p)
			if err != nil {
				return "", err
			}
			sum = "link:" + t
		case fi.IsDir():
			sum = "dir"
		case fi.Mode().IsRegular():
			f, err := os.Open(p)
			if err != nil {
				return "", err
			}
			fh := sha256.New()
			_, err = io.Copy(fh, f)
			f.Close()
			if err != nil {
				return "", err
			}
			sum = fmt.Sprintf("file:%o:%x", fi.Mode().Perm(), fh.Sum(nil))
		default:
			sum = "special:" + fi.Mode().Type().String()
		}
		fmt.Fprintf(&b, "%d:%s %s\n", len(rel), rel, sum)
	}
	return b.String(), nil
}

func (r *Reclaimer) cachedSize(ctx context.Context, path string) int64 {
	var res Result
	r.measure(ctx, &res, path)
	return res.SizeBytes
}

func totals(entries []SweepEntry) SweepTotals {
	t := SweepTotals{Seen: len(entries), HeldByReason: map[HeldReason]int{}, HeldBytesByReason: map[HeldReason]int64{}}
	for _, e := range entries {
		switch e.Outcome {
		case OutcomeReclaimed:
			t.Reclaimed++
			t.ReclaimedBytes += e.FreedBytes
		case OutcomeSweepDeferred:
			t.Deferred++
		case OutcomeSweepError:
			t.Errors++
		}
		switch e.Class {
		case ClassAutoSafe:
			t.AutoSafe++
			t.AutoSafeBytes += e.Bytes
		case ClassAutoCapture:
			t.AutoCapture++
			t.AutoCaptureBytes += e.Bytes
		case ClassNeedsApproval:
			t.NeedsApproval++
			t.NeedsApprovalBytes += e.Bytes
		case ClassHeld:
			if e.Outcome != OutcomeSweepDeferred {
				t.Held++
				t.HeldByReason[e.Reason]++
				if e.Bytes > 0 {
					t.HeldBytes += e.Bytes
					t.HeldBytesByReason[e.Reason] += e.Bytes
				} else {
					t.HeldUnmeasured++
				}
			}
		}
	}
	return t
}
