// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/diskwatch"
	"github.com/reliant-labs/reliant/internal/idlereclaim"
	"github.com/reliant-labs/reliant/internal/worktreereclaim"
)

// The disk guard's refusal names what the clean-ups that own the checkouts
// and scratch directories did last (diskguard.Guard.SetStatus): the worktree
// sweep and the idle reclaim run on schedules of their own, and the guard's
// own pass trims only caches. Each line is read from the report the clean-up
// writes after every pass, so it is the same answer `reliant worktree reclaim
// report` and `reliant storage idle report` give.

// diskGuardCleanupStatus is the status for the refusal, or nil when neither
// clean-up has written a report on this machine.
func diskGuardCleanupStatus() []string {
	state, err := worktreereclaim.DefaultStateDir()
	if err != nil {
		return nil
	}
	now := time.Now()
	var out []string
	if rep, err := worktreereclaim.ReadSweepReport(state); err == nil && !rep.StartedAt.IsZero() {
		out = append(out, sweepStatus(rep, now))
	}
	if rep, err := idlereclaim.ReadReport(state); err == nil && !rep.StartedAt.IsZero() {
		out = append(out, idleStatus(rep, now))
	}
	return out
}

// sweepStatus is the worktree sweep's last pass in a line: what it reclaimed
// (or, in dry-run, would have), what it kept and the commonest reasons why,
// and what waits on a person.
func sweepStatus(rep worktreereclaim.SweepReport, now time.Time) string {
	t := rep.Totals
	var b strings.Builder
	fmt.Fprintf(&b, "the worktree sweep at %s", statusTime(rep.StartedAt, now))
	switch rep.Mode {
	case worktreereclaim.SweepOn:
		fmt.Fprintf(&b, " reclaimed %d of %d worktrees", t.Reclaimed, t.Seen)
		if t.ReclaimedBytes > 0 {
			fmt.Fprintf(&b, " (%s)", diskwatch.FormatBytes(uint64(t.ReclaimedBytes)))
		}
	default:
		fmt.Fprintf(&b, " (mode %s, which removes nothing; RELIANT_WORKTREE_RECLAIM=on does) would reclaim %d of %d worktrees", modeOr(string(rep.Mode)), t.AutoSafe+t.AutoCapture, t.Seen)
	}
	if t.Held > 0 {
		fmt.Fprintf(&b, ", kept %d", t.Held)
		if reasons := topReasons(t.HeldByReason, 3); reasons != "" {
			fmt.Fprintf(&b, " (%s)", reasons)
		}
		if t.HeldBytes > 0 {
			fmt.Fprintf(&b, " holding about %s", diskwatch.FormatBytes(uint64(t.HeldBytes)))
		}
	}
	if t.NeedsApproval > 0 {
		fmt.Fprintf(&b, ", %d wait for a person's approval", t.NeedsApproval)
	}
	if t.Deferred > 0 {
		fmt.Fprintf(&b, ", %d deferred to the next pass", t.Deferred)
	}
	b.WriteString(" (`reliant worktree reclaim report` lists each)")
	return b.String()
}

// idleStatus is the idle reclaim's last pass in a line.
func idleStatus(rep idlereclaim.Report, now time.Time) string {
	t := rep.Totals
	var held int
	for _, e := range append(append([]idlereclaim.Entry(nil), rep.Scratch...), rep.Worktrees...) {
		if e.Action == idlereclaim.ActionHeld {
			held++
		}
	}
	verb := "removed"
	if rep.DryRun {
		verb = "would remove (dry-run)"
	}
	s := fmt.Sprintf("the idle clean-up at %s %s %d and stripped %d of %d scratch directories and stripped node_modules from %d idle worktrees, %s in all",
		statusTime(rep.StartedAt, now), verb, t.ScratchRemoved, t.ScratchStripped, t.ScratchDirs, t.WorktreesStripped,
		idlereclaim.HumanBytes(t.ScratchBytes+t.WorktreeBytes))
	if held > 0 {
		s += fmt.Sprintf(", and held %d it found idle", held)
	}
	return s + " (`reliant storage idle report` says why)"
}

// topReasons is "recently_active 18, archive_protocol 7", the n commonest
// reasons first (ties by name).
func topReasons(by map[worktreereclaim.HeldReason]int, n int) string {
	type kv struct {
		k string
		v int
	}
	var all []kv
	for k, v := range by {
		if v > 0 {
			all = append(all, kv{string(k), v})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].v != all[j].v {
			return all[i].v > all[j].v
		}
		return all[i].k < all[j].k
	})
	if len(all) > n {
		all = all[:n]
	}
	parts := make([]string, len(all))
	for i, e := range all {
		parts[i] = fmt.Sprintf("%s %d", e.k, e.v)
	}
	return strings.Join(parts, ", ")
}

// statusTime is the time of a pass, with its date when it was not today.
func statusTime(at, now time.Time) string {
	at = at.UTC()
	if now.UTC().Sub(at) >= 20*time.Hour {
		return at.Format("Jan 2 15:04 MST")
	}
	return at.Format("15:04 MST")
}

func modeOr(m string) string {
	if m == "" {
		return "unset"
	}
	return m
}
