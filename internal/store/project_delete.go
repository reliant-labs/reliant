// Copyright (c) 2025 Reliant Labs
package store

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Deleting a project, a bounded piece at a time.
//
// # Why this is not `DELETE FROM projects WHERE id = $1`
//
// That one statement cascades through everything the project owns — chats,
// their threads, messages, content blocks, tool calls, updates, worktrees —
// as a single transaction that holds the project's row from its first moment.
// Every write that names the project (each user_updates insert takes a key
// share on it) waits for that transaction, holding whatever it had already
// locked, and the writes behind those wait in turn. On a project with 35k
// chats and 1.4M messages the statement ran for 17 minutes and took prod's
// connection pool with it (2026-11-13).
//
// So the project's contents go first, in batches that are each their own short
// transaction and never touch the project's row, and the project row goes
// last, when the cascade left to it is small. (Between batches a purge stamps
// its claim on the row, in a transaction of its own: ProjectPurgeHold.)
//
// # Batches are bounded by rows, not only by chats
//
// A batch of chats is not a bounded amount of work: one chat can hold tens of
// thousands of messages and many times that in chat_updates and
// step_executions. A project whose first 25 chats held 33k messages (prod,
// 2026-11-18) could not delete in a 10s request, and every attempt rolled the
// whole batch back, so retrying made no progress. So before a batch of chats
// goes, the bulk under it is thinned: their messages (with the content blocks,
// tool calls and tool results under each), chat_updates, user_updates and
// step_executions go a bounded slice at a time, each slice its own
// transaction, until a slice comes back short. The batch's transaction then
// finds little left, and is still the last word for each chat: it locks it,
// tombstones it (the chat_write_admission protocol below) and deletes what
// remains, including anything a writer added while the slices ran.
//
// # A pass leaves less for the next one
//
// A deleted row stays in its index until vacuum removes it, and a statement
// that finds fewer rows than its limit has looked at every one of them. In
// prod (2026-12-21) the slices thinned all 500 chats of a project before the
// first chat went: 229 slices took 1.1M chat_updates, and the next ran into
// projectDeleteStatementTimeout, most likely passing the rows already deleted.
// So did the first slice of every pass after it, once an hour, with nothing
// deleted. Two things keep a pass from repeating the one before it:
//
//   - Each batch of chats is thinned and then deleted before the next is
//     touched, so a pass that stops leaves its finished chats gone, and the
//     next one never looks at their rows again.
//   - The slices, and the batch's own transaction, which passes the same
//     entries once more, read through plain index scans (chatIndexTx). One marks the
//     dead entries it passes that no open transaction can still see, and later
//     scans skip those, even when the statement that marked them timed out. A
//     bitmap scan, which the planner had chosen, marks nothing and pays for
//     every one each time; so does a sequential scan, which it chooses for a
//     project that holds much of a table.
//
// # What a failure leaves
//
// The delete is not atomic. A batch that fails, or a caller that goes away,
// leaves the project in place with fewer chats, and those of the batch it
// stopped in may have lost some of their messages and history to the thinning. Deleting again
// resumes from what is left. That is the trade for never holding a lock longer
// than a batch.
//
// A half-thinned chat is never shown to anyone, because every caller deletes
// a project only once it is hidden: the purge (internal/db project_schedule.go,
// PurgeProjectNow's claim and the purge worker's) claims the project first,
// which sets delete_after and purge_started_at, and from then on every read
// treats the project and its chats as absent and a restore is refused
// (core.ErrProjectPurgeStarted). The claim is what makes thinning first safe:
// a restore cannot bring back a chat with half its messages. (internal/db's
// Repo.DeleteProject, which deletes a project that is not hidden, is called
// only by tests; a new caller must claim the project first.)
//
// # The order inside a batch
//
// The same hazard internal/accountpurge documents: five foreign keys are ON
// DELETE RESTRICT (messages, tool_calls and approvals against threads;
// threads.fork_at_message_id and context_windows.fork_at_message_id against
// messages), so the rows that restrict go before what they point at.
//
// One thing differs from the account purge. A fork can cross chats: a thread
// or context window in a chat that is NOT being deleted may be forked at a
// message that is. Those pointers are cleared first, wherever they are — the
// alternative is a project that can never be deleted because another chat was
// once forked from one of its messages.
const (
	// projectDeleteChatBatch is how many chats one transaction removes. A chat
	// averages tens of messages and a few hundred chat_updates, but one can
	// hold tens of thousands; the thinning slices below take that bulk first,
	// so a batch of chats deletes what little is left under them.
	projectDeleteChatBatch = 25
	// projectThinMessageSlice is how many of a batch of chats' messages one
	// transaction removes, with the content blocks, tool calls and tool
	// results under each: a message carries a handful of those, so a slice
	// is around ten thousand rows.
	projectThinMessageSlice = 2000
	// projectThinRowSlice is how many rows of a flat table (chat_updates,
	// user_updates, step_executions and the others in chatThinSteps and
	// projectThinSteps) one
	// transaction removes. Nothing hangs off those rows.
	projectThinRowSlice = 5000
	// projectDeleteWorktreeBatch is how many worktrees one transaction removes.
	projectDeleteWorktreeBatch = 50
	// projectDeleteUpdateBatch is how many of the project's remaining
	// user_updates one transaction removes.
	projectDeleteUpdateBatch = 5000
	// projectDeleteStatementTimeout bounds each statement of a batch. A batch
	// that cannot finish in it fails, loudly, instead of holding its locks
	// while writes queue behind them.
	projectDeleteStatementTimeout = "60s"
	// projectDeleteLockTimeout bounds how long a batch waits for a row another
	// transaction holds.
	projectDeleteLockTimeout = "10s"
)

