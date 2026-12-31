// Copyright (c) 2026 Reliant Labs

// Package worksweep keeps the claims runs hold on tasks in step with the runs
// (dev-docs/design/work.md, "Claims"): a pass a minute, on one worker, reads
// each claim's run and renews, releases or fails the claim. It decides only
// what a run's row says; what that does to a claim is work.Service.SweepClaim.
//
//forge:exclude-contract: one concrete loop over the roles it declares; no second implementation and no seam to fake
package worksweep

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/work"
)

const (
	// passInterval is far inside work.DefaultLease: a live run's claim
	// lapses only after some fifteen passes in a row miss it, so a slow
	// pass, a deploy or a lost lock holder costs nothing. It is also how
	// long a finished run goes on holding its claim.
	passInterval = time.Minute
	// claimTimeout bounds one claim, so one whose task row is held by
	// something stuck does not keep the pass from the rest.
	claimTimeout = 10 * time.Second
)

// Claims is the runs' claims. work.Service satisfies it.
type Claims interface {
	ListRunClaims(ctx context.Context, afterID string, limit int) ([]work.RunClaim, error)
	SweepClaim(ctx context.Context, claim work.RunClaim, state work.RunState) error
}

// Runs reads a run's root workflow row. store.WorkflowExtStore satisfies it.
type Runs interface {
	LoadWorkflow(ctx context.Context, id string) (*core.Workflow, error)
}

// Locks elects the one worker that runs a pass. dblock.Service satisfies it.
type Locks interface {
	TryLock(ctx context.Context, key dblock.Key) (release func(), ok bool, err error)
}

// Deps is what the sweeper reads and writes.
type Deps struct {
	Claims Claims
	Runs   Runs
	Locks  Locks
}

// Sweeper runs the passes.
type Sweeper struct{ deps Deps }

// New returns the sweeper over deps, all of which are required.
func New(deps Deps) (*Sweeper, error) {
	if deps.Claims == nil || deps.Runs == nil || deps.Locks == nil {
		return nil, errors.New("worksweep: all dependencies are required")
	}
	return &Sweeper{deps: deps}, nil
}

// Run passes once a minute until ctx ends. A pass that fails is logged and
// made up for by the next.
func (s *Sweeper) Run(ctx context.Context) error {
	t := time.NewTicker(passInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if err := s.Pass(ctx); err != nil && ctx.Err() == nil {
				logging.WarnContext(ctx, "work claim sweep: pass failed", "error", err)
			}
		}
	}
}

// Pass sweeps every run claim once, unless another worker is doing so. A claim
// that cannot be swept does not hold up the others.
func (s *Sweeper) Pass(ctx context.Context) error {
	// With no run holding a claim, as where no org has tasks, a pass is this
	// one indexed query.
	held, err := s.deps.Claims.ListRunClaims(ctx, "", 1)
	if err != nil {
		return fmt.Errorf("list run claims: %w", err)
	}
	if len(held) == 0 {
		return nil
	}
	release, ok, err := s.deps.Locks.TryLock(ctx, dblock.WorkClaimSweep)
	if err != nil || !ok {
		return err
	}
	defer release()

	var failed int
	var first error
	for after := ""; ; {
		page, err := s.deps.Claims.ListRunClaims(ctx, after, work.MaxPageSize)
		if err != nil {
			return fmt.Errorf("list run claims: %w", err)
		}
		for _, c := range page {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := s.sweep(ctx, c); err != nil {
				failed++
				if first == nil {
					first = fmt.Errorf("claim %s: %w", c.ID, err)
				}
			}
		}
		if len(page) < work.MaxPageSize {
			break
		}
		after = page[len(page)-1].ID
	}
	if failed > 0 {
		return fmt.Errorf("%d claims not swept, the first %w", failed, first)
	}
	return nil
}

func (s *Sweeper) sweep(ctx context.Context, c work.RunClaim) error {
	ctx, cancel := context.WithTimeout(ctx, claimTimeout)
	defer cancel()
	// Read just before it is applied: a chat's next turn revives the same
	// run.
	state, known, err := s.runState(ctx, c.RunID)
	if err != nil || !known {
		return err
	}
	return s.deps.Claims.SweepClaim(ctx, c, state)
}

// runState is what the run's root row says of it. known is false when it says
// nothing to act on, which leaves the claim to its lease: a run that cannot be
// read has not ended.
//
// A run waiting for an answer or an approval, for a provider's usage limit to
// reset, or for its machine is still active in its row, and so running.
func (s *Sweeper) runState(ctx context.Context, runID string) (state work.RunState, known bool, err error) {
	run, err := s.deps.Runs.LoadWorkflow(ctx, runID)
	if svcerr.IsNotFound(err) {
		// Deleted with its chat.
		return work.RunEnded, true, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("read run: %w", err)
	}
	switch run.Status.State {
	case core.WorkflowStatePending, core.WorkflowStateActive:
		return work.RunRunning, true, nil
	case core.WorkflowStateStopped:
		switch run.Status.StopReason {
		case core.StopReasonPaused:
			return work.RunPaused, true, nil
		case core.StopReasonCompleted, core.StopReasonCancelled:
			return work.RunEnded, true, nil
		case core.StopReasonFailed:
			return work.RunFailed, true, nil
		}
	}
	return 0, false, nil
}
