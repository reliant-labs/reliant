// Copyright (c) 2025 Reliant Labs
//
// Package accountpurge removes every row reliant stores for one user.
//
// A concrete Purger over the forge ORM and the credential packages. It has one
// implementation and one caller; the only interface is the narrow Credentials slice
// each credential package satisfies.
//
// # Why this is a hand-written ordered SQL sequence
//
// Reliant has no `users` table. The Supabase `sub` claim is carried as a bare
// `user_id text` column on 23 tables with no foreign key to anything, so there
// is no single row whose deletion cascades the account away. Deleting an
// account means deleting from all 23, and the ORDER MATTERS — see below.
//
// # The RESTRICT hazard, which is the whole reason this file is careful
//
// Most of reliant's foreign keys are ON DELETE CASCADE from `chats` and
// `projects`. Five are ON DELETE RESTRICT:
//
//	approvals.thread_id                -> threads   RESTRICT
//	messages.thread_id                 -> threads   RESTRICT
//	tool_calls.thread_id               -> threads   RESTRICT
//	context_windows.fork_at_message_id -> messages  RESTRICT
//	threads.fork_at_message_id         -> messages  RESTRICT
//
// So the obvious implementation — `DELETE FROM chats WHERE user_id = $1` —
// FAILS. The cascade reaches `threads`, and `messages.thread_id RESTRICT`
// refuses to let those threads go. Postgres aborts the whole statement.
//
// The fix is to delete the RESTRICT-ing children explicitly, innermost first,
// before touching the cascade roots: content blocks and tool-call results,
// then tool calls and approvals and context windows, then messages, then
// threads, and only then chats. By the time `chats` is deleted, every
// RESTRICT-ing referent is already gone and the remaining cascades are free to
// fire.
//
// The self-referential FKs (threads.fork_at_message_id -> messages,
// context_windows.fork_at_message_id -> messages) are why messages cannot go
// before context_windows and threads even though messages look "deeper".
//
// # Why one transaction
//
// A partial purge is the worst outcome available: it leaves orphaned content
// under a user id that no longer has projects, still visible to nothing and
// billable to nobody, with no record of how far the delete got. The whole
// sequence runs in one transaction so it either completes or changes nothing
// and can be retried. The credential packages (internal/credentials) delete their
// own rows: each PurgeUser joins the transaction the ctx carries, so their rows go in
// the same all-or-nothing unit, last, and only for the one person.
//
// The audit trail of connections follows after the commit (eraseConnectionHistory):
// it can be long, an organization keeps its part of it without the person, and
// slow bookkeeping must not fail a deletion.
//
// # temporal_payload_blobs is deliberately not purged here
//
// That table holds claim-checked Temporal payloads (internal/temporal/claimcheck):
// large activity inputs/results offloaded from workflow history. Rows are
// content-addressed by sha256 and carry no user_id, so there is no per-user
// delete to issue — and one blob may be shared by identical payloads from
// several runs. A purged user's blobs stop being referenced once their
// workflows end and are deleted by the api-server's GC within the horizon
// (claimcheck.DefaultGCHorizon, 30 days; the API server's RELIANT_PAYLOAD_BLOB_GC_HORIZON).
// That horizon is this table's data-retention bound.
//
//forge:lint-disable-next-line forge-exclude-contract-outbound-io: its only I/O is the purge transaction it exists to run, against the store it is handed per call; one concrete Purger with one caller, so a contract.go would add a mock nobody substitutes
//forge:exclude-contract: one concrete Purger with a single caller (account deletion); no second implementation and no seam to fake
package accountpurge

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

// Credentials is the slice of a credential package the purge uses. Each takes effect in the
// transaction ctx carries and touches only the one person's rows.
type Credentials interface {
	// PurgeUser deletes the person's credential rows and returns how many.
	PurgeUser(ctx context.Context, userID string) (int64, error)
	// UserHasCredentials reports whether the person holds any.
	UserHasCredentials(ctx context.Context, userID string) (bool, error)
}

// Deps are what a Purger runs on.
type Deps struct {
	// DB is the forge ORM handle the purge's transaction opens on.
	DB DB
	// Automation, Accounts and Connections own the person's credential rows: automation tokens,
	// provider accounts and their grants, and connections with their OAuth flows.
	// Every table that holds a credential belongs to exactly one of them; a new one is added here
	// and to credentials() below, or its rows outlive the account.
	Automation  Credentials
	Accounts    Credentials
	Connections Credentials
	// ConnectionHistory takes the person out of the audit trail of connections,
	// after the purge committed.
	ConnectionHistory ConnectionHistory
}