// queueAttachments writes the attachments whose ids the query named selects to
// attachment_delete_queue (20270101035302_attachment_delete_queue): deleting a
// chat removes the only link from it to its files. It deletes no attachment,
// and another chat may still use one it lists. An id with no attachment is
// passed over, and so is one whose attachment is deleted at this moment: FOR
// KEY SHARE waits for that delete and then skips the row, where the queue's
// foreign key would fail the purge.
//
// Only ids held as ids are listed. One that stands in a message's text, a
// tool's input or result, a step's output or a run's parameters is not.
func queueAttachments(named string) string {
	return `
		INSERT INTO attachment_delete_queue (attachment_id)
		SELECT id FROM attachments WHERE id = ANY(ARRAY(` + named + `)) FOR KEY SHARE`
}

const (
	// blockNamesAttachment holds for a content block whose content is an
	// attachment's id: ContentBlockType IMAGE, FILE_REFERENCE and DOCUMENT.
	blockNamesAttachment = `block_type IN (4, 6, 7)`
	// agentMessageAttachmentsSQL is the attachment ids of an agent message, a
	// row each. Anything but an array would fail the statement.
	agentMessageAttachmentsSQL = `jsonb_array_elements_text(CASE WHEN jsonb_typeof(attachments) = 'array' THEN attachments ELSE '[]' END)`
)

// deleteAgentMessages deletes the agent messages where matches and lists the
// attachments they named (queueAttachments), in one statement: no index finds
// agent_messages by chat, so a statement of its own for the list would read the
// table again. The delete runs to its end whatever the rest of the statement
// finds.
func deleteAgentMessages(where string) string {
	return `
		WITH gone AS (DELETE FROM agent_messages WHERE ` + where + ` RETURNING attachments)` +
		queueAttachments(`SELECT `+agentMessageAttachmentsSQL+` FROM gone`)
}

