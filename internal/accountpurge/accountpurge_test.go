// Copyright (c) 2025 Reliant Labs
package accountpurge_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/accountpurge/purgetest"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llmusage/llmusagetest"
	"github.com/reliant-labs/reliant/internal/store"
)

// seedUser builds a realistic account: a project with a repo, a chat with a
// thread, messages with content blocks, tool calls with results, an approval,
// a context window, a worktree and a stored provider credential.
//
// It deliberately wires the two SELF-REFERENTIAL fork pointers
// (threads.fork_at_message_id and context_windows.fork_at_message_id), because
// those are ON DELETE RESTRICT against messages and are the exact reason a
// naive delete order fails. A seed without them would let a wrong
// implementation pass.
func seedUser(t *testing.T, rawDB *sql.DB, userID string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()

	id := func(kind string) string { return fmt.Sprintf("%s-%s", kind, userID) }

	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := rawDB.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
	}

	exec(`INSERT INTO projects (id, name, path, user_id, is_git_repo, created_at, updated_at, last_active)
	      VALUES ($1,$2,$3,$4,true,$5,$5,$5)`,
		id("proj"), "Test Project", "/tmp/"+id("proj"), userID, now)

	exec(`INSERT INTO repos (id, project_id, name, relative_path, created_at, updated_at)
	      VALUES ($1,$2,$3,$4,$5,$5)`,
		id("repo"), id("proj"), "repo", ".", now)

	// worktrees carry no user_id — ownership is through project_id.
	exec(`INSERT INTO worktrees (id, project_id, name, path, branch, base_branch, status, created_at, updated_at, last_active)
	      VALUES ($1,$2,$3,$4,$5,$6,1,$7,$7,$7)`,
		id("wt"), id("proj"), "wt", "/tmp/"+id("wt"), "feature", "main", now)

	exec(`INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
	      VALUES ($1,$2,$3,$4,$5,$5,$5)`,
		id("chat"), "Test Chat", id("proj"), userID, now)

	exec(`INSERT INTO threads (id, chat_id, origin, created_at)
	      VALUES ($1,$2,'root',$3)`,
		id("thread"), id("chat"), now)

	// context_windows must exist before messages: messages.context_window_id
	// is NOT NULL. The fork pointer is attached after the message exists.
	exec(`INSERT INTO context_windows (id, thread_id, sequence, created_at)
	      VALUES ($1,$2,1,$3)`,
		id("cw"), id("thread"), now)

	exec(`INSERT INTO messages (id, chat_id, ordinal, thread_id, context_window_id, role, created_at, updated_at, seq)
	      VALUES ($1,$2,1,$3,$4,1,$5,$5,1)`,
		id("msg"), id("chat"), id("thread"), id("cw"), now)

	exec(`INSERT INTO message_content_blocks (id, message_id, "position", block_type, content, created_at, updated_at)
	      VALUES ($1,$2,0,1,'hello',$3,$3)`,
		id("block"), id("msg"), now)

	exec(`INSERT INTO tool_calls (id, chat_id, thread_id, message_id, tool_name, status, requested_at, created_at, updated_at)
	      VALUES ($1,$2,$3,$4,'bash',1,$5,$5,$5)`,
		id("tc"), id("chat"), id("thread"), id("msg"), now)

	exec(`INSERT INTO tool_call_results (tool_call_id, message_id, content, created_at, updated_at)
	      VALUES ($1,$2,'ok',$3,$3)`,
		id("tc"), id("msg"), now)

	exec(`INSERT INTO approvals (id, chat_id, thread_id, approval_type, entity_id, status, title, created_at)
	      VALUES ($1,$2,$3,1,$4,1,'approve me',$5)`,
		id("appr"), id("chat"), id("thread"), id("tc"), now)

	// The two RESTRICT fork pointers against messages. This is the trap that
	// makes delete order load-bearing.
	exec(`UPDATE context_windows SET fork_at_message_id = $2 WHERE id = $1`, id("cw"), id("msg"))
	exec(`UPDATE threads SET fork_at_message_id = $2 WHERE id = $1`, id("thread"), id("msg"))

	// Every credential table. A credential table that is seeded but never
	// asserted on is indistinguishable from one the purge forgot, which is
	// precisely the bug these tables keep reintroducing. The secret columns
	// are vault ciphertext; the purge never opens them, so placeholder bytes
	// stand in for real sealed values.
	exec(`INSERT INTO api_keys (id, user_id, provider, api_key_sealed, created_at, updated_at)
	      VALUES ($1,$2,'reliant-automation:d1','\x00'::bytea,$3,$3)`, id("autotok"), userID, now)

	// The unified account table, with the rows that cascade from it: limit state, and a thread's
	// sticky assignment (which also references the seeded thread).
	exec(`INSERT INTO provider_accounts (id, user_id, provider, auth_kind, identity_key, priority, secret_sealed)
	      VALUES ($1,$2,'claude','oauth','acct:a/org:o',0,'\x00'::bytea)`, id("pacct"), userID)
	exec(`INSERT INTO provider_account_limits (account_id, user_id, observed_at) VALUES ($1,$2,$3)`, id("pacct"), userID, now)
	exec(`INSERT INTO thread_provider_accounts (thread_id, provider, account_id, assigned_at, reason)
	      VALUES ($1,'claude',$2,$3,'initial')`, id("thread"), id("pacct"), now)

	// The update ledger and the snapshot heads materialized from it: both are
	// keyed by chat with no foreign key, so nothing cascades them away.
	exec(`INSERT INTO chat_updates (id, chat_id, sequence_number, update_type, entity_id, data, created_at)
	      VALUES ($1,$2,1,2,$3,'{}',$4)`, id("chat")+"-1", id("chat"), id("appr"), now)
	exec(`INSERT INTO chat_update_heads (chat_id, head_key, update_id, sequence_number, update_type, entity_id, data, created_at)
	      VALUES ($1,'e:'||$2,$3,1,2,$2,'{}',$4)`, id("chat"), id("appr"), id("chat")+"-1", now)
	// The run event log projected from the ledger, and its per-run counter:
	// keyed by chat with no foreign key too.
	exec(`INSERT INTO run_event_log_counters (run_id, chat_id, last_seq, lifecycle)
	      VALUES ($1,$2,1,'run.started')`, id("wf"), id("chat"))
	exec(`INSERT INTO run_event_log (run_id, seq, chat_id, workflow_id, event_type, source_kind, source_id, occurred_at)
	      VALUES ($1,1,$2,$1,'run.started','chat_update',$3,$4)`, id("wf"), id("chat"), id("chat")+"-1", now)
	// What a node's observe: block recorded: keyed by chat with no foreign key.
	exec(`INSERT INTO node_observations (id, chat_id, workflow_id, step_id, created_at)
	      VALUES ($1,$2,$3,'plan',$4)`, id("obs"), id("chat"), id("wf"), now)

	exec(`INSERT INTO settings (id, user_id, key, value, value_type, created_at, updated_at)
	      VALUES ($1,$2,'theme','dark','string',$3,$3)`, id("set"), userID, now)
	exec(`INSERT INTO project_path_dismissals (user_id, org_key, path) VALUES ($1, '', $2)`, userID, "/deleted/"+userID)
	exec(`INSERT INTO project_app_deletions (project_id, app, org_id, request_key, actor_user_id, want) VALUES ($1, 'shop', 'org', 'k', $2, 'deleted')`, id("pad"), userID)

	exec(`INSERT INTO llm_call_usage (id, user_id, chat_id, provider, model, auth_mode, purpose, outcome, attempt, created_at)
	      VALUES ($1,$2,$3,'anthropic','m','byok','chat','success',1,$4)`, id("llm"), userID, id("chat"), now)
	exec(`INSERT INTO llm_call_usage_daily (user_id, day, provider, model, auth_mode, purpose, calls)
	      VALUES ($1,$2,'anthropic','m','byok','chat',1)`, userID, now)
	exec(`INSERT INTO tool_call_usage (id, attempt, user_id, chat_id, tool_name, tool_kind, location, outcome, created_at)
	      VALUES ($1,1,$2,$3,'shell','builtin','daemon','success',$4)`, id("tool"), userID, id("chat"), now)
	exec(`INSERT INTO user_app_sessions (user_id, first_session_at) VALUES ($1,$2)`, userID, now)
	exec(`INSERT INTO push_subscriptions (id, user_id, endpoint, p256dh, auth, vapid_public_key, label)
	      VALUES ($1,$2,$3,'p','a','v','Chrome on Android')`, id("push"), userID, "https://push.example/"+userID)
	exec(`INSERT INTO machine_samples (daemon_id, sampled_at, user_id) VALUES ($1,$2,$3)`, id("daemon"), now, userID)
	exec(`INSERT INTO machine_alerts (id, user_id, daemon_id, kind, started_at, updated_at) VALUES ($1,$2,$3,'disk_full',$4,$4)`, id("alert"), userID, id("daemon"), now)
	exec(`INSERT INTO machine_drive_reports (daemon_id, user_id, sudo_allowed) VALUES ($1,$2,true)`, id("daemon"), userID)
	exec(`INSERT INTO insights_model_calls_member_daily (user_id, day, provider, model, auth_mode, purpose, outcome, calls, latency_ms_hist, ttft_ms_hist)
	      VALUES ($1,$2,'anthropic','m','byok','chat','success',1,array_fill(0::bigint, ARRAY[48]),array_fill(0::bigint, ARRAY[48]))`, userID, now)
	exec(`INSERT INTO insights_tool_calls_member_daily (user_id, day, tool_name, tool_kind, location, outcome, calls, duration_ms_hist)
	      VALUES ($1,$2,'shell','builtin','daemon','success',1,array_fill(0::bigint, ARRAY[48]))`, userID, now)
}

