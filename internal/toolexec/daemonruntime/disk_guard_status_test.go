// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/idlereclaim"
	"github.com/reliant-labs/reliant/internal/worktreereclaim"
)

func TestSweepStatus_SaysWhatTheSweepReclaimedAndWhyItKeptTheRest(t *testing.T) {
	now := time.Date(2026, 11, 28, 19, 30, 0, 0, time.UTC)
	rep := worktreereclaim.SweepReport{
		Mode: worktreereclaim.SweepOn, StartedAt: now.Add(-20 * time.Minute),
		Totals: worktreereclaim.SweepTotals{
			Seen: 727, Reclaimed: 3, ReclaimedBytes: 2 << 30, Held: 700, HeldBytes: 30 << 30, NeedsApproval: 24,
			HeldByReason: map[worktreereclaim.HeldReason]int{"recently_active": 400, "archive_protocol": 200, "data": 90, "locked": 10},
		},
	}
	got := sweepStatus(rep, now)
	want := "the worktree sweep at 19:10 UTC reclaimed 3 of 727 worktrees (2.1 GB), kept 700 (recently_active 400, archive_protocol 200, data 90) holding about 32 GB, 24 wait for a person's approval (`reliant worktree reclaim report` lists each)"
	if got != want {
		t.Errorf("sweepStatus =\n%s\nwant\n%s", got, want)
	}

	rep.Mode = worktreereclaim.SweepDryRun
	rep.Totals = worktreereclaim.SweepTotals{Seen: 10, AutoSafe: 2, AutoCapture: 1}
	rep.StartedAt = now.Add(-48 * time.Hour)
	got = sweepStatus(rep, now)
	for _, want := range []string{"at Nov 26 19:30 UTC", "mode dry-run, which removes nothing", "would reclaim 3 of 10 worktrees"} {
		if !strings.Contains(got, want) {
			t.Errorf("dry-run status %q is missing %q", got, want)
		}
	}
}

func TestIdleStatus_SaysWhatTheIdleReclaimRemovedAndHeld(t *testing.T) {
	now := time.Date(2026, 11, 28, 19, 30, 0, 0, time.UTC)
	rep := idlereclaim.Report{
		StartedAt: now.Add(-30 * time.Minute),
		Scratch:   []idlereclaim.Entry{{Action: idlereclaim.ActionHeld}, {Action: idlereclaim.ActionActive}},
		Worktrees: []idlereclaim.Entry{{Action: idlereclaim.ActionHeld}},
		Totals:    idlereclaim.Totals{ScratchDirs: 307, ScratchRemoved: 4, ScratchBytes: 512 << 20, WorktreesStripped: 2, WorktreeBytes: 512 << 20},
	}
	got := idleStatus(rep, now)
	want := "the idle clean-up at 19:00 UTC removed 4 and stripped 0 of 307 scratch directories and stripped node_modules from 2 idle worktrees, " +
		idlereclaim.HumanBytes(1<<30) + " in all, and held 2 it found idle (`reliant storage idle report` says why)"
	if got != want {
		t.Errorf("idleStatus =\n%s\nwant\n%s", got, want)
	}
	rep.DryRun = true
	if got := idleStatus(rep, now); !strings.Contains(got, "would remove (dry-run) 4") {
		t.Errorf("dry-run status %q does not say it removed nothing", got)
	}
}