// chatPurgeSteps removes everything stored under a set of chats, ?0 being
// their ids, except the chats themselves. Read it top to bottom as "what
// restricts goes before what it points at". purgeLockedChats runs it, for a
// batch of a project's chats and for one chat deleted on its own
// (RemoveChat).
//
// A step that finds its rows through another table takes that table's ids as
// an array, `= ANY(ARRAY(SELECT ...))`, never `IN (SELECT ...)`: as an array
// they are an index condition whatever the planner estimates. As a join it may
// read the whole table instead. In prod (2026-12-23) a batch with 1,048
// workflows, whose steps the slices had already taken, stopped the purge there:
// the planner expected 47,000 step_executions, and its plan for finding them
// was a sequential scan of all 8.8M.
var chatPurgeSteps = []struct{ name, sql string }{
	// The attachments these chats' messages name, before the messages go.
	{"attachments of messages", queueAttachments(`
		SELECT content FROM message_content_blocks
		WHERE message_id = ANY(ARRAY(SELECT id FROM messages WHERE chat_id = ANY(?0)))
		  AND ` + blockNamesAttachment)},

	// Fork pointers at these chats' messages, from any chat (see above).
	{"thread fork pointers", `
		UPDATE threads SET fork_at_message_id = NULL
		WHERE fork_at_message_id = ANY(ARRAY(SELECT id FROM messages WHERE chat_id = ANY(?0)))`},
	{"context window fork pointers", `
		UPDATE context_windows SET fork_at_message_id = NULL
		WHERE fork_at_message_id = ANY(ARRAY(SELECT id FROM messages WHERE chat_id = ANY(?0)))`},

	// Children of messages. They cascade, but going first keeps the message
	// delete cheap.
	{"message_content_blocks", `
		DELETE FROM message_content_blocks
		WHERE message_id = ANY(ARRAY(SELECT id FROM messages WHERE chat_id = ANY(?0)))`},
	{"tool_call_results", `
		DELETE FROM tool_call_results
		WHERE message_id = ANY(ARRAY(SELECT id FROM messages WHERE chat_id = ANY(?0)))`},

	// tool_calls.thread_id and approvals.thread_id RESTRICT threads.
	{"tool_calls", `DELETE FROM tool_calls WHERE chat_id = ANY(?0)`},
	{"approvals", `
		DELETE FROM approvals
		WHERE thread_id = ANY(ARRAY(SELECT id FROM threads WHERE chat_id = ANY(?0)))`},
	{"context_windows", `
		DELETE FROM context_windows
		WHERE thread_id = ANY(ARRAY(SELECT id FROM threads WHERE chat_id = ANY(?0)))`},
	// Lists the files the messages named as it deletes them (deleteAgentMessages).
	{"agent_messages", deleteAgentMessages(`chat_id = ANY(?0)`)},

	// The agent's plans, on any of these chats' threads or stored under a
	// chat's own id; their tasks and the tasks' dependencies cascade. Before
	// threads, which is how they are found. A branch's copies are on the
	// branch's threads and stay.
	{"plans", `
		DELETE FROM plans
		WHERE thread_id = ANY(ARRAY(
			SELECT id FROM threads WHERE chat_id = ANY(?0)
			UNION ALL SELECT unnest(?0::text[])))`},

	// messages.thread_id RESTRICTs threads, so messages precede threads.
	{"messages", `DELETE FROM messages WHERE chat_id = ANY(?0)`},
	{"threads", `DELETE FROM threads WHERE chat_id = ANY(?0)`},

	// Rows keyed by chat with no foreign key: nothing cascades them, so a
	// project delete that left them to the cascade left them for good.
	{"step_executions", `
		DELETE FROM step_executions
		WHERE workflow_id = ANY(ARRAY(SELECT id FROM workflows WHERE chat_id = ANY(?0)))`},
	{"node_observations", `DELETE FROM node_observations WHERE chat_id = ANY(?0)`},
	{"workflow_checkpoints", `DELETE FROM workflow_checkpoints WHERE chat_id = ANY(?0)`},
	{"questions", `DELETE FROM questions WHERE chat_id = ANY(?0)`},
	{"chat_updates", `DELETE FROM chat_updates WHERE chat_id = ANY(?0)`},
	{"chat_update_heads", `DELETE FROM chat_update_heads WHERE chat_id = ANY(?0)`},
	// The run event log projected from chat_updates, and its per-run counters.
	{"run_event_log", `DELETE FROM run_event_log WHERE chat_id = ANY(?0)`},
	{"run_event_log_counters", `DELETE FROM run_event_log_counters WHERE chat_id = ANY(?0)`},
	// The chats' tool calls' usage records (tool_call_usage): a project's
	// deletion takes them, as an account's does (accountpurge).
	{"tool_call_usage", `DELETE FROM tool_call_usage WHERE chat_id = ANY(?0)`},
	{"workflows", `DELETE FROM workflows WHERE chat_id = ANY(?0)`},
	{"update_stream_counters", `
		DELETE FROM update_stream_counters WHERE stream_kind = 'chat' AND stream_id = ANY(?0)`},
	// The per-thread message counts the messages triggers maintain (deleting
	// the messages above wrote them) and the chats still pending a count.
	{"chat_thread_message_counts", `DELETE FROM chat_thread_message_counts WHERE chat_id = ANY(?0)`},
	{"chat_message_counts_pending", `DELETE FROM chat_message_counts_pending WHERE chat_id = ANY(?0)`},
	{"provider_backoff", `DELETE FROM provider_backoff WHERE chat_id = ANY(?0)`},
	{"chat_holds", `DELETE FROM chat_holds WHERE chat_id = ANY(?0)`},
	// (integration_writes, trigger_changes and video_generation_jobs, also
	// keyed by chat, have no chat_id index: the thinning slices take them for
	// the whole project, one scan a slice rather than one a chat batch. A
	// chat deleted on its own leaves them: see RemoveChat.)

	// The pull requests the chats produced: keyed by chat with no foreign
	// key. A link writer selects its chat FOR KEY SHARE, so one in flight is
	// waited for by this batch's FOR UPDATE and its row is deleted here. The
	// link's contributions and their frozen cost cascade from it.
	{"chat_pr_links", `DELETE FROM chat_pr_links WHERE chat_id = ANY(?0)`},

	// The commands the chats ran in the background, with their output. Their
	// chat_id is ON DELETE SET NULL, so they go before the chats. In a project
	// delete the bulk of the output went in the thinning slices.
	{"background_process_output", `
		DELETE FROM background_process_output
		WHERE process_id = ANY(ARRAY(SELECT id FROM background_processes WHERE chat_id = ANY(?0)))`},
	{"background_processes", `DELETE FROM background_processes WHERE chat_id = ANY(?0)`},
}

// projectChatPurgeSteps removes, for a batch of a project's chats (?0), their
// firings, whose chat_id is ON DELETE SET NULL: the chats' delete would keep
// them with no chat, and the project row's cascade sets their trigger to NULL
// too, so nothing reaches them afterwards. Before chats.
//
// Only a project's delete runs this. A chat deleted on its own runs
// singleChatPurgeSteps instead: its activation outlives it.
var projectChatPurgeSteps = []struct{ name, sql string }{
	{"trigger_events", `DELETE FROM trigger_events WHERE chat_id = ANY(?0)`},
}

