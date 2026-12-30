// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"io/fs"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	forgedb "github.com/reliant-labs/reliant/db"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The reconciler lists the calls with a process to ask about on every pass,
// from a table that is nearly all ended calls. Both reads, the calls that run
// in the background and those that were over before their process, must find
// their few rows through a partial index: on the statistics the migrations
// leave, when no process has been followed yet, and on later ones.
func TestBackgroundedProcessListReadsNoEndedCalls(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const chat = "background-plan-chat"
	seedPurgeChat(t, env, storetest.SeedUserID, storetest.SeedProjectID, chat)
	mustExec(t, env, `INSERT INTO tool_calls (id, chat_id, tool_name, input, status, background_process_id, daemon_id, requested_at, completed_at, created_at, updated_at)
		SELECT 'plan-ended-' || n, $1, 'shell', jsonb_build_object('command', repeat(md5(n::text), 30)), 3, 'p-' || n, 'd-1', now(), now(), now(), now() FROM generate_series(1, 20000) n`, chat)
	mustExec(t, env, `INSERT INTO tool_calls (id, chat_id, tool_name, status, background_process_id, daemon_id, requested_at, created_at, updated_at)
		SELECT 'plan-running-' || n, $1, 'shell', 6, 'p-' || n, 'd-1', now(), now(), now() FROM generate_series(1, 5) n`, chat)

	readsByIndex := func(when string) {
		t.Helper()
		var plan []string
		require.NoError(t, env.ORM.Bun().NewRaw(`EXPLAIN `+store.ListBackgroundedProcessToolCallsSQL).Scan(ctx, &plan))
		text := strings.Join(plan, "\n")
		t.Log(when + "\n" + text)
		require.NotContains(t, text, "Seq Scan on tool_calls", when)
		require.Contains(t, text, "idx_tool_calls_chat_live", when)
		require.Contains(t, text, "idx_tool_calls_process_followed", when)
	}
	// As a database is migrated: the older columns have statistics, and the
	// new one has those of its migration.
	var older string
	require.NoError(t, env.ORM.Bun().NewRaw(`SELECT string_agg(quote_ident(attname), ', ') FROM pg_attribute
		WHERE attrelid = 'tool_calls'::regclass AND attnum > 0 AND NOT attisdropped AND attname <> 'process_followed_since'`).Scan(ctx, &older))
	mustExec(t, env, `ANALYZE tool_calls (`+older+`)`)
	files, err := fs.Glob(forgedb.MigrationsFS, "migrations/*_tool_calls_process_followed_statistics.up.sql")
	require.NoError(t, err)
	require.Len(t, files, 1)
	migration, err := forgedb.MigrationsFS.ReadFile(files[0])
	require.NoError(t, err)
	mustExec(t, env, string(migration))
	readsByIndex("migrated, nothing followed")
	mustExec(t, env, `UPDATE tool_calls SET process_followed_since = now() WHERE id IN ('plan-ended-1', 'plan-ended-2')`)
	readsByIndex("migrated, two followed")
	mustExec(t, env, `ANALYZE tool_calls`)
	readsByIndex("analyzed with two followed")

	calls, err := store.ListBackgroundedProcessToolCalls(ctx, env.ORM)
	require.NoError(t, err)
	over := 0
	for _, call := range calls {
		if call.FollowedSince != nil {
			over++
		}
	}
	require.Len(t, calls, 7)
	require.Equal(t, 2, over)
}
