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

func TestThreadAmbientMemoryExclusionMonotonicLineage(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	require.NoError(t, store.InsertChat(ctx, env.ORM, convChat("memory-chat", time.Now().UTC())))
	for _, item := range []struct{ id, parent string }{{"root", ""}, {"child", "root"}, {"grandchild", "child"}, {"sibling", ""}} {
		var parent *string
		if item.parent != "" {
			parent = convStr(item.parent)
		}
		_, err := store.InsertThread(ctx, env.ORM, &core.Thread{ID: item.id, ChatID: "memory-chat", ParentThreadID: parent})
		require.NoError(t, err)
	}
	excluded, err := store.ResolveThreadAmbientMemoryExclusion(ctx, env.Repo.ORM(), "memory-chat", "root", false)
	require.NoError(t, err)
	require.False(t, excluded, "old/default rows preserve existing behavior")
	excluded, err = store.ResolveThreadAmbientMemoryExclusion(ctx, env.Repo.ORM(), "memory-chat", "root", true)
	require.NoError(t, err)
	require.True(t, excluded)
	for _, id := range []string{"root", "child", "grandchild"} {
		excluded, err = store.ResolveThreadAmbientMemoryExclusion(ctx, env.Repo.ORM(), "memory-chat", id, false)
		require.NoError(t, err)
		require.True(t, excluded, id)
		thread, err := store.GetThread(ctx, env.Repo.ORM(), id)
		require.NoError(t, err)
		require.True(t, thread.ExcludeAmbientMemory, "policy must latch, not just be computed transiently")
	}
	excluded, err = store.ResolveThreadAmbientMemoryExclusion(ctx, env.Repo.ORM(), "memory-chat", "sibling", false)
	require.NoError(t, err)
	require.False(t, excluded, "unrelated fresh thread keeps defaults")
	_, err = store.ResolveThreadAmbientMemoryExclusion(ctx, env.Repo.ORM(), "other-chat", "root", true)
	require.Error(t, err, "a policy write is scoped to the chat")

	// Cross-chat forks are legitimate lineage, not a missing ancestor.
	require.NoError(t, store.InsertChat(ctx, env.ORM, convChat("fork-chat", time.Now().UTC())))
	_, err = store.InsertThread(ctx, env.ORM, &core.Thread{ID: "cross-chat-fork", ChatID: "fork-chat", ParentThreadID: convStr("root")})
	require.NoError(t, err)
	excluded, err = store.ResolveThreadAmbientMemoryExclusion(ctx, env.Repo.ORM(), "fork-chat", "cross-chat-fork", false)
	require.NoError(t, err)
	require.True(t, excluded)

	// Once latched, a turn must not rewrite an already-true policy row.
	var before, after string
	require.NoError(t, env.ORM.Bun().NewRaw("SELECT xmin::text FROM threads WHERE id = 'root'").Scan(ctx, &before))
	excluded, err = store.ResolveThreadAmbientMemoryExclusion(ctx, env.Repo.ORM(), "memory-chat", "root", false)
	require.NoError(t, err)
	require.True(t, excluded)
	require.NoError(t, env.ORM.Bun().NewRaw("SELECT xmin::text FROM threads WHERE id = 'root'").Scan(ctx, &after))
	require.Equal(t, before, after, "already durable exclusions need no UPDATE")
}

func TestThreadAmbientMemoryExclusionDepthBoundary(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	require.NoError(t, store.InsertChat(ctx, env.ORM, convChat("depth-chat", time.Now().UTC())))
	_, err := env.ORM.Bun().NewRaw(`INSERT INTO threads
	 (id, chat_id, parent_thread_id, created_at, origin, exclude_ambient_memory)
	 SELECT 'depth-' || n, 'depth-chat', CASE WHEN n = 1 THEN NULL ELSE 'depth-' || (n - 1) END,
	 now(), 'node', n = 1 FROM generate_series(1, 257) n`).Exec(ctx)
	require.NoError(t, err)
	excluded, err := store.ResolveThreadAmbientMemoryExclusion(ctx, env.Repo.ORM(), "depth-chat", "depth-256", false)
	require.NoError(t, err, "a root at the bound is still proved")
	require.True(t, excluded)
	_, err = store.ResolveThreadAmbientMemoryExclusion(ctx, env.Repo.ORM(), "depth-chat", "depth-257", false)
	require.ErrorContains(t, err, "incomplete lineage", "even an excluded ancestor cannot hide traversal truncation")
}

