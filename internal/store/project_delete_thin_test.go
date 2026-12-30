// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// One chat can hold more than any one transaction should delete: a project
// whose first batch of chats held 33k messages could not delete inside a 10s
// request, and every attempt rolled the whole batch back (prod, 2026-11-18).
// So the bulk under a project's chats — messages with their content blocks,
// tool calls and results, chat_updates, user_updates, step_executions,
// node_observations, tool_call_usage — goes
// in row-bounded slices before their chat batch runs, each slice its own
// transaction, and nothing of it is left behind. A thread and context window
// of ANOTHER project forked at a thinned message lose the pointer, rather
// than refusing the delete.
//
// Not parallel: it installs DeleteUserProject's package-wide hook (keyed by
// project id, so other tests' deletes pass it by).
func TestDeleteUserProjectThinsALargeChatInRowBoundedSlices(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC) // fixture data, not a clock
	const (
		project, chat   = "proj-thin", "thin-chat"
		other, kept     = "proj-fork-holder", "fork-holder-chat"
		rowsPerTable    = 12
		messageSlice    = 3
		rowSlice        = 4
		thinnedMessage  = "thin-chat-msg-05"
		workflowOfChat  = "thin-chat-wf"
		messagesInChat  = 10
		minThinningTxns = 4 + 5*4 // ceil(10/3) message slices; 12/4 + one short slice per flat table (5)
	)

	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := env.SQL.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := env.SQL.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return n
	}
	seedProject := func(id string) {
		t.Helper()
		if err := store.InsertProject(ctx, env.ORM, &core.Project{
			ID: id, UserID: "owner", Name: id, Path: "/srv/" + id,
			CreatedAt: now, UpdatedAt: now, LastActive: now,
		}); err != nil {
			t.Fatalf("InsertProject: %v", err)
		}
	}
	seedChat := func(project, chat string) {
		exec(`INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
		      VALUES ($1,$1,$2,'owner',$3,$3,$3)`, chat, project, now)
		exec(`INSERT INTO threads (id, chat_id, origin, created_at) VALUES ($1,$2,'root',$3)`, chat+"-thread", chat, now)
		exec(`INSERT INTO context_windows (id, thread_id, sequence, created_at) VALUES ($1,$2,1,$3)`, chat+"-cw", chat+"-thread", now)
	}

	seedProject(project)
	seedProject(other)
	seedChat(project, chat)
	for i := range messagesInChat {
		msg := fmt.Sprintf("%s-msg-%02d", chat, i)
		exec(`INSERT INTO messages (id, chat_id, ordinal, thread_id, context_window_id, role, created_at, updated_at, seq)
		      VALUES ($1,$2,$3,$4,$5,1,$6,$6,$3)`, msg, chat, i+1, chat+"-thread", chat+"-cw", now)
		exec(`INSERT INTO message_content_blocks (id, message_id, "position", block_type, content, created_at, updated_at)
		      VALUES ($1,$2,0,1,'hello',$3,$3)`, msg+"-block", msg, now)
		exec(`INSERT INTO tool_calls (id, chat_id, thread_id, message_id, tool_name, status, requested_at, created_at, updated_at)
		      VALUES ($1,$2,$3,$4,'bash',1,$5,$5,$5)`, msg+"-tc", chat, chat+"-thread", msg, now)
		exec(`INSERT INTO tool_call_results (tool_call_id, message_id, content, created_at, updated_at)
		      VALUES ($1,$2,'ok',$3,$3)`, msg+"-tc", msg, now)
	}
	// A delivered agent message, whose record names a message being thinned.
	exec(`INSERT INTO agent_messages (id, chat_id, from_thread_id, to_thread_id, kind, body, status, created_at, delivered_at, delivered_message_id)
	      VALUES ($1,$2,$3,$3,1,'hi',2,$4,$4,$5)`, chat+"-am", chat, chat+"-thread", now, thinnedMessage)
	// The chat's own fork pointers, RESTRICT against its messages.
	exec(`UPDATE threads SET fork_at_message_id = $2 WHERE id = $1`, chat+"-thread", chat+"-msg-00")
	exec(`UPDATE context_windows SET fork_at_message_id = $2 WHERE id = $1`, chat+"-cw", chat+"-msg-00")
	exec(`INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at) VALUES ($1,$2,'agent','main',$3)`, workflowOfChat, chat, now)
	for i := range rowsPerTable {
		exec(`INSERT INTO chat_updates (id, chat_id, sequence_number, update_type, entity_id, data, created_at)
		      VALUES ($1,$2,$3,2,'ent','{}',$4)`, fmt.Sprintf("%s-upd-%02d", chat, i), chat, i+1, now)
		exec(`INSERT INTO user_updates (id, user_id, sequence_number, project_id, chat_id, update_type, entity_type, entity_id, data, created_at)
		      VALUES ($1,'owner',$2,$3,$4,1,1,$4,'{}',$5)`, fmt.Sprintf("%s-uu-%02d", chat, i), 1000+i, project, chat, now)
		exec(`INSERT INTO step_executions (id, workflow_id, step_id, activity_name, created_at)
		      VALUES ($1,$2,'step','CallLLM',$3)`, fmt.Sprintf("%s-step-%02d", chat, i), workflowOfChat, now)
		exec(`INSERT INTO node_observations (id, chat_id, workflow_id, step_id, attempt, created_at)
		      VALUES ($1,$2,$3,'step',$4,$5)`, fmt.Sprintf("%s-obs-%02d", chat, i), chat, workflowOfChat, i+1, now)
		exec(`INSERT INTO tool_call_usage (id, attempt, user_id, chat_id, tool_name, tool_kind, location, outcome, created_at)
		      VALUES ($1,1,'owner',$2,'shell','builtin','daemon','success',$3)`, fmt.Sprintf("%s-tcu-%02d", chat, i), chat, now)
	}

	// A chat of another project, forked at one of the messages being thinned.
	seedChat(other, kept)
	exec(`UPDATE threads SET fork_at_message_id = $2 WHERE id = $1`, kept+"-thread", thinnedMessage)
	exec(`UPDATE context_windows SET fork_at_message_id = $2 WHERE id = $1`, kept+"-cw", thinnedMessage)
	exec(`INSERT INTO tool_call_usage (id, attempt, user_id, chat_id, tool_name, tool_kind, location, outcome, created_at)
	      VALUES ($1,1,'owner',$2,'shell','builtin','daemon','success',$3)`, kept+"-tcu", kept, now)

	under := map[string]string{
		"messages":               `SELECT count(*) FROM messages WHERE chat_id = $1`,
		"message_content_blocks": `SELECT count(*) FROM message_content_blocks WHERE id LIKE $1 || '-%'`,
		"tool_calls":             `SELECT count(*) FROM tool_calls WHERE chat_id = $1`,
		"tool_call_results":      `SELECT count(*) FROM tool_call_results WHERE tool_call_id LIKE $1 || '-%'`,
		"chat_updates":           `SELECT count(*) FROM chat_updates WHERE chat_id = $1`,
		"user_updates":           `SELECT count(*) FROM user_updates WHERE chat_id = $1 OR id LIKE $1 || '-%'`,
		"step_executions":        `SELECT count(*) FROM step_executions WHERE id LIKE $1 || '-%'`,
		"node_observations":      `SELECT count(*) FROM node_observations WHERE chat_id = $1`,
		// No foreign key cascades the tool calls' usage records.
		"tool_call_usage": `SELECT count(*) FROM tool_call_usage WHERE chat_id = $1`,
		// The delivery record goes with its message, as in the chat batch,
		// rather than staying as a delivered record naming no message.
		"agent_messages": `SELECT count(*) FROM agent_messages WHERE chat_id = $1`,
	}

	probe := env.Probe(t)
	thinned := false
	defer store.SetProjectDeleteAfterThin(func(_ context.Context, id string) {
		if id != project {
			return
		}
		thinned = true
		// The slices removed the bulk before any chat batch ran: the chat
		// is still there, and nothing under it is.
		if n := count(`SELECT count(*) FROM chats WHERE id = $1`, chat); n != 1 {
			t.Errorf("the chat went before its chat batch: %d rows", n)
		}
		for table, query := range under {
			if n := count(query, chat); n != 0 {
				t.Errorf("%s: %d rows left for the chat batch, want the slices to take them all", table, n)
			}
		}
		if n := len(probe.Isolations()); n < minThinningTxns {
			t.Errorf("the thinning ran %d transactions, want at least %d slices", n, minThinningTxns)
		}
	})()

	probe.Reset()
	if err := store.DeleteUserProjectInSlices(ctx, probe.ORM, project, "owner", messageSlice, rowSlice); err != nil {
		t.Fatalf("DeleteUserProject: %v", err)
	}
	if !thinned {
		t.Fatal("the delete never reached its thinning hook")
	}

	if n := count(`SELECT count(*) FROM projects WHERE id = $1`, project); n != 0 {
		t.Errorf("project survived: %d", n)
	}
	for table, query := range map[string]string{
		"chats":           `SELECT count(*) FROM chats WHERE id = $1`,
		"threads":         `SELECT count(*) FROM threads WHERE chat_id = $1`,
		"context_windows": `SELECT count(*) FROM context_windows WHERE id = $1 || '-cw'`,
		"workflows":       `SELECT count(*) FROM workflows WHERE chat_id = $1`,
	} {
		under[table] = query
	}
	for table, query := range under {
		if n := count(query, chat); n != 0 {
			t.Errorf("%s: %d orphaned rows of the deleted project", table, n)
		}
	}

	// The other project is whole; its fork lost only the pointer.
	if n := count(`SELECT count(*) FROM projects WHERE id = $1`, other); n != 1 {
		t.Errorf("the other project was deleted: %d", n)
	}
	if n := count(`SELECT count(*) FROM threads WHERE id = $1 AND fork_at_message_id IS NULL`, kept+"-thread"); n != 1 {
		t.Error("the other project's thread is gone, or still forked at a deleted message")
	}
	if n := count(`SELECT count(*) FROM context_windows WHERE id = $1 AND fork_at_message_id IS NULL`, kept+"-cw"); n != 1 {
		t.Error("the other project's context window is gone, or still forked at a deleted message")
	}
	if n := count(`SELECT count(*) FROM tool_call_usage WHERE chat_id = $1`, kept); n != 1 {
		t.Errorf("the other project's tool usage records: %d, want 1", n)
	}
}

