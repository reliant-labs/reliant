// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"fmt"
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

func TestInboxNoticeConcurrentCapAndRetry(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	for i := 0; i < core.InboxNoticesPerRun-1; i++ {
		_, created, err := store.InsertInboxNotice(ctx, env.ORM, notice(fmt.Sprintf("seed-%d", i), storetest.SeedUserID, "", at))
		require.NoError(t, err)
		require.True(t, created)
	}
	type result struct {
		id      string
		created bool
		err     error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for _, key := range []string{"left", "right"} {
		go func(key string) {
			<-start
			id, created, err := store.InsertInboxNotice(ctx, env.ORM, notice(key, storetest.SeedUserID, key, at))
			results <- result{id, created, err}
		}(key)
	}
	close(start)
	var winner string
	successes := 0
	for range 2 {
		r := <-results
		if r.err == nil {
			require.True(t, r.created)
			winner = r.id
			successes++
		} else {
			require.Contains(t, r.err.Error(), "already sent 20 notices")
			require.False(t, r.created)
		}
	}
	require.Equal(t, 1, successes)
	count, err := store.CountRunInboxNotices(ctx, env.ORM, "notice-run")
	require.NoError(t, err)
	require.Equal(t, core.InboxNoticesPerRun, count)
	id, created, err := store.InsertInboxNotice(ctx, env.ORM, notice("retry", storetest.SeedUserID, winner, at))
	require.NoError(t, err)
	assert.Equal(t, winner, id)
	assert.False(t, created)
}

func TestInboxNoticeDismissalsBeforeLimit(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	older := notice("older", storetest.SeedUserID, "", at)
	_, _, err := store.InsertInboxNotice(ctx, env.ORM, older)
	require.NoError(t, err)
	var dismissed []string
	for i := 0; i < 50; i++ {
		n := notice(fmt.Sprintf("new-%d", i), storetest.SeedUserID, "", at.Add(time.Minute))
		n.RunID = n.ID
		_, _, err := store.InsertInboxNotice(ctx, env.ORM, n)
		require.NoError(t, err)
		dismissed = append(dismissed, "notice:"+n.ID)
	}
	require.NoError(t, store.DismissInboxItems(ctx, env.ORM, storetest.SeedUserID, dismissed, at))
	// Another recipient's dismissal must not hide this person's notice.
	require.NoError(t, store.DismissInboxItems(ctx, env.ORM, "someone-else", []string{"notice:older"}, at))
	got, err := store.ListInboxNotices(ctx, env.ORM, storetest.SeedUserID, at.Add(time.Hour), 50)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "older", got[0].ID)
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
