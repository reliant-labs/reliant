// Copyright (c) 2026 Reliant Labs
package accountpurge_test

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/accountpurge/purgetest"
	"github.com/reliant-labs/reliant/internal/db"
)

const (
	insertRunSQL = `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, state, stop_reason) VALUES ($1, $2, 'agent', $1, $3, 2, 0)`
	// What a run writes as it goes: an update of its chat, and a step.
	insertUpdateSQL = `INSERT INTO chat_updates (id, chat_id, sequence_number, update_type, entity_id, data, created_at) VALUES ($1 || '-upd', $1, 1, 2, 'ent', '{}', $2)`
	insertStepSQL   = `INSERT INTO step_executions (id, workflow_id, step_id, activity_name, created_at) VALUES ($1 || '-step', $1, 'step', 'CallLLM', $2)`
)

// A run or a tool call that has not heard of the deletion cannot write to a
// chat that went with the account, another person's chat in the user's project
// included. Everyone else's runs go on writing.
func TestPurge_ALateWriteToADeletedChatIsRefused(t *testing.T) {
	repo, d, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	project, own := seedChatOwner(t, d, "user-gone")
	keptProject, kept := seedChatOwner(t, d, "user-kept")
	// Each person's chat in the other's project.
	const guest, away = "chat-guest", "chat-away"
	mustExec(t, d, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
		VALUES ($1, $1, $2, 'user-kept', $5, $5, $5), ($3, $3, $4, 'user-gone', $5, $5, $5)`,
		guest, project, away, keptProject, chatTablesNow)
	for _, chat := range []string{own, guest, away, kept} {
		mustExec(t, d, insertRunSQL, chat+"-run", chat, chatTablesNow)
	}

	_, err := purgetest.New(t, repo).Purge(t.Context(), "user-gone")
	require.NoError(t, err)

	write := func(sql string, args ...any) error {
		_, err := d.Exec(sql, args...)
		return err
	}
	for _, chat := range []string{own, guest, away} {
		require.ErrorContains(t, write(insertUpdateSQL, chat, chatTablesNow), "was deleted", chat)
		require.ErrorContains(t, write(insertRunSQL, chat+"-new", chat, chatTablesNow), "was deleted", chat)
		require.ErrorContains(t, write(insertStepSQL, chat+"-run", chatTablesNow), "was deleted", chat)
	}
	require.NoError(t, write(insertUpdateSQL, kept, chatTablesNow))
	require.NoError(t, write(insertStepSQL, kept+"-run", chatTablesNow))
}

// A write in flight when the purge starts is waited for, and its row goes too.
func TestPurge_WaitsForAWriteInFlightAndDeletesItsRow(t *testing.T) {
	repo, d, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	_, chat := seedChatOwner(t, d, "user-gone")
	tx, err := d.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec(insertRunSQL, "run-late", chat, chatTablesNow)
	require.NoError(t, err)

	purged := make(chan error, 1)
	purger := purgetest.New(t, repo)
	go func() {
		_, err := purger.Purge(context.WithoutCancel(t.Context()), "user-gone")
		purged <- err
	}()
	testkit.Eventually(t, "the purge waits for the write", func() bool {
		var waiting bool
		return d.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting) == nil && waiting
	})
	require.NoError(t, tx.Commit())
	require.NoError(t, testkit.Receive(t, "the purge", purged))

	var left int
	require.NoError(t, d.QueryRow(`SELECT count(*) FROM workflows WHERE id = 'run-late'`).Scan(&left))
	assert.Zero(t, left)
}
