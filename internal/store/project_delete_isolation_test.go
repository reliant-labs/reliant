// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// purgeContents is how many rows of each table a project's delete thins or
// deletes are stored under a chat.
func purgeContents(t *testing.T, env *storetest.Env, chat string) map[string]int {
	t.Helper()
	out := map[string]int{}
	for table, where := range map[string]string{
		"chats": "id = $1", "threads": "chat_id = $1", "messages": "chat_id = $1", "chat_updates": "chat_id = $1",
		"user_updates": "chat_id = $1", "workflows": "chat_id = $1", "node_observations": "chat_id = $1", "tool_call_usage": "chat_id = $1",
		"message_content_blocks": "message_id IN (SELECT id FROM messages WHERE chat_id = $1)",
		"step_executions":        "workflow_id IN (SELECT id FROM workflows WHERE chat_id = $1)",
	} {
		var n int
		require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM `+table+` WHERE `+where, chat).Scan(&n), table)
		out[table] = n
	}
	return out
}

// seedPurgeChat gives user's project a chat with three rows in each of the
// tables purgeContents counts under it.
func seedPurgeChat(t *testing.T, env *storetest.Env, user, project, chat string) {
	t.Helper()
	mustExec(t, env, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active) VALUES ($1, 'chat', $2, $3, now(), now(), now())`, chat, project, user)
	mustExec(t, env, `INSERT INTO threads (id, chat_id, origin, created_at) VALUES ($1 || '-t', $1, 'root', now())`, chat)
	mustExec(t, env, `INSERT INTO context_windows (id, thread_id, sequence, created_at) VALUES ($1 || '-cw', $1 || '-t', 1, now())`, chat)
	mustExec(t, env, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at) VALUES ($1 || '-w', $1, 'agent', 'main', now())`, chat)
	for _, q := range []string{
		`INSERT INTO messages (id, chat_id, ordinal, thread_id, context_window_id, role, created_at, updated_at, seq) SELECT $1 || '-m' || n, $1, n, $1 || '-t', $1 || '-cw', 1, now(), now(), n FROM generate_series(1, 3) n`,
		`INSERT INTO message_content_blocks (id, message_id, "position", block_type, content, created_at, updated_at) SELECT $1 || '-b' || n, $1 || '-m' || n, 0, 1, 'hello', now(), now() FROM generate_series(1, 3) n`,
		`INSERT INTO chat_updates (id, chat_id, sequence_number, update_type, entity_id, data, created_at) SELECT $1 || '-u' || n, $1, n, 2, 'ent', '{}', now() FROM generate_series(1, 3) n`,
		`INSERT INTO step_executions (id, workflow_id, step_id, activity_name, created_at) SELECT $1 || '-s' || n, $1 || '-w', 'step', 'CallLLM', now() FROM generate_series(1, 3) n`,
		`INSERT INTO node_observations (id, chat_id, workflow_id, step_id, attempt, created_at) SELECT $1 || '-o' || n, $1, $1 || '-w', 'step', n, now() FROM generate_series(1, 3) n`,
	} {
		mustExec(t, env, q, chat)
	}
	mustExec(t, env, `INSERT INTO user_updates (id, user_id, sequence_number, project_id, chat_id, update_type, entity_type, entity_id, data, created_at)
		SELECT $1 || '-uu' || n, $2, 1000 + n + (SELECT count(*) FROM user_updates WHERE user_id = $2), $3, $1, 1, 1, $1, '{}', now() FROM generate_series(1, 3) n`, chat, user, project)
	mustExec(t, env, `INSERT INTO tool_call_usage (id, attempt, user_id, chat_id, tool_name, tool_kind, location, outcome, created_at)
		SELECT $1 || '-tcu' || n, 1, $2, $1, 'shell', 'builtin', 'daemon', 'success', now() FROM generate_series(1, 3) n`, chat, user)
}

func seedPurgeProject(t *testing.T, env *storetest.Env, user, project string) {
	t.Helper()
	mustExec(t, env, `INSERT INTO projects (id, name, path, user_id, is_git_repo, created_at, updated_at, last_active, is_forge) VALUES ($1, $1, '/srv/' || $1, $2, true, now(), now(), now(), false)`, project, user)
}

// A project's delete removes that project's chats and nobody else's: not
// another user's, whose chats sort among them, nor the same user's in another
// project. Asked for by a user who does not own it, it removes nothing.
func TestDeleteUserProjectTouchesNoOtherProject(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedPurgeProject(t, env, "alice", "iso-doomed")
	seedPurgeProject(t, env, "alice", "iso-kept")
	seedPurgeProject(t, env, "bob", "iso-bob")
	var doomed []string
	kept := map[string]map[string]int{}
	for i := range 28 { // more than one batch of chats
		chat := fmt.Sprintf("iso-%02d-a", i)
		seedPurgeChat(t, env, "alice", "iso-doomed", chat)
		doomed = append(doomed, chat)
		if i%9 == 0 {
			for chat, p := range map[string][2]string{fmt.Sprintf("iso-%02d-b", i): {"bob", "iso-bob"}, fmt.Sprintf("iso-%02d-k", i): {"alice", "iso-kept"}} {
				seedPurgeChat(t, env, p[0], p[1], chat)
				kept[chat] = purgeContents(t, env, chat)
			}
		}
	}
	whole := purgeContents(t, env, doomed[0])

	require.NoError(t, store.DeleteUserProjectInSlices(ctx, env.ORM, "iso-doomed", "bob", 5, 5))
	for _, chat := range doomed {
		require.Equal(t, whole, purgeContents(t, env, chat), "another user's delete must remove nothing of %s", chat)
	}

	require.NoError(t, store.DeleteUserProjectInSlices(ctx, env.ORM, "iso-doomed", "alice", 5, 5))
	for _, chat := range doomed {
		for table, n := range purgeContents(t, env, chat) {
			require.Zero(t, n, "%s of %s", table, chat)
		}
	}
	for chat, want := range kept {
		require.Equal(t, want, purgeContents(t, env, chat), chat)
	}
	var projects int
	require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM projects WHERE id LIKE 'iso-%'`).Scan(&projects))
	require.Equal(t, 2, projects)
}

