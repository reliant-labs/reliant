// Copyright (c) 2026 Reliant Labs
package accountpurge_test

import (
	"context"
	"database/sql"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/accountpurge/purgetest"
	"github.com/reliant-labs/reliant/internal/db"
)

// memoryTablesCovered is every memory_* table and how its purge is proven
// below. A new memory table fails TestPurge_CoversEveryMemoryTable until it
// is added here, with a seed and an assertion in TestPurge_RemovesMemory.
var memoryTablesCovered = []string{
	"memory_citations",           // cascades with the user's facts
	"memory_consolidation_state", // by owner
	"memory_episodes",            // the user's chats' and their own
	"memory_items",               // the user's facts; an approved org fact is reassigned (O2)
	"memory_keyed_receipts",      // by owner, including retained org facts
	"memory_org_settings",        // the org's: kept
	"memory_review_flags",        // cascades with the facts; resolved_by nulled
	"memory_sources",             // cascades with the facts; others' scrubbed of the user's chat
	"memory_thread_policies",     // the user's chats'
	"memory_user_settings",       // by user
	"memory_uses",                // the user's chats' and their facts'
}

func TestPurge_CoversEveryMemoryTable(t *testing.T) {
	_, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	rows, err := rawDB.Query(`SELECT table_name FROM information_schema.tables
		WHERE table_schema = 'public' AND table_name LIKE 'memory\_%' ORDER BY table_name`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var tables []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		tables = append(tables, name)
	}
	require.NoError(t, rows.Err())
	want := append([]string(nil), memoryTablesCovered...)
	sort.Strings(want)
	require.Equal(t, want, tables, "a memory table the purge test does not cover: add it to memoryTablesCovered and TestPurge_RemovesMemory")
}

