// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accountpurge/purgetest"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// seedChatContent writes one of everything a chat holds under its root
// thread, each id prefixed by chat: a context window, a message with a
// content block, a tool call with its result, an update and its head, and a
// run event.
func seedChatContent(t *testing.T, env *storetest.Env, chat string) {
	t.Helper()
	now := projectDeleteWriterNow
	for _, q := range []string{
		`INSERT INTO threads (id, chat_id, origin, created_at) VALUES ($1 || '-thread', $1, 'root', $2)`,
		`INSERT INTO context_windows (id, thread_id, sequence, created_at) VALUES ($1 || '-cw', $1 || '-thread', 1, $2)`,
		`INSERT INTO messages (id, chat_id, ordinal, thread_id, context_window_id, role, created_at, updated_at, seq)
		 VALUES ($1 || '-msg', $1, 1, $1 || '-thread', $1 || '-cw', 1, $2, $2, 1)`,
		`INSERT INTO message_content_blocks (id, message_id, "position", block_type, content, created_at, updated_at)
		 VALUES ($1 || '-block', $1 || '-msg', 0, 1, 'hello', $2, $2)`,
		`INSERT INTO tool_calls (id, chat_id, thread_id, message_id, tool_name, status, requested_at, created_at, updated_at)
		 VALUES ($1 || '-tc', $1, $1 || '-thread', $1 || '-msg', 'bash', 1, $2, $2, $2)`,
		`INSERT INTO tool_call_results (tool_call_id, message_id, content, created_at, updated_at)
		 VALUES ($1 || '-tc', $1 || '-msg', 'ok', $2, $2)`,
		`INSERT INTO chat_updates (id, chat_id, sequence_number, update_type, entity_id, data, created_at)
		 VALUES ($1 || '-upd', $1, 1, 2, $1 || '-tc', '{}', $2)`,
		`INSERT INTO chat_update_heads (chat_id, head_key, update_id, sequence_number, update_type, entity_id, data, created_at)
		 VALUES ($1, 'e:' || $1 || '-tc', $1 || '-upd', 1, 2, $1 || '-tc', '{}', $2)`,
		`INSERT INTO run_event_log (run_id, seq, chat_id, workflow_id, event_type, source_kind, source_id, occurred_at)
		 VALUES ($1 || '-run', 1, $1, $1 || '-run', 'run.started', 'chat_update', $1 || '-upd', $2)`,
	} {
		execOrFatal(t, env, q, chat, now)
	}
}

// seedApproval writes an approval on thread. A decided one carries who
// decided it and the one-use ticket its approval minted
// (secret_exec_tickets, which cascades from approvals).
func seedApproval(t *testing.T, env *storetest.Env, chat, thread string, decided bool) {
	t.Helper()
	id := thread + "-appr"
	if !decided {
		execOrFatal(t, env, `INSERT INTO approvals (id, chat_id, thread_id, approval_type, entity_id, status, title, created_at)
			VALUES ($1, $2, $3, 1, $2 || '-tc', 1, 'approve me', $4)`, id, chat, thread, projectDeleteWriterNow)
		return
	}
	execOrFatal(t, env, `INSERT INTO approvals (id, chat_id, thread_id, approval_type, entity_id, status, title, created_at, resolved_at, decided_by, action_taken)
		VALUES ($1, $2, $3, 1, $2 || '-tc', 2, 'approve me', $4, $4, 'owner', 'approved')`, id, chat, thread, projectDeleteWriterNow)
	hex := strings.Repeat("a", 64)
	execOrFatal(t, env, `INSERT INTO secret_exec_tickets (id, approval_id, chat_id, thread_id, owner_user_id, daemon_id, refs_sha256, argv_sha256, recipient_public_key, created_at, expires_at)
		VALUES ($1 || '-ticket', $1, $2, $3, 'owner', 'daemon-1', $4, $4, $5, $6, $6::timestamptz + INTERVAL '30 seconds')`,
		id, chat, thread, hex, strings.Repeat("A", 43)+"=", projectDeleteWriterNow)
}

// seedSubAgentThread writes a sub-agent thread spawned from the chat's root
// thread, with a message of its own, and returns its id.
func seedSubAgentThread(t *testing.T, env *storetest.Env, chat string) string {
	t.Helper()
	thread := chat + "-sub"
	execOrFatal(t, env, `INSERT INTO threads (id, chat_id, parent_thread_id, origin, created_at) VALUES ($1, $2, $2 || '-thread', 'spawn', $3)`,
		thread, chat, projectDeleteWriterNow)
	execOrFatal(t, env, `INSERT INTO context_windows (id, thread_id, sequence, created_at) VALUES ($1 || '-cw', $1, 1, $2)`, thread, projectDeleteWriterNow)
	execOrFatal(t, env, `INSERT INTO messages (id, chat_id, ordinal, thread_id, context_window_id, role, created_at, updated_at, seq)
		VALUES ($1 || '-msg', $2, 2, $1, $1 || '-cw', 1, $3, $3, 2)`, thread, chat, projectDeleteWriterNow)
	return thread
}

