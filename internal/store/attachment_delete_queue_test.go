// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// seedAttachments writes an attachment of user under each id.
func seedAttachments(t *testing.T, env *storetest.Env, user string, ids ...string) {
	t.Helper()
	for _, id := range ids {
		mustExec(t, env, `INSERT INTO attachments (id, user_id, filename, size, mime_type, file_path, created_at, updated_at, attachment_type, content)
			VALUES ($1, $2, 'notes.txt', 5, 'text/plain', '', now(), now(), 'file', 'hello')`, id, user)
	}
}

// seedNamedAttachments makes the chat seedPurgeChat wrote name attachments in
// every way a chat holds one as an id: an image, a file reference and a
// document block, and a delivered and a waiting agent message. Each is named
// prefix plus where it stands. Two ids have no attachment, and one attachment
// is named in text only. It returns the ids the chat's deletion lists.
func seedNamedAttachments(t *testing.T, env *storetest.Env, chat, prefix string) (listed []string) {
	t.Helper()
	listed = []string{prefix + "delivered", prefix + "document", prefix + "image", prefix + "reference", prefix + "waiting"}
	seedAttachments(t, env, storetest.SeedUserID, listed...)
	seedAttachments(t, env, storetest.SeedUserID, prefix+"text")
	for i, b := range []struct {
		message   string
		blockType int
		content   string
	}{
		{"-m1", 4, prefix + "image"},
		{"-m1", 4, prefix + "image"}, // twice in one chat
		{"-m2", 6, prefix + "reference"},
		{"-m3", 7, prefix + "document"},
		{"-m3", 1, prefix + "text"},
		{"-m3", 4, prefix + "missing"},
	} {
		mustExec(t, env, `INSERT INTO message_content_blocks (id, message_id, "position", block_type, content, created_at, updated_at)
			VALUES ($1 || '-att' || $2::int, $1 || $3, 10 + $2::int, $4, $5, now(), now())`, chat, i, b.message, b.blockType, b.content)
	}
	mustExec(t, env, `INSERT INTO agent_messages (id, chat_id, from_thread_id, to_thread_id, kind, body, status, created_at, delivered_at, delivered_message_id, attachments)
		VALUES ($1 || '-am1', $1, $1 || '-t', $1 || '-t', 1, 'hi', 2, now(), now(), $1 || '-m2', jsonb_build_array($2::text, $3::text))`,
		chat, prefix+"delivered", prefix+"missing-too")
	mustExec(t, env, `INSERT INTO agent_messages (id, chat_id, from_thread_id, to_thread_id, kind, body, status, created_at, attachments)
		VALUES ($1 || '-am2', $1, $1 || '-t', $1 || '-t', 1, 'hi', 1, now(), jsonb_build_array($2::text))`, chat, prefix+"waiting")
	return listed
}

// queuedAttachments is the distinct ids in attachment_delete_queue, sorted.
func queuedAttachments(t *testing.T, env *storetest.Env) []string {
	t.Helper()
	var ids []string
	require.NoError(t, env.ORM.Bun().NewRaw(`SELECT DISTINCT attachment_id FROM attachment_delete_queue ORDER BY attachment_id`).Scan(context.Background(), &ids))
	return ids
}

// attachmentsDigest covers every column of every attachment.
func attachmentsDigest(t *testing.T, env *storetest.Env) string {
	t.Helper()
	var digest string
	require.NoError(t, env.SQL.QueryRow(`SELECT md5(string_agg(a::text, '|' ORDER BY id)) FROM attachments a`).Scan(&digest))
	return digest
}

// Deleting a chat for good lists the attachments it names, and changes none,
// in the deletion that also empties its launch event and GitHub check.
func TestRemoveChatListsItsAttachments(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const chat, kept = "list-chat", "list-kept"
	seedPurgeChat(t, env, storetest.SeedUserID, storetest.SeedProjectID, chat)
	seedPurgeChat(t, env, storetest.SeedUserID, storetest.SeedProjectID, kept)
	listed := seedNamedAttachments(t, env, chat, "a-")
	seedNamedAttachments(t, env, kept, "b-")
	seedStoreTrigger(t, env, "list-trigger", storetest.SeedProjectID)
	seedLaunchEvent(t, env, launchEventSeed{id: "list-event", chat: chat, kind: core.TriggerEventKindWebhook, trigger: "list-trigger", dedupe: "list-key", check: "finished"})
	before := attachmentsDigest(t, env)

	require.NoError(t, store.RemoveChat(ctx, env.ORM, chat))
	require.Equal(t, listed, queuedAttachments(t, env))
	require.Equal(t, before, attachmentsDigest(t, env), "the attachments changed")
	require.NotContains(t, rowText(t, env, "trigger_events", "list-event"), launchEventMarker)
	require.NotContains(t, rowText(t, env, "workflow_check_runs", "list-event-check"), launchEventMarker)
}