// ownershipCount maps a table to the query that counts one user's rows in it.
// Not every table carries user_id: worktrees are owned through project_id and
// workflows through chat_id, which is exactly the kind of detail a purge gets
// wrong, so the test spells the real path out rather than assuming a column.
var ownershipCount = map[string]string{
	"projects":                          `SELECT COUNT(*) FROM projects WHERE user_id = $1`,
	"chats":                             `SELECT COUNT(*) FROM chats WHERE user_id = $1`,
	"settings":                          `SELECT COUNT(*) FROM settings WHERE user_id = $1`,
	"project_path_dismissals":           `SELECT COUNT(*) FROM project_path_dismissals WHERE user_id = $1`,
	"project_app_deletions":             `SELECT COUNT(*) FROM project_app_deletions WHERE actor_user_id = $1`,
	"llm_call_usage":                    `SELECT COUNT(*) FROM llm_call_usage WHERE user_id = $1`,
	"llm_call_usage_daily":              `SELECT COUNT(*) FROM llm_call_usage_daily WHERE user_id = $1`,
	"tool_call_usage":                   `SELECT COUNT(*) FROM tool_call_usage WHERE user_id = $1`,
	"push_subscriptions":                `SELECT COUNT(*) FROM push_subscriptions WHERE user_id = $1`,
	"machine_samples":                   `SELECT COUNT(*) FROM machine_samples WHERE user_id = $1`,
	"machine_alerts":                    `SELECT COUNT(*) FROM machine_alerts WHERE user_id = $1`,
	"machine_drive_reports":             `SELECT COUNT(*) FROM machine_drive_reports WHERE user_id = $1`,
	"user_app_sessions":                 `SELECT COUNT(*) FROM user_app_sessions WHERE user_id = $1`,
	"insights_model_calls_member_daily": `SELECT COUNT(*) FROM insights_model_calls_member_daily WHERE user_id = $1`,
	"insights_tool_calls_member_daily":  `SELECT COUNT(*) FROM insights_tool_calls_member_daily WHERE user_id = $1`,
	"api_keys":                          `SELECT COUNT(*) FROM api_keys WHERE user_id = $1`,
	"provider_accounts":                 `SELECT COUNT(*) FROM provider_accounts WHERE user_id = $1`,
	"provider_account_limits":           `SELECT COUNT(*) FROM provider_account_limits WHERE user_id = $1`,
	"thread_provider_accounts": `SELECT COUNT(*) FROM thread_provider_accounts t
	                               JOIN provider_accounts a ON a.id = t.account_id WHERE a.user_id = $1`,
	"worktrees": `SELECT COUNT(*) FROM worktrees w
	                JOIN projects p ON p.id = w.project_id WHERE p.user_id = $1`,
	"messages": `SELECT COUNT(*) FROM messages m
	               JOIN chats c ON c.id = m.chat_id WHERE c.user_id = $1`,
	"threads": `SELECT COUNT(*) FROM threads th
	              JOIN chats c ON c.id = th.chat_id WHERE c.user_id = $1`,
	"tool_calls": `SELECT COUNT(*) FROM tool_calls tc
	                 JOIN chats c ON c.id = tc.chat_id WHERE c.user_id = $1`,
	// The chat ids seedUser writes (chat-<user>): these rows outlive their
	// chat row if the purge forgets them, so they are counted by id, not by
	// a join the chat's own deletion would empty.
	"chat_updates":           `SELECT COUNT(*) FROM chat_updates WHERE chat_id = 'chat-' || $1`,
	"chat_update_heads":      `SELECT COUNT(*) FROM chat_update_heads WHERE chat_id = 'chat-' || $1`,
	"run_event_log":          `SELECT COUNT(*) FROM run_event_log WHERE chat_id = 'chat-' || $1`,
	"run_event_log_counters": `SELECT COUNT(*) FROM run_event_log_counters WHERE chat_id = 'chat-' || $1`,
	"node_observations":      `SELECT COUNT(*) FROM node_observations WHERE chat_id = 'chat-' || $1`,
}

