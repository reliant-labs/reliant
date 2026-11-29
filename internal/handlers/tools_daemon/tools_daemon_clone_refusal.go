// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// ── A clone the machine refused for a moment ───────────────────────────
//
// A daemon refuses new work for a moment while it finalizes a worktree's
// recovery (toolexec.ErrRecoveryFinalizing): nothing ran, and the command is
// to be sent again. A daemon older than the one that scopes git.clone to its
// destination refuses it while ANY worktree on the machine finalizes, which
// the reclaim sweep of a machine with hundreds of worktrees does back to
// back. Prod 2026-11-28 (obs 53175624): the restore of a pool member's
// checkout took the refusal as the clone's failure, recorded the checkout
// failed with the daemon's "retry this operation", and every machine tool of
// the chat was refused from then on with "retrying will not help".
//
// So a restore's clone is sent again while the machine refuses it, for at
// most cloneRefusalBudget; the row stays installed-unverified meanwhile,
// which placement reads as "checking its checkout" and waits for.

// cloneRefusal is a git.clone the daemon refused with ErrRecoveryFinalizing,
// in the daemon's words.
type cloneRefusal string

func (e cloneRefusal) Error() string { return string(e) }

func (e cloneRefusal) Is(target error) bool { return target == toolexec.ErrRecoveryFinalizing }

// Tests replace the clock and sleep so they wait no real time.
var (
	cloneRefusalNow = time.Now
	// cloneRefusalFirst is the first wait, doubling up to cloneRefusalMax.
	cloneRefusalFirst = 2 * time.Second
	cloneRefusalMax   = 10 * time.Second
	// cloneRefusalBudget is the most one clone waits in total. A lease is
	// held for at most two minutes, but a sweep takes them one worktree
	// after another, and an older daemon refuses the clone under each.
	cloneRefusalBudget = 10 * time.Minute
	cloneRefusalSleep  = func(ctx context.Context, d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	}
)

// cloneRefusedTooLongError is a clone the machine was still refusing when
// cloneRefusalBudget ran out. Its text is what the checkout's failure says,
// so it says what happened and what to do, never the daemon's "retry this
// operation": the row is failed, and only cloning it again retries.
type cloneRefusedTooLongError struct {
	waited time.Duration
	cause  error
}

func (e *cloneRefusedTooLongError) Error() string {
	return fmt.Sprintf("the machine was busy finalizing another workspace's removal and refused the clone for %s",
		e.waited.Round(time.Second))
}

func (e *cloneRefusedTooLongError) Unwrap() error { return e.cause }

// patientClone runs each clone through run, sending it again while the
// machine refuses it for a recovery finalization.
func patientClone(run cloneRunner) cloneRunner {
	return func(ctx context.Context, step cloneStep) error {
		started := cloneRefusalNow()
		wait := cloneRefusalFirst
		logged := false
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			if deadline, ok := ctx.Deadline(); ok && !cloneRefusalNow().Before(deadline) {
				return context.DeadlineExceeded
			}
			err := run(ctx, step)
			if err == nil || !errors.Is(err, toolexec.ErrRecoveryFinalizing) {
				if err == nil && logged {
					logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" restore: the machine finished its recovery finalization; cloned",
						"path", step.Path, "waited", cloneRefusalNow().Sub(started))
				}
				return err
			}
			if !logged {
				logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" restore: the machine is finalizing a workspace's recovery; waiting to send the clone again",
					"path", step.Path, "error", err)
				logged = true
			}
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
			now := cloneRefusalNow()
			elapsed := now.Sub(started)
			remaining := cloneRefusalBudget - elapsed
			if deadline, ok := ctx.Deadline(); ok {
				if !now.Before(deadline) {
					return context.DeadlineExceeded
				}
				remaining = min(remaining, deadline.Sub(now))
			}
			if remaining <= 0 {
				return &cloneRefusedTooLongError{waited: elapsed, cause: err}
			}
			if serr := cloneRefusalSleep(ctx, min(wait, remaining)); serr != nil {
				return serr
			}
			wait = min(2*wait, cloneRefusalMax)
		}
	}
}
