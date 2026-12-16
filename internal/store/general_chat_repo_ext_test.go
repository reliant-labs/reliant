package store_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/stretchr/testify/require"
)

func TestEnsureGeneralChatProjectConcurrentAndScoped(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	const n = 8
	ids := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ids[i], errs[i] = store.EnsureGeneralChatProject(ctx, env.ORM, "user", "org-a")
		}(i)
	}
	wg.Wait()
	for i := range ids {
		require.NoError(t, errs[i])
		require.Equal(t, ids[0], ids[i])
	}
	other, err := store.EnsureGeneralChatProject(ctx, env.ORM, "user", "org-b")
	require.NoError(t, err)
	require.NotEqual(t, ids[0], other)
	otherUser, err := store.EnsureGeneralChatProject(ctx, env.ORM, "other", "org-a")
	require.NoError(t, err)
	require.NotEqual(t, ids[0], otherUser)
	p, err := store.GetProject(ctx, env.ORM, ids[0])
	require.NoError(t, err)
	require.True(t, p.SystemGeneralChat)
	require.True(t, p.NoCheckout)
	var count int
	require.NoError(t, env.SQL.QueryRowContext(ctx, `SELECT count(*) FROM worktrees WHERE project_id = $1 AND is_main`, ids[0]).Scan(&count))
	require.Equal(t, 1, count)

	at := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	chat := &core.Chat{ID: "general-chat-marker", UserID: "user", ProjectID: ids[0], GeneralChat: true, CreatedAt: at, UpdatedAt: at, LastActive: at}
	require.NoError(t, store.InsertChat(ctx, env.ORM, chat))
	read, err := store.GetChat(ctx, env.ORM, chat.ID)
	require.NoError(t, err)
	require.True(t, read.GeneralChat)
	listed, err := store.ListChats(ctx, env.ORM, core.ChatFilters{UserID: "user"})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.True(t, listed[0].GeneralChat)
}
