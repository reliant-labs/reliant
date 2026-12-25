// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// inboxWorktrees is the worktree rows whose archive, and its undo, tell the
// owner's clients to read their Inbox when the row carries a reclaim mark: a
// marked worktree is an item there only while it is live.
type inboxWorktrees struct {
	store.WorktreeExtStore
	db    orm.Context
	inbox chatupdates.UserRefetcher
}

func inboxWorktreesOf(db orm.Context, pub core.UpdatePublisher) inboxWorktrees {
	return inboxWorktrees{WorktreeExtStore: store.NewWorktreeExtStore(db), db: db, inbox: updatesOver(db, pub)}
}

func (w inboxWorktrees) ArchiveWorktree(ctx context.Context, id string) error {
	if err := w.WorktreeExtStore.ArchiveWorktree(ctx, id); err != nil {
		return err
	}
	w.moved(ctx, id)
	return nil
}

func (w inboxWorktrees) UnarchiveWorktree(ctx context.Context, id string) error {
	if err := w.WorktreeExtStore.UnarchiveWorktree(ctx, id); err != nil {
		return err
	}
	w.moved(ctx, id)
	return nil
}

// moved announces worktree id to its project's owner if it is marked. Neither
// write above touches the mark, so it can be read after them.
func (w inboxWorktrees) moved(ctx context.Context, id string) {
	chatupdates.AnnounceInboxOf(ctx, w.inbox, "marked worktree archived or restored", id, func(ctx context.Context) (string, error) {
		wt, err := store.GetWorktree(ctx, w.db, id)
		if err != nil || !wt.CleanupMetadata.Marked() {
			return "", err
		}
		project, err := store.GetProject(ctx, w.db, wt.ProjectID)
		if err != nil {
			return "", err
		}
		return project.UserID, nil
	})
}

// ArchiveWorktree is Reads.ArchiveWorktree, announced (inboxWorktrees).
func (r Repo) ArchiveWorktree(ctx context.Context, id string) error {
	if err := r.Reads.ArchiveWorktree(ctx, id); err != nil {
		return err
	}
	inboxWorktreesOf(r.Context, r.pub).moved(ctx, id)
	return nil
}

// UnarchiveWorktree is Reads.UnarchiveWorktree, announced (inboxWorktrees).
func (r Repo) UnarchiveWorktree(ctx context.Context, id string) error {
	if err := r.Reads.UnarchiveWorktree(ctx, id); err != nil {
		return err
	}
	inboxWorktreesOf(r.Context, r.pub).moved(ctx, id)
	return nil
}
