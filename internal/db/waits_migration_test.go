// Copyright (c) 2025 Reliant Labs
package db

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

func TestWaitsMigrationUpgradeKeepsExistingRows(t *testing.T) {
	testkit.Slow(t, "builds a database through BASE's waits migration, then upgrades it")
	t.Parallel()

	// This version is already on BASE. Keeping it fixed detects both moving
	// the migration and adding a second copy that replays CREATE TABLE.
	dsn, raw := schemaAt(t, 20261216171834)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := raw.Exec(q, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO projects (id, user_id, name, path, created_at, updated_at, last_active)
		VALUES ('wait-project', 'wait-user', 'p', '/wait-project', now(), now(), now())`)
	exec(`INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
		VALUES ('wait-chat', 't', 'wait-project', 'wait-user', now(), now(), now())`)
	exec(`INSERT INTO waits (id, org_id, user_id, chat_id, thread_id, tool_call_id, title, mode, conditions, deadline, state)
		VALUES ('w_existing', 'wait-org', 'wait-user', 'wait-chat', 'main', 'call-1', 'existing wait', 'any', '[]', '2027-01-01', 'open')`)
	exec(`INSERT INTO wait_watches (wait_id, provider, resource, family)
		VALUES ('w_existing', 'github', 'repo-1', 'pull_request')`)

	_, err := migrate(dsn)
	require.NoError(t, err, "upgrade must not replay the waits CREATE statements")
	require.Equal(t, latestEmbedded(t), migrationState(t, raw).Version)
	require.Equal(t, 1, countRows(t, raw, `SELECT count(*) FROM waits
		WHERE id = 'w_existing' AND title = 'existing wait' AND state = 'open'
		AND outcome IS NULL AND deadline = '2027-01-01'::timestamptz`))
	require.Equal(t, 1, countRows(t, raw, `SELECT count(*) FROM wait_watches
		WHERE wait_id = 'w_existing' AND provider = 'github' AND resource = 'repo-1' AND family = 'pull_request'`))

	// All closed sets and lifecycle constraints still hold after an upgrade.
	for _, tc := range []struct {
		name, query, constraint string
	}{
		{"mode", `UPDATE waits SET mode = 'invalid'`, "waits_mode_check"},
		{"state", `UPDATE waits SET state = 'invalid', outcome = 'met'`, "waits_state_check"},
		{"outcome", `UPDATE waits SET state = 'resolved', outcome = 'invalid'`, "waits_outcome_check"},
		{"open outcome", `UPDATE waits SET outcome = 'met'`, "waits_outcome_matches_state"},
		{"resolved outcome", `UPDATE waits SET state = 'resolved'`, "waits_outcome_matches_state"},
		{"terminal schedule", `UPDATE waits SET state = 'cancelled', outcome = 'cancelled', next_check_at = now()`, "waits_next_check_only_pending"},
		{"delivery time", `UPDATE waits SET state = 'delivered', outcome = 'met'`, "waits_delivered_has_time"},
		{"tool call deduplication", `INSERT INTO waits (id, org_id, user_id, chat_id, thread_id, tool_call_id, title, mode, conditions, deadline, state)
			SELECT 'w_duplicate', org_id, user_id, chat_id, thread_id, tool_call_id, title, mode, conditions, deadline, state FROM waits`, "waits_chat_tool_call_key"},
		{"watch deduplication", `INSERT INTO wait_watches SELECT * FROM wait_watches`, "wait_watches_pkey"},
		{"watch foreign key", `INSERT INTO wait_watches VALUES ('missing', 'github', 'repo-1', 'push')`, "wait_watches_wait_id_fkey"},
		{"chat foreign key", `UPDATE waits SET chat_id = 'missing'`, "waits_chat_id_fkey"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := raw.Exec(tc.query)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.constraint)
		})
	}

	// A valid lifecycle remains writable, and deleting the chat cascades
	// through the wait to its routing keys.
	exec(`UPDATE waits SET state = 'resolved', outcome = 'met', resolved_at = now()`)
	exec(`UPDATE waits SET state = 'delivered', delivered_at = now()`)
	exec(`DELETE FROM chats WHERE id = 'wait-chat'`)
	require.Zero(t, countRows(t, raw, `SELECT count(*) FROM waits`))
	require.Zero(t, countRows(t, raw, `SELECT count(*) FROM wait_watches`))
}
