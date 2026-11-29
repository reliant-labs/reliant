// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// shrinkRecoveryWaits makes the wait for a daemon's recovery refusal test-sized.
func shrinkRecoveryWaits(t *testing.T) {
	t.Helper()
	first, maxWait, budget, cloneBudget, sleep := recoveryRefusalWaitFirst, recoveryRefusalWaitMax, recoveryRefusalBudget, recoveryRefusalCloneBudget, recoveryRefusalSleep
	recoveryRefusalWaitFirst, recoveryRefusalWaitMax = time.Millisecond, 2*time.Millisecond
	recoveryRefusalBudget, recoveryRefusalCloneBudget = 80*time.Millisecond, 80*time.Millisecond
	t.Cleanup(func() {
		recoveryRefusalWaitFirst, recoveryRefusalWaitMax, recoveryRefusalBudget, recoveryRefusalCloneBudget, recoveryRefusalSleep = first, maxWait, budget, cloneBudget, sleep
	})
}

// refusal is the daemon's answer while it finalizes a worktree's recovery: a
// command with no path scope (repo.discover, git.clone) is refused, Success=false.
func refusal() *reliantv1.DaemonCommandResponse {
	return &reliantv1.DaemonCommandResponse{Success: false, ErrorMessage: toolexec.ErrRecoveryFinalizing.Error()}
}

func countOf(log []string, prefix string) (n int) {
	for _, entry := range log {
		if len(entry) >= len(prefix) && entry[:len(prefix)] == prefix {
			n++
		}
	}
	return n
}

// Prod 2026-11-29: a daemon that had just upgraded refused every repo.discover
// while its reclaim sweep held recovery leases, and the reconcile read each
// refusal as "the checkout is not on this machine". A refusal that does not
// clear stops the pass for a retry: nothing is recorded, nothing is restored.
func TestReconcile_ARecoveryRefusalIsNotAMissingCheckout(t *testing.T) {
	shrinkRecoveryWaits(t)
	svc, conn, link, _, upserts, _ := linkTestService(t)
	link.respond = func(commandType string, _ []byte) *reliantv1.DaemonCommandResponse {
		if commandType == "repo.discover" {
			return refusal()
		}
		return nil
	}

	_, perr := svc.probeLink(context.Background(), conn)
	require.NoError(t, perr)
	err := svc.reconcileProjectDaemonsOnConnect(context.Background(), conn)

	require.ErrorIs(t, err, errReconcileInterrupted, "a refusal that outlasts the wait stops the pass, to be retried")
	require.Empty(t, upserts())
	require.Zero(t, countOf(link.received(), "git.clone"), "a refused probe is not a missing checkout: nothing is cloned")
}

// A refusal that clears while the pass waits for it is as if it never was: the
// checkouts are on the disk, and are recorded.
func TestReconcile_ARecoveryRefusalThatClearsIsWaitedOut(t *testing.T) {
	shrinkRecoveryWaits(t)
	svc, conn, link, _, upserts, paths := linkTestService(t)
	var refused atomic.Int32
	link.respond = func(commandType string, _ []byte) *reliantv1.DaemonCommandResponse {
		if commandType == "repo.discover" && refused.Add(1) <= 2 {
			return refusal()
		}
		return nil
	}

	_, err := svc.probeLink(context.Background(), conn)
	require.NoError(t, err)
	require.NoError(t, svc.reconcileProjectDaemonsOnConnect(context.Background(), conn))

	require.ElementsMatch(t, paths, upserts(), "every checkout on the disk is recorded")
	require.Zero(t, countOf(link.received(), "git.clone"))
}

// A path the daemon really does not have is still a missing checkout: only the
// refusal text is a transient failure, not every Success=false.
func TestReconcile_ANotADirectoryFailureIsStillMissing(t *testing.T) {
	shrinkRecoveryWaits(t)
	svc, conn, link, _, upserts, _ := linkTestService(t)
	link.respond = func(commandType string, _ []byte) *reliantv1.DaemonCommandResponse {
		if commandType == "repo.discover" {
			return &reliantv1.DaemonCommandResponse{Success: false, ErrorMessage: "stat /p/a: no such file or directory"}
		}
		return nil
	}

	_, err := svc.probeLink(context.Background(), conn)
	require.NoError(t, err)
	require.NoError(t, svc.reconcileProjectDaemonsOnConnect(context.Background(), conn))
	require.Empty(t, upserts())
}

