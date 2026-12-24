// Copyright (c) 2025 Reliant Labs
package chatupdates

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// inboxAnnounceBudget bounds AnnounceInbox's write. The change it reports has
// committed, and its caller may be ending (a request answered, an activity
// finishing), so the write runs without the caller's cancellation and with
// this bound instead. The caller waits for it, as it does for an activity
// event (chatactivity), so the bound is short: a dismissal or a launch is
// never held up longer for an event its clients can do without. A var for the
// tests.
var inboxAnnounceBudget = 2 * time.Second

// UserRefetcher tells a user's clients to re-read data. Service satisfies it.
type UserRefetcher interface {
	EmitUserRefetch(ctx context.Context, userID string, refetchType core.RefetchType, opts core.RefetchOpts) error
}

// AnnounceInbox tells userID's clients that their Inbox gained or lost an
// item: kind names what changed and id the row it is about, for the log.
//
// It is always written after the change commits, never in its transaction
// (inside one it waits for the OUTERMOST commit, and a rollback sends
// nothing). The write takes the user's sequence counter, which an activity
// event takes BEFORE the key share its foreign keys need on the chat's project
// and worktree. A change that already holds the worktree's row, or a trigger's
// (which a project's deletion waits for while it holds the project's), would
// close that cycle and deadlock.
//
// Best effort: the change stands whatever happens here, so a failure is logged
// and not returned. A nil updates announces nothing.
func AnnounceInbox(ctx context.Context, updates UserRefetcher, userID, kind, id string) {
	AnnounceInboxOf(ctx, updates, kind, id, func(context.Context) (string, error) { return userID, nil })
}

// AnnounceInboxOf is AnnounceInbox for a caller that has to read whose Inbox
// moved, or whether one did ("" announces nothing). owner runs after the
// commit too: a read that fails inside the change's transaction would abort it.
func AnnounceInboxOf(ctx context.Context, updates UserRefetcher, kind, id string, owner func(ctx context.Context) (userID string, err error)) {
	if updates == nil {
		return
	}
	send := func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), inboxAnnounceBudget)
		defer cancel()
		userID, err := owner(ctx)
		if err == nil && userID != "" {
			err = updates.EmitUserRefetch(ctx, userID, core.RefetchInbox, core.RefetchOpts{})
		}
		if err != nil {
			logging.ErrorContext(ctx, "[Inbox] A change was not announced; clients see it at their next read",
				"kind", kind, "id", id, "userID", userID, "error", err)
		}
	}
	if !orm.InTx(ctx) {
		send(ctx)
		return
	}
	if err := orm.AfterCommit(ctx, send); err != nil {
		logging.ErrorContext(ctx, "[Inbox] A change could not be queued for its announcement", "kind", kind, "id", id, "error", err)
	}
}