// ConnectionHistory erases a deleted account from the audit trail of connections.
type ConnectionHistory interface {
	// EraseUserConnectionEvents deletes the rows of the connections that went with the account and
	// clears the person from those of an organization's. It commits in batches of its own, and
	// what one call leaves the next one finds.
	EraseUserConnectionEvents(ctx context.Context, userID string) (int64, error)
}

// Purger previews and purges one user's data.
type Purger struct {
	deps Deps
}

// New returns a Purger. Every dependency is required: a Purger missing one would leave that
// credential's rows behind after the account is deleted.
func New(deps Deps) (*Purger, error) {
	switch {
	case deps.DB == nil:
		return nil, errors.New("accountpurge: Deps.DB is required")
	case deps.Automation == nil:
		return nil, errors.New("accountpurge: Deps.Automation is required")
	case deps.Accounts == nil:
		return nil, errors.New("accountpurge: Deps.Accounts is required")
	case deps.Connections == nil:
		return nil, errors.New("accountpurge: Deps.Connections is required")
	case deps.ConnectionHistory == nil:
		return nil, errors.New("accountpurge: Deps.ConnectionHistory is required")
	}
	return &Purger{deps: deps}, nil
}

// named is a credential package with the step name an error reports it under.
type named struct {
	name string
	c    Credentials
}

// credentials is every credential package, in the order their rows are deleted.
func (p *Purger) credentials() []named {
	return []named{
		{"automation tokens", p.deps.Automation},
		{"provider accounts", p.deps.Accounts},
		{"connections", p.deps.Connections},
	}
}

// Counts is a preview of what Purge would delete. Headline aggregates only:
// removing a chat also removes its messages, threads and tool calls by
// cascade, so these numbers describe scale rather than the exact row total.
type Counts struct {
	Projects  int64
	Chats     int64
	Worktrees int64
	Messages  int64
	// HasProviderCredentials reports stored third-party credentials (Claude /
	// Codex / Copilot / Antigravity OAuth tokens, or provider API keys).
	// Every credential table belongs to one of the Credentials packages, which
	// answers for it in both Preview and Purge; a package missing from
	// credentials() leaves live credentials behind after the account is deleted.
	// Surfaced separately because losing a credential differs in kind from
	// losing content.
	HasProviderCredentials bool
}

// Preview counts the caller's data without modifying anything.
func (p *Purger) Preview(ctx context.Context, userID string) (Counts, error) {
	var c Counts
	// One round trip. The message count joins through chats because messages
	// carry no user_id of their own.
	row := p.deps.DB.QueryRow(ctx, `
		SELECT
			(SELECT COUNT(*) FROM projects  WHERE user_id = $1),
			(SELECT COUNT(*) FROM chats     WHERE user_id = $1),
			(SELECT COUNT(*) FROM worktrees w
			   JOIN projects p ON p.id = w.project_id
			  WHERE p.user_id = $1),
			(SELECT COUNT(*) FROM messages m
			   JOIN chats c ON c.id = m.chat_id
			  WHERE c.user_id = $1)`,
		userID)
	if err := row.Scan(&c.Projects, &c.Chats, &c.Worktrees, &c.Messages); err != nil {
		return Counts{}, fmt.Errorf("accountpurge: preview: %w", err)
	}
	for _, cred := range p.credentials() {
		has, err := cred.c.UserHasCredentials(ctx, userID)
		if err != nil {
			return Counts{}, fmt.Errorf("accountpurge: preview %s: %w", cred.name, err)
		}
		c.HasProviderCredentials = c.HasProviderCredentials || has
	}
	return c, nil
}

// step is one DELETE in the ordered sequence. The comment on each explains
// why it sits where it does; reordering this slice is how the RESTRICT
// constraints above get violated.
type step struct {
	name string
	sql  string
}

// lockChatsStep is the one step that removes and changes nothing: its rows are
// not counted.
const lockChatsStep = "chats_lock"