// Rows a slice deleted stay in the index until vacuum, and only a plain index
// scan marks them for later scans to skip (see "A pass leaves less for the
// next one" in project_delete.go). So every slice must read its table that
// way, even where the planner would rather not: here one chat holds the whole
// table, which it reads sequentially, and in prod it chose bitmap scans.
func TestProjectDeleteSlicesReadThroughPlainIndexScans(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedPurgeChat(t, env, storetest.SeedUserID, storetest.SeedProjectID, "plan-chat")
	mustExec(t, env, `INSERT INTO chat_updates (id, chat_id, sequence_number, update_type, entity_id, data, created_at)
		SELECT 'plan-' || n, 'plan-chat', n, 2, 'ent', '{}', now() FROM generate_series(10, 5000) n`)
	mustExec(t, env, `ANALYZE chats, messages, chat_updates, user_updates, step_executions, tool_call_usage`)

	for name, step := range store.ProjectDeleteSliceSQL() {
		var plan []string
		err := store.ChatIndexTx(ctx, env.ORM, func(ctx context.Context) error {
			return env.ORM.Bun().NewRaw(`EXPLAIN (COSTS OFF) `+step,
				pgdialect.Array([]string{"plan-chat"}), 5000, storetest.SeedProjectID).Scan(ctx, &plan)
		})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		text := strings.Join(plan, "\n")
		if strings.Contains(text, "Bitmap") || strings.Contains(text, "Seq Scan") {
			t.Errorf("%s: every table must be read through a plain index scan. Plan:\n%s", name, text)
		}
	}
}

