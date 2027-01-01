// Copyright (c) 2026 Reliant Labs
package accountpurge_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/accountpurge/purgetest"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

// chatTablesNow is the fixtures' timestamp: data, not a clock.
var chatTablesNow = time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)

// chatKeyedTable is a table keyed by chat that account purge once left behind
// (reliant#3503): how to write one row of it for a user's chat, and how to
// find that row again. It is found by its own column, never through chats,
// because the chat is gone after the purge whether or not the row is.
type chatKeyedTable struct {
	table string
	// seed writes one row for user, whose project is project and chat is
	// chat. other is another user's project, for a row whose own foreign key
	// would otherwise cascade it away with the user's projects.
	seed func(t *testing.T, d *sql.DB, user, project, chat, other string)
	// byChat finds the row by chat_id; otherwise by user_id.
	byChat bool
}

var chatKeyedTables = []chatKeyedTable{
	{
		table: "chat_thread_message_counts", byChat: true,
		seed: func(t *testing.T, d *sql.DB, _, _, chat, _ string) {
			mustExec(t, d, `INSERT INTO chat_thread_message_counts (chat_id, thread_id, message_count) VALUES ($1, 'th', 3)`, chat)
		},
	},
	{
		table: "chat_message_counts_pending", byChat: true,
		seed: func(t *testing.T, d *sql.DB, _, _, chat, _ string) {
			mustExec(t, d, `INSERT INTO chat_message_counts_pending (chat_id) VALUES ($1)`, chat)
		},
	},
	{
		table: "provider_backoff", byChat: true,
		seed: func(t *testing.T, d *sql.DB, _, _, chat, _ string) {
			mustExec(t, d, `INSERT INTO provider_backoff (thread_id, chat_id, updated_at) VALUES ($1 || '-th', $1, $2)`, chat, chatTablesNow)
		},
	},
	{
		table: "user_activations",
		seed: func(t *testing.T, d *sql.DB, user, _, chat, _ string) {
			mustExec(t, d, `INSERT INTO user_activations (user_id, message_id, chat_id, activated_at) VALUES ($1, 'msg', $2, $3)`, user, chat, chatTablesNow)
		},
	},
	{
		table: "trigger_events",
		seed: func(t *testing.T, d *sql.DB, user, _, chat, _ string) {
			mustExec(t, d, `INSERT INTO trigger_events (id, user_id, kind, dedupe_key, occurred_at, outcome, chat_id, payload)
				VALUES ($1 || '-ev', $1, 'webhook', $1, $3, 'launched', $2, '{"body":"private"}')`, user, chat, chatTablesNow)
		},
	},
	{
		// The trigger lives in another user's (an org's) project, so the
		// purge's projects cascade does not reach its history.
		table: "trigger_changes",
		seed: func(t *testing.T, d *sql.DB, user, _, chat, other string) {
			mustExec(t, d, `INSERT INTO triggers (id, user_id, project_id, name, kind, workflow) VALUES ($1 || '-trg', $1, $2, 'nightly', 'schedule', 'agent')`, user, other)
			mustExec(t, d, `INSERT INTO trigger_changes (id, trigger_id, user_id, chat_id, operation, after_state, created_at)
				VALUES ($1 || '-chg', $1 || '-trg', $1, $2, 'created', '{"message":"private"}', $3)`, user, chat, chatTablesNow)
		},
	},
	{
		table: "attention_incidents",
		seed: func(t *testing.T, d *sql.DB, user, project, chat, _ string) {
			mustExec(t, d, `INSERT INTO attention_incidents (user_id, project_id, incident_key, chat_id, detail) VALUES ($1, $2, 'k', $3, 'private')`, user, project, chat)
		},
	},
	{
		table: "attention_actors",
		seed: func(t *testing.T, d *sql.DB, user, project, chat, _ string) {
			mustExec(t, d, `INSERT INTO attention_actors (run_id, chat_id, user_id, project_id, incident_key, started_at, started_at_ns)
				VALUES ($1 || '-run', $2, $1, $3, 'k', $4, $5)`, user, chat, project, chatTablesNow, chatTablesNow.UnixNano())
		},
	},
	{
		table: "integration_writes",
		seed: func(t *testing.T, d *sql.DB, user, _, chat, _ string) {
			mustExec(t, d, `INSERT INTO integration_writes (id, user_id, chat_id, integration, action, scope, target, status, created_at)
				VALUES ($1 || '-iw', $1, $2, 'github', 'comment', 'acme/app', 'issue 1', 'done', $3)`, user, chat, chatTablesNow)
		},
	},
	{
		table: "video_generation_jobs",
		seed: func(t *testing.T, d *sql.DB, user, _, chat, _ string) {
			mustExec(t, d, `INSERT INTO video_generation_jobs (tool_call_id, user_id, chat_id, driver, model_id, api_model, provider_job, state, created_at, updated_at)
				VALUES ($1 || '-tc', $1, $2, 'gemini', 'veo', 'veo-3', 'job-1', 'done', $3, $3)`, user, chat, chatTablesNow)
		},
	},
	{
		// Keyed by the caller alone: nothing about the chat cascades it.
		table: "run_start_idempotency_keys",
		seed: func(t *testing.T, d *sql.DB, user, _, chat, _ string) {
			mustExec(t, d, `INSERT INTO run_start_idempotency_keys (user_id, idempotency_key, request_hash, generation, run_id, created_at)
				VALUES ($1, 'nightly-1', 'hash', 'gen', $2 || '-run', $3)`, user, chat, chatTablesNow)
		},
	},
	{
		table: "notification_channels",
		seed: func(t *testing.T, d *sql.DB, user, _, _, _ string) {
			mustExec(t, d, `INSERT INTO notification_channels (user_id, channel, address, blocked, needs_you, automations, notices,
				time_zone, quiet_enabled, quiet_start, quiet_end, quiet_allow_blocked, digest_minute, include_titles)
				VALUES ($1, 'slack', 'U1', 'now', 'digest', 'digest', 'off', 'UTC', true, 1320, 480, false, 540, false)`, user)
		},
	},
	{
		table: "notification_messages",
		seed: func(t *testing.T, d *sql.DB, user, _, _, _ string) {
			mustExec(t, d, `INSERT INTO notification_messages (id, user_id, channel, org_id, reason, state, item_count, created_at)
				VALUES ($1 || '-msg', $1, 'slack', 'acme', 'now', 'sent', 1, $2)`, user, chatTablesNow)
		},
	},
	{
		table: "notification_items",
		seed: func(t *testing.T, d *sql.DB, user, _, chat, _ string) {
			mustExec(t, d, `INSERT INTO notification_items (user_id, channel, item_id, state, first_seen_at, last_seen_at, state_at)
				VALUES ($1, 'slack', 'approval:' || $2, 'sent', $3, $3, $3)`, user, chat, chatTablesNow)
		},
	},
}

