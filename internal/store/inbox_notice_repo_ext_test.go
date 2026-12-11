// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

func notice(id, userID, key string, at time.Time) *core.InboxNotice {
	return &core.InboxNotice{
		ID: id, UserID: userID, SenderUserID: userID, ChatID: "notice-chat", RunID: "notice-run",
		ProjectID: storetest.SeedProjectID, WorkflowName: "gtm-founder-reminders",
		Title: "Digest " + id, BodyMD: "**body** " + id, DedupeKey: key,
		CreatedAt: at, ExpiresAt: at.Add(30 * 24 * time.Hour),
	}
}

func TestInboxNotices(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	require.NoError(t, store.InsertChat(ctx, env.ORM, convChat("notice-chat", at)))

	id, created, err := store.InsertInboxNotice(ctx, env.ORM, notice("n-1", storetest.SeedUserID, "week-1", at))
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, "n-1", id)

	// The same key to the same recipient is the notice already stored.
	id, created, err = store.InsertInboxNotice(ctx, env.ORM, notice("n-1b", storetest.SeedUserID, "week-1", at.Add(time.Minute)))
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, "n-1", id)

	// No key never dedupes.
	for _, nid := range []string{"n-2", "n-3"} {
		_, created, err = store.InsertInboxNotice(ctx, env.ORM, notice(nid, storetest.SeedUserID, "", at.Add(2*time.Minute)))
		require.NoError(t, err)
		assert.True(t, created)
	}
	// Expired, and another person's.
	expired := notice("n-old", storetest.SeedUserID, "", at.Add(-60*24*time.Hour))
	expired.ExpiresAt = at.Add(-time.Minute)
	_, _, err = store.InsertInboxNotice(ctx, env.ORM, expired)
	require.NoError(t, err)
	_, _, err = store.InsertInboxNotice(ctx, env.ORM, notice("n-other", "someone-else", "week-1", at))
	require.NoError(t, err)

	got, err := store.ListInboxNotices(ctx, env.ORM, storetest.SeedUserID, time.Now().UTC(), 10)
	require.NoError(t, err)
	ids := make([]string, len(got))
	for i, n := range got {
		ids[i] = n.ID
	}
	assert.Equal(t, []string{"n-2", "n-3", "n-1"}, ids, "the recipient's live notices, newest first")
	assert.Equal(t, "**body** n-1", got[2].BodyMD)
	assert.True(t, got[2].ChatLive)
	assert.Equal(t, "chat notice-chat", got[2].ChatTitle)
	assert.NotEmpty(t, got[2].ProjectName)

	got, err = store.ListInboxNotices(ctx, env.ORM, storetest.SeedUserID, time.Now().UTC(), 1)
	require.NoError(t, err)
	assert.Len(t, got, 1, "limit applies")

	n, err := store.CountRunInboxNotices(ctx, env.ORM, "notice-run")
	require.NoError(t, err)
	assert.Equal(t, 5, n, "every notice the run sent, to anyone")

	_, err = store.ListInboxNotices(ctx, env.ORM, "", time.Now(), 10)
	assert.Error(t, err, "an empty recipient fails closed")
	_, _, err = store.InsertInboxNotice(ctx, env.ORM, notice("n-x", "", "", at))
	assert.Error(t, err)
}