// A clone the daemon refuses for a recovery finalization did not fail: nothing
// ran. The row is not marked failed (a failed row is never retried), and the
// restore reports it was refused so the pass is retried.
func TestRestorePoolMemberCheckouts_ARecoveryRefusalIsNotAFailure(t *testing.T) {
	s, missing := newRestoreWorld()
	var clones int
	run := func(_ context.Context, step cloneStep) error {
		clones++
		return fmt.Errorf("clone %s: %w", step.Repo, toolexec.DaemonReportedFailure("git.clone", toolexec.ErrRecoveryFinalizing.Error()))
	}

	refused := restorePoolMemberCheckouts(context.Background(), s, s, run, "d-1", "user-1", nil, missing)

	require.True(t, refused)
	require.Empty(t, s.failed, "a refused clone must not mark the project failed")
	require.Empty(t, s.installed)
	require.Equal(t, 1, clones, "the refusal covers every path on the machine: the pass stops at the first")
}

// A restore with no refusal reports none.
func TestRestorePoolMemberCheckouts_NoRefusalIsNotReported(t *testing.T) {
	s, missing := newRestoreWorld()
	refused := restorePoolMemberCheckouts(context.Background(), s, s, func(context.Context, cloneStep) error { return nil }, "d-1", "user-1", nil, missing)
	require.False(t, refused)
}

// The clone the restore and the nested-clone pass send waits out a refusal,
// and hands back one that does not clear as the refusal, not as a failure text.
func TestConnCloneRunner_WaitsOutARecoveryRefusal(t *testing.T) {
	shrinkRecoveryWaits(t)
	svc, conn, link, _, _, _ := linkTestService(t)
	var refused atomic.Int32
	link.respond = func(commandType string, _ []byte) *reliantv1.DaemonCommandResponse {
		if commandType == "git.clone" && refused.Add(1) <= 2 {
			return refusal()
		}
		return nil
	}
	_, err := svc.probeLink(context.Background(), conn)
	require.NoError(t, err)
	run := svc.connCloneRunner(conn, 1000)

	require.NoError(t, run(context.Background(), cloneStep{Repo: "https://example.com/r.git", Path: "/p/a"}))
	require.Equal(t, 3, countOf(link.received(), "git.clone"))

	link.respond = func(commandType string, _ []byte) *reliantv1.DaemonCommandResponse {
		if commandType == "git.clone" {
			return refusal()
		}
		return nil
	}
	err = run(context.Background(), cloneStep{Repo: "https://example.com/r.git", Path: "/p/a"})
	require.Error(t, err)
	require.True(t, toolexec.IsRecoveryFinalizing(err), "got %v", err)
}

// Another clone failure is final at once: no waiting for it.
func TestConnCloneRunner_OtherFailuresAreNotRetried(t *testing.T) {
	shrinkRecoveryWaits(t)
	svc, conn, link, _, _, _ := linkTestService(t)
	link.respond = func(commandType string, _ []byte) *reliantv1.DaemonCommandResponse {
		if commandType == "git.clone" {
			return &reliantv1.DaemonCommandResponse{Success: false, ErrorMessage: "the directory already exists and is not empty"}
		}
		return nil
	}
	_, err := svc.probeLink(context.Background(), conn)
	require.NoError(t, err)
	err = svc.connCloneRunner(conn, 1000)(context.Background(), cloneStep{Repo: "https://example.com/r.git", Path: "/p/a"})
	require.ErrorContains(t, err, "already exists")
	require.False(t, toolexec.IsRecoveryFinalizing(err))
	require.Equal(t, 1, countOf(link.received(), "git.clone"))
}