// assertNoRowOfChat fails for every row left in any table that names the
// deleted chat, or one of its threads or messages, by a chat_id, thread_id or
// message_id column. The tables come from the applied schema, so a table
// added later is checked without being listed here. The tombstones a purge
// writes (purged_chats, purged_workflows) are the only rows meant to stay,
// and tombstoned says whether the path that deleted it writes them.
func assertNoRowOfChat(t *testing.T, env *storetest.Env, chat string, tombstoned bool) {
	t.Helper()
	ctx := context.Background()
	var cols []struct {
		Table  string `bun:"table_name"`
		Column string `bun:"column_name"`
	}
	if err := env.ORM.Bun().NewRaw(`
		SELECT table_name::text, column_name::text FROM information_schema.columns
		WHERE table_schema = 'public' AND column_name IN ('chat_id', 'thread_id', 'message_id')
		  AND table_name NOT IN ('purged_chats', 'purged_workflows')
		  AND table_name IN (SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE')
		ORDER BY table_name, column_name`).Scan(ctx, &cols); err != nil {
		t.Fatal(err)
	}
	if len(cols) == 0 {
		t.Fatal("the schema has no chat_id, thread_id or message_id column")
	}
	for _, c := range cols {
		// Every id this test writes under the chat starts with its name.
		q := fmt.Sprintf(`SELECT count(*) FROM %q WHERE %q::text = $1 OR %q::text LIKE $1 || '-%%'`, c.Table, c.Column, c.Column)
		var n int
		if err := env.SQL.QueryRowContext(ctx, q, chat).Scan(&n); err != nil {
			t.Fatalf("%s.%s: %v", c.Table, c.Column, err)
		}
		if n != 0 {
			t.Errorf("%s: %d rows name the deleted chat by %s", c.Table, n, c.Column)
		}
	}
	if !tombstoned {
		return
	}
	var found bool
	if err := env.SQL.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM purged_chats WHERE chat_id = $1)`, chat).Scan(&found); err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Errorf("the deleted chat is not tombstoned in purged_chats, so a late write to it is admitted")
	}
}

// approvalShapes are the approvals a chat can hold, each written on top of
// seedChatContent.
var approvalShapes = []struct {
	name string
	seed func(t *testing.T, env *storetest.Env, chat string)
}{
	{"pending approval", func(t *testing.T, env *storetest.Env, chat string) {
		seedApproval(t, env, chat, chat+"-thread", false)
	}},
	{"decided approval", func(t *testing.T, env *storetest.Env, chat string) {
		seedApproval(t, env, chat, chat+"-thread", true)
	}},
	{"approval on a sub-agent thread", func(t *testing.T, env *storetest.Env, chat string) {
		seedApproval(t, env, chat, seedSubAgentThread(t, env, chat), true)
	}},
}

// Deleting a chat for good (DeleteChat on an archived chat, through
// RemoveChat) used to be the generated `DELETE FROM chats`, and failed on
// approvals_thread_id_fkey for any chat that ever had an approval:
// approvals.thread_id RESTRICTs threads and approvals.chat_id has no foreign
// key, so nothing took the approval before the chat's threads. The chat then
// stayed in the archive for good (2026-12-23). Every shape of approval now
// goes with its chat, with everything else stored under it, and another
// chat's approvals stay.
func TestRemoveChatWithApprovalsLeavesNoOrphans(t *testing.T) {
	for _, tc := range approvalShapes {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := storetest.New(t)
			ctx := context.Background()
			const chat, kept = "chat-deleted", "chat-kept"
			seedProjectWithChat(t, env, "proj", chat)
			seedProjectWithChat(t, env, "proj-kept", kept)
			for _, c := range []string{chat, kept} {
				seedChatContent(t, env, c)
				tc.seed(t, env, c)
			}
			var keptApprovals int
			if err := env.SQL.QueryRowContext(ctx, `SELECT count(*) FROM approvals WHERE chat_id = $1`, kept).Scan(&keptApprovals); err != nil {
				t.Fatal(err)
			}

			if err := store.RemoveChat(ctx, env.ORM, chat); err != nil {
				t.Fatalf("RemoveChat: %v", err)
			}
			assertNoRowOfChat(t, env, chat, true)
			deleted, err := store.ListDeletedChats(ctx, env.ORM, []string{chat, kept, "chat-never-existed"})
			if err != nil || len(deleted) != 1 || deleted[0] != chat {
				t.Errorf("ListDeletedChats = %v, %v, want only the deleted chat", deleted, err)
			}
			if others, err := store.ListDeletedChats(ctx, env.ORM, []string{kept}); err != nil || len(others) != 0 {
				t.Errorf("ListDeletedChats = %v, %v, want nothing about a chat that was not asked for", others, err)
			}

			assertChatWhole(t, env, kept)
			var n int
			if err := env.SQL.QueryRowContext(ctx, `SELECT count(*) FROM approvals WHERE chat_id = $1`, kept).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != keptApprovals || n == 0 {
				t.Errorf("the kept chat has %d approvals, want %d", n, keptApprovals)
			}

			// Deleting it again is a no-op, as for a chat that never existed.
			if err := store.RemoveChat(ctx, env.ORM, chat); err != nil {
				t.Fatalf("RemoveChat again: %v", err)
			}
		})
	}
}

// assertChatWhole fails unless the chat seedChatContent wrote is still all
// there, with no fork pointer left on its root thread or context window.
func assertChatWhole(t *testing.T, env *storetest.Env, chat string) {
	t.Helper()
	for what, q := range map[string]string{
		"chat":                  `SELECT count(*) FROM chats WHERE id = $1`,
		"root thread, unforked": `SELECT count(*) FROM threads WHERE id = $1 || '-thread' AND fork_at_message_id IS NULL`,
		"context, unforked":     `SELECT count(*) FROM context_windows WHERE id = $1 || '-cw' AND fork_at_message_id IS NULL`,
		"message":               `SELECT count(*) FROM messages WHERE id = $1 || '-msg'`,
		"tool call":             `SELECT count(*) FROM tool_calls WHERE id = $1 || '-tc'`,
		"update":                `SELECT count(*) FROM chat_updates WHERE chat_id = $1`,
	} {
		var n int
		if err := env.SQL.QueryRowContext(context.Background(), q, chat).Scan(&n); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if n != 1 {
			t.Errorf("the kept chat's %s: %d rows, want 1", what, n)
		}
	}
}

// A chat whose threads fork at its own messages, and that another chat was
// branched from, is deleted too. Both fork pointers RESTRICT messages: the
// chat's own refused the delete (which of the cascades runs first decides),
// and the other chat's refused it for good. The other chat keeps its
// content and loses only the pointer, as in a project delete.
func TestRemoveChatOfABranchedChatLeavesNoOrphans(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const chat, branch = "chat-deleted", "chat-branch"
	seedProjectWithChat(t, env, "proj", chat)
	seedProjectWithChat(t, env, "proj-kept", branch)
	seedChatContent(t, env, chat)
	seedChatContent(t, env, branch)
	seedSubAgentThread(t, env, chat)
	// The chat's sub-agent thread and its context window fork at the
	// chat's own message; the branch forks at it from another chat.
	execOrFatal(t, env, `UPDATE threads SET fork_at_message_id = $1 || '-msg' WHERE id = $1 || '-sub'`, chat)
	execOrFatal(t, env, `UPDATE context_windows SET fork_at_message_id = $1 || '-msg' WHERE id = $1 || '-sub-cw'`, chat)
	execOrFatal(t, env, `UPDATE threads SET fork_at_message_id = $1 WHERE id = $2`, chat+"-msg", branch+"-thread")
	execOrFatal(t, env, `UPDATE context_windows SET fork_at_message_id = $1 WHERE id = $2`, chat+"-msg", branch+"-cw")

	if err := store.RemoveChat(ctx, env.ORM, chat); err != nil {
		t.Fatalf("RemoveChat: %v", err)
	}
	assertNoRowOfChat(t, env, chat, true)
	assertChatWhole(t, env, branch)
}

// The commands a chat ran in the background go with it, output included. A
// process of the same project that no chat started stays, as do another chat's
// and the firing that started the chat.
func TestRemoveChatTakesItsBackgroundProcesses(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const chat, kept = "chat-deleted", "chat-kept"
	seedProjectWithChat(t, env, "proj", chat)
	seedProjectWithChat(t, env, "proj-kept", kept)
	for _, p := range []struct{ id, chat, project string }{
		{chat + "-bp1", chat, "proj"},
		{chat + "-bp2", chat, "proj"},
		{"no-chat-bp", "", "proj"},
		{kept + "-bp", kept, "proj-kept"},
	} {
		execOrFatal(t, env, `INSERT INTO background_processes (id, command, working_dir, chat_id, project_id, user_id, status, created_at, updated_at)
			VALUES ($1, 'npm run dev', '/srv', NULLIF($2, ''), $3, 'owner', 2, $4, $4)`, p.id, p.chat, p.project, projectDeleteWriterNow)
		execOrFatal(t, env, `INSERT INTO background_process_output (process_id, seq, stream, line, created_at)
			SELECT $1, seq, 'stdout', 'line', $2 FROM generate_series(1, 3) seq`, p.id, projectDeleteWriterNow)
	}
	if err := store.InsertTrigger(ctx, env.ORM, newStoreTrigger("trg", "hook", projectDeleteWriterNow)); err != nil {
		t.Fatalf("InsertTrigger: %v", err)
	}
	execOrFatal(t, env, `INSERT INTO trigger_events (id, user_id, trigger_id, kind, dedupe_key, occurred_at, outcome, chat_id)
		VALUES ('firing', 'owner', 'trg', 'webhook', 'firing', $1, 'launched', $2)`, projectDeleteWriterNow, chat)

	if err := store.RemoveChat(ctx, env.ORM, chat); err != nil {
		t.Fatalf("RemoveChat: %v", err)
	}
	for what, q := range map[string]struct{ query, want string }{
		"processes": {`SELECT COALESCE(string_agg(id, ',' ORDER BY id), '') FROM background_processes`, kept + "-bp,no-chat-bp"},
		"output": {`SELECT COALESCE(string_agg(process_id || ':' || n, ',' ORDER BY process_id), '')
			FROM (SELECT process_id, count(*) AS n FROM background_process_output GROUP BY process_id) o`, kept + "-bp:3,no-chat-bp:3"},
		"firings": {`SELECT COALESCE(string_agg(id, ','), '') FROM trigger_events`, "firing"},
	} {
		var got string
		if err := env.SQL.QueryRowContext(ctx, q.query).Scan(&got); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if got != q.want {
			t.Errorf("%s left: %q, want %q", what, got, q.want)
		}
	}
}

// The output goes before the chat, in slices each its own transaction, so a
// delete that is cut off leaves less of it to the next. The chat itself stays
// whole until everything goes.
func TestRemoveChatTakesALargeOutputInSlicesFirst(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const chat = "chat-deleted"
	seedProjectWithChat(t, env, "proj", chat)
	seedChatContent(t, env, chat)
	execOrFatal(t, env, `INSERT INTO background_processes (id, command, working_dir, chat_id, user_id, status, created_at, updated_at)
		VALUES ('bp', 'npm run dev', '/srv', $1, 'owner', 2, $2, $2)`, chat, projectDeleteWriterNow)
	execOrFatal(t, env, `INSERT INTO background_process_output (process_id, seq, stream, line, created_at)
		SELECT 'bp', seq, 'stdout', 'line', $1 FROM generate_series(1, 50001) seq`, projectDeleteWriterNow)
	execOrFatal(t, env, `CREATE FUNCTION refuse_delete() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$`)
	execOrFatal(t, env, `CREATE TRIGGER refuse_delete BEFORE DELETE ON chats FOR EACH ROW EXECUTE FUNCTION refuse_delete()`)

	count := func(q string) int {
		t.Helper()
		var n int
		if err := env.SQL.QueryRowContext(ctx, q).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	if err := store.RemoveChat(ctx, env.ORM, chat); err == nil {
		t.Fatal("RemoveChat succeeded, want the refusal")
	}
	assertChatWhole(t, env, chat)
	if n := count(`SELECT count(*) FROM background_processes`); n != 1 {
		t.Errorf("%d processes after the refused delete, want 1", n)
	}
	if n := count(`SELECT count(*) FROM background_process_output`); n != 0 {
		t.Errorf("%d lines of output after the refused delete, want 0", n)
	}

	execOrFatal(t, env, `DROP TRIGGER refuse_delete ON chats`)
	if err := store.RemoveChat(ctx, env.ORM, chat); err != nil {
		t.Fatalf("RemoveChat: %v", err)
	}
	assertNoRowOfChat(t, env, chat, true)
	if n := count(`SELECT count(*) FROM background_processes`); n != 0 {
		t.Errorf("%d processes after the delete, want 0", n)
	}
}

// What a command reports after its chat is deleted is stored nowhere: its
// output and a new record of it are refused, and its end finds no record.
func TestRemoveChatLeavesNoRoomForALateProcessReport(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	chat, now := "chat-deleted", projectDeleteWriterNow
	seedProjectWithChat(t, env, "proj", chat)
	process := &core.BackgroundProcess{ID: "bp", Command: "npm run dev", WorkingDir: "/srv", ChatID: &chat, UserID: "owner",
		Status: reliantv1.BackgroundProcessStatus_BACKGROUND_PROCESS_STATUS_RUNNING, StartedAt: now, CreatedAt: now, UpdatedAt: now, SourceType: core.BgProcessSourceLLM}
	if err := store.InsertBackgroundProcess(ctx, env.ORM, process); err != nil {
		t.Fatal(err)
	}
	if err := store.RemoveChat(ctx, env.ORM, chat); err != nil {
		t.Fatalf("RemoveChat: %v", err)
	}

	if err := store.InsertBackgroundProcessOutput(ctx, env.ORM, []core.BackgroundProcessOutputLine{{ProcessID: "bp", Seq: 1, Stream: "stdout", Line: "late"}}); err == nil {
		t.Error("late output was stored")
	}
	code := 0
	if err := store.SetBackgroundProcessStatus(ctx, env.ORM, "bp", reliantv1.BackgroundProcessStatus_BACKGROUND_PROCESS_STATUS_COMPLETED, &code, &now); err != nil {
		t.Errorf("a late end: %v, want it ignored", err)
	}
	if err := store.InsertBackgroundProcess(ctx, env.ORM, process); err == nil {
		t.Error("a late record of the process was stored")
	}
	var n int
	if err := env.SQL.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM background_processes) + (SELECT count(*) FROM background_process_output)`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d rows after the late reports, want 0", n)
	}
}

