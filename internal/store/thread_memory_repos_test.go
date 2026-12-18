package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The repos whose memory a thread carries in full only ever grow, so a
// thread's memory prefix never flaps between a repo's full memory and its
// index entry; and a turn that adds nothing writes nothing.
func TestRecordThreadMemoryRepos_GrowsOnlyAndIsChatScoped(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	require.NoError(t, store.InsertChat(ctx, env.ORM, convChat("repos-chat", time.Now().UTC())))
	_, err := store.InsertThread(ctx, env.ORM, &core.Thread{ID: "repos-thread", ChatID: "repos-chat"})
	require.NoError(t, err)

	got, err := store.RecordThreadMemoryRepos(ctx, env.ORM, "repos-chat", "repos-thread", nil)
	require.NoError(t, err)
	require.Empty(t, got, "a new thread works in no repo yet")

	got, err = store.RecordThreadMemoryRepos(ctx, env.ORM, "repos-chat", "repos-thread", []string{"reliant", "forge"})
	require.NoError(t, err)
	require.Equal(t, []string{"forge", "reliant"}, got, "sorted")

	var before, after string
	require.NoError(t, env.ORM.Bun().NewRaw("SELECT xmin::text FROM threads WHERE id = 'repos-thread'").Scan(ctx, &before))
	got, err = store.RecordThreadMemoryRepos(ctx, env.ORM, "repos-chat", "repos-thread", []string{"forge"})
	require.NoError(t, err)
	require.Equal(t, []string{"forge", "reliant"}, got, "a turn that names fewer repos removes none")
	require.NoError(t, env.ORM.Bun().NewRaw("SELECT xmin::text FROM threads WHERE id = 'repos-thread'").Scan(ctx, &after))
	require.Equal(t, before, after, "nothing new: no write")

	got, err = store.RecordThreadMemoryRepos(ctx, env.ORM, "repos-chat", "repos-thread", []string{"control-plane", "reliant"})
	require.NoError(t, err)
	require.Equal(t, []string{"control-plane", "forge", "reliant"}, got)

	_, err = store.RecordThreadMemoryRepos(ctx, env.ORM, "other-chat", "repos-thread", []string{"x"})
	require.Error(t, err, "scoped to the thread's chat")
	_, err = store.RecordThreadMemoryRepos(ctx, env.ORM, "repos-chat", "missing", []string{"x"})
	require.Error(t, err)
}