// singleChatPurgeSteps removes the text the launch events of a chat deleted on
// its own (?0, RemoveChat) hold: the payload (the event as its source sent it,
// and launch's start record with the first message), who sent it, which run
// caused it, the workflow definition it ran, the error its run ended with, and
// the output and errors of its GitHub check. Before chats, whose delete sets
// their chat_id to NULL. deletedChatEventColumns (its test) names every column
// of these tables, and why one that stays holds no text.
//
// An event stays, emptied, with its time and outcome: an activation's history
// shows it, and its key is what recognizes a repeat of what started the chat.
// One of an automation that has been deleted (trigger_id is ON DELETE SET
// NULL) goes, because nothing can repeat it, unless something still reads it: a
// run that holds a capacity slot (ListTriggerCapacityExecutions), or a GitHub
// check not yet finished, which cascades from it and would stay open on GitHub.
//
// Keys stay as they were recorded.
var singleChatPurgeSteps = []struct{ name, sql string }{
	// IS TRUE keeps trigger_id and kind out of the index choice: an index on
	// either would read every event of no activation, or of those kinds, when
	// the statistics expect few.
	{"trigger_events of a deleted automation", `
		DELETE FROM trigger_events e
		WHERE e.chat_id = ANY(?0) AND (e.trigger_id IS NULL) IS TRUE
		  AND (e.kind IN ` + eventKindsSQL(automationEventKinds) + `) IS TRUE
		  AND NOT (e.capacity_order IS NOT NULL AND e.outcome = 'launched' AND NOT e.capacity_released)
		  AND NOT EXISTS (SELECT 1 FROM workflow_check_runs c WHERE c.trigger_event_id = e.id AND c.finished_at IS NULL)`},
	// A check not yet finished keeps its output until the syncer has written it
	// to GitHub (SaveWorkflowCheckRunSync). Every check is locked first, so one
	// being finished right now is waited for, and the next step sees it.
	{"workflow_check_runs lock", `
		SELECT id FROM workflow_check_runs
		WHERE trigger_event_id = ANY(ARRAY(SELECT id FROM trigger_events WHERE chat_id = ANY(?0)))
		ORDER BY id FOR UPDATE`},
	{"workflow_check_runs content", `
		UPDATE workflow_check_runs SET ` + emptyCheckRunSQL + `
		WHERE trigger_event_id = ANY(ARRAY(SELECT id FROM trigger_events WHERE chat_id = ANY(?0)))
		  AND finished_at IS NOT NULL`},
	// An agent's start_run keeps the calling chat's id, the one part of its
	// payload that holds no text. A launched event's detail is its run's error,
	// which the history then says is removed, or which newer firing superseded
	// the run, which names an event and stays.
	{"trigger_events content", `
		UPDATE trigger_events SET sender = NULL, origin = NULL, definition = NULL,
			payload = CASE
				WHEN kind = '` + string(core.TriggerEventKindAgentStartRun) + `' AND payload->>'parent_chat_id' IS NOT NULL
					THEN jsonb_build_object('parent_chat_id', payload->>'parent_chat_id')
				ELSE '{}'::jsonb END,
			outcome_detail = CASE
				WHEN starts_with(outcome_detail, '` + TriggerCapacitySupersededPrefix + `') THEN outcome_detail
				WHEN outcome_detail <> '' OR run_status = '` + core.TriggerRunFailed + `' OR run_outcome = '` + core.RunOutcomeFailureHandled + `' THEN '` + TriggerEventDetailRemoved + `'
				ELSE '' END
		WHERE chat_id = ANY(?0)`},
}

// purgeLockedChats deletes chats the caller's transaction has locked FOR
// UPDATE, with everything stored under them (chatPurgeSteps, then the extra
// steps the caller passes), the chats last. It tombstones them first, the
// chat_write_admission protocol purgeProjectContents describes, so a writer
// that comes after the lock is refused.
func purgeLockedChats(ctx context.Context, db orm.Context, ids []string, extra ...struct{ name, sql string }) error {
	if _, err := db.Bun().NewRaw(`INSERT INTO purged_chats (chat_id) SELECT unnest(?0::text[]) ON CONFLICT DO NOTHING`, pgdialect.Array(ids)).Exec(ctx); err != nil {
		return fmt.Errorf("tombstone chats: %w", err)
	}
	// A step execution names its workflow, not its chat: one
	// written after the workflow is gone is refused by this
	// tombstone (20261114225415_chat_purge_workflow_admission).
	if _, err := db.Bun().NewRaw(`INSERT INTO purged_workflows (workflow_id, chat_id)
		SELECT id, chat_id FROM workflows WHERE chat_id = ANY(?0) ON CONFLICT DO NOTHING`, pgdialect.Array(ids)).Exec(ctx); err != nil {
		return fmt.Errorf("tombstone workflows: %w", err)
	}
	for _, step := range append(chatPurgeSteps[:len(chatPurgeSteps):len(chatPurgeSteps)], extra...) {
		if _, err := db.Bun().NewRaw(step.sql, pgdialect.Array(ids)).Exec(ctx); err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
	}
	if _, err := db.Bun().NewRaw(deleteChatsSQL, pgdialect.Array(ids)).Exec(ctx); err != nil {
		return fmt.Errorf("chats: %w", err)
	}
	return nil
}

// deleteChatsSQL deletes the chats (?0) purgeLockedChats has emptied, and
// what still cascades from them (user_updates, run_events, chat_selections,
// chat_members and the rest).
const deleteChatsSQL = `DELETE FROM chats WHERE id = ANY(?0)`

// DeleteUserProject deletes the user's project and everything it owns. A
// project that is missing or another user's is left alone, without an error.
//
// It works in bounded batches, each its own transaction (see the top of this
// file), so it must not be called inside a transaction, which would join every
// batch into it. A failure leaves the project with whatever was not yet
// removed; calling it again resumes.
func DeleteUserProject(ctx context.Context, db orm.Context, id, userID string) error {
	return deleteUserProject(ctx, db, id, userID, nil, defaultProjectDeleteSizes)
}

// projectDeleteSizes is how much each kind of batch removes: the defaults
// above, or smaller ones a test passes to cross batch boundaries cheaply.
type projectDeleteSizes struct {
	chats, worktrees, updates int
	// messages and rows size the thinning slices (projectThinMessageSlice,
	// projectThinRowSlice).
	messages, rows int
}

var defaultProjectDeleteSizes = projectDeleteSizes{
	chats:     projectDeleteChatBatch,
	worktrees: projectDeleteWorktreeBatch,
	updates:   projectDeleteUpdateBatch,
	messages:  projectThinMessageSlice,
	rows:      projectThinRowSlice,
}

