// Copyright (c) 2025 Reliant Labs
package chatupdates_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// change is the write the announcements below are about: a dismissal.
func (f *fixture) change(t *testing.T, ctx context.Context, id string) {
	t.Helper()
	require.NoError(t, store.DismissInboxItems(ctx, f.repo.ORM(), f.userID, []string{id}, time.Now()))
}

func (f *fixture) changed(t *testing.T, id string) bool {
	t.Helper()
	ids, err := store.ListDismissedInboxItemIDs(context.Background(), f.repo.ORM(), f.userID, []string{id})
	require.NoError(t, err)
	return ids[id]
}

// inboxEvents is how many inbox refetches the user's stream holds, each of
// which must have been published too.
func (f *fixture) inboxEvents(t *testing.T) int {
	t.Helper()
	rows, err := store.UserUpdatesSince(context.Background(), f.repo.ORM(), f.userID, 0, 100)
	require.NoError(t, err)
	n := 0
	for _, u := range rows {
		if u.EntityID == string(core.RefetchInbox) {
			require.JSONEq(t, `{"type":"inbox"}`, string(u.Data))
			n++
		}
	}
	_, published := f.pub.counts()
	require.Equal(t, n, published)
	return n
}

func TestAnnounceInbox_OnceAfterTheOutermostCommit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	err := f.repo.RunTx(context.Background(), orm.ReadCommitted, func(outer context.Context) error {
		if err := f.repo.RunTx(outer, orm.ReadCommitted, func(inner context.Context) error {
			f.change(t, inner, "item")
			chatupdates.AnnounceInbox(inner, f.svc, f.userID, "test", "item")
			return nil
		}); err != nil {
			return err
		}
		require.Zero(t, f.inboxEvents(t), "sent when the nested transaction ended")
		return nil
	})
	require.NoError(t, err)
	require.True(t, f.changed(t, "item"))
	require.Equal(t, 1, f.inboxEvents(t))
}

func TestAnnounceInbox_NothingWhenTheOutermostRollsBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	boom := errors.New("boom")
	err := f.repo.RunTx(context.Background(), orm.ReadCommitted, func(outer context.Context) error {
		require.NoError(t, f.repo.RunTx(outer, orm.ReadCommitted, func(inner context.Context) error {
			f.change(t, inner, "item")
			chatupdates.AnnounceInbox(inner, f.svc, f.userID, "test", "item")
			return nil
		}))
		return boom
	})
	require.ErrorIs(t, err, boom)
	require.False(t, f.changed(t, "item"))
	require.Zero(t, f.inboxEvents(t))
}

// The request that made the change may end as it commits; the event is still
// owed.
func TestAnnounceInbox_SurvivesACancelledCaller(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.change(t, ctx, "item")
	cancel()
	chatupdates.AnnounceInbox(ctx, f.svc, f.userID, "test", "item")
	require.Equal(t, 1, f.inboxEvents(t))
}

// refuse is a UserRefetcher whose every send fails, noting its deadline.
type refuse struct{ left time.Duration }

func (r *refuse) EmitUserRefetch(ctx context.Context, _ string, _ core.RefetchType, _ core.RefetchOpts) error {
	if at, ok := ctx.Deadline(); ok {
		r.left = time.Until(at)
	}
	return errors.New("no")
}

// A send that fails leaves the change in place and its caller successful, and
// has a short limit of its own.
func TestAnnounceInbox_AFailedSendLeavesTheChange(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := &refuse{}
	require.NoError(t, f.repo.RunTx(context.Background(), orm.ReadCommitted, func(ctx context.Context) error {
		f.change(t, ctx, "item")
		chatupdates.AnnounceInbox(ctx, r, f.userID, "test", "item")
		return nil
	}))
	require.True(t, f.changed(t, "item"))
	require.Positive(t, r.left)
	require.LessOrEqual(t, r.left, 2*time.Second)
}

// Whose Inbox moved is read after the commit; nobody's, or a read that fails,
// announces nothing.
func TestAnnounceInboxOf_ReadsTheOwnerAfterTheCommit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for name, tc := range map[string]struct {
		owner string
		err   error
	}{"nobody": {}, "unreadable": {owner: f.userID, err: errors.New("no")}, "somebody": {owner: f.userID}} {
		require.NoError(t, f.repo.RunTx(context.Background(), orm.ReadCommitted, func(ctx context.Context) error {
			chatupdates.AnnounceInboxOf(ctx, f.svc, "test", name, func(ctx context.Context) (string, error) {
				require.False(t, orm.InTx(ctx), name)
				return tc.owner, tc.err
			})
			return nil
		}))
	}
	require.Equal(t, 1, f.inboxEvents(t), "only somebody's")
	chatupdates.AnnounceInbox(context.Background(), nil, f.userID, "test", "no updates to send through")
}
