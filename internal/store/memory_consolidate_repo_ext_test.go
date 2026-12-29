// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/memory/memscope"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// memOwnerScope is the consolidation step's scope: one owner's own facts.
func memOwnerScope(actor string) memscope.ReadScope {
	return memOwnScope(actor, func(g *memscope.Grant) { g.OwnedOnly = true })
}

// The consolidation queries read threads and messages, not facts, so they
// cannot be narrowed by the scope predicate: they refuse any scope but one
// owner's, and an unsealed one.
func TestMemoryConsolidationQueriesNeedAnOwnerScope(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Now()
	for name, scope := range map[string]memscope.ReadScope{"a chat's": memOwnScope("ada"), "unsealed": {}} {
		_, err := store.ListLearnableMemoryThreads(ctx, env.ORM, scope, store.MemoryLearnableFilter{Cut: now})
		require.Error(t, err, name)
		_, err = store.OldestUnlearnedMemoryActivity(ctx, env.ORM, scope, store.MemoryLearnableFilter{Cut: now})
		require.Error(t, err, name)
		_, err = store.GetMemoryThreadText(ctx, env.ORM, scope, "c", "t", now, 10)
		require.Error(t, err, name)
		_, err = store.MemoryThreadQuotes(ctx, env.ORM, scope, "c", "t", now, "quote")
		require.Error(t, err, name)
		require.Error(t, store.UpsertMemoryEpisode(ctx, env.ORM, scope, &store.MemoryEpisode{OwnerUserID: "ada"}), name)
		require.Error(t, store.RecordMemoryConsolidation(ctx, env.ORM, scope, now, nil, ""), name)
		_, err = store.CountDueMemoryItems(ctx, env.ORM, scope)
		require.Error(t, err, name)
		_, err = store.SweepMemoryNearDuplicates(ctx, env.ORM, scope, now, 0.7, 20)
		require.Error(t, err, name)
	}
	// A thread of a chat the owner does not own is not found (the memory
	// tests' leak matrix covers another person's real chat).
	_, err := store.GetMemoryThreadText(ctx, env.ORM, memOwnerScope("bob"), "ada-chat", "ada-thread", now, 10)
	require.True(t, svcerr.IsNotFound(err), "%v", err)
}

// The near-duplicate sweep flags the owner's near-identical active facts in
// one scope and namespace once, and never another person's.
func TestSweepMemoryNearDuplicates(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	ada := memOwnScope("ada")
	write := func(owner, ns, subject, body string) string {
		t.Helper()
		row, _, err := store.InsertMemoryItem(ctx, env.ORM, memOwnScope(owner), store.MemoryWrite{Item: memFact(owner, ns, subject, body)})
		require.NoError(t, err)
		return row.ID
	}
	a := write("ada", "general", "Database", "The API runs Postgres 16 in production")
	b := write("ada", "general", "Database version", "The API runs Postgres 16 in production today")
	write("ada", "gtm", "Database", "The API runs Postgres 16 in production")
	write("ada", "general", "Lunch", "Tacos on Tuesday")
	write("bob", "general", "Database", "The API runs Postgres 16 in production")

	n, err := store.SweepMemoryNearDuplicates(ctx, env.ORM, memOwnerScope("ada"), time.Now().Add(-time.Hour), 0.7, 20)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, 1, memCount(t, env, `SELECT count(*) FROM memory_review_flags WHERE kind = 'duplicate'
		AND LEAST(a_id, b_id) = LEAST($1, $2) AND GREATEST(a_id, b_id) = GREATEST($1, $2)`, a, b))
	n, err = store.SweepMemoryNearDuplicates(ctx, env.ORM, memOwnerScope("ada"), time.Now().Add(-time.Hour), 0.7, 20)
	require.NoError(t, err)
	require.Zero(t, n, "a pair is flagged once")

	dup, err := store.FindMemoryNearDuplicate(ctx, env.ORM, ada, a, 0.7)
	require.NoError(t, err)
	require.Equal(t, b, dup)
}

// The newest messages of a thread with a huge history and many small
// sub-agents are found without reading the history: each thread is read from
// the end of idx_messages_thread_seq.
func TestMemoryRecentMessagesDoNotReadTheHistory(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	mustExec(t, env, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
		VALUES ('c', 'c', $1, $2, now(), now(), now())`, storetest.SeedProjectID, storetest.SeedUserID)
	mustExec(t, env, `INSERT INTO threads (id, chat_id, origin, created_at) VALUES ('t-0', 'c', 'main', now())`)
	mustExec(t, env, `INSERT INTO threads (id, chat_id, origin, parent_thread_id, created_at)
		SELECT 't-' || n, 'c', 'spawn', 't-0', now() FROM generate_series(1, 60) n`)
	mustExec(t, env, `INSERT INTO context_windows (id, thread_id, sequence, created_at) SELECT id || '-cw', id, 1, now() FROM threads WHERE chat_id = 'c'`)
	// Every 25th message is one of the sub-agents' (20 each), the rest t-0's.
	mustExec(t, env, `INSERT INTO messages (id, chat_id, ordinal, thread_id, context_window_id, role, created_at, updated_at, seq)
		SELECT 'm-' || s, 'c', s, th, th || '-cw', 2, now() - (30000 - s) * interval '1 second', now(), s
		FROM (SELECT s, CASE WHEN s % 25 = 0 THEN 't-' || (s / 25) % 60 + 1 ELSE 't-0' END AS th FROM generate_series(1, 30000) s) x`)
	// The test server commits asynchronously, and VACUUM marks no page visible
	// whose commit is not flushed. ANALYZE's synchronous commit flushes it, so
	// the index alone answers here as it does in production.
	tx, err := env.SQL.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec(`SET LOCAL synchronous_commit = on`)
	require.NoError(t, err)
	_, err = tx.Exec(`ANALYZE chats, threads, messages`)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	mustExec(t, env, `VACUUM messages`)

	var lines []string
	require.NoError(t, env.ORM.Bun().NewRaw(`EXPLAIN (ANALYZE, TIMING OFF, FORMAT JSON) `+store.MemoryRecentMessagesSQL,
		"t-0", "c", storetest.SeedUserID, time.Now().Add(time.Hour), store.MemoryTouchedMessages).Scan(ctx, &lines))
	text := strings.Join(lines, "\n")
	var plan []struct{ Plan planNode }
	require.NoError(t, json.Unmarshal([]byte(text), &plan))
	require.Contains(t, text, "idx_messages_thread_seq")
	require.Contains(t, text, "messages_chat_seq_key")
	// From the index 1000 of t-0 and all 1200 of the sub-agents, then the rows of
	// 1000, and the threads.
	read := plan[0].Plan.read()
	t.Logf("%.0f rows read", read)
	require.Greater(t, read, 1000.0)
	require.Less(t, read, 4000.0, text)

	var got []string
	require.NoError(t, env.ORM.Bun().NewRaw(store.MemoryRecentMessagesSQL, "t-0", "c", storetest.SeedUserID, time.Now().Add(time.Hour), store.MemoryTouchedMessages).Scan(ctx, &got))
	require.Len(t, got, store.MemoryTouchedMessages)
	require.Equal(t, 0, memCount(t, env, `SELECT count(*) FROM unnest($1::text[]) id JOIN messages m USING (id) WHERE m.seq <= 29000`, "{"+strings.Join(got, ",")+"}"))
}