func countRows(t *testing.T, rawDB *sql.DB, table, userID string) int {
	t.Helper()
	q, ok := ownershipCount[table]
	if !ok {
		t.Fatalf("countRows: no ownership query registered for %q", table)
	}
	var n int
	if err := rawDB.QueryRow(q, userID).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// TestPurge_RemovesEverythingForUser is the core assertion: a fully-populated
// account, including the RESTRICT fork pointers, purges completely.
//
// Before the ordered sequence in purgeSteps existed, this failed at the
// `chats` delete with a foreign-key violation on messages_thread_id_fkey.
func TestPurge_RemovesEverythingForUser(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	purger := purgetest.New(t, repo)
	defer cleanup()

	const userID = "user-under-test"
	seedUser(t, rawDB, userID)

	total, err := purger.Purge(context.Background(), userID)
	if err != nil {
		t.Fatalf("Purge: %v", err)
	}
	if total == 0 {
		t.Fatal("Purge reported 0 rows deleted for a seeded account")
	}

	// Includes the join-reached tables (messages, threads, tool_calls,
	// worktrees) — the ones a user_id-only purge would silently orphan.
	for _, table := range append([]string{
		"projects", "chats", "worktrees", "settings", "project_path_dismissals", "project_app_deletions", "llm_call_usage", "llm_call_usage_daily", "tool_call_usage",
		"user_app_sessions", "push_subscriptions", "machine_samples", "machine_alerts", "machine_drive_reports", "messages", "threads", "tool_calls",
		"insights_model_calls_member_daily", "insights_tool_calls_member_daily",
		"provider_account_limits", "thread_provider_accounts",
		"chat_updates", "chat_update_heads", "node_observations",
		"run_event_log", "run_event_log_counters",
	}, credentialTables...) {
		if n := countRows(t, rawDB, table, userID); n != 0 {
			t.Errorf("%s: %d rows survived the purge, want 0", table, n)
		}
	}
}

func TestPurge_RemovesOnlyUsersInboxNudges(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	purger := purgetest.New(t, repo)
	for _, user := range []string{"deleted", "retained"} {
		for _, org := range []string{"org-a", "org-b"} {
			if _, err := rawDB.Exec(`INSERT INTO inbox_notice_nudges (user_id, org_id, day, unread, outcome)
				VALUES ($1, $2, '2026-12-12', 2, 'sent')`, user, org); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := purger.Purge(context.Background(), "deleted"); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	ledgerRows := func(user string) int {
		t.Helper()
		var n int
		if err := rawDB.QueryRow(`SELECT count(*) FROM inbox_notice_nudges WHERE user_id = $1`, user).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := ledgerRows("deleted"); n != 0 {
		t.Errorf("deleted user's ledger retained %d rows", n)
	}
	if n := ledgerRows("retained"); n != 2 {
		t.Errorf("other user's ledger has %d rows, want 2", n)
	}
}

// credentialTables is every table that holds a credential. Adding one means
// adding it here, to purgeSteps, AND to the EXISTS union in Preview — the two
// lists in accountpurge.go are separate and a credential table has previously
// been added to one and not the other.
var credentialTables = []string{
	"api_keys",
	"provider_accounts",
}

// TestPurge_RemovesEveryProviderCredential is the regression test for the
// quietest failure in this package: a new provider's token table missing from
// purgeSteps. Nothing errors — the account is deleted, the UI reports success,
// and a live third-party OAuth refresh token stays in the database forever.
//
// It asserts per-table rather than in aggregate so a failure names the exact
// provider that was missed.
func TestPurge_RemovesEveryProviderCredential(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	purger := purgetest.New(t, repo)
	defer cleanup()

	const userID = "user-credentials"
	seedUser(t, rawDB, userID)

	// The seed must actually populate every table, or this test passes by
	// asserting 0 == 0 on a row that was never there.
	for _, table := range credentialTables {
		if n := countRows(t, rawDB, table, userID); n != 1 {
			t.Fatalf("%s: seeded %d rows, want 1 — the seed is not exercising this table", table, n)
		}
	}

	if _, err := purger.Purge(context.Background(), userID); err != nil {
		t.Fatalf("Purge: %v", err)
	}

	for _, table := range credentialTables {
		if n := countRows(t, rawDB, table, userID); n != 0 {
			t.Errorf("%s: %d credential rows SURVIVED account deletion, want 0 "+
				"— add the table to purgeSteps in accountpurge.go", table, n)
		}
	}
}

// TestPreview_DetectsEachProviderCredentialAlone pins the OTHER hardcoded
// list: Preview's EXISTS union. A table missing there makes the deletion
// dialog tell the user they have no stored credentials while they do.
//
// Each table is checked in isolation — with all of them seeded, a union that
// covers only one still reports true and the gap stays invisible.
func TestPreview_DetectsEachProviderCredentialAlone(t *testing.T) {
	for _, table := range credentialTables {
		t.Run(table, func(t *testing.T) {
			repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
			purger := purgetest.New(t, repo)
			defer cleanup()

			const userID = "user-single-credential"
			seedUser(t, rawDB, userID)

			// Leave exactly one credential table populated.
			for _, other := range credentialTables {
				if other == table {
					continue
				}
				if _, err := rawDB.Exec(
					fmt.Sprintf(`DELETE FROM %s WHERE user_id = $1`, other), userID); err != nil {
					t.Fatalf("clear %s: %v", other, err)
				}
			}

			counts, err := purger.Preview(context.Background(), userID)
			if err != nil {
				t.Fatalf("Preview: %v", err)
			}
			if !counts.HasProviderCredentials {
				t.Errorf("HasProviderCredentials = false with only %s populated "+
					"— add it to the EXISTS union in Preview", table)
			}
		})
	}
}

// TestNaiveDeleteFails pins the reason purgeSteps is ordered rather than a
// loop over 23 tables.
//
// It asserts that the obvious implementation — DELETE FROM chats WHERE
// user_id = $1 — is REJECTED by Postgres on a realistic account, because the
// cascade into threads collides with messages.thread_id ON DELETE RESTRICT.
//
// If a future migration relaxes that constraint this test starts failing, and
// that is the point: it would mean the careful ordering in purgeSteps is no
// longer load-bearing and the comment explaining it has gone stale.
func TestNaiveDeleteFails(t *testing.T) {
	_, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()

	const userID = "user-naive"
	seedUser(t, rawDB, userID)

	_, err := rawDB.ExecContext(context.Background(),
		`DELETE FROM chats WHERE user_id = $1`, userID)
	if err == nil {
		t.Fatal("DELETE FROM chats succeeded; the RESTRICT constraints that " +
			"purgeSteps orders around appear to be gone — re-check the " +
			"ordering rationale in accountpurge.go")
	}
	t.Logf("naive delete correctly rejected: %v", err)
}

// TestPurge_LeavesOtherUsersIntact guards the blast radius. Every statement is
// user-scoped, so a second account seeded identically must be untouched.
func TestPurge_LeavesOtherUsersIntact(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	purger := purgetest.New(t, repo)
	defer cleanup()

	const victim = "user-deleted"
	const bystander = "user-retained"
	seedUser(t, rawDB, victim)
	seedUser(t, rawDB, bystander)

	if _, err := purger.Purge(context.Background(), victim); err != nil {
		t.Fatalf("Purge: %v", err)
	}

	for _, table := range append([]string{
		"projects", "chats", "worktrees", "settings", "user_app_sessions",
		"messages", "threads", "tool_calls", "chat_updates", "chat_update_heads",
		"run_event_log", "run_event_log_counters",
	}, credentialTables...) {
		if n := countRows(t, rawDB, table, victim); n != 0 {
			t.Errorf("%s: victim left %d rows, want 0", table, n)
		}
		if n := countRows(t, rawDB, table, bystander); n == 0 {
			t.Errorf("%s: bystander lost their rows", table)
		}
	}
}

// TestPreview_ReportsCountsWithoutDeleting checks the dialog's numbers are
// real and that asking the question changes nothing.
func TestPreview_ReportsCountsWithoutDeleting(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	purger := purgetest.New(t, repo)
	defer cleanup()

	const userID = "user-preview"
	seedUser(t, rawDB, userID)

	counts, err := purger.Preview(context.Background(), userID)
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if counts.Projects != 1 {
		t.Errorf("Projects = %d, want 1", counts.Projects)
	}
	if counts.Chats != 1 {
		t.Errorf("Chats = %d, want 1", counts.Chats)
	}
	if counts.Worktrees != 1 {
		t.Errorf("Worktrees = %d, want 1", counts.Worktrees)
	}
	if counts.Messages != 1 {
		t.Errorf("Messages = %d, want 1", counts.Messages)
	}
	if !counts.HasProviderCredentials {
		t.Error("HasProviderCredentials = false, want true (credentials seeded)")
	}

	if n := countRows(t, rawDB, "projects", userID); n != 1 {
		t.Errorf("Preview deleted data: projects = %d, want 1", n)
	}
}

// TestPurge_EmptyUserIDRejected: a missing auth context must be a loud error,
// never a silent "deleted 0 rows" success.
func TestPurge_EmptyUserIDRejected(t *testing.T) {
	repo, _, cleanup := db.SetupTestDBWithRawDB(t)
	purger := purgetest.New(t, repo)
	defer cleanup()

	if _, err := purger.Purge(context.Background(), ""); err == nil {
		t.Fatal("Purge(\"\") returned nil error, want a rejection")
	}
}

// TestPurge_IsIdempotent: a retry after a successful delete must succeed and
// report nothing, so a client that resends is not shown an error.
func TestPurge_IsIdempotent(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	purger := purgetest.New(t, repo)
	defer cleanup()

	const userID = "user-twice"
	seedUser(t, rawDB, userID)

	if _, err := purger.Purge(context.Background(), userID); err != nil {
		t.Fatalf("first Purge: %v", err)
	}
	second, err := purger.Purge(context.Background(), userID)
	if err != nil {
		t.Fatalf("second Purge: %v", err)
	}
	if second != 0 {
		t.Errorf("second Purge deleted %d rows, want 0", second)
	}
}

// A deleted account leaves no connection, ciphertext, audit row, in-flight
// OAuth flow, or wrapped data-encryption key. Dropping the DEK is the
// crypto-shredding step: it makes any sealed copy that survives elsewhere
// (a backup) unreadable.
func TestPurge_RemovesConnectionsAndShredsVaultKey(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	purger := purgetest.New(t, repo)
	defer cleanup()
	ctx := context.Background()
	const userID, otherID = "user-under-test", "bystander"

	for _, u := range []string{userID, otherID} {
		mustExec(t, rawDB, `INSERT INTO vault_keys (id, tenant_kind, tenant_id, version, kek_id, wrapped_dek, state)
			VALUES ($1,'user',$2,1,'v1','\x01','primary')`, "vk-"+u, u)
		mustExec(t, rawDB, `INSERT INTO connections (id, user_id, integration_id, auth_kind, name, status)
			VALUES ($1,$2,'github','api_key','n','active')`, "conn-"+u, u)
		mustExec(t, rawDB, `INSERT INTO connection_secrets (connection_id, field, vault_key_id, ciphertext)
			VALUES ($1,'api_key',$2,'\x02')`, "conn-"+u, "vk-"+u)
		mustExec(t, rawDB, `INSERT INTO connection_events (connection_id, user_id, kind, actor) VALUES ($1,$2,'created','x')`, "conn-"+u, u)
		mustExec(t, rawDB, `INSERT INTO oauth_flows (state_hash, user_id, session_id_hash, integration_id, pkce_verifier_sealed, expires_at)
			VALUES ($1,$2,'\x01','github','\x01', now())`, []byte("h-"+u), u)
	}

	if _, err := purger.Purge(ctx, userID); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	for _, q := range []string{
		`SELECT count(*) FROM connections WHERE user_id = $1`,
		`SELECT count(*) FROM connection_secrets WHERE connection_id = 'conn-' || $1`,
		`SELECT count(*) FROM connection_events WHERE user_id = $1`,
		`SELECT count(*) FROM oauth_flows WHERE user_id = $1`,
		`SELECT count(*) FROM vault_keys WHERE tenant_id = $1`,
	} {
		var n int
		if err := rawDB.QueryRowContext(ctx, q, userID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%s: %d rows survived the purge", q, n)
		}
	}
	var survived int
	if err := rawDB.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM connections WHERE user_id=$1)
		+ (SELECT count(*) FROM vault_keys WHERE tenant_id=$1) + (SELECT count(*) FROM connection_secrets WHERE connection_id='conn-'||$1)`, otherID).Scan(&survived); err != nil {
		t.Fatal(err)
	}
	if survived != 3 {
		t.Errorf("the purge touched another user's vault data: %d/3 rows remain", survived)
	}
}

// An org connection's user_id is the admin who created it, for attribution
// only: deleting that admin's account must not delete the org's connection,
// its secrets (sealed under the org's tenant) or the org's vault key.
func TestPurge_KeepsTheOrgConnectionsAnAdminCreated(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	purger := purgetest.New(t, repo)
	defer cleanup()
	ctx := context.Background()
	const admin = "org-admin"
	seedUser(t, rawDB, admin)
	mustExec(t, rawDB, `INSERT INTO vault_keys (id, tenant_kind, tenant_id, version, kek_id, wrapped_dek, state)
		VALUES ('vk-user','user',$1,1,'v1','\x01','primary'), ('vk-org','org','org-1',1,'v1','\x01','primary')`, admin)
	mustExec(t, rawDB, `INSERT INTO connections (id, owner_kind, user_id, org_id, integration_id, auth_kind, name, status)
		VALUES ('conn-personal','user',$1,NULL,'slack','api_key','mine','active'),
		       ('conn-org','org',$1,'org-1','slack','api_key','org bot','active')`, admin)
	mustExec(t, rawDB, `INSERT INTO connection_secrets (connection_id, field, vault_key_id, ciphertext)
		VALUES ('conn-personal','api_key','vk-user','\x02'), ('conn-org','api_key','vk-org','\x02')`)

	if _, err := purger.Purge(ctx, admin); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	var personal, org, orgSecrets, orgKey int
	if err := rawDB.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM connections WHERE id='conn-personal'),
		(SELECT count(*) FROM connections WHERE id='conn-org'),
		(SELECT count(*) FROM connection_secrets WHERE connection_id='conn-org'),
		(SELECT count(*) FROM vault_keys WHERE id='vk-org')`).Scan(&personal, &org, &orgSecrets, &orgKey); err != nil {
		t.Fatal(err)
	}
	if personal != 0 {
		t.Errorf("the admin's personal connection survived the purge")
	}
	if org != 1 || orgSecrets != 1 || orgKey != 1 {
		t.Errorf("the purge removed the org's connection (%d), its secrets (%d) or the org's key (%d); want all kept", org, orgSecrets, orgKey)
	}
}

// An org's provider account (an API key an admin added) is the org's, keyed by
// the owner key 'org:<org_id>' and sealed under the org's tenant. Purging the
// admin who added it removes their own accounts and their grants, and keeps the
// org's key, its grants to others and its limit state
// (control-plane docs/design/org-provider-accounts.md §3.1, §6).
func TestPurge_KeepsTheOrgProviderAccountsAnAdminCreated(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	purger := purgetest.New(t, repo)
	defer cleanup()
	ctx := context.Background()
	const admin = "org-admin"
	seedUser(t, rawDB, admin)
	mustExec(t, rawDB, `INSERT INTO provider_accounts (id, user_id, provider, auth_kind, identity_key, priority, secret_sealed)
		VALUES ('acct-personal', $1, 'anthropic', 'api_key', 'key:mine', 0, '\x01')`, admin)
	mustExec(t, rawDB, `INSERT INTO provider_accounts (id, user_id, owner_kind, org_id, org_access, created_by_user_id,
			provider, auth_kind, identity_key, priority, secret_sealed)
		VALUES ('acct-org', 'org:org-1', 'org', 'org-1', 'selected', $1, 'anthropic', 'api_key', 'key:org', 0, '\x01')`, admin)
	mustExec(t, rawDB, `INSERT INTO provider_account_grants (account_id, org_id, user_id, granted_by_user_id)
		VALUES ('acct-org', 'org-1', $1, $1), ('acct-org', 'org-1', 'member-2', $1)`, admin)
	mustExec(t, rawDB, `INSERT INTO provider_account_limits (account_id, user_id, observed_at) VALUES ('acct-org', 'org:org-1', '2026-11-13T00:00:00Z')`)

	if _, err := purger.Purge(ctx, admin); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	var personal, org, adminGrant, otherGrant, orgLimits int
	if err := rawDB.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM provider_accounts WHERE id='acct-personal'),
		(SELECT count(*) FROM provider_accounts WHERE id='acct-org'),
		(SELECT count(*) FROM provider_account_grants WHERE user_id=$1),
		(SELECT count(*) FROM provider_account_grants WHERE user_id='member-2'),
		(SELECT count(*) FROM provider_account_limits WHERE account_id='acct-org')`, admin).
		Scan(&personal, &org, &adminGrant, &otherGrant, &orgLimits); err != nil {
		t.Fatal(err)
	}
	if personal != 0 || adminGrant != 0 {
		t.Errorf("the admin's own account (%d) or grant (%d) survived the purge", personal, adminGrant)
	}
	if org != 1 || otherGrant != 1 || orgLimits != 1 {
		t.Errorf("the purge removed the org's key (%d), a grant the admin made to another member (%d) or the key's limits (%d); want all kept", org, otherGrant, orgLimits)
	}
}

func mustExec(t *testing.T, d *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := d.Exec(q, args...); err != nil {
		t.Fatalf("exec %q: %v", q, err)
	}
}

// A model call that is still in flight when its account is deleted finishes
// afterwards and records its usage. That must not bring the user's usage back:
// the purge fences the user, and the ledger refuses a fenced user. Run with the
// writer racing the purge so both orderings are exercised: a write that lands
// first is deleted by the purge, a write that lands after is refused.
func TestPurge_AnInFlightModelCallCannotRecreateUsage(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	purger := purgetest.New(t, repo)
	defer cleanup()
	ctx := context.Background()

	const userID = "user-in-flight"
	seedUser(t, rawDB, userID)

	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := llmusagetest.New(t, repo).RecordLLMCallUsage(ctx, db.LLMCallUsage{
				ID: fmt.Sprintf("late-%d", i), UserID: userID, ChatID: "gone", Provider: "anthropic", Model: "m",
				AuthMode: "byok", Purpose: "chat", InputTokens: 10, Outcome: "success", Attempt: 1, CreatedAt: time.Now(),
			})
			if err != nil {
				t.Errorf("RecordLLMCallUsage: %v", err)
			}
		}()
	}
	close(start)
	if _, err := purger.Purge(ctx, userID); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	wg.Wait()

	// Writers that were still running after the purge committed are refused, and
	// those that finished before it were deleted by it.
	for _, table := range []string{"llm_call_usage", "llm_call_usage_daily"} {
		if n := countRows(t, rawDB, table, userID); n != 0 {
			t.Errorf("%s: %d rows for a purged account, want 0", table, n)
		}
	}

	// A call that finishes long after the purge is refused too.
	written, err := llmusagetest.New(t, repo).RecordLLMCallUsage(ctx, db.LLMCallUsage{
		ID: "much-later", UserID: userID, Provider: "anthropic", Model: "m", AuthMode: "byok", Purpose: "chat",
		Outcome: "success", Attempt: 1, CreatedAt: time.Now(),
	})
	if err != nil || written {
		t.Fatalf("a call after the purge: written=%v err=%v, want refused", written, err)
	}
	if n := countRows(t, rawDB, "llm_call_usage_daily", userID); n != 0 {
		t.Errorf("rollup recreated after the purge: %d rows", n)
	}
}

// The reviewer's reproduction: a call that STARTS after the purge transaction
// began, while the purge is still running, and commits after it. The purge's
// fence timestamp is the transaction's start, so any comparison of times lets
// this call through. The purge holds the user's lock; the call is started
// during that window and must be refused once the purge commits.
func TestPurge_ACallStartedMidPurgeCannotRecreateUsage(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	ctx := context.Background()

	const userID = "user-mid-purge"
	seedUser(t, rawDB, userID)

	// The purge's lock, fence and ledger deletes, held open: what a concurrent
	// writer can observe of Purge before it commits.
	tx, err := rawDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, store.LLMUsageUserLockKey(userID)); err != nil {
		t.Fatalf("lock: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO llm_usage_purged_users (user_id) VALUES ($1)`, userID); err != nil {
		t.Fatalf("fence: %v", err)
	}
	for _, table := range []string{"llm_call_usage", "llm_call_usage_daily"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE user_id = $1`, userID); err != nil {
			t.Fatalf("delete %s: %v", table, err)
		}
	}
	time.Sleep(2 * time.Millisecond) // a clock tick: the purge transaction is now older than the call below

	type result struct {
		written bool
		err     error
	}
	done := make(chan result, 1)
	go func() {
		written, err := llmusagetest.New(t, repo).RecordLLMCallUsage(ctx, db.LLMCallUsage{
			ID: "started-mid-purge", UserID: userID, ChatID: "gone", Provider: "anthropic", Model: "m",
			AuthMode: "byok", Purpose: "chat", InputTokens: 10, Outcome: "success", Attempt: 1,
			CreatedAt: time.Now(), // later than the purge transaction's start
		})
		done <- result{written, err}
	}()

	select {
	case r := <-done:
		t.Fatalf("the call did not wait for the purge's lock: %+v", r)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	r := <-done
	if r.err != nil {
		t.Fatalf("RecordLLMCallUsage: %v", r.err)
	}
	if r.written {
		t.Error("a call that started during the purge was recorded after it")
	}
	if n := countRows(t, rawDB, "llm_call_usage", userID); n != 0 {
		t.Errorf("llm_call_usage: %d rows after the purge, want 0", n)
	}
	if n := countRows(t, rawDB, "llm_call_usage_daily", userID); n != 0 {
		t.Errorf("llm_call_usage_daily: %d rows after the purge, want 0", n)
	}
}

// The run-scope columns of a model call (agent-analytics.md §3.2, §4) go with
// the account: deleting it leaves no row that names the account's projects,
// runs, workflows, provider requests, gateway calls or costs. They are on llm_call_usage,
// which the purge deletes by user, so this pins that no new column moved them
// anywhere the purge does not reach.
func TestPurge_RemovesTheRunScopeOfModelCalls(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	purger := purgetest.New(t, repo)
	defer cleanup()
	ctx := context.Background()

	const userID = "user-run-scope"
	seedUser(t, rawDB, userID)
	ttft, nanos := int64(300), int64(4_500_000)
	written, err := llmusagetest.New(t, repo).RecordLLMCallUsage(ctx, db.LLMCallUsage{
		ID: "scoped-call", UserID: userID, ChatID: "chat-" + userID, Provider: "reliant", Model: "m",
		AuthMode: "managed", Purpose: "chat", Outcome: "success", Attempt: 1,
		CreatedAt:  time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC),
		WorkflowID: "wf-run-scope", ThreadID: "thread-run-scope", WorkflowName: "agent", NodeID: "call_llm",
		Preset: "researcher", ProjectID: "proj-run-scope", AIRunID: "ai-run-scope", AIRootRunID: "ai-root-run-scope",
		ProviderRequestID: "req-run-scope", GatewayCallID: "call-run-scope", TTFTMs: &ttft, CostUSDNanos: &nanos, CostBasis: store.LLMCostBasisReported,
	})
	if err != nil || !written {
		t.Fatalf("RecordLLMCallUsage: written=%v err=%v", written, err)
	}

	if _, err := purger.Purge(ctx, userID); err != nil {
		t.Fatalf("Purge: %v", err)
	}

	var n int
	if err := rawDB.QueryRow(`SELECT count(*) FROM llm_call_usage WHERE user_id = $1
		OR workflow_id = 'wf-run-scope' OR thread_id = 'thread-run-scope' OR project_id = 'proj-run-scope'
		OR ai_run_id = 'ai-run-scope' OR ai_root_run_id = 'ai-root-run-scope' OR provider_request_id = 'req-run-scope'
		OR gateway_call_id = 'call-run-scope'`,
		userID).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Errorf("llm_call_usage: %d rows still name the purged account's runs, want 0", n)
	}
}

// A purged user's chat grants go with them (control-plane
// docs/design/chat-collaboration.md §3.1): the grants they held on other
// people's chats, and every grant on their own chats. Another person's
// grants on another person's chat stay.
func TestPurge_RemovesChatGrants(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	purger := purgetest.New(t, repo)
	defer cleanup()
	ctx := context.Background()
	const victim, bystander, third = "user-deleted", "user-retained", "user-third"
	seedUser(t, rawDB, victim)
	seedUser(t, rawDB, bystander)
	// The victim holds a grant on the bystander's chat; the bystander and a
	// third person hold grants on the victim's chat; the third person holds
	// one on the bystander's chat.
	mustExec(t, rawDB, `INSERT INTO chat_members (chat_id, user_id, role, granted_by) VALUES
		('chat-user-retained', $1, 'reply', $2),
		('chat-user-deleted', $2, 'manage', $1),
		('chat-user-deleted', $3, 'view', $1),
		('chat-user-retained', $3, 'view', $2)`, victim, bystander, third)

	if _, err := purger.Purge(ctx, victim); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	var held, onTheirs, kept int
	if err := rawDB.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM chat_members WHERE user_id = $1),
		(SELECT count(*) FROM chat_members WHERE chat_id = 'chat-user-deleted'),
		(SELECT count(*) FROM chat_members WHERE chat_id = 'chat-user-retained' AND user_id = $2)`,
		victim, third).Scan(&held, &onTheirs, &kept); err != nil {
		t.Fatal(err)
	}
	if held != 0 || onTheirs != 0 {
		t.Errorf("the purge left %d grants the victim held and %d on their chat, want none", held, onTheirs)
	}
	if kept != 1 {
		t.Errorf("the purge removed another person's grant on another person's chat")
	}
}