// The other paths that delete chats — a project's delete (the purge worker,
// PurgeProjectNow) and an account's — delete approvals before the threads
// they RESTRICT, so every shape of approval goes with them too, and nothing
// of the chat is left.
func TestProjectAndAccountDeleteTakeEveryApproval(t *testing.T) {
	for _, path := range []struct {
		name       string
		tombstoned bool
		delete     func(t *testing.T, env *storetest.Env)
	}{
		{"project delete", true, func(t *testing.T, env *storetest.Env) {
			if err := store.DeleteUserProject(context.Background(), env.ORM, "proj", "owner"); err != nil {
				t.Fatalf("DeleteUserProject: %v", err)
			}
		}},
		{"account delete", false, func(t *testing.T, env *storetest.Env) {
			if _, err := purgetest.New(t, env.Repo).Purge(context.Background(), "owner"); err != nil {
				t.Fatalf("Purge: %v", err)
			}
		}},
	} {
		for _, tc := range approvalShapes {
			t.Run(path.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				env := storetest.New(t)
				const chat = "chat-deleted"
				seedProjectWithChat(t, env, "proj", chat)
				seedChatContent(t, env, chat)
				tc.seed(t, env, chat)
				path.delete(t, env)
				assertNoRowOfChat(t, env, chat, path.tombstoned)
			})
		}
	}
}

