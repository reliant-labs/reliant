// Copyright (c) 2026 Reliant Labs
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

// What placing a new chat weighs about each machine: its state now, whatever
// started its live runs, and when the owner last started a chat on it.
func TestListMachineLoads(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	mustExec(t, env, `INSERT INTO daemons (id, user_id, is_default, storage_state, created_at, updated_at) VALUES
		('ml-busy', 'test-user', true, '{"disk":1}', now(), now()),
		('ml-idle', 'test-user', false, '', now(), now()),
		('ml-gone', 'test-user', false, '', now(), now()),
		('ml-never', 'test-user', false, '', now(), now()),
		('ml-foreign', 'someone-else', false, '', now(), now())`)
	mustExec(t, env, `INSERT INTO daemon_attachment (daemon_id, user_id, source, attached_at, last_stream_activity, upgrade_state, health_state, resource_stats) VALUES
		('ml-busy', 'test-user', 'inbound', now() - interval '1 hour', now(), $1, $2, '{"machine":{"cpus":48}}'),
		('ml-idle', 'test-user', 'inbound', now() - interval '1 hour', now(), '', '', '{"machine":{"cpus":16}}'),
		('ml-gone', 'test-user', 'inbound', now() - interval '1 hour', now() - interval '10 minutes', '', '', '')`,
		"drained", string(core.MachineHealthDegraded))
	mustExec(t, env, `INSERT INTO project_daemons (project_id, daemon_id, path, verified_at) VALUES
		('test-project', 'ml-busy', '/w', now()),
		('test-project', 'ml-idle', '/w', now() - interval '2 hours'),
		('test-project', 'ml-gone', '/w', now())`)
	// Two live runs on ml-busy, neither placed by a pool, and one finished.
	mustExec(t, env, `INSERT INTO chats (id, title, project_id, user_id, state, created_at, updated_at, last_active, unread, no_machine, active_daemon_id) VALUES
		('ml-1', 'c', 'test-project', 'test-user', 1, now() - interval '3 hours', now(), now(), 0, false, 'ml-busy'),
		('ml-2', 'c', 'test-project', 'test-user', 1, now() - interval '1 hour', now(), now(), 0, false, 'ml-busy'),
		('ml-3', 'c', 'test-project', 'test-user', 1, now() - interval '2 hours', now(), now(), 0, false, 'ml-busy'),
		('ml-4', 'c', 'test-project', 'test-user', 1, now() - interval '2 hours', now(), now(), 0, true, NULL)`)
	mustExec(t, env, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, state, stop_reason, owner_user_id) VALUES
		('ml-1', 'ml-1', 'wf', 'ml-1', now(), 2, 0, 'test-user'),
		('ml-2', 'ml-2', 'wf', 'ml-2', now(), 2, 0, 'test-user'),
		('ml-3', 'ml-3', 'wf', 'ml-3', now(), 3, 1, 'test-user'),
		('ml-4', 'ml-4', 'wf', 'ml-4', now(), 2, 0, 'test-user')`)

	rows, err := store.ListMachineLoads(ctx, env.ORM, "test-user", "test-project",
		[]string{"ml-busy", "ml-idle", "ml-gone", "ml-never", "ml-foreign", "ml-missing"})
	require.NoError(t, err)
	got := map[string]core.MachineLoadRow{}
	for _, r := range rows {
		got[r.DaemonID] = r
	}
	require.Len(t, got, 4, "another user's machine is not weighed")

	busy := got["ml-busy"]
	require.False(t, busy.LastChatAt.IsZero())
	var newest time.Time
	require.NoError(t, env.SQL.QueryRowContext(ctx, `SELECT created_at FROM chats WHERE id = 'ml-2'`).Scan(&newest))
	require.True(t, busy.LastChatAt.Equal(newest), "the newest chat, not the newest row: %s vs %s", busy.LastChatAt, newest)
	busy.LastChatAt = got["ml-idle"].LastChatAt
	require.Equal(t, core.MachineLoadRow{
		DaemonID: "ml-busy", IsDefault: true, Connected: true, Verified: true, Restarting: true, Degraded: true,
		StorageState: `{"disk":1}`, LiveRuns: 2, CPUs: 48,
	}, busy)
	require.Equal(t, core.MachineLoadRow{DaemonID: "ml-idle", Connected: true, CPUs: 16}, got["ml-idle"],
		"a checkout last seen before the machine connected is not verified")
	require.Equal(t, core.MachineLoadRow{DaemonID: "ml-gone", Verified: true}, got["ml-gone"])
	require.Equal(t, core.MachineLoadRow{DaemonID: "ml-never"}, got["ml-never"])

	rows, err = store.ListMachineLoads(ctx, env.ORM, "test-user", "test-project", nil)
	require.NoError(t, err)
	require.Empty(t, rows)
}