// seedChatOwner writes a user with one project and one chat, and returns
// their ids.
func seedChatOwner(t *testing.T, d *sql.DB, user string) (project, chat string) {
	t.Helper()
	project, chat = "proj-"+user, "chat-"+user
	mustExec(t, d, `INSERT INTO projects (id, name, path, user_id, is_git_repo, created_at, updated_at, last_active)
		VALUES ($1, $1, '/srv/' || $1, $2, true, $3, $3, $3)`, project, user, chatTablesNow)
	mustExec(t, d, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
		VALUES ($1, $1, $2, $3, $4, $4, $4)`, chat, project, user, chatTablesNow)
	return project, chat
}

// TestPurge_RemovesEveryChatKeyedTable proves, one table at a time, that
// account deletion removes the rows of each table keyed by chat that it once
// left behind, and leaves another user's rows of it alone.
func TestPurge_RemovesEveryChatKeyedTable(t *testing.T) {
	for _, tc := range chatKeyedTables {
		t.Run(tc.table, func(t *testing.T) {
			repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
			defer cleanup()
			purger := purgetest.New(t, repo)

			const victim, bystander = "user-gone", "user-kept"
			victimProject, victimChat := seedChatOwner(t, rawDB, victim)
			bystanderProject, bystanderChat := seedChatOwner(t, rawDB, bystander)
			tc.seed(t, rawDB, victim, victimProject, victimChat, bystanderProject)
			tc.seed(t, rawDB, bystander, bystanderProject, bystanderChat, bystanderProject)

			count := func(user, chat string) int {
				t.Helper()
				column, key := "user_id", user
				if tc.byChat {
					column, key = "chat_id", chat
				}
				var n int
				if err := rawDB.QueryRow(`SELECT count(*) FROM `+tc.table+` WHERE `+column+` = $1`, key).Scan(&n); err != nil {
					t.Fatalf("count %s: %v", tc.table, err)
				}
				return n
			}
			if n := count(victim, victimChat); n != 1 {
				t.Fatalf("%s: seeded %d rows, want 1", tc.table, n)
			}

			if _, err := purger.Purge(context.Background(), victim); err != nil {
				t.Fatalf("Purge: %v", err)
			}

			if n := count(victim, victimChat); n != 0 {
				t.Errorf("%s: %d rows survived account deletion, want 0 — add it to purgeSteps in accountpurge.go", tc.table, n)
			}
			if n := count(bystander, bystanderChat); n != 1 {
				t.Errorf("%s: the other user has %d rows after the purge, want 1", tc.table, n)
			}
		})
	}
}

// Deleting the account removes the launch events that outlived their chats and
// name neither a chat nor an activation, also when their project is already
// gone, with the checks and pool waiters that hang on them, and nothing else.
func TestPurge_RemovesLaunchEventsThatOutlivedTheirChats(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	ctx := context.Background()
	const victim, bystander = "user-gone", "user-kept"
	for _, user := range []string{victim, bystander} {
		project, chat := seedChatOwner(t, rawDB, user)
		mustExec(t, rawDB, `INSERT INTO trigger_events (id, user_id, kind, dedupe_key, occurred_at, outcome, chat_id, payload, capacity_project_id, capacity_workflow_ref, capacity_order)
			SELECT $1 || k, $1, k, $1 || k, $3, 'launched', $2, '{"parent_chat_id": "caller"}', CASE WHEN slot THEN 'p' END, CASE WHEN slot THEN 'wf' END,
				CASE WHEN slot THEN nextval('trigger_capacity_order_seq') END
			FROM (VALUES ('agent.start_run', false), ('webhook', true), ('integration', false)) v(k, slot)`, user, chat, chatTablesNow)
		mustExec(t, rawDB, `INSERT INTO workflow_check_runs (id, trigger_event_id, name, user_id, owner, repo, head_sha, timeout_seconds, next_sync_at)
			VALUES ($1 || '-check', $1 || 'integration', 'ci', $1, 'o', 'r', 'sha', 60, $2)`, user, chatTablesNow)
		mustExec(t, rawDB, `INSERT INTO machine_pools (id, user_id, name, selector, min_members, max_members, member_size, max_runs_per_member, created_at, updated_at)
			VALUES ($1 || '-pool', $1, 'ci', '{"role": "ci"}', 0, 0, '', 2, $2, $2)`, user, chatTablesNow)
		mustExec(t, rawDB, `INSERT INTO machine_pool_waiters (machine_pool_id, waiter_key, user_id, project_id, trigger_event_id)
			VALUES ($1 || '-pool', 'event:' || $1, $1, 'p', $1 || 'webhook')`, user)
		if err := store.RemoveChat(ctx, repo.ORM(), chat); err != nil {
			t.Fatalf("RemoveChat: %v", err)
		}
		if err := store.DeleteUserProject(ctx, repo.ORM(), project, user); err != nil {
			t.Fatalf("DeleteUserProject: %v", err)
		}
	}
	count := func(table, user string) int {
		t.Helper()
		var n int
		if err := rawDB.QueryRow(`SELECT count(*) FROM `+table+` WHERE user_id = $1`, user).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	want := map[string]int{"trigger_events": 3, "workflow_check_runs": 1, "machine_pool_waiters": 1}
	for table, n := range want {
		if got := count(table, victim); got != n {
			t.Fatalf("%s: %d rows outlived the chat, want %d", table, got, n)
		}
	}
	if _, err := purgetest.New(t, repo).Purge(ctx, victim); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	for table, n := range want {
		if got := count(table, victim); got != 0 {
			t.Errorf("%s: %d rows survived the account", table, got)
		}
		if got := count(table, bystander); got != n {
			t.Errorf("%s: %d rows of an account that stays, want %d", table, got, n)
		}
	}
}