// A chat deleted on its own runs the purge a project's batch runs, so it
// runs under the same settings (chatIndexTx): its statements, and its
// foreign keys' checks, reach the chat's rows by index whatever the
// planner's statistics say (TestProjectDeleteBatchLooksItsRowsUpByIndex),
// and the settings end with its transaction.
func TestRemoveChatRunsUnderTheIndexSettings(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const chat = "settings-chat"
	seedProjectWithChat(t, env, "proj", chat)
	execOrFatal(t, env, `CREATE TABLE remove_chat_settings (seqscan text, bitmapscan text, jit text)`)
	execOrFatal(t, env, `CREATE FUNCTION remove_chat_settings() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		INSERT INTO remove_chat_settings VALUES (current_setting('enable_seqscan'), current_setting('enable_bitmapscan'), current_setting('jit'));
		RETURN OLD; END $$`)
	execOrFatal(t, env, `CREATE TRIGGER remove_chat_settings BEFORE DELETE ON chats FOR EACH ROW WHEN (OLD.id = 'settings-chat') EXECUTE FUNCTION remove_chat_settings()`)

	if err := store.RemoveChat(ctx, env.ORM, chat); err != nil {
		t.Fatalf("RemoveChat: %v", err)
	}
	var got string
	if err := env.SQL.QueryRowContext(ctx, `SELECT string_agg(seqscan || ',' || bitmapscan || ',' || jit, ';') FROM remove_chat_settings`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "off,off,off" {
		t.Errorf("the chat's delete ran with seqscan,bitmapscan,jit = %q, want off,off,off", got)
	}
	var after string
	if err := env.ORM.QueryRow(ctx, `SELECT current_setting('enable_seqscan')`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != "on" {
		t.Errorf("enable_seqscan is %q after the delete, want on: the settings end with their transaction", after)
	}
}