// deleteUserProject deletes the project for DeleteUserProject, or, with a hold,
// for the purge that claimed it.
func deleteUserProject(ctx context.Context, db orm.Context, id, userID string, hold *ProjectPurgeHold, sizes projectDeleteSizes) error {
	var owned bool
	if err := db.Bun().NewRaw(`SELECT EXISTS (SELECT 1 FROM projects WHERE id = ?0 AND user_id = ?1)`, id, userID).Scan(ctx, &owned); err != nil {
		return fmt.Errorf("delete project: read the project: %w", err)
	}
	if !owned {
		if hold != nil {
			return fmt.Errorf("delete project: %w", core.ErrProjectPurgeClaimLost)
		}
		return nil
	}
	for round := 1; ; round++ {
		if err := purgeProjectContents(ctx, db, id, sizes); err != nil {
			return err
		}
		if hook := projectDeleteBeforeFinal.Load(); hook != nil {
			(*hook)(ctx, id)
		}
		deleted, err := deleteProjectRow(ctx, db, id, userID, hold)
		if err != nil {
			return fmt.Errorf("delete project: %w", err)
		}
		if deleted {
			return nil
		}
		if round == projectDeleteMaxRounds {
			return fmt.Errorf("delete project: chats or worktrees kept arriving through %d rounds; delete it again", round)
		}
	}
}

// projectDeleteMaxRounds bounds how many times a delete goes back to the
// batch loops because chats or worktrees arrived while they ran.
const projectDeleteMaxRounds = 5

// projectDeleteBeforeFinal, when set (tests only), runs after the batch loops
// and before the project row's transaction, with the project's id: where a
// concurrent write that lands after the loops passed lands.
var projectDeleteBeforeFinal atomic.Pointer[func(ctx context.Context, projectID string)]

// projectDeleteAfterThin, when set (tests only), runs after each batch of
// chats is thinned and before it is deleted, with the project's id.
var projectDeleteAfterThin atomic.Pointer[func(ctx context.Context, projectID string)]

// purgeProjectContents runs the batch loops: the flat history the project's
// chats are not indexed by, its worktrees' updates, then its chats a batch at a
// time (the bulk under the batch in row-bounded slices, then the chats with
// what is left under them), its worktrees, then its remaining updates.
func purgeProjectContents(ctx context.Context, db orm.Context, id string, sizes projectDeleteSizes) error {
	for _, step := range projectThinSteps {
		if err := projectDeleteUntilShort(ctx, db, projectDeleteBatch, sizes.rows, step.sql, id); err != nil {
			return fmt.Errorf("delete project: thin %s: %w", step.name, err)
		}
	}
	if err := projectDeleteUntilShort(ctx, db, chatIndexTx, sizes.rows, worktreeUpdateSliceSQL, id); err != nil {
		return fmt.Errorf("delete project: thin worktree user_updates: %w", err)
	}
	worktreeBatch, updateBatch := sizes.worktrees, sizes.updates

	// Chats, with everything stored under them.
	for {
		var batch []string
		if err := db.Bun().NewRaw(`SELECT id FROM chats WHERE project_id = ?0 ORDER BY id LIMIT ?1`, id, orm.Arg(sizes.chats)).Scan(ctx, &batch); err != nil {
			return fmt.Errorf("delete project: list chats: %w", err)
		}
		if len(batch) == 0 {
			break
		}
		if err := thinChats(ctx, db, id, batch, sizes); err != nil {
			return fmt.Errorf("delete project: %w", err)
		}
		if hook := projectDeleteAfterThin.Load(); hook != nil {
			(*hook)(ctx, id)
		}
		err := chatIndexTx(ctx, db, func(ctx context.Context) error {
			// FOR UPDATE, then the tombstones, before anything is deleted:
			// the protocol of chat_write_admission (migrations
			// 20261114221537_chat_purge_write_admission and
			// 20261114225415_chat_purge_workflow_admission, which cover every
			// table below with no foreign key to chats). A writer to one of
			// these chats that is in flight holds a key share on it, so the
			// lock waits for it and the DELETEs below then see its rows; one
			// that comes later waits for this transaction and is refused.
			var ids []string
			if err := db.Bun().NewRaw(`SELECT id FROM chats WHERE id = ANY(?0) AND project_id = ?1 ORDER BY id FOR UPDATE`, pgdialect.Array(batch), id).Scan(ctx, &ids); err != nil {
				return fmt.Errorf("lock chats: %w", err)
			}
			if len(ids) == 0 {
				return nil
			}
			return purgeLockedChats(ctx, db, ids, projectChatPurgeSteps...)
		})
		if err != nil {
			return fmt.Errorf("delete project: chats: %w", err)
		}
	}

	// Worktrees. Each clears the threads and triggers that named it and takes
	// any of its user_updates written since the slices above.
	if err := projectDeleteUntilShort(ctx, db, chatIndexTx, worktreeBatch, `
		DELETE FROM worktrees WHERE id IN (
			SELECT id FROM worktrees WHERE project_id = ?0 ORDER BY id LIMIT ?1)`, id); err != nil {
		return fmt.Errorf("delete project: worktrees: %w", err)
	}

	// The updates that name the project and neither a chat nor a worktree of
	// it. On a long-lived project these alone are hundreds of thousands of
	// rows, which is too many to leave to the project row's cascade.
	if err := projectDeleteUntilShort(ctx, db, chatIndexTx, updateBatch, `
		DELETE FROM user_updates WHERE id IN (
			SELECT id FROM user_updates WHERE project_id = ?0 LIMIT ?1)`, id); err != nil {
		return fmt.Errorf("delete project: user updates: %w", err)
	}

	// What names the project with no foreign key, which the project row's
	// cascade would leave behind (project_schedule.go).
	if err := purgeProjectOrphans(ctx, db, id); err != nil {
		return fmt.Errorf("delete project: %w", err)
	}
	return nil
}