// TestPurge_RemovesMemory proves, table by table, that account deletion
// removes the person's memory and leaves everyone else's alone; an org fact
// another person approved is reassigned to them instead (owner decision O2).
func TestPurge_RemovesMemory(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	purger := purgetest.New(t, repo)
	const victim, bystander = "user-mem-gone", "user-mem-kept"
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := rawDB.Exec(q, args...)
		require.NoError(t, err, q)
	}
	for _, u := range []string{victim, bystander} {
		seedUser(t, rawDB, u)
		exec(`INSERT INTO memory_items (id, scope, owner_user_id, kind, subject, body, author_kind, content_hash)
			VALUES ('fact-' || $1, 'user', $1, 'preference', 'TZ', 'UTC+1', 'user', 'h-' || $1)`, u)
		exec(`INSERT INTO memory_items (id, scope, owner_user_id, project_id, kind, subject, body, author_kind, content_hash)
			VALUES ('pfact-' || $1, 'project', $1, 'proj-' || $1, 'fact', 'CI', 'runs migrations', 'agent', 'hp-' || $1)`, u)
		exec(`INSERT INTO memory_items (id, scope, owner_user_id, kind, subject, body, author_kind, content_hash, status, retired_at, superseded_by)
			VALUES ('old-' || $1, 'user', $1, 'preference', 'TZ', 'UTC', 'user', 'ho-' || $1, 'superseded', now(), 'fact-' || $1)`, u)
		exec(`INSERT INTO memory_sources (id, memory_id, source_kind, chat_id, thread_id, excerpt) VALUES ('src-' || $1, 'fact-' || $1, 'chat', 'chat-' || $1, 'thread-' || $1, 'I am in Berlin')`, u)
		exec(`INSERT INTO memory_citations (id, memory_id, ref_kind, ref) VALUES ('cite-' || $1, 'pfact-' || $1, 'url', '{"url":"https://example.com"}')`, u)
		exec(`INSERT INTO memory_episodes (id, chat_id, thread_id, owner_user_id, title, summary) VALUES ('ep-' || $1, 'chat-' || $1, 'thread-' || $1, $1, 'Fixed CI', 'It was flaky')`, u)
		exec(`INSERT INTO memory_uses (id, chat_id, thread_id, memory_id, how) VALUES ('use-' || $1, 'chat-' || $1, 'thread-' || $1, 'fact-' || $1, 'recall')`, u)
		exec(`INSERT INTO memory_thread_policies (thread_id, chat_id, read_namespaces, write_namespace, resolved_from) VALUES ('thread-' || $1, 'chat-' || $1, '{gtm,general}', 'gtm', 'workflow')`, u)
		exec(`INSERT INTO memory_review_flags (id, kind, a_id, b_id, detected_by) VALUES ('flag-' || $1, 'duplicate', 'fact-' || $1, 'pfact-' || $1, 'consolidator')`, u)
		exec(`INSERT INTO memory_user_settings (user_id, mode) VALUES ($1, 'no_learn')`, u)
		exec(`INSERT INTO memory_consolidation_state (owner_user_id, watermark) VALUES ($1, now())`, u)
		exec(`INSERT INTO memory_keyed_receipts (owner_user_id, idempotency_key, memory_id)
			VALUES ($1, 'execution-' || $1, 'fact-' || $1), ($1, 'old-execution-' || $1, 'old-' || $1)`, u)
	}
	// The bystander's fact learned in the victim's (shared) chat, and a flag
	// between bystander facts the victim resolved.
	exec(`INSERT INTO memory_sources (id, memory_id, source_kind, chat_id, thread_id, message_id, excerpt)
		VALUES ('src-cross', 'fact-` + bystander + `', 'chat', 'chat-` + victim + `', 'thread-` + victim + `', 'msg-1', 'the victim said this')`)
	exec(`INSERT INTO memory_review_flags (id, kind, a_id, b_id, detected_by, resolved_at, resolved_by, resolution)
		VALUES ('flag-resolved', 'conflict', 'fact-`+bystander+`', 'pfact-`+bystander+`', 'user', now(), $1, 'kept_both')`, victim)
	// Org facts: one the victim wrote and the bystander approved (reassigned),
	// one the victim approved themselves and one still a proposal (both go).
	exec(`INSERT INTO memory_items (id, scope, org_id, owner_user_id, kind, subject, body, author_kind, content_hash, status, approved_by, approved_at)
		VALUES ('org-approved', 'org', 'org-1', $1, 'decision', 'ICP', 'platform teams', 'agent', 'h-icp', 'active', $2, now()),
		       ('org-self', 'org', 'org-1', $1, 'decision', 'Ships', 'Tuesdays', 'user', 'h-ships', 'active', $1, now()),
		       ('org-proposal', 'org', 'org-1', $1, 'decision', 'Tone', 'terse', 'agent', 'h-tone', 'candidate', NULL, NULL)`, victim, bystander)
	exec(`INSERT INTO memory_keyed_receipts (owner_user_id, idempotency_key, memory_id)
		VALUES ($1, 'org-execution', 'org-approved')`, victim)
	exec(`INSERT INTO memory_org_settings (org_id, share_learned_facts, updated_by) VALUES ('org-1', false, $1)`, victim)

	if _, err := purger.Purge(context.Background(), victim); err != nil {
		t.Fatalf("Purge: %v", err)
	}

	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		require.NoError(t, rawDB.QueryRow(q, args...).Scan(&n), q)
		return n
	}
	for _, u := range []struct {
		user string
		want int
	}{{victim, 0}, {bystander, 1}} {
		require.Equal(t, u.want*3, count(`SELECT count(*) FROM memory_items WHERE owner_user_id = $1 AND scope <> 'org'`, u.user), "memory_items of %s", u.user)
		require.Equal(t, u.want*2, count(`SELECT count(*) FROM memory_keyed_receipts WHERE owner_user_id = $1`, u.user), "memory_keyed_receipts of %s", u.user)
		require.Equal(t, u.want, count(`SELECT count(*) FROM memory_citations WHERE id = 'cite-' || $1`, u.user), "memory_citations of %s", u.user)
		require.Equal(t, u.want, count(`SELECT count(*) FROM memory_sources WHERE id = 'src-' || $1`, u.user), "memory_sources of %s", u.user)
		require.Equal(t, u.want, count(`SELECT count(*) FROM memory_episodes WHERE owner_user_id = $1`, u.user), "memory_episodes of %s", u.user)
		require.Equal(t, u.want, count(`SELECT count(*) FROM memory_uses WHERE id = 'use-' || $1`, u.user), "memory_uses of %s", u.user)
		require.Equal(t, u.want, count(`SELECT count(*) FROM memory_thread_policies WHERE thread_id = 'thread-' || $1`, u.user), "memory_thread_policies of %s", u.user)
		require.Equal(t, u.want, count(`SELECT count(*) FROM memory_review_flags WHERE id = 'flag-' || $1`, u.user), "memory_review_flags of %s", u.user)
		require.Equal(t, u.want, count(`SELECT count(*) FROM memory_user_settings WHERE user_id = $1`, u.user), "memory_user_settings of %s", u.user)
		require.Equal(t, u.want, count(`SELECT count(*) FROM memory_consolidation_state WHERE owner_user_id = $1`, u.user), "memory_consolidation_state of %s", u.user)
	}
	// The bystander's source from the victim's chat stays, without the victim's words.
	var chatID, excerpt, threadID, messageID sql.NullString
	require.NoError(t, rawDB.QueryRow(`SELECT chat_id, excerpt, thread_id, message_id FROM memory_sources WHERE id = 'src-cross'`).Scan(&chatID, &excerpt, &threadID, &messageID))
	require.False(t, chatID.Valid || excerpt.Valid || threadID.Valid || messageID.Valid, "scrubbed: %v %v %v %v", chatID, excerpt, threadID, messageID)
	require.Equal(t, 1, count(`SELECT count(*) FROM memory_review_flags WHERE id = 'flag-resolved' AND resolved_by IS NULL`))
	// O2: the approved org fact now belongs to its approver; the rest went.
	require.Equal(t, 1, count(`SELECT count(*) FROM memory_items WHERE id = 'org-approved' AND owner_user_id = $1 AND status = 'active'`, bystander))
	require.Equal(t, 0, count(`SELECT count(*) FROM memory_items WHERE id IN ('org-self', 'org-proposal')`))
	require.Equal(t, 1, count(`SELECT count(*) FROM memory_org_settings WHERE org_id = 'org-1'`), "the org's switch is the org's")
}
