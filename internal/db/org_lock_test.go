package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/store"
)

// A saved-workflow write decides on its row under its owner's org lock, so
// what changed between the caller's own check and the write is what it
// decides on: a backfill that stamped the draft into an org the caller has
// left, or an insert of such a draft into a slug that was free. Neither is
// overwritten nor deleted.
func TestWorkflowDrafts_WritesDecideOnTheRowUnderTheOrgLock(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	userID := "user-draft-lock-" + uuid.NewString()[:8]
	ctx := authz.WithMembership(context.Background(), liveIn{"home": true})
	stored := func(id string) *WorkflowDraft {
		t.Helper()
		d, err := testDrafts(t, repo).GetWorkflowDraft(context.Background(), id)
		require.NoError(t, err)
		return d
	}

	// Two drafts with no org: the caller may change them, so a check made
	// now admits an upsert and a delete.
	upserted, deleted := newDraftForTest(userID), newDraftForTest(userID)
	for _, d := range []*WorkflowDraft{upserted, deleted} {
		require.NoError(t, testDrafts(t, repo).CreateWorkflowDraft(ctx, d))
	}
	// The backfill commits between that check and the writes, stamping both
	// with acme, which the caller has left.
	require.NoError(t, store.AssignUnassignedOrg(context.Background(), repo.ORM(), userID, "acme"))

	overwrite := *upserted
	overwrite.ID = uuid.NewString()
	overwrite.Definition = "name: overwritten\n"
	_, err := testDrafts(t, repo).UpsertWorkflowDraft(ctx, &overwrite)
	require.ErrorIs(t, err, ErrWorkflowSlugTaken, "an upsert over a draft stamped into a left org")
	require.Equal(t, upserted.Definition, stored(upserted.ID).Definition)

	require.NoError(t, testDrafts(t, repo).DeleteWorkflowDraftBySlug(ctx, userID, deleted.Slug))
	require.NotNil(t, stored(deleted.ID), "a delete of a draft stamped into a left org deletes nothing")

	// A slug free when the caller checked it: another write inserts acme's
	// draft there first. The upsert does not overwrite it.
	intervening := newDraftForTest(userID)
	acme := "acme"
	intervening.OrgID = &acme
	require.NoError(t, testDrafts(t, repo).CreateWorkflowDraft(context.Background(), intervening))
	fresh := newDraftForTest(userID)
	fresh.Slug, fresh.Definition = intervening.Slug, "name: mine\n"
	_, err = testDrafts(t, repo).UpsertWorkflowDraft(ctx, fresh)
	require.ErrorIs(t, err, ErrWorkflowSlugTaken, "an upsert into a slug a denied draft took")
	require.Equal(t, intervening.Definition, stored(intervening.ID).Definition)

	// Each by-id write decides on the locked row too.
	_, err = testDrafts(t, repo).SetWorkflowDraftHidden(ctx, upserted.ID, true)
	require.Error(t, err, "hide a draft stamped into a left org")
	require.False(t, stored(upserted.ID).IsHidden)
}