// projectChatIDs selects the project's chats, ?0 being its id, for
// projectThinSteps to select under.
const projectChatIDs = `SELECT id FROM chats WHERE project_id = ?0`

// projectFirings is the WHERE clause for the trigger_events a project's delete
// removes on their own, ?0 being its id: the firings of the project's triggers
// that name no chat. One that names a chat goes with that chat, in its batch
// (projectChatPurgeSteps), so a chat that is still there keeps its launch
// event, also after a delete that failed partway; a chat now in another project
// keeps it for good, and the project row's delete leaves it with no trigger.
//
// The purge and the final recheck (deleteProjectRow) both use it: they must
// agree, or a delete never finishes. IS TRUE keeps chat_id out of the index
// choice: idx_trigger_events_chat would read every event that names no chat.
const projectFirings = `trigger_id IN (SELECT id FROM triggers WHERE project_id = ?0)
	AND (chat_id IS NULL) IS TRUE`

// messageThinSteps removes a slice of messages, ?0 being their ids, with what
// hangs off them. As in chatPurgeSteps, what restricts goes first: the fork
// pointers at these messages, from any chat (a chat of another project
// included, see the top of this file).
var messageThinSteps = []struct{ name, sql string }{
	// The attachments they name, as in chatPurgeSteps: the batch's own
	// transaction no longer finds these messages.
	{"attachments of messages", queueAttachments(`
		SELECT content FROM message_content_blocks
		WHERE message_id = ANY(?0) AND ` + blockNamesAttachment)},

	{"thread fork pointers", `UPDATE threads SET fork_at_message_id = NULL WHERE fork_at_message_id = ANY(?0)`},
	{"context window fork pointers", `UPDATE context_windows SET fork_at_message_id = NULL WHERE fork_at_message_id = ANY(?0)`},
	// They cascade, but going first keeps the message delete cheap.
	{"message_content_blocks", `DELETE FROM message_content_blocks WHERE message_id = ANY(?0)`},
	{"tool_call_results", `DELETE FROM tool_call_results WHERE message_id = ANY(?0)`},
	{"tool_calls", `DELETE FROM tool_calls WHERE message_id = ANY(?0)`},
	// The delivery records of these messages go with them, as
	// chatPurgeSteps removes agent_messages before messages. Left to
	// delivered_message_id's ON DELETE SET NULL, a slice would leave a
	// delivered record naming no message until its chat batch ran (or for
	// good, after a failed delete). Only records of the messages' own chats:
	// one of a chat outside the slice keeps its row and loses the pointer.
	{"agent_messages", deleteAgentMessages(`delivered_message_id = ANY(?0)
		  AND chat_id IN (SELECT chat_id FROM messages WHERE id = ANY(?0))`)},
	{"messages", `DELETE FROM messages WHERE id = ANY(?0)`},
}

// batchChatIDs is the ids of a batch's chats that are still in the project, ?0
// being the batch and ?2 the project. A batch's slices are many transactions,
// and a chat can be moved to another project between two of them: from then on
// its content is that project's, so every slice asks again. As an array it is
// an index condition whatever the planner estimates.
const batchChatIDs = `ARRAY(SELECT id FROM chats WHERE id = ANY(?0) AND project_id = ?2)`

// listMessageSliceSQL is the ids of the next ?1 messages of a batch of chats
// (batchChatIDs), for messageThinSteps to remove.
const listMessageSliceSQL = `SELECT id FROM messages WHERE chat_id = ANY(` + batchChatIDs + `) LIMIT ?1`

// chatThinSteps each remove up to ?1 rows under a batch of chats
// (batchChatIDs): flat history that can hold millions of rows, indexed by chat.
var chatThinSteps = []struct{ name, sql string }{
	{"chat_updates", `
		DELETE FROM chat_updates WHERE id IN (
			SELECT id FROM chat_updates WHERE chat_id = ANY(` + batchChatIDs + `) LIMIT ?1)`},
	// One row per mapped chat update: it grows with the ledger.
	{"run_event_log", `
		DELETE FROM run_event_log WHERE (run_id, seq) IN (
			SELECT run_id, seq FROM run_event_log WHERE chat_id = ANY(` + batchChatIDs + `) LIMIT ?1)`},
	{"user_updates", `
		DELETE FROM user_updates WHERE id IN (
			SELECT id FROM user_updates WHERE chat_id = ANY(` + batchChatIDs + `) LIMIT ?1)`},
	{"step_executions", `
		DELETE FROM step_executions WHERE id IN (
			SELECT id FROM step_executions WHERE workflow_id = ANY(ARRAY(
				SELECT id FROM workflows WHERE chat_id = ANY(` + batchChatIDs + `))) LIMIT ?1)`},
	{"node_observations", `
		DELETE FROM node_observations WHERE id IN (
			SELECT id FROM node_observations WHERE chat_id = ANY(` + batchChatIDs + `) LIMIT ?1)`},
	// One row per tool call: a long chat holds as many as it has messages.
	{"tool_call_usage", `
		DELETE FROM tool_call_usage WHERE (id, attempt) IN (
			SELECT id, attempt FROM tool_call_usage WHERE chat_id = ANY(` + batchChatIDs + `) LIMIT ?1)`},
}

