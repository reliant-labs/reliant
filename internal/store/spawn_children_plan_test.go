// Copyright (c) 2027 Reliant Labs
package store_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// A turn lists its thread's spawn calls before the model call. In a long
// thread they are a few among thousands of calls: the read must find them
// through the index that holds nothing else, whether the plan is made for the
// thread or for any thread.
func TestListSpawnChildrenReadsOnlySpawnCalls(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const chat, thread = "spawn-plan-chat", "spawn-plan-chat-t"
	seedPurgeChat(t, env, storetest.SeedUserID, storetest.SeedProjectID, chat)
	// The long thread: every 500th call is a spawn, the newest written first.
	mustExec(t, env, `INSERT INTO tool_calls (id, chat_id, thread_id, tool_name, input, status, requested_at, completed_at, created_at, updated_at)
		SELECT 'plan-call-' || n, $1, $2, CASE WHEN n % 500 = 0 THEN 'spawn' ELSE 'shell' END, jsonb_build_object('command', repeat(md5(n::text), 10)), 3,
		       now() - n * interval '1 second', now(), now(), now() FROM generate_series(1, 20000) n`, chat, thread)
	// Other threads of the chat, with spawns of their own.
	mustExec(t, env, `INSERT INTO threads (id, chat_id, origin, created_at) SELECT 'plan-thread-' || n, $1, 'root', now() FROM generate_series(1, 100) n`, chat)
	mustExec(t, env, `INSERT INTO tool_calls (id, chat_id, thread_id, tool_name, status, requested_at, completed_at, created_at, updated_at)
		SELECT 'plan-other-' || n, $1, 'plan-thread-' || (n % 100 + 1), CASE WHEN n % 10 = 0 THEN 'spawn' ELSE 'shell' END, 3, now(), now(), now(), now() FROM generate_series(1, 5000) n`, chat)
	mustExec(t, env, `ANALYZE tool_calls`)

	conn, err := env.SQL.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.ExecContext(ctx, `PREPARE spawn_children(text) AS `+strings.ReplaceAll(store.ListSpawnChildrenForThreadSQL, "?0", "$1"))
	require.NoError(t, err)
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		_, err := conn.ExecContext(ctx, `SET plan_cache_mode = `+mode)
		require.NoError(t, err)
		rows, err := conn.QueryContext(ctx, `EXPLAIN (ANALYZE, BUFFERS) EXECUTE spawn_children('`+thread+`')`)
		require.NoError(t, err)
		var lines []string
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			lines = append(lines, line)
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
		plan := strings.Join(lines, "\n")
		t.Log(mode + "\n" + plan)
		require.Contains(t, plan, "idx_tool_calls_thread_spawn", mode)
		require.NotContains(t, plan, "idx_tool_calls_thread_id", mode)
		require.NotContains(t, plan, "Seq Scan on tool_calls", mode)
	}

	children, err := store.ListSpawnChildren(ctx, env.ORM, thread)
	require.NoError(t, err)
	require.Len(t, children, 40)
	for i := 1; i < len(children); i++ {
		require.True(t, children[i-1].RequestedAt.Before(children[i].RequestedAt), "oldest first")
	}
}