// A tool call in flight when its account is deleted finishes afterwards and
// writes its usage record (tool_call_usage). It takes the model calls' lock
// and fence, so the record either commits first and goes with the purge, or
// is refused: none outlives the account.
func TestPurge_AnInFlightToolCallCannotRecreateUsage(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	purger := purgetest.New(t, repo)
	defer cleanup()
	ctx := context.Background()
	at := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC) // fixture data, not a clock

	const userID = "user-tool-in-flight"
	seedUser(t, rawDB, userID)
	rec := func(id string) store.ToolCallUsageRecord {
		return store.ToolCallUsageRecord{
			ID: id, Attempt: 1, UserID: userID, ChatID: "chat-" + userID, ToolName: "shell",
			ToolKind: store.ToolKindBuiltin, Location: "daemon", Outcome: store.ToolOutcomeSuccess, CreatedAt: at,
		}
	}

	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			// The account purge tombstones no chat, so the table's write
			// admission admits a late write; the fence refuses it.
			if _, err := llmusagetest.New(t, repo).RecordToolCallUsage(ctx, rec(fmt.Sprintf("late-%d", i))); err != nil {
				t.Errorf("RecordToolCallUsage: %v", err)
			}
		}()
	}
	close(start)
	if _, err := purger.Purge(ctx, userID); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	wg.Wait()
	if n := countRows(t, rawDB, "tool_call_usage", userID); n != 0 {
		t.Errorf("tool_call_usage: %d rows for a purged account, want 0", n)
	}

	written, err := llmusagetest.New(t, repo).RecordToolCallUsage(ctx, rec("much-later"))
	if err != nil || written {
		t.Fatalf("a tool call after the purge: written=%v err=%v, want refused", written, err)
	}
}