// A chat moved to another project while its batch is being thinned belongs to
// that project from then on: the slices after the move leave it whole.
func TestDeleteUserProjectLeavesAChatThatMovesAway(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedPurgeProject(t, env, "alice", "mv-doomed")
	seedPurgeProject(t, env, "alice", "mv-kept")
	seedPurgeChat(t, env, "alice", "mv-doomed", "mv-1-stays")
	seedPurgeChat(t, env, "alice", "mv-doomed", "mv-2-moves")
	want := purgeContents(t, env, "mv-2-moves")
	// The move lands with the first slice, which is of the other chat.
	mustExec(t, env, `CREATE FUNCTION mv_move() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		UPDATE chats SET project_id = 'mv-kept' WHERE id = 'mv-2-moves' AND project_id = 'mv-doomed';
		RETURN OLD; END $$`)
	mustExec(t, env, `CREATE TRIGGER mv_move BEFORE DELETE ON messages FOR EACH ROW WHEN (OLD.chat_id = 'mv-1-stays') EXECUTE FUNCTION mv_move()`)

	require.NoError(t, store.DeleteUserProjectInSlices(ctx, env.ORM, "mv-doomed", "alice", 1, 1))
	got := purgeContents(t, env, "mv-2-moves")
	// Not its feed entries from before the move: they name the project it was
	// in, and go with that project.
	delete(want, "user_updates")
	delete(got, "user_updates")
	require.Equal(t, want, got, "the moved chat keeps its content")
	require.Zero(t, purgeContents(t, env, "mv-1-stays")["chats"])
	var project string
	require.NoError(t, env.SQL.QueryRow(`SELECT project_id FROM chats WHERE id = 'mv-2-moves'`).Scan(&project))
	require.Equal(t, "mv-kept", project)
}
