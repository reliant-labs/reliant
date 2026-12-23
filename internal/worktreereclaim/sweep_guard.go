// Copyright (c) 2026 Reliant Labs
package worktreereclaim

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

// reclaimGuard is the daemon's admission over the paths of one checkout being
// reclaimed, held (and renewed) from before it is parked until its files are
// gone.
type reclaimGuard struct {
	r        *Reclaimer
	key      string
	paths    []string
	lease    RecoveryLease
	acquired time.Time
	// pinned are the inspection's own descriptors in the parked copy: the
	// only ones a check, a renewal's included, does not count as use.
	pinned []*os.File
}

// guardReclaim takes the admission lease over paths for the reclaim of key.
func (r *Reclaimer) guardReclaim(ctx context.Context, key string, paths ...string) (*reclaimGuard, error) {
	lease, err := r.Acquire(ctx, paths)
	if err != nil || lease == nil {
		return nil, errors.New(admissionRefused("daemon work is running in it", err))
	}
	return &reclaimGuard{r: r, key: key, paths: paths, lease: lease, acquired: time.Now()}, nil
}

func (g *reclaimGuard) release() { g.lease.Release() }

// check is the full check: the lease is still held (renewed before it
// lapses), and no process uses the paths.
func (g *reclaimGuard) check(ctx context.Context) error {
	// The renewal inspects processes as every check does, so it carries the
	// exemption too. Without it the daemon met its own pinned descriptors at
	// the first renewal, and no deletion longer than leaseRenewAfter could
	// ever finish (2026-12-22: ten a pass stopped so, for days, "workspace
	// open by process <the daemon>").
	ctx = withInspectionFiles(ctx, g.pinned)
	renew := g.r.leaseRenewEvery
	if renew <= 0 {
		renew = leaseRenewAfter
	}
	if time.Since(g.acquired) > renew {
		g.lease.Release()
		next, err := g.r.Acquire(ctx, g.paths)
		if err != nil || next == nil {
			return errors.New(admissionRefused("daemon work started in it", err))
		}
		g.lease, g.acquired = next, time.Now()
	}
	if err := g.lease.Check(ctx); err != nil {
		return err
	}
	if err := g.r.ProcessUse(ctx, g.paths); err != nil {
		return err
	}
	for _, p := range g.paths {
		if h := g.r.inUse(ctx, Worktree{ID: g.key, Path: p}, true); h != nil {
			return errors.New(h.Detail)
		}
	}
	return nil
}

// boundary is the check tree.remove runs before each entry of the checkout
// parked at q (from orig, locked under fence): its original path is still
// free, and, paced, the full check, the lock, the checkout's own git state
// and its capture are all as they were when the deletion was authorized.
//
// The repository's shared refs are not compared: other checkouts commit and
// fetch all the time, and none of that changes what the capture holds. What a
// shared ref can change is whether a commit in this checkout's reflog has
// another name, which retireReclaimed proves before the reflog goes.
func (g *reclaimGuard) boundary(ctx context.Context, orig, q, fence string, capt Capture, state retirementGitState) func() error {
	paced := newDisposalCheck(g.r.DisposalCheckEvery, func() error {
		if err := g.check(ctx); err != nil {
			return err
		}
		info, err := inspectLock(ctx, q)
		if err != nil || !info.Locked || info.Reason != reclaimingLock(g.key, fence) {
			return errors.New("the reclaim lock changed")
		}
		if s, err := inspectRetirementGitState(ctx, q); err != nil {
			return fmt.Errorf("its git state cannot be read: %w", err)
		} else if s != state {
			return errors.New("its git state changed")
		}
		if captureIntact(ctx, capt) != nil {
			return errors.New("its capture is missing or moved")
		}
		return nil
	})
	return func() error {
		if _, err := os.Lstat(orig); !os.IsNotExist(err) {
			return errors.New("original path became occupied")
		}
		return paced.run()
	}
}

// retireReclaimed drops the registration of the checkout that was parked at q,
// whose files are gone. Its admin directory holds the reflog, so first every
// commit that names must be on a branch, a remote, a tag or a capture of key:
// one whose branch was deleted while the files were has no other name left.
// An error keeps the registration, locked, for retireGoneParked to look at
// again. Never a repository-wide prune: that drops other missing checkouts'
// reflogs.
func retireReclaimed(ctx context.Context, common, admin, q, key string) error {
	lost, err := adminOnlyCommits(ctx, common, admin, key)
	if err != nil {
		return fmt.Errorf("its history cannot be checked: %w", err)
	}
	if len(lost) > 0 {
		return fmt.Errorf("its reflog reaches %d commit(s) on no branch, remote, tag or capture, starting %s", len(lost), short(lost[0]))
	}
	_, _ = git(ctx, "", nil, "--git-dir="+common, "worktree", "unlock", q)
	_, err = git(ctx, "", nil, "--git-dir="+common, "worktree", "remove", q)
	return err
}