// purgeSteps is the ordered delete sequence. Read it top to bottom as
// "innermost RESTRICT-ing children first, cascade roots last".
//
// Every statement is scoped by user_id, directly or through a join, so a bug
// here can only ever under-delete (leaving the user's own rows), never reach
// another user's data.
var purgeSteps = []step{
	// --- Depth 0: what the user wrote in other people's chats. ---

	// A chat member's messages, answers and queued messages in someone
	// else's chat are that chat's history and stay (control-plane
	// docs/design/chat-collaboration.md §6.1), still attributed to "not the
	// owner": author_user_id keeps the opaque id, as share_events and
	// chat_members.granted_by do, and is never set NULL, which would mean
	// the chat's owner wrote them. Only the display name they were written
	// under is personal, and goes: the transcript names them "a member" from
	// here on. questions.answered_by and approvals.decided_by hold an id and
	// nothing else, and stay for the same reason; so does an async answer's
	// claim (questions.answer_claimed_by, with answer_claim_response, the
	// claimed copy of the answer response_data will hold), which lives only
	// until its question is resolved or the claim released. Rows in the
	// user's own chats are deleted below with the chats.
	{"messages_author_name", `
		UPDATE messages SET author_name = NULL
		WHERE author_user_id = $1 AND author_user_id IS NOT NULL AND author_name IS NOT NULL`},
	{"agent_messages_author_name", `
		UPDATE agent_messages SET author_name = NULL WHERE author_user_id = $1 AND author_name IS NOT NULL`},

	// --- Depth 1: rows that RESTRICT the deletion of messages/threads. ---

	// Content blocks and tool-call results hang off messages by CASCADE, but
	// deleting them explicitly keeps the later message delete cheap and makes
	// the sequence readable as a whole.
	{"message_content_blocks", `
		DELETE FROM message_content_blocks WHERE message_id IN (
			SELECT m.id FROM messages m JOIN chats c ON c.id = m.chat_id WHERE c.user_id = $1)`},
	{"tool_call_results", `
		DELETE FROM tool_call_results WHERE message_id IN (
			SELECT m.id FROM messages m JOIN chats c ON c.id = m.chat_id WHERE c.user_id = $1)`},

	// tool_calls.thread_id and approvals.thread_id are RESTRICT: these must go
	// before threads.
	{"tool_calls", `
		DELETE FROM tool_calls WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},
	{"approvals", `
		DELETE FROM approvals WHERE thread_id IN (
			SELECT t.id FROM threads t JOIN chats c ON c.id = t.chat_id WHERE c.user_id = $1)`},

	// context_windows.fork_at_message_id is RESTRICT against messages, and
	// context_windows.thread_id CASCADEs from threads. Delete before both.
	{"context_windows", `
		DELETE FROM context_windows WHERE thread_id IN (
			SELECT t.id FROM threads t JOIN chats c ON c.id = t.chat_id WHERE c.user_id = $1)`},

	// agent_messages reference threads and messages; clear before either.
	{"agent_messages", `
		DELETE FROM agent_messages WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},

	// --- Depth 2: messages, then threads. ---

	// messages.thread_id RESTRICTs threads, so messages must precede threads.
	// threads.fork_at_message_id RESTRICTs messages, so any thread still
	// pointing at a message would block this — but fork pointers only ever
	// reference messages within the same chat, and the thread rows themselves
	// are removed in the next step, so clear the pointers first.
	{"threads_fork_pointers", `
		UPDATE threads SET fork_at_message_id = NULL WHERE chat_id IN (
			SELECT id FROM chats WHERE user_id = $1) AND fork_at_message_id IS NOT NULL`},
	{"messages", `
		DELETE FROM messages WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},
	{"threads", `
		DELETE FROM threads WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},

	// --- Depth 3: workflow and chat-adjacent rows. ---

	// workflows carry no user_id: they are owned through chat_id. Same for
	// their step_executions and checkpoints, reached one hop further.
	{"step_executions", `
		DELETE FROM step_executions WHERE workflow_id IN (
			SELECT w.id FROM workflows w JOIN chats c ON c.id = w.chat_id WHERE c.user_id = $1)`},
	// What workflow nodes' observe: blocks recorded, keyed by chat with no
	// foreign key.
	{"node_observations", `
		DELETE FROM node_observations WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},
	{"workflow_checkpoints", `
		DELETE FROM workflow_checkpoints WHERE chat_id IN (
			SELECT id FROM chats WHERE user_id = $1)`},
	{"questions", `
		DELETE FROM questions WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},
	{"chat_updates", `
		DELETE FROM chat_updates WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},
	// The snapshot heads materialized from chat_updates: copies of its rows,
	// payloads included, keyed by chat with no foreign key.
	{"chat_update_heads", `
		DELETE FROM chat_update_heads WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},
	// The run event log projected from chat_updates, and its per-run
	// counters: keyed by chat with no foreign key.
	{"run_event_log", `
		DELETE FROM run_event_log WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},
	{"run_event_log_counters", `
		DELETE FROM run_event_log_counters WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},
	// Per-person grants (chat-collaboration.md §3.1): the grants the user
	// holds on other people's chats, and every grant on their own chats
	// (which chats would cascade, deleted explicitly so a future FK change
	// cannot silently orphan them).
	{"chat_members", `
		DELETE FROM chat_members WHERE user_id = $1 OR chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},
	// The per-thread message counts the messages triggers maintain, and the
	// chats still waiting for theirs to be counted: keyed by chat with no
	// foreign key. They follow messages, whose delete writes the counts.
	{"chat_thread_message_counts", `
		DELETE FROM chat_thread_message_counts WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},
	{"chat_message_counts_pending", `
		DELETE FROM chat_message_counts_pending WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},
	// A thread's provider backoff marker, keyed by chat with no foreign key.
	{"provider_backoff", `
		DELETE FROM provider_backoff WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},
	{"background_process_output", `
		DELETE FROM background_process_output WHERE process_id IN (
			SELECT id FROM background_processes WHERE user_id = $1)`},
	{"background_processes", `DELETE FROM background_processes WHERE user_id = $1`},

	// Memory (internal/memory; MEMORY_DESIGN.md §4.1). Every memory_* table
	// is covered here (memory_test.go enumerates them from the catalog).
	//
	// Another person's fact learned in the user's chat keeps its fact but
	// loses what quoted the user: the source's excerpt and pointers into the
	// chat (chat_id itself is nulled by its foreign key with the chat).
	{"memory_sources_scrub", `
		UPDATE memory_sources SET excerpt = NULL, thread_id = NULL, message_id = NULL, run_id = NULL
		WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},
	// Receipts belong to the user even when their org facts are retained.
	{"memory_keyed_receipts", `DELETE FROM memory_keyed_receipts WHERE owner_user_id = $1`},
	// Team knowledge outlives its author (owner decision O2): an org fact the
	// user wrote and another person approved is reassigned to its approver.
	// A copy the approver already holds wins (the dedupe index allows one),
	// and the moved row drops the user's idempotency and import keys.
	{"memory_items_org_dedupe", `
		DELETE FROM memory_items m WHERE m.owner_user_id = $1 AND m.scope = 'org' AND m.status = 'active'
		  AND m.approved_by IS NOT NULL AND m.approved_by <> $1
		  AND EXISTS (SELECT 1 FROM memory_items x WHERE x.owner_user_id = m.approved_by AND x.scope = 'org'
		      AND x.org_id = m.org_id AND x.namespace = m.namespace AND x.content_hash = m.content_hash
		      AND x.status IN ('candidate', 'active'))`},
	{"memory_items_org_reassign", `
		UPDATE memory_items SET owner_user_id = approved_by, idempotency_key = NULL, legacy_ref = NULL, updated_at = now()
		WHERE owner_user_id = $1 AND scope = 'org' AND status = 'active' AND approved_by IS NOT NULL AND approved_by <> $1`},
	// Every other fact the user owns, of every scope and status, with its
	// whole supersede history: sources, citations, uses and review flags go
	// by cascade.
	{"memory_items", `DELETE FROM memory_items WHERE owner_user_id = $1`},
	{"memory_review_flags_resolver", `
		UPDATE memory_review_flags SET resolved_by = NULL WHERE resolved_by = $1`},
	// Episodes, uses and thread policies of the user's chats cascade from
	// chats; deleted explicitly, as the other chat-keyed tables are, and
	// episodes by owner too.
	{"memory_episodes", `
		DELETE FROM memory_episodes WHERE owner_user_id = $1 OR chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},
	{"memory_uses", `
		DELETE FROM memory_uses WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},
	{"memory_thread_policies", `
		DELETE FROM memory_thread_policies WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},
	{"memory_user_settings", `DELETE FROM memory_user_settings WHERE user_id = $1`},
	{"memory_consolidation_state", `DELETE FROM memory_consolidation_state WHERE owner_user_id = $1`},
	// memory_org_settings is the org's, not the person's: an admin's switch
	// stays with updated_by naming who last flipped it, as an org project
	// group keeps its created_by.

	{"workflows", `
		DELETE FROM workflows WHERE chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},

	// user_updates CASCADEs from chats/projects/worktrees, but also carries
	// its own user_id for rows tied to none of them.
	{"user_updates", `DELETE FROM user_updates WHERE user_id = $1`},

	// update_stream_counters is keyed by (stream_kind, stream_id) and has no
	// user_id column. The user's own row is the stream_kind='user' one keyed
	// by their id; per-chat counters are removed alongside their chats.
	{"update_stream_counters_user", `
		DELETE FROM update_stream_counters WHERE stream_kind = 'user' AND stream_id = $1`},
	{"update_stream_counters_chats", `
		DELETE FROM update_stream_counters WHERE stream_kind = 'chat' AND stream_id IN (
			SELECT id FROM chats WHERE user_id = $1)`},

	// --- Depth 4: the cascade roots. ---

	// FOR UPDATE, in id order as a project's purge and merge take them: a use
	// of a connection being recorded holds a key share on its chat
	// (store.InsertConnectionEvent), so this waits for it and the next step
	// sees its row, and one that comes later waits for the purge and finds no
	// chat.
	{lockChatsStep, `SELECT id FROM chats WHERE user_id = $1 ORDER BY id FOR UPDATE`},
	// What someone else's run did in one of the user's chats with an
	// organization's connection is that connection's history and stays, without
	// chat_id. Its run_id stays too, because it groups what one run did; for a
	// chat's main run that is the chat's own id. The user's own rows are
	// cleared after the commit, run_id included (eraseConnectionHistory).
	{"connection_events_chat", `
		UPDATE connection_events SET chat_id = NULL
		WHERE user_id <> $1 AND chat_id IN (SELECT id FROM chats WHERE user_id = $1)`},

	// Safe now: every RESTRICT-ing referent above is gone, so the remaining
	// CASCADEs (threads, messages, tool_calls, user_updates) have nothing left
	// to trip over.
	{"chats", `DELETE FROM chats WHERE user_id = $1`},
	// The pull requests the user's chats produced (chat_pr_links): keyed by
	// chat, with the chat's owner as user_id, and no foreign key. After the
	// chats: a link writer holds a key share on its chat, which the chats
	// delete waits for, so a link committed meanwhile is visible here, and
	// one that comes later finds no chat and writes nothing. The links'
	// contributions and their frozen cost (change_contributions) cascade.
	{"chat_pr_links", `DELETE FROM chat_pr_links WHERE user_id = $1`},

	// Project children that CASCADE, deleted explicitly so a future FK change
	// cannot silently orphan them.
	{"plans", `
		DELETE FROM plans WHERE project_id IN (SELECT id FROM projects WHERE user_id = $1)`},
	{"project_configs", `
		DELETE FROM project_configs WHERE project_id IN (SELECT id FROM projects WHERE user_id = $1)`},
	{"project_daemons", `
		DELETE FROM project_daemons WHERE project_id IN (SELECT id FROM projects WHERE user_id = $1)`},
	{"repos", `
		DELETE FROM repos WHERE project_id IN (SELECT id FROM projects WHERE user_id = $1)`},
	// The people named on the user's projects, and the user's name on other
	// people's. granted_by keeps an opaque id, as chat_members' does.
	{"project_members", `
		DELETE FROM project_members WHERE user_id = $1 OR project_id IN (SELECT id FROM projects WHERE user_id = $1)`},
	// worktrees carry no user_id either — ownership is via project_id. They
	// must go before projects (no FK cascade covers them).
	{"worktrees", `
		DELETE FROM worktrees WHERE project_id IN (SELECT id FROM projects WHERE user_id = $1)`},
	{"projects", `DELETE FROM projects WHERE user_id = $1`},
	// A person's private project groups are theirs alone (their members
	// went with the projects above, or are other people's projects, which
	// a member row only names). An org group they created holds other
	// people's projects, is the org's and stays: one stored 'org', or stored
	// private with folder_saved_at = updated_at.
	{"project_groups", `
		DELETE FROM project_groups WHERE created_by = $1 AND visibility <> 'org' AND folder_saved_at IS DISTINCT FROM updated_at`},

	// --- Depth 5: standalone user-owned rows, no ordering constraints. ---

	{"connector_client_bindings", `
		DELETE FROM connector_client_bindings WHERE user_id = $1`},
	{"connector_grants", `DELETE FROM connector_grants WHERE user_id = $1`},
	{"connector_audit_log", `DELETE FROM connector_audit_log WHERE user_id = $1`},
	{"daemon_attachment", `DELETE FROM daemon_attachment WHERE user_id = $1`},
	{"machine_samples", `DELETE FROM machine_samples WHERE user_id = $1`},
	{"machine_alerts", `DELETE FROM machine_alerts WHERE user_id = $1`},
	{"machine_drive_reports", `DELETE FROM machine_drive_reports WHERE user_id = $1`},
	{"access_tokens", `DELETE FROM access_tokens WHERE acting_user_id = $1`},
	{"daemons", `DELETE FROM daemons WHERE user_id = $1`},
	{"user_default_daemons", `DELETE FROM user_default_daemons WHERE user_id = $1`},
	{"workflow_scenarios", `DELETE FROM workflow_scenarios WHERE user_id = $1`},
	{"workflow_drafts", `DELETE FROM workflow_drafts WHERE user_id = $1`},
	{"presets", `DELETE FROM presets WHERE user_id = $1`},
	// NOTE: default_preset_assignments and item_defaults are deliberately
	// absent — both are global catalog tables keyed by workflow/slug with no
	// user_id column, not per-user state.
	{"visibility_overrides", `DELETE FROM visibility_overrides WHERE user_id = $1`},
	{"command_favorites", `DELETE FROM command_favorites WHERE user_id = $1`},
	{"settings", `DELETE FROM settings WHERE user_id = $1`},
	// The folders of the projects the person deleted (keyed by them, no
	// foreign key): what keeps a machine from re-creating those projects.
	{"project_path_dismissals", `DELETE FROM project_path_dismissals WHERE user_id = $1`},
	// The app deletions the person's project deletes asked for: they name
	// the person, and the control plane refuses a departed actor anyway.
	{"project_app_deletions", `DELETE FROM project_app_deletions WHERE actor_user_id = $1`},
	// The list of deleted chats' attachments names a file by id alone, so its
	// owner is found through the file, which goes next.
	{"attachment_delete_queue", `
		DELETE FROM attachment_delete_queue
		WHERE attachment_id IN (SELECT id FROM attachments WHERE user_id = $1)`},
	{"attachments", `DELETE FROM attachments WHERE user_id = $1`},

	// The LLM usage ledger and its daily rollup: counts keyed by the user. Both
	// go with the account; the privacy page says so.
	{"llm_call_usage", `DELETE FROM llm_call_usage WHERE user_id = $1`},
	{"llm_call_usage_daily", `DELETE FROM llm_call_usage_daily WHERE user_id = $1`},
	// The org-funded rollup an org admin reads: the member's rows go with them.
	{"llm_org_usage_daily", `DELETE FROM llm_org_usage_daily WHERE user_id = $1`},
	// The tool calls' ledger (agent-analytics.md §3.5): counts keyed by the
	// chat's owner, with no foreign key to cascade them. Its writes take the
	// same lock and fence as the model calls' above.
	{"tool_call_usage", `DELETE FROM tool_call_usage WHERE user_id = $1`},
	// The insights member rollups (agent-analytics.md §3.1): a member's daily
	// totals, keyed by user. Their writes take the lock above. The team
	// rollups name no one and stay with the org.
	{"insights_model_calls_member_daily", `DELETE FROM insights_model_calls_member_daily WHERE user_id = $1`},
	{"insights_tool_calls_member_daily", `DELETE FROM insights_tool_calls_member_daily WHERE user_id = $1`},
	// A chat's question before it uses the person's own account (§10): it names
	// their account's label. Chats cascade it too; this covers a chat kept.
	{"chat_personal_funding", `DELETE FROM chat_personal_funding WHERE user_id = $1`},
	// The person's pick of a chat's root provider, their consent to spend
	// their own account there: it goes with them. Chats cascade it too.
	{"chat_person_picks", `DELETE FROM chat_person_picks WHERE user_id = $1`},
	// The notices the person's workflows put in their Inbox (notify), and any
	// their runs sent to someone else: the text is theirs either way.
	{"inbox_notices", `DELETE FROM inbox_notices WHERE user_id = $1 OR sender_user_id = $1`},
	{"inbox_notice_nudges", `DELETE FROM inbox_notice_nudges WHERE user_id = $1`},
	// The browsers and phones the person gets push notifications on.
	{"push_subscriptions", `DELETE FROM push_subscriptions WHERE user_id = $1`},
	// What the person was told outside the app. Their settings go first: the
	// sender writes no message or item without them.
	{"notification_channels", `DELETE FROM notification_channels WHERE user_id = $1`},
	{"notification_messages", `DELETE FROM notification_messages WHERE user_id = $1`},
	{"notification_items", `DELETE FROM notification_items WHERE user_id = $1`},
	// The GitHub checks the person's automations posted (workflowcheck):
	// where each was written, and the run's check output. Their firings
	// cascade them too; this covers a firing kept.
	{"workflow_check_runs", `DELETE FROM workflow_check_runs WHERE user_id = $1`},

	// The durable first-session marker (app_first_session analytics): when the
	// user first used the app. No users table cascades it.
	{"user_app_sessions", `DELETE FROM user_app_sessions WHERE user_id = $1`},
	// The activation milestone (user_first_message analytics), which names the
	// message and chat that earned it. It outlives a deleted chat on purpose,
	// not the account.
	{"user_activations", `DELETE FROM user_activations WHERE user_id = $1`},

	// Automation history. trigger_events (each firing, with its payload) and
	// trigger_changes (each configuration edit, before and after) are keyed by
	// the trigger's owner: trigger_events.trigger_id is ON DELETE SET NULL, so
	// the projects cascade above leaves every firing behind.
	{"trigger_events", `DELETE FROM trigger_events WHERE user_id = $1`},
	{"trigger_changes", `DELETE FROM trigger_changes WHERE user_id = $1`},
	// Automation attention: incidents and their per-run fences. They have no
	// foreign key so a chat's deletion keeps the fence; the account's does
	// not. A late write cannot recreate them: each checks its chat still
	// exists and is owned (store.ApplyAttentionUpdate).
	{"attention_actors", `DELETE FROM attention_actors WHERE user_id = $1`},
	{"attention_incidents", `DELETE FROM attention_incidents WHERE user_id = $1`},
	// The ledger of what the person's agents wrote to connected integrations
	// (writeledger, kept 30 days otherwise): target, object and correlation.
	{"integration_writes", `DELETE FROM integration_writes WHERE user_id = $1`},
	// Video generation jobs: the provider's job id and the attachment made.
	{"video_generation_jobs", `DELETE FROM video_generation_jobs WHERE user_id = $1`},
	// The idempotency keys the person's StartRun calls named
	// (internal/runstart), with the runs they are bound to. Kept 24 hours
	// otherwise.
	{"run_start_idempotency_keys", `DELETE FROM run_start_idempotency_keys WHERE user_id = $1`},
	// Reliant Engine's record of the runs an app (a service account) started:
	// its end users' ids and its metadata tags. They cascade with the runs;
	// deleted by owner too, so a run kept for any reason never keeps them.
	{"engine_runs", `DELETE FROM engine_runs WHERE user_id = $1`},
}

// releaseWorkClaims releases the person's active claims on tasks, their own and
// their runs'. Tasks, goals and what the person wrote on them are the org's and
// stay (dev-docs/design/work.md). A claim says who is working on a task now,
// which a deleted account is not, and a person's has no lease to run out.
//
// It locks in the tasks domain's order, the org's board and then its tasks.
// The board is taken exclusively: a lane's removal, a renumbering and a new
// wait on a task each lock several tasks under it, and this locks several too.
// It runs after the other steps, so a board is held briefly.
func (p *Purger) releaseWorkClaims(ctx context.Context, userID string) (int64, error) {
	if _, err := p.deps.DB.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($2::text || org_id, 0))
		FROM (SELECT DISTINCT org_id FROM work_claims WHERE user_id = $1 AND state = 'active' ORDER BY org_id) o`,
		userID, store.WorkBoardLockPrefix); err != nil {
		return 0, fmt.Errorf("accountpurge: lock task boards: %w", err)
	}
	return p.exec(ctx, step{"work_claims_release", `
		WITH held AS (
			SELECT t.org_id, t.id FROM work_tasks t
			WHERE EXISTS (SELECT 1 FROM work_claims c WHERE c.org_id = t.org_id AND c.task_id = t.id
				AND c.user_id = $1 AND c.state = 'active')
			ORDER BY t.org_id, t.id
			FOR NO KEY UPDATE OF t
		), released AS (
			UPDATE work_claims c SET state = 'released', reason = 'the account was deleted', ended_at = now()
			FROM held WHERE c.org_id = held.org_id AND c.task_id = held.id AND c.user_id = $1 AND c.state = 'active'
			RETURNING c.org_id, c.task_id, c.role, c.holder_kind, c.reason
		)
		INSERT INTO work_events (id, org_id, task_id, type, actor_kind, data)
		SELECT gen_random_uuid()::text, org_id, task_id, 'task.claim_released', 'system',
			jsonb_build_object('role', role, 'holder_kind', holder_kind, 'outcome', 'released', 'reason', reason)
		FROM released`}, userID)
}

