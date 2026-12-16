// Copyright (c) 2026 Reliant Labs
package worktreesweep

import (
	"context"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

const (
	// observesPerPass bounds the rows one pass asks one daemon to observe
	// for git recovery (CommandRecoveryObserve). Each observe is cheap for
	// the daemon but holds a gateway in-flight slot, and on 2026-12-13 one
	// pass sent ~600 of them to a machine with hundreds of worktrees in 30s.
	// Recovery needs a workspace idle for worktreereclaim.RecoveryIdleFloor
	// (a week), so reaching every row over a few passes costs it nothing.
	observesPerPass = 40
	// guardObservesPerPass is the bound while the daemon's disk guard is
	// acting: space is needed, so more rows are reached per pass, but the
	// guard also makes every row due at once, which is when an unbounded
	// pass would send the most.
	guardObservesPerPass = 4 * observesPerPass
	// observeTurnTTL is how long a row's last observe turn is remembered. A
	// row is due at least daily (lockRecheck, holdBackoffMax), so one not
	// seen for a week is gone.
	observeTurnTTL = 7 * 24 * time.Hour
)

// observeTurns remembers when each row on each daemon was last given an
// observe turn, so a pass gives its budget to the rows that waited longest.
// It is in memory: a new sweep leader starts empty and falls back to the
// pass's own order (sortForFairness), which is fair too, only less exact.
type observeTurns struct {
	mu   sync.Mutex
	last map[leaseKey]time.Time
	// perPass and guardPerPass are the budgets (observesPerPass,
	// guardObservesPerPass); tests shrink them.
	perPass, guardPerPass int
}

// plan gives this pass's observe turns for t's group: the limit rows of cands
// that waited longest, stamped as having had their turn now.
func (o *observeTurns) plan(now time.Time, daemonID string, cands []*core.ReclaimCandidate, limit int) map[string]bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.last == nil {
		o.last = map[leaseKey]time.Time{}
	}
	ranked := slices.Clone(cands)
	sort.SliceStable(ranked, func(i, j int) bool {
		return o.last[leaseKey{daemonID, ranked[i].Worktree.ID}].Before(o.last[leaseKey{daemonID, ranked[j].Worktree.ID}])
	})
	allowed := make(map[string]bool, min(limit, len(ranked)))
	for _, c := range ranked[:min(limit, len(ranked))] {
		allowed[c.Worktree.ID] = true
		o.last[leaseKey{daemonID, c.Worktree.ID}] = now
	}
	return allowed
}

// prune forgets turns older than before.
func (o *observeTurns) prune(before time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for k, at := range o.last {
		if at.Before(before) {
			delete(o.last, k)
		}
	}
}

// observeBudget is one pass's observe turns for one daemon. A nil budget
// allows every observe: a Settle of a single just-archived row is not
// bounded here (at most settleSlots run at once).
type observeBudget struct {
	limit   int
	guarded bool
	// planned is the rows the budget covers; recoverHeld stops before
	// observing any other (a main checkout, an archived row with no machine
	// on record), so those pass through as before.
	planned  map[string]bool
	allowed  map[string]bool
	observed map[string]bool
	deferred map[string]bool
}

// take reports whether the row may be observed now. A row refused is left to
// a later pass: nothing about it is recorded as failed, and its reconcile
// answer is applied as usual.
func (b *observeBudget) take(worktreeID string) bool {
	if b == nil || !b.planned[worktreeID] {
		return true
	}
	if b.allowed[worktreeID] {
		b.observed[worktreeID] = true
		return true
	}
	b.deferred[worktreeID] = true
	return false
}

// report logs, once per pass per daemon, the rows whose observe was deferred.
func (b *observeBudget) report(ctx context.Context, t target) {
	if b == nil || len(b.deferred) == 0 {
		return
	}
	logging.InfoContext(ctx, "[WorktreeSweep] deferred git recovery observes to a later pass",
		"userID", t.userID, "daemonID", t.daemonID, "deferred", len(b.deferred), "observed", len(b.observed),
		"budget", b.limit, "disk_guard", b.guarded)
}

// observesLive reports whether settleBatch asks every live row's daemon to
// observe it for git recovery.
func (s *Sweeper) observesLive() bool {
	return s.recovery != nil && s.recovery.enabled && s.auto != nil && s.auto.mode == AutoArchiveOn
}

// observeBudgetFor plans the observe turns of one daemon's group this pass.
// The candidates are the rows recoverHeld could send an observe for: live
// rows when live recovery is on, and owned archived rows (any of which may
// come back held for its work). A disk-guarded daemon gets the larger budget.
func (s *Sweeper) observeBudgetFor(t target, group []*core.ReclaimCandidate, keep bool) *observeBudget {
	if s.recovery == nil || !s.recovery.enabled || keep {
		return nil // recoverHeld sends nothing
	}
	var cands []*core.ReclaimCandidate
	planned := map[string]bool{}
	for _, c := range group {
		wt := c.Worktree
		if wt.IsMain || wt.DaemonID == nil || (wt.DeletedAt == nil && !s.observesLive()) {
			continue
		}
		cands = append(cands, c)
		planned[wt.ID] = true
	}
	guarded := false
	if m := s.guarded.Load(); m != nil {
		guarded = (*m)[t.daemonID]
	}
	limit := s.observes.perPass
	if guarded {
		limit = s.observes.guardPerPass
	}
	return &observeBudget{
		limit:    limit,
		guarded:  guarded,
		planned:  planned,
		allowed:  s.observes.plan(s.now(), t.daemonID, cands, limit),
		observed: map[string]bool{},
		deferred: map[string]bool{},
	}
}
