// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// A project's worktree rows, and the two chat reads that say whether one is
// in use. Every area that creates, lists, settles or archives a workspace
// names these in its store role, so they ride with the by-id reads rather
// than in a role of their own, the writes included: each runs on the ctx it
// is given, so a write made inside a caller's transaction joins it.

// EnsureMainWorktree gives the project its main worktree when it has none
// (store.EnsureMainWorktree). Every path that creates a project calls it.
func (r Reads) EnsureMainWorktree(ctx context.Context, projectID string) error {
	if r.conn == nil {
		return ErrNoDatabase
	}
	if projectID == "" {
		return fmt.Errorf("project ID cannot be empty")
	}
	_, err := store.EnsureMainWorktree(ctx, r.conn, projectID, time.Now().UTC())
	return err
}

// CreateWorktree stores a new worktree. A branch workspace (not main, on a
// machine) is a git worktree of the project's checkout on that machine: it is
// inserted under the shared side of the lock a detach of that checkout holds
// (store.LockProjectCheckout), so it lands before the detach's workspace
// guard reads or after the detach committed, and never while a remove or
// reclone of that checkout may still be deleting it
// (db.CheckoutTeardownPendingError; BeginCheckoutTeardown takes the exclusive
// side).
func (r Reads) CreateWorktree(ctx context.Context, worktree *core.Worktree) error {
	if r.conn == nil {
		return ErrNoDatabase
	}
	if worktree == nil {
		return fmt.Errorf("worktree cannot be nil")
	}
	if worktree.ID == "" {
		return fmt.Errorf("worktree ID cannot be empty")
	}
	if worktree.Name == "" {
		return fmt.Errorf("worktree name cannot be empty")
	}
	if worktree.IsMain || worktree.DaemonID == nil || *worktree.DaemonID == "" {
		return store.InsertWorktree(ctx, r.conn, worktree)
	}
	return r.conn.RunTx(ctx, orm.ReadCommitted, func(txCtx context.Context) error {
		if err := store.LockProjectCheckout(txCtx, r.conn, worktree.ProjectID, *worktree.DaemonID, true); err != nil {
			return err
		}
		pending, err := store.PendingCheckoutTeardown(txCtx, r.conn, worktree.ProjectID, *worktree.DaemonID, false)
		if err != nil {
			return err
		}
		if pending != nil {
			return &db.CheckoutTeardownPendingError{Teardown: pending}
		}
		return store.InsertWorktree(txCtx, r.conn, worktree)
	})
}

// GetLiveWorktreeByName returns the project's unarchived worktree called
// name, or (nil, nil). At most one exists.
func (r Reads) GetLiveWorktreeByName(ctx context.Context, projectID, name string) (*core.Worktree, error) {
	if r.conn == nil {
		return nil, ErrNoDatabase
	}
	if projectID == "" || name == "" {
		return nil, nil
	}
	return store.GetLiveWorktreeByName(ctx, r.conn, projectID, name)
}

// ListWorktreesByBranch returns every row of the project recorded against
// the branch, archived ones included.
func (r Reads) ListWorktreesByBranch(ctx context.Context, projectID, branch string) ([]*core.Worktree, error) {
	if r.conn == nil {
		return nil, ErrNoDatabase
	}
	if projectID == "" || branch == "" {
		return nil, nil
	}
	return store.ListWorktreesByBranch(ctx, r.conn, projectID, branch)
}

// ListFailedWorktreesForDaemon returns daemonID's FAILED workspaces created
// since `since` whose leftover checkouts are not yet known to be gone, newest
// first, at most limit (store.ListFailedWorktreesForDaemon).
func (r Reads) ListFailedWorktreesForDaemon(ctx context.Context, daemonID string, since time.Time, limit int) ([]*core.Worktree, error) {
	if r.conn == nil {
		return nil, ErrNoDatabase
	}
	if daemonID == "" {
		return nil, nil
	}
	return store.ListFailedWorktreesForDaemon(ctx, r.conn, daemonID, since, limit)
}

// ListWorktrees lists the worktrees filters select (store.ListWorktrees).
func (r Reads) ListWorktrees(ctx context.Context, filters core.WorktreeFilters) ([]*core.Worktree, error) {
	if r.conn == nil {
		return nil, ErrNoDatabase
	}
	return store.ListWorktrees(ctx, r.conn, filters)
}

// ListWorktreesByIDs reads the worktrees named by ids.
func (r Reads) ListWorktreesByIDs(ctx context.Context, ids []string) ([]*core.Worktree, error) {
	if r.conn == nil {
		return nil, ErrNoDatabase
	}
	return store.ListWorktreesByIDs(ctx, r.conn, ids)
}