// worktreeUpdateSliceSQL removes up to ?1 user_updates that name a worktree of
// the project, ?0 being its id. They cascade from the worktree, and one worktree
// can hold hundreds of thousands, so a batch of worktrees is not a bounded
// amount of work: one of 50 took 24.5s in prod (2026-12-23). They go before the
// chats do, while a slice still finds live rows to stop at rather than passing
// every one the chats' slices deleted.
const worktreeUpdateSliceSQL = `
	DELETE FROM user_updates WHERE id IN (
		SELECT id FROM user_updates WHERE worktree_id = ANY(ARRAY(
			SELECT id FROM worktrees WHERE project_id = ?0)) LIMIT ?1)`

// projectThinSteps each remove up to ?1 rows under the whole project, ?0 being
// its id, before its chats go. Process output precedes its parent processes.
var projectThinSteps = []struct{ name, sql string }{
	// Keyed by chat with no foreign key and no chat_id index, so they are
	// taken here, for all the project's chats at once, rather than in each
	// chat batch: what the chats' agents wrote to integrations, the trigger
	// edits they made (those of the project's own triggers would also go with
	// the project row's cascade), and their video generation jobs.
	{"integration_writes", `
		DELETE FROM integration_writes WHERE id IN (
			SELECT id FROM integration_writes WHERE chat_id IN (` + projectChatIDs + `) LIMIT ?1)`},
	{"trigger_changes", `
		DELETE FROM trigger_changes WHERE id IN (
			SELECT id FROM trigger_changes WHERE chat_id IN (` + projectChatIDs + `) LIMIT ?1)`},
	{"video_generation_jobs", `
		DELETE FROM video_generation_jobs WHERE tool_call_id IN (
			SELECT tool_call_id FROM video_generation_jobs WHERE chat_id IN (` + projectChatIDs + `) LIMIT ?1)`},
	// Firings with no chat still belong to the project's triggers. Delete
	// them before the project cascade removes the trigger and nulls the FK,
	// and before the chats: a waiting one can still start a chat.
	{"project trigger_events", `
		DELETE FROM trigger_events WHERE id IN (
			SELECT id FROM trigger_events WHERE ` + projectFirings + ` LIMIT ?1)`},
	// One row per line a background process printed: a dev server left
	// running prints hundreds of thousands. Include manual/package commands
	// that name the project but have no chat, before deleting their processes.
	{"background_process_output", `
		DELETE FROM background_process_output WHERE id IN (
			SELECT id FROM background_process_output WHERE process_id IN (
				SELECT id FROM background_processes WHERE project_id = ?0
				OR chat_id IN (` + projectChatIDs + `)) LIMIT ?1)`},
	{"project background_processes", `
		DELETE FROM background_processes WHERE id IN (
			SELECT id FROM background_processes WHERE project_id = ?0 LIMIT ?1)`},
}