// vaultKeysStep is the last statement of the purge, after every credential package has deleted
// its rows. Dropping the user's wrapped DEK is crypto-shredding: anything the purge missed, or a
// backup, becomes unreadable. It must follow every table holding data sealed under it
// (connection_secrets references vault_keys), so it cannot move earlier.
var vaultKeysStep = step{"vault_keys", `DELETE FROM vault_keys WHERE tenant_kind = 'user' AND tenant_id = $1`}

// Purge deletes every row owned by userID, in one transaction, and returns the
// total number of rows removed. Either everything goes or nothing does. Once it
// committed, the person is taken out of connections' audit trail, which cannot
// fail it (eraseConnectionHistory).
//
// The transaction is READ COMMITTED and one attempt, never retried: the user's LLM-usage advisory
// lock taken first is what serializes this against the ledger's writers, and the delete is a fixed
// sequence with no read-then-write to conflict.
func (p *Purger) Purge(ctx context.Context, userID string) (int64, error) {
	if userID == "" {
		// A blank user id would make every `WHERE user_id = ''` match nothing,
		// so this is not destructive — but it always indicates a caller bug
		// (missing auth context), and silently reporting "deleted 0 rows"
		// would look like success.
		return 0, fmt.Errorf("accountpurge: empty user id")
	}

	var total int64
	err := p.deps.DB.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		total = 0

		// Fence the LLM usage ledger before deleting anything. A model call already
		// in flight finishes after the account is gone and writes its usage row; the
		// ledger takes this same lock (shared) per write and refuses a fenced user, so
		// a write either commits before the lock is granted and is deleted by the
		// steps below, or waits for this transaction and is refused. Neither lock nor fence counts toward the deleted total.
		if _, err := p.deps.DB.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, store.LLMUsageUserLockKey(userID)); err != nil {
			return fmt.Errorf("accountpurge: lock llm usage: %w", err)
		}
		if _, err := p.deps.DB.Exec(ctx, `INSERT INTO llm_usage_purged_users (user_id) VALUES ($1)
			ON CONFLICT (user_id) DO UPDATE SET purged_at = now()`, userID); err != nil {
			return fmt.Errorf("accountpurge: fence llm usage: %w", err)
		}

		for _, s := range purgeSteps {
			n, err := p.exec(ctx, s, userID)
			if err != nil {
				return err
			}
			if s.name != lockChatsStep {
				total += n
			}
		}

		released, err := p.releaseWorkClaims(ctx, userID)
		if err != nil {
			return err
		}
		total += released

		// Credentials last. These are live third-party OAuth refresh tokens and provider API
		// keys; if any earlier step fails and the transaction rolls back, the user keeps working
		// with their credentials intact rather than being left authenticated to nothing.
		for _, cred := range p.credentials() {
			n, err := cred.c.PurgeUser(ctx, userID)
			if err != nil {
				return fmt.Errorf("accountpurge: %s: %w", cred.name, err)
			}
			total += n
		}
		n, err := p.exec(ctx, vaultKeysStep, userID)
		if err != nil {
			return err
		}
		total += n
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total + p.eraseConnectionHistory(ctx, userID), nil
}

// connectionHistoryTimeout bounds the erasure a deletion waits for.
const connectionHistoryTimeout = 30 * time.Second

// eraseConnectionHistory takes the person out of connections' audit trail, now
// that the purge committed, and returns how many rows changed. A failure, or a
// server that stops before this, does not fail the deletion: the person is on
// the list of deleted accounts the purge wrote in its transaction, and the
// audit retention job works that list off.
func (p *Purger) eraseConnectionHistory(ctx context.Context, userID string) int64 {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), connectionHistoryTimeout)
	defer cancel()
	n, err := p.deps.ConnectionHistory.EraseUserConnectionEvents(ctx, userID)
	if err != nil {
		logging.WarnContext(ctx, "accountpurge: erasing the connection history failed; the audit retention job finishes it",
			"user_id", userID, "changed", n, "error", err)
	}
	return n
}

func (p *Purger) exec(ctx context.Context, s step, userID string) (int64, error) {
	res, err := p.deps.DB.Exec(ctx, s.sql, userID)
	if err != nil {
		return 0, fmt.Errorf("accountpurge: %s: %w", s.name, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("accountpurge: %s: rows affected: %w", s.name, err)
	}
	return n, nil
}
