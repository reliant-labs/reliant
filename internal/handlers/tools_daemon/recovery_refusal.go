// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"errors"
	"fmt"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// A daemon refuses a command that names no path it can scope (repo.discover,
// git.clone) while ANY worktree on its machine finalizes a recovery, and a
// daemon that has just started holds those leases while its reclaim sweep
// runs. The refusal says nothing about the path the command named: nothing
// ran. Prod 2026-11-29: both self-hosted pool machines upgraded and
// reconnected, the sweep refused every reconcile probe, and each existing
// checkout read as missing; the restore's clones were refused too and marked
// every project failed, for good.

// Tests replace these so they wait no real time.
var (
	recoveryRefusalWaitFirst = time.Second
	recoveryRefusalWaitMax   = 4 * time.Second
	// recoveryRefusalBudget is the most one command waits for a refusal to
	// clear; past it the caller treats the refusal as transient and tries
	// again on its own schedule.
	recoveryRefusalBudget = 20 * time.Second
	// recoveryRefusalCloneBudget is the same for a clone, which is not on the
	// pass's 60s clock: a finalization holds its lease for at most two minutes.
	recoveryRefusalCloneBudget = 150 * time.Second
	recoveryRefusalSleep       = waitOrDone
)

// recoveryRefusalOf returns the error for a daemon's recovery-finalization
// refusal in resp (errors.Is toolexec.ErrRecoveryFinalizing), or nil when resp
// is anything else. A command response carries only the daemon's failure
// text, so that is what is matched.
func recoveryRefusalOf(commandType string, resp *reliantv1.DaemonCommandResponse) error {
	if resp == nil || resp.GetSuccess() {
		return nil
	}
	if toolexec.IsRecoveryRefusalText(resp.GetErrorMessage()) {
		return toolexec.DaemonReportedFailure(commandType, toolexec.ErrRecoveryFinalizing.Error())
	}
	return nil
}

// retryWhileRecovering runs attempt again, waiting between runs, for as long
// as it fails with the daemon's recovery refusal, for at most budget. Any
// other outcome is returned at once. A refusal that outlasts the budget is
// returned still matching toolexec.IsRecoveryFinalizing.
func retryWhileRecovering(ctx context.Context, what string, budget time.Duration, attempt func(context.Context) error) error {
	deadline := time.Now().Add(budget)
	wait := recoveryRefusalWaitFirst
	for waited := false; ; waited = true {
		err := attempt(ctx)
		if err == nil && waited {
			logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" The daemon finished a recovery finalization; the command ran", "command", what)
		}
		if err == nil || !toolexec.IsRecoveryFinalizing(err) || ctx.Err() != nil {
			return err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("refused for %s while the daemon finalized a workspace's recovery: %w", budget, err)
		}
		if !waited {
			logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" The daemon is finalizing a workspace's recovery; waiting to send the command again", "command", what)
		}
		if !recoveryRefusalSleep(ctx, min(wait, remaining)) {
			return errors.Join(err, ctx.Err())
		}
		wait = min(2*wait, recoveryRefusalWaitMax)
	}
}