// thinChats removes the bulk stored under a batch of chats in slices of
// bounded rows, each its own transaction, until each comes back short (see
// the top of this file): the messages with what hangs off them, then the flat
// tables. It leaves the chats, threads and workflows, which the batch's own
// transaction removes under their tombstones.
func thinChats(ctx context.Context, db orm.Context, id string, chats []string, sizes projectDeleteSizes) error {
	for {
		var n int
		err := chatIndexTx(ctx, db, func(ctx context.Context) error {
			var ids []string
			if err := db.Bun().NewRaw(listMessageSliceSQL,
				pgdialect.Array(chats), orm.Arg(sizes.messages), id).Scan(ctx, &ids); err != nil {
				return fmt.Errorf("list messages: %w", err)
			}
			n = len(ids)
			if n == 0 {
				return nil
			}
			for _, step := range messageThinSteps {
				if _, err := db.Bun().NewRaw(step.sql, pgdialect.Array(ids)).Exec(ctx); err != nil {
					return fmt.Errorf("%s: %w", step.name, err)
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("thin messages: %w", err)
		}
		if n < sizes.messages {
			break
		}
	}
	for _, step := range chatThinSteps {
		if err := projectDeleteUntilShort(ctx, db, chatIndexTx, sizes.rows, step.sql, pgdialect.Array(chats), id); err != nil {
			return fmt.Errorf("thin %s: %w", step.name, err)
		}
	}
	return nil
}

// deleteProjectRow deletes the project row, and the little that still
// cascades from it: its repos, plans, triggers, configs, machine catalogs and
// any update written since the loops passed. It reports false, deleting
// nothing, when a chat, worktree, process or trigger event arrived after the
// loops passed it: history without a cascading foreign key would otherwise
// survive, so the caller runs the loops again instead.
//
// FOR UPDATE on the project row is what makes the recheck the last word: every
// insert of a chat or worktree takes a key share on it, which conflicts, so
// one in flight is waited for (and then seen) and one that starts later waits
// for this transaction and then fails its foreign key.
//
// With a hold, the row is deleted only while the claim is still the purge's: of
// two purges of one project, one deletes it and the other learns it lost.
func deleteProjectRow(ctx context.Context, db orm.Context, id, userID string, hold *ProjectPurgeHold) (bool, error) {
	deleted := false
	err := projectDeleteBatch(ctx, db, func(ctx context.Context) error {
		if hold != nil {
			if err := hold.lockHeld(ctx, db); err != nil {
				return err
			}
		}
		var locked []string
		if err := db.Bun().NewRaw(`SELECT id FROM projects WHERE id = ?0 AND user_id = ?1 FOR UPDATE`, id, userID).Scan(ctx, &locked); err != nil {
			return fmt.Errorf("lock the project: %w", err)
		}
		if len(locked) == 0 {
			deleted = true // gone already (a concurrent delete)
			return nil
		}
		// Event inserts take a key share on their trigger, not the project.
		// Lock those too before checking for late firings, so none can slip
		// between the recheck and the cascade that nulls trigger_id.
		var triggers []string
		if err := db.Bun().NewRaw(`SELECT id FROM triggers WHERE project_id = ?0 FOR UPDATE`, id).Scan(ctx, &triggers); err != nil {
			return fmt.Errorf("lock the project's triggers: %w", err)
		}
		var arrived bool
		if err := db.Bun().NewRaw(`SELECT EXISTS (SELECT 1 FROM chats WHERE project_id = ?0)
			OR EXISTS (SELECT 1 FROM worktrees WHERE project_id = ?0)
			OR EXISTS (SELECT 1 FROM background_processes WHERE project_id = ?0)
			OR EXISTS (SELECT 1 FROM trigger_events WHERE `+projectFirings+`)`, id).Scan(ctx, &arrived); err != nil {
			return fmt.Errorf("recheck the project's contents: %w", err)
		}
		if arrived {
			return nil
		}
		// The folders stay on the machines, which keep reporting them:
		// remembered here, a report never brings the project back.
		if err := dismissDeletedProjectPaths(ctx, db, id); err != nil {
			return err
		}
		if _, err := db.Bun().NewRaw(`DELETE FROM projects WHERE id = ?0 AND user_id = ?1`, id, userID).Exec(ctx); err != nil {
			return err
		}
		// The insights rows that name the project (no foreign key). Here,
		// after the row's delete: a usage write folding into them holds a key
		// share on the project, so the FOR UPDATE above waited for it and its
		// rows are seen, and a later one finds no project. The member rows go;
		// the org's team rows move to the no-project bucket, so its totals
		// stay whole and keep no trace of the project's id.
		if err := deleteInsightsMemberRowsOfProject(ctx, db, id); err != nil {
			return err
		}
		if err := mergeInsightsTeamRowsOfProject(ctx, db, id); err != nil {
			return err
		}
		deleted = true
		return nil
	})
	return deleted, err
}

// projectDeleteTx is projectDeleteBatch or chatIndexTx.
type projectDeleteTx func(ctx context.Context, db orm.Context, f func(ctx context.Context) error) error

// projectDeleteUntilShort runs a `DELETE ... LIMIT ?1` statement over what
// under names (?0: the project, or a batch of its chats; more binds ?2 on), one
// transaction a batch, until a batch removes fewer rows than the
// limit. It stops on a short batch rather than an empty one so that rows
// arriving while it runs cannot keep it going forever; the project row's own
// cascade takes the stragglers (deleteProjectRow sends a late chat or worktree
// back through the loops instead).
func projectDeleteUntilShort(ctx context.Context, db orm.Context, inTx projectDeleteTx, batch int, query string, under any, more ...any) error {
	for {
		var n int64
		err := inTx(ctx, db, func(ctx context.Context) error {
			res, err := db.Bun().NewRaw(query, append([]any{under, orm.Arg(batch)}, more...)...).Exec(ctx)
			if err != nil {
				return err
			}
			n, err = res.RowsAffected()
			return err
		})
		if err != nil {
			return err
		}
		if n < int64(batch) {
			return nil
		}
	}
}

// projectDeleteBatch runs f as one transaction under the delete's statement
// and lock timeouts.
func projectDeleteBatch(ctx context.Context, db orm.Context, f func(ctx context.Context) error) error {
	return db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if _, err := db.Bun().NewRaw("SET LOCAL statement_timeout = '" + projectDeleteStatementTimeout + "'").Exec(ctx); err != nil {
			return err
		}
		if _, err := db.Bun().NewRaw("SET LOCAL lock_timeout = '" + projectDeleteLockTimeout + "'").Exec(ctx); err != nil {
			return err
		}
		return f(ctx)
	})
}

// chatIndexTx is projectDeleteBatch for a slice under a batch of chats, for the
// batch itself, and for the project's worktrees and updates, read through plain
// index scans so that later statements skip the dead rows it passes (see "A pass
// leaves less for the next one" above). The queries its foreign keys run are
// planned under the same settings.
// A table that no index serves is still read sequentially, as it was:
// agent_messages by chat, which is small, and chats by source_general_chat_id
// (TestProjectDeleteForeignKeyChecksNeverWalkAWholeIndex holds the list, and
// that no check walks an index that cannot seek to its rows). The planner then counts the scan it was told to avoid as
// enormously expensive, which would have it compile the query (jit) to read a
// few rows, so that is off too. SET LOCAL: each setting ends with the
// transaction.
func chatIndexTx(ctx context.Context, db orm.Context, f func(ctx context.Context) error) error {
	return projectDeleteBatch(ctx, db, func(ctx context.Context) error {
		for _, setting := range []string{"enable_bitmapscan", "enable_seqscan", "jit"} {
			if _, err := db.Bun().NewRaw("SET LOCAL " + setting + " = off").Exec(ctx); err != nil {
				return err
			}
		}
		return f(ctx)
	})
}