// A member's insights rollups (agent-analytics.md §3.1) go with the account;
// the org's team totals, which name no one, stay. A call that predates the
// rollups goes with the purge too, so the backfill folds nothing for the
// account afterwards.
func TestPurge_RemovesInsightsMemberRowsKeepsTeamTotals(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	purger := purgetest.New(t, repo)
	defer cleanup()
	ctx := context.Background()
	at := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC) // fixture data, not a clock

	const userID = "user-insights"
	seedUser(t, rawDB, userID)
	ledger := llmusagetest.New(t, repo)
	call := func(id string) db.LLMCallUsage {
		return db.LLMCallUsage{ID: id, UserID: userID, OrgID: "org-insights", ChatID: "chat-" + userID, Provider: "reliant",
			Model: "m", AuthMode: "managed", Purpose: "chat", Outcome: "success", Attempt: 1, CreatedAt: at}
	}
	for _, id := range []string{"a", "b"} {
		if written, err := ledger.RecordLLMCallUsage(ctx, call(id)); err != nil || !written {
			t.Fatalf("RecordLLMCallUsage: written=%v err=%v", written, err)
		}
	}
	if _, err := rawDB.Exec(`UPDATE llm_call_usage SET insights_folded = false WHERE id = 'b'`); err != nil {
		t.Fatal(err)
	}

	if _, err := purger.Purge(ctx, userID); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	if n, err := ledger.FoldInsights(ctx); err != nil || n != 0 {
		t.Fatalf("FoldInsights after the purge: folded=%d err=%v, want nothing left to fold", n, err)
	}
	for _, table := range []string{"insights_model_calls_member_daily", "insights_tool_calls_member_daily"} {
		if n := countRows(t, rawDB, table, userID); n != 0 {
			t.Errorf("%s: %d rows survived the purge, want 0", table, n)
		}
	}
	var team int
	if err := rawDB.QueryRow(`SELECT coalesce(sum(calls), 0) FROM insights_model_calls_daily WHERE org_id = 'org-insights'`).Scan(&team); err != nil {
		t.Fatal(err)
	}
	if team != 2 {
		t.Errorf("the org's team totals after the purge: %d calls, want 2", team)
	}
}

