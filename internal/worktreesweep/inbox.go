// Copyright (c) 2025 Reliant Labs
package worktreesweep

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// What AnnounceInbox logs these as.
const (
	inboxMarked   = "marked worktree"
	inboxRecovery = "worktree recovery"
)

// InboxMarks is the worktree rows whose reclaim mark writes tell the owner's
// clients to read their Inbox, where a marked worktree is an item. It
// satisfies MarkStore and MarkDecisionStore.
type InboxMarks struct {
	store.WorktreeExtStore
	db    orm.Context
	inbox chatupdates.UserRefetcher
}

// NewInboxMarks is the marks over db, publishing through pub.
func NewInboxMarks(db orm.Context, pub core.UpdatePublisher) InboxMarks {
	return InboxMarks{WorktreeExtStore: store.NewWorktreeExtStore(db), db: db, inbox: chatupdates.NewFromORM(db, db, pub)}
}

// moved announces that worktree id's mark changed, to its project's owner;
// archived, that the worktree was archived, if it carries one.
func (m InboxMarks) moved(ctx context.Context, id string)    { m.announce(ctx, id, false) }
func (m InboxMarks) archived(ctx context.Context, id string) { m.announce(ctx, id, true) }

func (m InboxMarks) announce(ctx context.Context, id string, onlyMarked bool) {
	chatupdates.AnnounceInboxOf(ctx, m.inbox, inboxMarked, id, func(ctx context.Context) (string, error) {
		wt, err := store.GetWorktree(ctx, m.db, id)
		if err != nil || onlyMarked && !wt.CleanupMetadata.Marked() {
			return "", err
		}
		project, err := store.GetProject(ctx, m.db, wt.ProjectID)
		if err != nil {
			return "", err
		}
		return project.UserID, nil
	})
}

func (m InboxMarks) MarkWorktreeForReclaim(ctx context.Context, id, markID string, quietSince time.Time, use *time.Time, reason string) (bool, error) {
	ok, err := m.WorktreeExtStore.MarkWorktreeForReclaim(ctx, id, markID, quietSince, use, reason)
	if err == nil && ok {
		m.moved(ctx, id)
	}
	return ok, err
}

func (m InboxMarks) ClearWorktreeMark(ctx context.Context, id, markID string) (bool, error) {
	ok, err := m.WorktreeExtStore.ClearWorktreeMark(ctx, id, markID)
	if err == nil && ok {
		m.moved(ctx, id)
	}
	return ok, err
}

func (m InboxMarks) ArchiveMarkedWorktree(ctx context.Context, id, markID string) (bool, error) {
	ok, err := m.WorktreeExtStore.ArchiveMarkedWorktree(ctx, id, markID)
	if err == nil && ok {
		m.moved(ctx, id)
	}
	return ok, err
}

// ArchiveWorktree and ArchiveRecoverableIdleWorktree archive a row that may
// carry a mark without touching it, so whether it does is read after them.
func (m InboxMarks) ArchiveWorktree(ctx context.Context, id string) error {
	if err := m.WorktreeExtStore.ArchiveWorktree(ctx, id); err != nil {
		return err
	}
	m.archived(ctx, id)
	return nil
}

func (m InboxMarks) ArchiveRecoverableIdleWorktree(ctx context.Context, id string, quietSince time.Time) (bool, error) {
	ok, err := m.WorktreeExtStore.ArchiveRecoverableIdleWorktree(ctx, id, quietSince)
	if err == nil && ok {
		m.archived(ctx, id)
	}
	return ok, err
}

func (m InboxMarks) ClearWorktreeMarkForUser(ctx context.Context, userID, id, markID string) (bool, error) {
	ok, err := m.WorktreeExtStore.ClearWorktreeMarkForUser(ctx, userID, id, markID)
	if err == nil && ok {
		chatupdates.AnnounceInbox(ctx, m.inbox, userID, inboxMarked, id)
	}
	return ok, err
}

func (m InboxMarks) ApproveWorktreeMarkForUser(ctx context.Context, userID, id, markID string) (bool, error) {
	ok, err := m.WorktreeExtStore.ApproveWorktreeMarkForUser(ctx, userID, id, markID)
	if err == nil && ok {
		chatupdates.AnnounceInbox(ctx, m.inbox, userID, inboxMarked, id)
	}
	return ok, err
}

// InboxRecoveries is the recovery journal whose writes tell its owner's
// clients to read their Inbox: a recovery's item shows its phase, its
// operation and its last error, which each of these can move.
type InboxRecoveries struct {
	store.WorktreeRecoveryExtStore
	inbox chatupdates.UserRefetcher
}

// NewInboxRecoveries is the journal over db, publishing through pub.
func NewInboxRecoveries(db orm.Context, pub core.UpdatePublisher) InboxRecoveries {
	return InboxRecoveries{WorktreeRecoveryExtStore: store.NewWorktreeRecoveryExtStore(db), inbox: chatupdates.NewFromORM(db, db, pub)}
}

// announced passes err on, announcing owner's recovery id when it is nil.
func (r InboxRecoveries) announced(ctx context.Context, owner, id string, err error) error {
	if err == nil {
		chatupdates.AnnounceInbox(ctx, r.inbox, owner, inboxRecovery, id)
	}
	return err
}

func (r InboxRecoveries) InsertWorktreeRecovery(ctx context.Context, row *core.WorktreeRecovery) error {
	if err := r.WorktreeRecoveryExtStore.InsertWorktreeRecovery(ctx, row); err != nil {
		return err
	}
	return r.announced(ctx, row.OwnerUserID, row.ID, nil)
}

func (r InboxRecoveries) ClaimWorktreeRecovery(ctx context.Context, owner, id string, generation int64) error {
	return r.announced(ctx, owner, id, r.WorktreeRecoveryExtStore.ClaimWorktreeRecovery(ctx, owner, id, generation))
}

func (r InboxRecoveries) RecordWorktreeRecoveryReceipt(ctx context.Context, owner, id, repo, encoded string) error {
	return r.announced(ctx, owner, id, r.WorktreeRecoveryExtStore.RecordWorktreeRecoveryReceipt(ctx, owner, id, repo, encoded))
}

func (r InboxRecoveries) AuthorizeWorktreeRecovery(ctx context.Context, owner, id string, until time.Time) error {
	return r.announced(ctx, owner, id, r.WorktreeRecoveryExtStore.AuthorizeWorktreeRecovery(ctx, owner, id, until))
}

func (r InboxRecoveries) CancelWorktreeRecovery(ctx context.Context, owner, id, detail string) error {
	return r.announced(ctx, owner, id, r.WorktreeRecoveryExtStore.CancelWorktreeRecovery(ctx, owner, id, detail))
}

func (r InboxRecoveries) BeginWorktreeRecoveryOperation(ctx context.Context, owner, id, op, key, target string) error {
	return r.announced(ctx, owner, id, r.WorktreeRecoveryExtStore.BeginWorktreeRecoveryOperation(ctx, owner, id, op, key, target))
}

func (r InboxRecoveries) CompleteWorktreeRecoveryCheckout(ctx context.Context, owner, id, repo, phase, detail string) error {
	return r.announced(ctx, owner, id, r.WorktreeRecoveryExtStore.CompleteWorktreeRecoveryCheckout(ctx, owner, id, repo, phase, detail))
}
