// Copyright (c) 2025 Reliant Labs
package worktreesweep

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// A mark placed, approved and cancelled reaches its owner's Inbox once each; a
// write the row refuses reaches nobody.
func TestInboxMarksAnnounceWhatTheyChange(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	old := time.Now().UTC().Add(-48 * time.Hour)
	require.NoError(t, rowreads.Of(repo).CreateWorktree(ctx, &db.Worktree{
		ID: "quiet", Name: "quiet", Path: t.TempDir(), Branch: "quiet", BaseBranch: "main", ProjectID: "test-project",
		Status: 2, CreatedAt: old, UpdatedAt: old, LastActive: old,
	}))
	marks := NewInboxMarks(repo, repo.UpdatePublisher())
	seen := 0
	step := func(name string, want int, wrote bool, write func() (bool, error)) {
		t.Helper()
		ok, err := write()
		require.NoError(t, err, name)
		require.Equal(t, wrote, ok, name)
		updates, err := store.UserUpdatesSince(ctx, repo.ORM(), "test-user", 0, 1000)
		require.NoError(t, err)
		n := 0
		for _, u := range updates {
			if u.EntityID == string(core.RefetchInbox) {
				n++
			}
		}
		require.Equal(t, want, n-seen, name)
		seen = n
	}
	mark := func() (bool, error) {
		return marks.MarkWorktreeForReclaim(ctx, "quiet", "m-1", time.Now(), nil, core.ArchivedBecauseLanded)
	}
	step("marked", 1, true, mark)
	step("marked already", 0, false, mark)
	step("another mark", 0, false, func() (bool, error) { return marks.ClearWorktreeMark(ctx, "quiet", "m-2") })
	step("not theirs", 0, false, func() (bool, error) { return marks.ApproveWorktreeMarkForUser(ctx, "someone", "quiet", "m-1") })
	step("approved", 1, true, func() (bool, error) { return marks.ApproveWorktreeMarkForUser(ctx, "test-user", "quiet", "m-1") })
	step("kept", 1, true, func() (bool, error) { return marks.ClearWorktreeMarkForUser(ctx, "test-user", "quiet", "m-1") })
	step("marked again", 1, true, mark)
	step("cancelled", 1, true, func() (bool, error) { return marks.ClearWorktreeMark(ctx, "quiet", "m-1") })
	archive := func() (bool, error) { return true, marks.ArchiveWorktree(ctx, "quiet") }
	step("archived without a mark", 0, true, archive)
	require.NoError(t, marks.UnarchiveWorktree(ctx, "quiet"))
	step("marked once more", 1, true, mark)
	step("archived with its mark", 1, true, archive)
}

type fakeJournal struct {
	store.WorktreeRecoveryExtStore
	err error
}

func (j fakeJournal) CancelWorktreeRecovery(context.Context, string, string, string) error {
	return j.err
}

type countRefetch struct{ users []string }

func (c *countRefetch) EmitUserRefetch(_ context.Context, userID string, _ core.RefetchType, _ core.RefetchOpts) error {
	c.users = append(c.users, userID)
	return nil
}

// A recovery's write reaches its owner's Inbox; one the journal refuses does
// not, and its error is the caller's.
func TestInboxRecoveriesAnnounceWhatTheyChange(t *testing.T) {
	t.Parallel()
	sent := &countRefetch{}
	require.NoError(t, InboxRecoveries{WorktreeRecoveryExtStore: fakeJournal{}, inbox: sent}.CancelWorktreeRecovery(context.Background(), "ada", "r-1", "why"))
	require.Equal(t, []string{"ada"}, sent.users)
	refused := InboxRecoveries{WorktreeRecoveryExtStore: fakeJournal{err: core.ErrRecoveryConflict}, inbox: sent}
	require.ErrorIs(t, refused.CancelWorktreeRecovery(context.Background(), "ada", "r-1", "why"), core.ErrRecoveryConflict)
	require.Len(t, sent.users, 1)
}