// A purged person's private project groups go; an org group they created is
// the org's and stays, one stored with folder_saved_at too: it can hold other
// people's projects. One the previous release saved since (updated_at moved
// on) is private again, and goes.
func TestPurge_RemovesPrivateProjectGroupsOnly(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	purger := purgetest.New(t, repo)
	defer cleanup()

	const userID = "group-user"
	mustExec(t, rawDB, `INSERT INTO project_groups (id, org_id, created_by, name, visibility) VALUES
		('private-group', 'acme', $1, 'Mine', 'private'),
		('org-group', 'acme', $1, 'Team', 'org'),
		('someone-elses', 'acme', 'other-user', 'Theirs', 'private')`, userID)
	saved := time.Date(2027, 1, 1, 12, 0, 0, 123456000, time.UTC)
	mustExec(t, rawDB, `INSERT INTO project_groups (id, org_id, created_by, name, visibility, updated_at, folder_saved_at) VALUES
		('folder', 'acme', $1, 'Shop', 'private', $2, $2),
		('saved-since', 'acme', $1, 'Hidden', 'private', $3, $2)`, userID, saved, saved.Add(time.Minute))
	mustExec(t, rawDB, `INSERT INTO projects (id, user_id, name, path, org_id, created_at, updated_at, last_active) VALUES
		('others-project', 'other-user', 'web', '/home/other/web', 'acme', $1, $1, $1)`, saved)
	mustExec(t, rawDB, `INSERT INTO project_group_members (group_id, project_id, position) VALUES
		('folder', 'others-project', 0)`)
	if _, err := purger.Purge(context.Background(), userID); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	var left []string
	rows, err := rawDB.Query(`SELECT id FROM project_groups ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		left = append(left, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(left, ",") != "folder,org-group,someone-elses" {
		t.Fatalf("project groups left after the purge: %v, want folder, org-group and someone-elses", left)
	}
	var members int
	if err := rawDB.QueryRow(`SELECT count(*) FROM project_group_members WHERE group_id = 'folder'`).Scan(&members); err != nil {
		t.Fatal(err)
	}
	if members != 1 {
		t.Fatalf("the folder kept %d of another person's projects, want 1", members)
	}
}

// What a purged user wrote, answered or queued in someone else's chat as a
// member stays in that chat's history, still not the owner's (its author id
// is kept, never NULL, which would mean the owner), but the name it was
// written under goes (control-plane docs/design/chat-collaboration.md §6.1).
// The bystander's own rows are untouched.
func TestPurge_KeepsAMembersWordsAndForgetsTheirName(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	purger := purgetest.New(t, repo)
	defer cleanup()
	ctx := context.Background()
	const victim, bystander = "user-deleted", "user-retained"
	seedUser(t, rawDB, victim)
	seedUser(t, rawDB, bystander)
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	// In the bystander's chat: the victim's message, the bystander's own
	// (named, author_user_id NULL), the victim's queued message and answer.
	mustExec(t, rawDB, `INSERT INTO messages (id, chat_id, ordinal, thread_id, context_window_id, role, created_at, updated_at, seq, author_user_id, author_name)
		VALUES ('member-msg', 'chat-user-retained', 2, 'thread-user-retained', 'cw-user-retained', 1, $2, $2, 2, $1, 'Dana'),
		       ('owner-msg', 'chat-user-retained', 3, 'thread-user-retained', 'cw-user-retained', 1, $2, $2, 3, NULL, 'Alex')`, victim, now)
	// The owner sent theirs before the member's was delivered: the chat's
	// latest human turn is the member's.
	mustExec(t, rawDB, `UPDATE messages SET sent_at = $2 WHERE id = $1`, "owner-msg", now.Add(-time.Minute))
	mustExec(t, rawDB, `INSERT INTO agent_messages (id, chat_id, from_thread_id, to_thread_id, kind, body, status, created_at, author_user_id, author_name)
		VALUES ('member-queued', 'chat-user-retained', 'thread-user-retained', 'thread-user-retained', 4, 'hi', 1, $2, $1, 'Dana')`, victim, now)
	mustExec(t, rawDB, `INSERT INTO questions (id, chat_id, workflow_id, thread_id, step_id, status, answered_by, created_at)
		VALUES ('member-answer', 'chat-user-retained', 'wf', 'thread-user-retained', 's', 2, $1, $2)`, victim, now)

	if _, err := purger.Purge(ctx, victim); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	var author, name, ownerName sql.NullString
	if err := rawDB.QueryRowContext(ctx, `SELECT author_user_id, author_name FROM messages WHERE id = 'member-msg'`).Scan(&author, &name); err != nil {
		t.Fatalf("the member's message in another's chat must stay: %v", err)
	}
	if author.String != victim || name.Valid {
		t.Errorf("member's message: author %q name %v, want the id kept and the name cleared", author.String, name)
	}
	if err := rawDB.QueryRowContext(ctx, `SELECT author_name FROM messages WHERE id = 'owner-msg'`).Scan(&ownerName); err != nil || ownerName.String != "Alex" {
		t.Errorf("the bystander's own name changed: %v %v", ownerName, err)
	}
	var queuedAuthor, queuedName sql.NullString
	if err := rawDB.QueryRowContext(ctx, `SELECT author_user_id, author_name FROM agent_messages WHERE id = 'member-queued'`).Scan(&queuedAuthor, &queuedName); err != nil {
		t.Fatalf("the member's queued message must stay: %v", err)
	}
	if queuedAuthor.String != victim || queuedName.Valid {
		t.Errorf("queued message: author %q name %v, want the id kept and the name cleared", queuedAuthor.String, queuedName)
	}
	var answeredBy sql.NullString
	if err := rawDB.QueryRowContext(ctx, `SELECT answered_by FROM questions WHERE id = 'member-answer'`).Scan(&answeredBy); err != nil || answeredBy.String != victim {
		t.Errorf("an answer in another's chat must stay theirs, never the owner's (NULL): %v %v", answeredBy, err)
	}
	// So the purged member's turn stays the latest: purging them neither
	// turns it into the owner's nor drops it, which would fall back to the
	// owner's older message and end the span with nothing new from the owner.
	if author, stamped, err := store.LatestHumanTurnAuthor(ctx, repo.ORM(), "chat-user-retained"); err != nil || !stamped || author != victim {
		t.Errorf("latest turn after the purge: (%q, %v, %v), want the purged member's", author, stamped, err)
	}
}

// The people named on the user's projects, and the user's name on another
// person's, go with the account; the rest of that project's stay.
func TestPurge_RemovesProjectMembers(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	purger := purgetest.New(t, repo)
	const victim, bystander = "user-named-gone", "user-named-kept"
	for _, u := range []string{victim, bystander} {
		mustExec(t, rawDB, `INSERT INTO projects (id, name, path, user_id, is_git_repo, created_at, updated_at, last_active)
			VALUES ('proj-' || $1, 'p', '/p/' || $1, $1, true, now(), now(), now())`, u)
	}
	for _, row := range [][2]string{{"proj-" + victim, bystander}, {"proj-" + bystander, victim}, {"proj-" + bystander, "someone-else"}} {
		mustExec(t, rawDB, `INSERT INTO project_members (project_id, user_id, granted_by) VALUES ($1, $2, 'o')`, row[0], row[1])
	}
	if _, err := purger.Purge(context.Background(), victim); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	var left string
	if err := rawDB.QueryRow(`SELECT coalesce(string_agg(project_id || ':' || user_id, ',' ORDER BY user_id), '') FROM project_members`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if want := "proj-" + bystander + ":someone-else"; left != want {
		t.Errorf("project_members after the purge = %q, want %q", left, want)
	}
}