// ListMainWorktreesForUser returns the main workspace of each of the user's
// projects, or of each project named that the user owns when projects is
// non-empty.
func (r Reads) ListMainWorktreesForUser(ctx context.Context, userID string, projects []string) ([]*core.Worktree, error) {
	if r.conn == nil {
		return nil, ErrNoDatabase
	}
	return store.ListMainWorktreesForUser(ctx, r.conn, userID, projects)
}

// UpdateWorktree writes a worktree's settled columns (store.ReplaceWorktree).
func (r Reads) UpdateWorktree(ctx context.Context, worktree *core.Worktree) error {
	if r.conn == nil {
		return ErrNoDatabase
	}
	if worktree == nil {
		return fmt.Errorf("worktree cannot be nil")
	}
	if worktree.ID == "" {
		return fmt.Errorf("worktree ID cannot be empty")
	}
	return store.ReplaceWorktree(ctx, r.conn, worktree)
}

// UpdateWorktreeCleanupMetadata replaces a worktree's cleanup metadata (nil
// clears it).
func (r Reads) UpdateWorktreeCleanupMetadata(ctx context.Context, id string, metadata *core.CleanupMetadata) error {
	if r.conn == nil {
		return ErrNoDatabase
	}
	if id == "" {
		return fmt.Errorf("worktree ID cannot be empty")
	}
	return store.SetWorktreeCleanupMetadata(ctx, r.conn, id, metadata)
}

// MergeWorktreeCleanupMetadata is a read-modify-write of one row's
// cleanup_metadata under SELECT ... FOR UPDATE.
func (r Reads) MergeWorktreeCleanupMetadata(ctx context.Context, id string, fn func(m *core.CleanupMetadata, archived bool) bool) error {
	if r.conn == nil {
		return ErrNoDatabase
	}
	if id == "" {
		return fmt.Errorf("worktree ID cannot be empty")
	}
	return store.MergeWorktreeCleanupMetadata(ctx, r.conn, id, fn)
}

// AdoptWorktreeDaemon records the daemon that found a workspace's directory
// (store.AdoptWorktreeDaemon).
func (r Reads) AdoptWorktreeDaemon(ctx context.Context, id, daemonID string) (string, error) {
	if r.conn == nil {
		return "", ErrNoDatabase
	}
	if id == "" || daemonID == "" {
		return "", fmt.Errorf("worktree and daemon IDs cannot be empty")
	}
	return store.AdoptWorktreeDaemon(ctx, r.conn, id, daemonID)
}

// ArchiveWorktree stamps the worktree archived as of now.
func (r Reads) ArchiveWorktree(ctx context.Context, id string) error {
	if r.conn == nil {
		return ErrNoDatabase
	}
	if id == "" {
		return fmt.Errorf("worktree ID cannot be empty")
	}
	return store.ArchiveWorktree(ctx, r.conn, id)
}

// UnarchiveWorktree clears the worktree's archive stamp.
func (r Reads) UnarchiveWorktree(ctx context.Context, id string) error {
	if r.conn == nil {
		return ErrNoDatabase
	}
	if id == "" {
		return fmt.Errorf("worktree ID cannot be empty")
	}
	return store.UnarchiveWorktree(ctx, r.conn, id)
}

// GetLiveChatIDForWorktree returns one non-archived bound chat, or an empty
// string.
func (r Reads) GetLiveChatIDForWorktree(ctx context.Context, worktreeID string) (string, error) {
	if r.conn == nil {
		return "", ErrNoDatabase
	}
	return store.GetLiveChatIDForWorktree(ctx, r.conn, worktreeID)
}

// ListWorktreeIDsWithRunningChat reports which of worktreeIDs have a run going
// in them: a bound chat's run, or a bound thread's own
// (store.WorktreeRunActivities).
func (r Reads) ListWorktreeIDsWithRunningChat(ctx context.Context, worktreeIDs []string) (map[string]bool, error) {
	if r.conn == nil {
		return nil, ErrNoDatabase
	}
	return store.ListWorktreeIDsWithRunningChat(ctx, r.conn, worktreeIDs)
}

// GetLiveBoundThreadRunForWorktree returns a sub-agent thread bound to this
// worktree whose latest run is still live (pending, active or paused), or nil
// (store.GetLiveBoundThreadRunForWorktree).
func (r Reads) GetLiveBoundThreadRunForWorktree(ctx context.Context, worktreeID string) (*core.BoundThreadRun, error) {
	if r.conn == nil {
		return nil, ErrNoDatabase
	}
	return store.GetLiveBoundThreadRunForWorktree(ctx, r.conn, worktreeID)
}
