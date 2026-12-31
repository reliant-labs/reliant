// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"regexp"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// keptWhenAChatIsDeleted names every table with a chat, thread or run column
// whose rows a chat's deletion leaves, and why. One line a table, in name
// order.
var keptWhenAChatIsDeleted = map[string]string{
	"attention_actors":           "per-run fence against a late completion; goes with the account",
	"attention_incidents":        "fence against a late completion; goes with the account",
	"background_processes":       "the project's processes; go with the project or account",
	"chats":                      "source_general_chat_id of another chat, set NULL by the key",
	"connection_events":          "a connection's history; run_id only labels the event",
	"connection_grant_requests":  "a connection's grant request; run_id only labels it",
	"gtm_auto_send_grants":       "the org's GTM settings; run_id is provenance",
	"gtm_email_messages":         "gmail_thread_id is Gmail's",
	"gtm_first_party_sources":    "the org's GTM records; the chat id is provenance",
	"gtm_ideas":                  "the org's GTM records; the chat id is provenance",
	"gtm_items":                  "gmail_thread_id is Gmail's",
	"gtm_metric_snapshots":       "the org's GTM records; the chat id is provenance",
	"gtm_publications":           "the org's GTM records; the run id is provenance",
	"gtm_share_links":            "the org's GTM records; the chat id is provenance",
	"gtm_signals":                "the org's GTM records; the run id is provenance",
	"gtm_strategies":             "the org's GTM records; the chat id is provenance",
	"gtm_work_attempts":          "the org's GTM work queue; the run id is provenance",
	"inbox_notices":              "the person's Inbox; goes with the account",
	"incidents":                  "the project's incident history",
	"integration_writes":         "log of writes to connected services, kept 30 days",
	"llm_call_usage":             "usage ledger, counts only; goes with the account",
	"main_health":                "the project's pipeline state",
	"memory_sources":             "a remembered fact's source, which outlives the chat with its excerpt",
	"pipeline_attempts":          "the project's pipeline history",
	"pipeline_decisions":         "the project's pipeline history",
	"pr_head_verdicts":           "the project's pull request state",
	"pr_pipeline":                "the project's pull request state",
	"pr_record_checks":           "check_run_id is GitHub's",
	"purged_chats":               "the tombstone the deletion writes",
	"purged_workflows":           "the tombstone the deletion writes",
	"queue_batches":              "the project's merge queue",
	"run_start_idempotency_keys": "StartRun's keys, kept 24 hours",
	"service_account_run_starts": "a service account's start counter",
	"trigger_changes":            "the activation's configuration history",
	"trigger_events":             "the activation's firing history",
	"user_activations":           "the person's first-message milestone; goes with the account",
	"video_generation_jobs":      "a provider job's record; goes with the project or account",
	"webhook_deliveries":         "delivery log of a webhook endpoint",
	"webhook_outbox":             "deliveries still to send to a webhook endpoint",
	"workflow_carries":           "an activation's carried value; run_id names the run that saved it",
	"workflow_check_runs":        "GitHub check of a firing; goes with its firing",
	"workflow_drafts":            "the person's workflow draft, which outlives the chat",
	"worktrees":                  "the project's checkout, which outlives the chat",
}

var deletesFrom = regexp.MustCompile(`DELETE FROM (\w+)`)

// A table that says which chat, thread or run a row is of is either emptied of
// a deleted chat's rows, by a statement of the purge or by an ON DELETE
// CASCADE from a table the purge deletes, or named in keptWhenAChatIsDeleted
// with the reason it is not. Both the tables and the keys are read from the
// migrated schema.
func TestEveryChatKeyedTableIsPurgedOrKeptForAReason(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()

	purged := map[string]bool{}
	for _, stmt := range store.ChatPurgeStatements() {
		for _, m := range deletesFrom.FindAllStringSubmatch(stmt, -1) {
			purged[m[1]] = true
		}
	}
	require.True(t, purged["chats"], "the purge's statements delete the chats")

	var cascades []struct {
		Child  string `bun:"child"`
		Parent string `bun:"parent"`
	}
	require.NoError(t, env.ORM.Bun().NewRaw(`
		SELECT c.relname::text AS child, p.relname::text AS parent
		FROM pg_constraint k
		JOIN pg_class c ON c.oid = k.conrelid
		JOIN pg_class p ON p.oid = k.confrelid
		WHERE k.contype = 'f' AND k.confdeltype = 'c' AND c.relnamespace = 'public'::regnamespace`).Scan(ctx, &cascades))
	for grew := true; grew; {
		grew = false
		for _, c := range cascades {
			if purged[c.Parent] && !purged[c.Child] {
				purged[c.Child], grew = true, true
			}
		}
	}

	var keyed []string
	require.NoError(t, env.ORM.Bun().NewRaw(`
		SELECT DISTINCT c.table_name::text
		FROM information_schema.columns c
		JOIN information_schema.tables t USING (table_schema, table_name)
		WHERE c.table_schema = 'public' AND t.table_type = 'BASE TABLE'
		  AND c.column_name ~ '(^|_)(chat|thread|run)_ids?$'
		ORDER BY 1`).Scan(ctx, &keyed))
	require.Contains(t, keyed, "plans", "the schema query finds the chat-keyed tables")

	for _, table := range keyed {
		_, kept := keptWhenAChatIsDeleted[table]
		// chats is emptied of the chat and keeps other chats' pointer to it.
		if table == "chats" {
			continue
		}
		assert.False(t, !purged[table] && !kept,
			"%s has a chat, thread or run column: delete its rows in chatPurgeSteps, give it an ON DELETE CASCADE key, or name it in keptWhenAChatIsDeleted with the reason", table)
		assert.False(t, purged[table] && kept,
			"%s is deleted with the chat now: remove it from keptWhenAChatIsDeleted", table)
	}
	for table, reason := range keptWhenAChatIsDeleted {
		assert.True(t, slices.Contains(keyed, table), "%s is no chat-keyed table: remove it from keptWhenAChatIsDeleted", table)
		assert.NotEmpty(t, reason, "%s needs a reason", table)
	}
}