// A project's delete lists the same attachments, although its slices remove
// the messages before the chat's own transaction runs.
func TestDeleteUserProjectListsItsChatsAttachments(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const chat, second, kept = "list-chat", "list-second", "list-kept"
	seedPurgeProject(t, env, storetest.SeedUserID, "list-other")
	seedPurgeChat(t, env, storetest.SeedUserID, storetest.SeedProjectID, chat)
	seedPurgeChat(t, env, storetest.SeedUserID, storetest.SeedProjectID, second)
	seedPurgeChat(t, env, storetest.SeedUserID, "list-other", kept)
	listed := seedNamedAttachments(t, env, chat, "a-")
	more := seedNamedAttachments(t, env, second, "b-")
	seedNamedAttachments(t, env, kept, "c-")
	before := attachmentsDigest(t, env)

	require.NoError(t, store.DeleteUserProjectInSlices(ctx, env.ORM, storetest.SeedProjectID, storetest.SeedUserID, 1, 2))
	require.Equal(t, append(listed, more...), queuedAttachments(t, env))
	require.Equal(t, before, attachmentsDigest(t, env), "the attachments changed")
}

// The statement that deletes agent messages removes each of them, whatever they
// name: no file, a file that is gone, or something that is no list of files.
func TestDeletingAgentMessagesRemovesEveryOne(t *testing.T) {
	t.Parallel()
	batch := store.ProjectDeleteBatchSQL()["agent_messages"]
	slice := store.ProjectDeleteMessageSliceSQL()["agent_messages"]
	for name, step := range map[string]struct{ sql, key string }{
		"a chat":            {batch, "am-chat"},
		"a slice's message": {slice, "am-chat-m1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := storetest.New(t)
			const chat = "am-chat"
			seedPurgeChat(t, env, storetest.SeedUserID, storetest.SeedProjectID, chat)
			seedAttachments(t, env, storetest.SeedUserID, "there")
			for i, attachments := range []string{`null`, `[]`, `["gone"]`, `{"id": "there"}`, `"there"`, `["there"]`} {
				mustExec(t, env, `INSERT INTO agent_messages (id, chat_id, from_thread_id, to_thread_id, kind, body, status, created_at, delivered_at, delivered_message_id, attachments)
					VALUES ('am-' || $2::int, $1, $1 || '-t', $1 || '-t', 1, 'hi', 2, now(), now(), $1 || '-m1', NULLIF($3, 'null')::jsonb)`, chat, i, attachments)
			}

			_, err := env.ORM.Bun().NewRaw(step.sql, pgdialect.Array([]string{step.key})).Exec(context.Background())
			require.NoError(t, err)

			var left int
			require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM agent_messages`).Scan(&left))
			require.Zero(t, left)
			require.Equal(t, []string{"there"}, queuedAttachments(t, env))
		})
	}
}

// An attachment two chats name is listed by each deletion in a row of its own.
func TestRemoveChatListsASharedAttachmentEachTime(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedAttachments(t, env, storetest.SeedUserID, "shared")
	for i, chat := range []string{"share-one", "share-two"} {
		seedPurgeChat(t, env, storetest.SeedUserID, storetest.SeedProjectID, chat)
		mustExec(t, env, `UPDATE message_content_blocks SET block_type = 4, content = 'shared' WHERE message_id LIKE $1 || '-m%'`, chat)
		require.NoError(t, store.RemoveChat(ctx, env.ORM, chat))
		var n int
		require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM attachment_delete_queue WHERE attachment_id = 'shared'`).Scan(&n))
		require.Equal(t, i+1, n)
	}
}

// Deleting one attachment takes its rows of the list with it and no other's.
func TestDeleteAttachmentLeavesTheList(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedAttachments(t, env, storetest.SeedUserID, "gone", "stays")
	mustExec(t, env, `INSERT INTO attachment_delete_queue (attachment_id) VALUES ('gone'), ('gone'), ('stays')`)
	require.NoError(t, store.DeleteAttachment(ctx, env.ORM, "gone"))
	require.Equal(t, []string{"stays"}, queuedAttachments(t, env))
}

// An attachment deleted while its chat is being deleted is not listed, and
// does not fail the chat's deletion.
func TestRemoveChatPassesOverAnAttachmentBeingDeleted(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const chat = "race-chat"
	seedPurgeChat(t, env, storetest.SeedUserID, storetest.SeedProjectID, chat)
	listed := seedNamedAttachments(t, env, chat, "a-")
	tx, err := env.SQL.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `DELETE FROM attachments WHERE id = 'a-image'`)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() { done <- store.RemoveChat(ctx, env.ORM, chat) }()
	waitForLockWait(t, env, done)
	require.NoError(t, tx.Commit())
	require.NoError(t, <-done)
	require.Equal(t, slices.DeleteFunc(listed, func(id string) bool { return id == "a-image" }), queuedAttachments(t, env))
}