// A branch whose source chat is gone is excluded, for its turns and for what
// memory learns from alike; no other missing parent is taken for one. On such a
// broken lineage the two differ: a turn fails, while learning looks for an
// exclusion only and finds none.
func TestThreadAmbientMemoryExclusionOfABranch(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	cases := []struct {
		id, chat, parent, origin string
		excluded, broken         bool
	}{
		{id: "source", chat: "source", origin: core.ThreadOriginNode},
		{id: "branch", chat: "branch", parent: "source", origin: core.ThreadOriginFork},
		{id: "left-out", chat: "left-out", origin: core.ThreadOriginNode, excluded: true},
		{id: "branch-of-left-out", chat: "branch-of-left-out", parent: "left-out", origin: core.ThreadOriginFork, excluded: true},
		{id: "orphan", chat: "orphan", parent: "gone", origin: core.ThreadOriginFork, excluded: true},
		{id: "branch-of-orphan", chat: "branch-of-orphan", parent: "orphan", origin: core.ThreadOriginFork, excluded: true},
		{id: "agent-of-orphan", chat: "orphan", parent: "orphan", origin: core.ThreadOriginSpawn, excluded: true},
		{id: "fork-in-chat", chat: "source", parent: "gone", origin: core.ThreadOriginFork, broken: true},
		{id: "agent-in-chat", chat: "source", parent: "gone", origin: core.ThreadOriginSpawn, broken: true},
		{id: "not-a-fork", chat: "not-a-fork", parent: "gone", origin: core.ThreadOriginNode, broken: true},
	}
	for i, c := range cases {
		if c.id == c.chat {
			require.NoError(t, store.InsertChat(ctx, env.ORM, convChat(c.chat, time.Now().UTC())))
			convWorkflow(t, env, c.id, c.chat, core.WorkflowState(0), core.WorkflowStopReason(0))
		}
		var parent *string
		if c.parent != "" {
			parent = convStr(c.parent)
		}
		_, err := store.InsertThread(ctx, env.ORM, &core.Thread{ID: c.id, ChatID: c.chat, ParentThreadID: parent, Origin: c.origin,
			ExcludeAmbientMemory: c.id == "left-out", CreatedAt: time.Now().UTC()})
		require.NoError(t, err)
		mustExec(t, env, `INSERT INTO context_windows (id, thread_id, sequence, created_at) VALUES ($1, $1, 1, now())`, c.id)
		mustExec(t, env, `INSERT INTO messages (id, chat_id, ordinal, thread_id, context_window_id, role, created_at, updated_at, seq)
			VALUES ($1, $2, 1, $1, $1, 1, now(), now(), $3)`, c.id, c.chat, i+1)
	}

	// Before the threads are resolved: that records what it finds on them.
	learnable, err := store.ListLearnableMemoryThreads(ctx, env.ORM, memOwnerScope(storetest.SeedUserID),
		store.MemoryLearnableFilter{Since: time.Now().Add(-time.Hour), Cut: time.Now().Add(time.Hour)})
	require.NoError(t, err)
	learns := map[string]bool{}
	for _, th := range learnable {
		learns[th.ThreadID] = true
	}
	for _, c := range cases {
		reads, readErr := store.ThreadExcludesAmbientMemory(ctx, env.ORM, c.chat, c.id)
		thread, err := store.GetThread(ctx, env.ORM, c.id)
		require.NoError(t, err)
		require.Equal(t, c.id == "left-out", thread.ExcludeAmbientMemory, "%s: reading records nothing", c.id)
		excluded, err := store.ResolveThreadAmbientMemoryExclusion(ctx, env.ORM, c.chat, c.id, false)
		if c.broken {
			require.ErrorContains(t, readErr, "incomplete lineage", c.id)
			require.ErrorContains(t, err, "incomplete lineage", c.id)
			require.True(t, learns[c.id], c.id)
			continue
		}
		require.NoError(t, readErr, c.id)
		require.Equal(t, c.excluded, reads, c.id)
		require.NoError(t, err, c.id)
		require.Equal(t, c.excluded, excluded, c.id)
		require.Equal(t, !c.excluded, learns[c.id], "%s: learned from", c.id)
		thread, err = store.GetThread(ctx, env.ORM, c.id)
		require.NoError(t, err)
		require.Equal(t, c.excluded, thread.ExcludeAmbientMemory, "%s: recorded", c.id)
	}

	// A chat that names no root run is not known to be a branch.
	mustExec(t, env, `UPDATE chats SET workflow_id = NULL WHERE id = 'branch-of-orphan'`)
	mustExec(t, env, `UPDATE threads SET parent_thread_id = 'gone', exclude_ambient_memory = false WHERE id = 'branch-of-orphan'`)
	_, err = store.ResolveThreadAmbientMemoryExclusion(ctx, env.ORM, "branch-of-orphan", "branch-of-orphan", false)
	require.ErrorContains(t, err, "incomplete lineage")
}
