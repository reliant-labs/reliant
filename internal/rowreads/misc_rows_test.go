// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
)

const (
	workflowItemType = int32(1) // reliantv1.HiddenItemType_HIDDEN_ITEM_TYPE_WORKFLOW
	presetItemType   = int32(2) // reliantv1.HiddenItemType_HIDDEN_ITEM_TYPE_PRESET
)

// A user's visibility overrides are theirs alone: another user listing the
// same item type sees none of them. The facade classified this read personal
// (internal/authz userScopedReads); this pins the owner predicate it keeps.
func TestVisibilityOverridesAreTheirOwnersOnly(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)

	require.NoError(t, r.SetVisibilityOverride(ctx, "owner", workflowItemType, "deploy", false))
	require.NoError(t, r.SetVisibilityOverride(ctx, "owner", presetItemType, "fast", true))

	other, err := r.ListVisibilityOverrides(ctx, "other", workflowItemType)
	require.NoError(t, err)
	require.Empty(t, other, "another user read the owner's overrides")

	// The owner still reads theirs, one item type at a time, so the empty
	// answer above is the owner predicate, not a missing row.
	own, err := r.ListVisibilityOverrides(ctx, "owner", workflowItemType)
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"deploy": false}, own)

	// A second write replaces the first.
	require.NoError(t, r.SetVisibilityOverride(ctx, "owner", workflowItemType, "deploy", true))
	own, err = r.ListVisibilityOverrides(ctx, "owner", workflowItemType)
	require.NoError(t, err)
	require.Equal(t, map[string]bool{"deploy": true}, own)
}

// The visibility reads keep the facade's guards: an item type other than
// WORKFLOW or PRESET, a missing user or a missing slug fails before a query.
func TestVisibilityGuards(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)

	_, err := r.ListVisibilityOverrides(ctx, "", workflowItemType)
	require.EqualError(t, err, "user_id cannot be empty")
	_, err = r.ListVisibilityOverrides(ctx, "u", 0)
	require.EqualError(t, err, "item_type must be WORKFLOW (1) or PRESET (2)")
	require.EqualError(t, r.SetVisibilityOverride(ctx, "u", 3, "s", true), "item_type must be WORKFLOW (1) or PRESET (2)")
	require.EqualError(t, r.SetVisibilityOverride(ctx, "u", presetItemType, "", true), "slug cannot be empty")
	_, err = r.ListHiddenItemDefaults(ctx, 0)
	require.EqualError(t, err, "item_type must be WORKFLOW (1) or PRESET (2)")
	defaults, err := r.ListHiddenItemDefaults(ctx, workflowItemType)
	require.NoError(t, err)
	require.NotNil(t, defaults)

	_, err = Reads{}.ListHiddenItemDefaults(ctx, workflowItemType)
	require.ErrorIs(t, err, ErrNoDatabase)
}

// SetString creates the user's setting, then replaces its value, as the
// facade's SetString did; another user's same key is a separate row.
func TestSetString(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)

	require.NoError(t, r.SetString(ctx, "owner", nil, "funding", "personal"))
	require.NoError(t, r.SetString(ctx, "owner", nil, "funding", "org"))
	got, err := r.GetSetting(ctx, "owner", nil, "funding")
	require.NoError(t, err)
	require.Equal(t, "org", got.Value)
	require.Equal(t, "string", got.ValueType)
	all, err := r.ListSettings(ctx, "owner", nil)
	require.NoError(t, err)
	require.Len(t, all, 1, "the second write replaced the first")

	require.NoError(t, r.SetString(ctx, "other", nil, "funding", "personal"))
	got, err = r.GetSetting(ctx, "owner", nil, "funding")
	require.NoError(t, err)
	require.Equal(t, "org", got.Value, "another user's write left the owner's setting alone")

	require.EqualError(t, r.SetString(ctx, "", nil, "k", "v"), "user_id cannot be empty")
	require.EqualError(t, r.SetString(ctx, "u", nil, "", "v"), "setting key cannot be empty")
	require.ErrorIs(t, Reads{}.SetString(ctx, "u", nil, "k", "v"), ErrNoDatabase)
}

// The attachment and question rows read back what was written; a missing
// one is (nil, nil), and an empty question id is refused before a query.
func TestAttachmentAndQuestionRows(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)
	now := time.Now().UTC()

	id := uuid.NewString()
	require.NoError(t, r.CreateAttachment(ctx, &db.Attachment{ID: id, UserID: "test-user", Filename: "a.png", MimeType: "image/png",
		AttachmentType: "image", FilePath: "/a.png", CreatedAt: now, UpdatedAt: now}))
	got, err := r.GetAttachment(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "a.png", got.Filename)
	missing, err := r.GetAttachment(ctx, "no-such-attachment")
	require.NoError(t, err)
	require.Nil(t, missing)
	many, err := r.GetAttachmentsByIDs(ctx, []string{id, "no-such-attachment"})
	require.NoError(t, err)
	require.Len(t, many, 1)

	q, err := r.GetQuestionByID(ctx, "no-such-question")
	require.NoError(t, err)
	require.Nil(t, q)
	_, err = r.GetQuestionByID(ctx, "")
	require.EqualError(t, err, "question ID cannot be empty")

	_, err = Reads{}.GetAttachment(ctx, id)
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = Reads{}.GetQuestionByID(ctx, "q")
	require.ErrorIs(t, err, ErrNoDatabase)
}