// The batch's own transaction runs once the slices have taken the bulk, and its
// statements look the same rows up again. In prod (2026-12-23) one that found
// them through a join stopped every pass: a batch with 1,048 workflows had no
// steps left, but the planner expected 47,000 and read all of step_executions.
// This is that shape: one chat with 1,000 workflows, statistics from before the
// slices took its steps, and a table that is mostly other chats'. Each
// statement must reach its rows by the batch's ids through an index, whatever
// the statistics say.
func TestProjectDeleteBatchLooksItsRowsUpByIndex(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const chat = "batch-plan-chat"
	seedPurgeChat(t, env, storetest.SeedUserID, storetest.SeedProjectID, chat)
	seedPurgeChat(t, env, storetest.SeedUserID, storetest.SeedProjectID, "batch-plan-other")
	mustExec(t, env, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at)
		SELECT 'batch-plan-wf-' || n, $1, 'agent', 'main', now() FROM generate_series(1, 1000) n`, chat)
	mustExec(t, env, `INSERT INTO step_executions (id, workflow_id, step_id, activity_name, created_at)
		SELECT 'batch-plan-step-' || n, CASE WHEN n % 2 = 0 THEN 'batch-plan-wf-' || (n % 1000 + 1) ELSE 'batch-plan-other-w' END, 'step', 'CallLLM', now()
		FROM generate_series(1, 20000) n`)
	mustExec(t, env, `ANALYZE`)
	mustExec(t, env, `DELETE FROM step_executions WHERE workflow_id LIKE 'batch-plan-wf-%'`)

	explain := func(query string) string {
		t.Helper()
		var plan []string
		if err := store.ChatIndexTx(ctx, env.ORM, func(ctx context.Context) error {
			return env.ORM.Bun().NewRaw(`EXPLAIN (COSTS OFF) `+query, pgdialect.Array([]string{chat})).Scan(ctx, &plan)
		}); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return strings.Join(plan, "\n")
	}
	// The shape is prod's: joined, with the planner left to choose, the lookup
	// reads the whole table.
	var joined []string
	if err := env.ORM.Bun().NewRaw(`EXPLAIN (COSTS OFF) DELETE FROM step_executions
		WHERE workflow_id IN (SELECT id FROM workflows WHERE chat_id = ANY(?0))`, pgdialect.Array([]string{chat})).Scan(ctx, &joined); err != nil {
		t.Fatal(err)
	}
	if text := strings.Join(joined, "\n"); !strings.Contains(text, "Seq Scan on step_executions") {
		t.Fatalf("the fixture no longer makes a joined lookup read all of step_executions, so it proves nothing. Plan:\n%s", text)
	}

	// agent_messages has no index that serves every row of a chat. It is small.
	unindexed := map[string]bool{"agent_messages": true, "attachments of agent_messages": true}
	for name, step := range store.ProjectDeleteBatchSQL() {
		if unindexed[name] {
			continue
		}
		text := explain(step)
		for _, bad := range []string{"Seq Scan", "Bitmap", "Join", "Nested Loop"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s: want an index lookup by the batch's ids, got %q. Plan:\n%s", name, bad, text)
			}
		}
	}
}

// The plans above hold only under chatIndexTx's settings, so the transaction
// that deletes a batch's chats must run under them, and no other may be left
// with them.
func TestProjectDeleteBatchRunsUnderTheIndexSettings(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedPurgeChat(t, env, storetest.SeedUserID, storetest.SeedProjectID, "settings-chat")
	mustExec(t, env, `CREATE TABLE batch_settings (seqscan text, bitmapscan text, jit text)`)
	mustExec(t, env, `CREATE FUNCTION batch_settings() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		INSERT INTO batch_settings VALUES (current_setting('enable_seqscan'), current_setting('enable_bitmapscan'), current_setting('jit'));
		RETURN OLD; END $$`)
	mustExec(t, env, `CREATE TRIGGER batch_settings BEFORE DELETE ON chats FOR EACH ROW WHEN (OLD.id = 'settings-chat') EXECUTE FUNCTION batch_settings()`)

	if err := store.DeleteUserProject(ctx, env.ORM, storetest.SeedProjectID, storetest.SeedUserID); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := env.SQL.QueryRowContext(ctx, `SELECT string_agg(seqscan || ',' || bitmapscan || ',' || jit, ';') FROM batch_settings`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "off,off,off" {
		t.Errorf("the chat batch ran with seqscan,bitmapscan,jit = %q, want off,off,off", got)
	}
	var after string
	if err := env.ORM.QueryRow(ctx, `SELECT current_setting('enable_seqscan')`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != "on" {
		t.Errorf("enable_seqscan is %q after the delete, want on: the settings end with their transaction", after)
	}
}

// Deleting a batch also runs its foreign keys' own queries, under the same
// settings, and the plans above do not show them. With sequential scans off,
// a reference with no index of its own must not fall to a walk of some other
// index from end to end, which can cost more than the sequential scan it
// replaces. An index that has the column second is walked that way and still
// shows an index condition, so the index itself is checked: every reference is
// looked up in one led by its column, or read sequentially because none serves
// it.
func TestProjectDeleteForeignKeyChecksNeverWalkAWholeIndex(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()

	// What the batch deletes: each table its statements name first.
	target := regexp.MustCompile(`DELETE FROM (\w+)`)
	tables := []string{"worktrees"} // a batch of them runs under the same settings
	for _, step := range store.ProjectDeleteBatchSQL() {
		if m := target.FindStringSubmatch(step); m != nil {
			tables = append(tables, m[1])
		}
	}
	rows, err := env.SQL.QueryContext(ctx, `
		SELECT c.conrelid::regclass::text, a.attname, c.confdeltype::text
		FROM pg_constraint c
		JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
		WHERE c.contype = 'f' AND cardinality(c.conkey) = 1 AND c.confrelid::regclass::text = ANY($1::text[])
		ORDER BY 1, 2`, "{"+strings.Join(tables, ",")+"}")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type reference struct{ table, column, action string }
	var references []reference
	for rows.Next() {
		var r reference
		if err := rows.Scan(&r.table, &r.column, &r.action); err != nil {
			t.Fatal(err)
		}
		references = append(references, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(references) < 30 {
		t.Fatalf("found %d foreign keys onto the batch's tables, want at least 30: the query no longer finds them", len(references))
	}

	scan := regexp.MustCompile(`Index (?:Only )?Scan using (\S+) on`)
	var sequential []string
	for _, r := range references {
		// As Postgres writes them (ri_triggers.c), planned for any id.
		query := map[string]string{
			"c": `DELETE FROM ONLY %[1]s WHERE $1 = %[2]s`,
			"n": `UPDATE ONLY %[1]s SET %[2]s = NULL WHERE $1 = %[2]s`,
		}[r.action]
		if query == "" {
			query = `SELECT 1 FROM ONLY %[1]s x WHERE $1 = %[2]s FOR KEY SHARE OF x`
		}
		name := r.table + "." + r.column
		var plan []string
		if err := store.ChatIndexTx(ctx, env.ORM, func(ctx context.Context) error {
			for _, q := range []string{
				`SET LOCAL plan_cache_mode = force_generic_plan`,
				`PREPARE fk_check AS ` + fmt.Sprintf(query, r.table, r.column),
			} {
				if _, err := env.ORM.Bun().NewRaw(q).Exec(ctx); err != nil {
					return err
				}
			}
			if err := env.ORM.Bun().NewRaw(`EXPLAIN (COSTS OFF) EXECUTE fk_check('an-id')`).Scan(ctx, &plan); err != nil {
				return err
			}
			_, err := env.ORM.Bun().NewRaw(`DEALLOCATE fk_check`).Exec(ctx)
			return err
		}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		text := strings.Join(plan, "\n")
		if strings.Contains(text, "Seq Scan") {
			sequential = append(sequential, name)
			continue
		}
		index := scan.FindStringSubmatch(text)
		if index == nil {
			t.Errorf("%s: want one index scan. Plan:\n%s", name, text)
			continue
		}
		var led string
		if err := env.SQL.QueryRowContext(ctx, `SELECT pg_get_indexdef($1::regclass, 1, true)`, index[1]).Scan(&led); err != nil {
			t.Fatal(err)
		}
		if led != r.column || !strings.Contains(text, "Index Cond") {
			t.Errorf("%s: the check walks all of %s, which is led by %s. Plan:\n%s", name, index[1], led, text)
		}
	}
	t.Logf("%d foreign keys checked; read sequentially: %v", len(references), sequential)
	for _, name := range sequential {
		// triggers is small: about 100 rows in prod.
		if name != "agent_messages.chat_id" && name != "chats.source_general_chat_id" && name != "triggers.worktree_id" {
			t.Errorf("%s has no index a delete of the row it references can use, so each row deleted reads the whole table", name)
		}
	}
}

// A worktree's updates cascade from it, and one worktree can hold hundreds of
// thousands, so a batch of worktrees is not a bounded amount of work: in prod
// (2026-12-23) one of 50 took 24.5s of its 60s. So they go in row-bounded slices
// first, and before the chats: after them, a slice would pass every update the
// chats' slices deleted before it found a live one to stop at.
func TestDeleteUserProjectTakesAWorktreesUpdatesInSlices(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const updates, rowSlice = 12, 4
	seedPurgeChat(t, env, storetest.SeedUserID, storetest.SeedProjectID, "wt-chat")
	mustExec(t, env, `INSERT INTO worktrees (id, project_id, name, path, branch, base_branch, created_at, updated_at, last_active)
		VALUES ('wt-updates', $1, 'wt-updates', '/srv/wt-updates', 'b', 'main', now(), now(), now())`, storetest.SeedProjectID)
	mustExec(t, env, `INSERT INTO user_updates (id, user_id, sequence_number, project_id, worktree_id, chat_id, update_type, entity_type, entity_id, data, created_at)
		SELECT 'wt-uu-' || n, $1, 100000 + n, $2, 'wt-updates', CASE WHEN n % 2 = 0 THEN 'wt-chat' END, 19, 1, 'wt-updates', '{}', now()
		FROM generate_series(1, $3::int) n`, storetest.SeedUserID, storetest.SeedProjectID, updates)
	// What each statement took of them, the cascade included, and whether the
	// chat was still there.
	mustExec(t, env, `CREATE TABLE update_slices (n int, chats int)`)
	mustExec(t, env, `CREATE FUNCTION update_slices() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		INSERT INTO update_slices SELECT count(*), (SELECT count(*) FROM chats WHERE id = 'wt-chat')
		FROM gone WHERE worktree_id = 'wt-updates' HAVING count(*) > 0; RETURN NULL; END $$`)
	mustExec(t, env, `CREATE TRIGGER update_slices AFTER DELETE ON user_updates REFERENCING OLD TABLE AS gone
		FOR EACH STATEMENT EXECUTE FUNCTION update_slices()`)

	// Read by worktree, through a plain index scan, as every slice is.
	var plan []string
	if err := store.ChatIndexTx(ctx, env.ORM, func(ctx context.Context) error {
		return env.ORM.Bun().NewRaw(`EXPLAIN (COSTS OFF) `+store.WorktreeUpdateSliceSQL, storetest.SeedProjectID, rowSlice).Scan(ctx, &plan)
	}); err != nil {
		t.Fatal(err)
	}
	if text := strings.Join(plan, "\n"); !strings.Contains(text, "Index Scan using idx_user_updates_worktree") {
		t.Errorf("want the updates read through a plain scan of idx_user_updates_worktree. Plan:\n%s", text)
	}

	if err := store.DeleteUserProjectInSlices(ctx, env.ORM, storetest.SeedProjectID, storetest.SeedUserID, 3, rowSlice); err != nil {
		t.Fatal(err)
	}
	var total, largest, afterChat, left int
	if err := env.SQL.QueryRowContext(ctx, `SELECT coalesce(sum(n), 0), coalesce(max(n), 0), coalesce(sum(n) FILTER (WHERE chats = 0), 0),
		(SELECT count(*) FROM worktrees WHERE id = 'wt-updates') FROM update_slices`).Scan(&total, &largest, &afterChat, &left); err != nil {
		t.Fatal(err)
	}
	if total != updates || left != 0 {
		t.Fatalf("%d of %d updates deleted, %d worktrees left, want all and none", total, updates, left)
	}
	if largest > rowSlice {
		t.Errorf("one statement deleted %d of the worktree's updates, want at most a slice of %d", largest, rowSlice)
	}
	if afterChat != 0 {
		t.Errorf("%d of the worktree's updates went after the chats, want them all before", afterChat)
	}
}
