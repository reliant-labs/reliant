// Copyright (c) 2025 Reliant Labs
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// AtomicMessageWrite is everything one SaveMessage persists: the message row,
// its content blocks, and the chat_update that announces it.
//
// Ordinal and Seq are deliberately ABSENT — they are allocated by the database
// as part of the write and returned. A caller cannot supply them, which is what
// makes the read-then-insert race structurally impossible rather than merely
// avoided by convention.
type AtomicMessageWrite struct {
	MessageID       string
	ChatID          string
	ThreadID        string
	ContextWindowID string
	Role            reliantv1.MessageRole
	DisplayStyle    *reliantv1.DisplayStyle
	Model           *string
	Agent           *string
	TokenCount      *int
	Cost            *float64
	WorkflowID      *string
	RunID           *string
	NodeID          *string
	NodePath        *string
	ActivityID      *string
	CreatedAt       time.Time

	// ProviderAccountID is the provider account that served an assistant
	// message (messages.provider_account_id); nil for every other message.
	ProviderAccountID *string

	// SenderThreadID and SenderKind (messages.sender_thread_id/sender_kind)
	// attribute a message another agent wrote; nil for the human and for the
	// model's own output.
	SenderThreadID *string
	SenderKind     *reliantv1.AgentMessageKind
	// SenderSubject (messages.sender_subject) is the sending agent's one-line
	// subject; nil when it gave none.
	SenderSubject *string
	// ThinkingLevel (messages.thinking_level) is the effective thinking level
	// an assistant turn ran at; nil when none was recorded.
	ThinkingLevel *string
	// AuthorUserID and AuthorName (messages.author_user_id/author_name) name
	// a human message's author: a collaborator's id and name, or the owner's
	// name alone (chat-collaboration.md §6.1); nil otherwise.
	AuthorUserID *string
	AuthorName   *string
	// SentAt (messages.sent_at) is when that author sent the message; nil
	// for a message with no author stamp.
	SentAt *time.Time
	// OwnerVerified (messages.owner_verified) is true when the send path
	// checked that the chat's owner sent the message themselves.
	OwnerVerified *bool

	Blocks []core.MessageContentBlock

	// Replace, when set, makes this write take over the row MessageID already
	// names instead of inserting one. See MessageReplacement.
	Replace *MessageReplacement
	// Rewrite, for a Replace, builds the blocks to write from the attachment
	// ids the replaced row holds, read under its lock in the write's
	// transaction. It runs again if the transaction does. Nil writes Blocks.
	Rewrite func(ctx context.Context, held []string) ([]core.MessageContentBlock, error)

	// ChatUpdateData is the chat_update payload. It is built by the caller
	// EXCEPT for ordinal and seq, which do not exist until this statement
	// runs; BuildChatUpdateData patches them in from the RETURNING values.
	ChatUpdateData   func(ordinal, seq, updateSeq int64) (string, error)
	ChatUpdateType   reliantv1.ChatUpdateType
	ChatUpdateEntity string
}

// MessageReplacement names the row an AtomicMessageWrite takes over.
//
// The row is rewritten in place: it keeps its id, so everything that points at
// it (agent_messages.delivered_message_id, step rows, an open client) still
// does. Its content blocks are replaced, its tool calls, none of which ran, are
// removed, and it moves to the end of the thread, where a message
// saved now belongs: the turn that produced the new content read whatever
// arrived after the old one.
type MessageReplacement struct {
	// ActivityID is the idempotency key the row must still carry. A row under
	// any other key is another writer's.
	ActivityID string
	// Attempt is the activity attempt that replaces the row. A row that a newer
	// attempt wrote (message_content_blocks.attempt_number) stays.
	Attempt int32
}

// ErrMessageNotReplaceable reports that the row a MessageReplacement names
// must stay as it is, and that nothing was written: it is gone or carries
// another key, a newer attempt wrote it, a tool call it made ran or has a
// result, or a thread was forked at it or at a later message of its thread and
// so inherited it. None of these is undone later, so the caller can store its
// message as a row of its own.
var ErrMessageNotReplaceable = errors.New("message cannot be replaced")

// ErrContextWindowMoved reports that a compaction opened a newer context
// window of the thread after the caller chose AtomicMessageWrite's, and that
// nothing was written and no number taken. The caller chooses again: a message
// in the window before is not in the thread's context any more.
var ErrContextWindowMoved = errors.New("the thread has a newer context window")

// AtomicMessageResult reports the numbers the database assigned.
type AtomicMessageResult struct {
	Ordinal         int64
	Seq             int64
	UpdateSeq       int64
	ChatUpdate      core.ChatUpdate
	ChatUpdateBytes string
}

// saveMessageAtomicSQL writes a message and its content blocks, and allocates
// the message's ordinal, seq and chat update sequence, in ONE statement.
//
// # Why one statement
//
// This replaces a SERIALIZABLE transaction that made 5+N network round trips:
// MAX(ordinal) scan, a WITH RECURSIVE fork-chain walk for seq, the message
// insert, one insert PER content block in a Go loop, then the counter upsert
// and ledger insert. Locks were held across every one of those round trips, so
// a transaction doing microseconds of real work stayed open for seconds — and
// the longer it was open, the wider the window for another writer on the same
// chat to collide. Measured on one dev session: 881 SQLSTATE 40001 conflicts,
// 35 of which exhausted all 7 retry attempts and surfaced to users as errors.
//
// Collapsing to a single statement means the locks are held for the duration of
// one statement. unnest() is what removes the per-block round trips: N content
// blocks are passed as parallel arrays and inserted in one go. It stays hand
// SQL in the ORM port for the same reason: no builder chain expresses "one
// statement holding row locks for one statement" more clearly than the SQL.
//
// # Why the counters
//
// ordinal and seq come from message_order_counters (messageOrderCTEs), never
// from MAX()+1. A MAX() read followed by an INSERT into the range just read
// takes an SSI predicate lock over that range, so concurrent savers abort each
// other. An upsert on a single counter row takes a row lock instead: a
// concurrent writer WAITS microseconds rather than aborting. The counters are
// authoritative: every other message writer allocates from them too, or
// raises them to the numbers it wrote (InsertMessage).
//
// # Why this is safe at READ COMMITTED
//
// Every allocation here is an atomic upsert-returning on ONE row. At READ
// COMMITTED a concurrent writer blocks on the row lock and then re-reads the
// committed row (EvalPlanQual), so it observes N and takes N+1 — no lost
// update, and no 40001. The row lock is still held until COMMIT, so sequence
// order still cannot diverge from commit order: the client's `WHERE
// sequence_number > cursor` resume contract is preserved exactly.
//
// What READ COMMITTED gives up is cross-statement stability, and the only
// other statement in the transaction is the ledger insert, which reads
// nothing.
//
// It runs through orm.Context's raw passthrough with real bind parameters
// ($N), not through bun's NewRaw, which would format every value — the ids,
// the block contents — into the text: a new statement for every message,
// parsed and planned on every save, where this text is prepared once per
// connection and reused. On the hottest write path that difference measured
// +40% per save (P1 benchmark, research/forge-migration/08-p5b-spike.md).
const saveMessageAtomicSQL = saveMessageCountersSQL + `
msg AS (
    INSERT INTO messages (
        id, chat_id, ordinal, seq, thread_id, context_window_id,
        node_id, node_path, role, display_style, model, agent,
        token_count, cost, workflow_id, run_id, activity_id,
        created_at, updated_at, provider_account_id,
        sender_thread_id, sender_kind, sender_subject,
        thinking_level, author_user_id, author_name, sent_at,
        owner_verified
    )
    SELECT
        $3, $2, ord.last_assigned, sq.last_assigned, $1, $4,
        $5, $6, $7, $8, $9, $10,
        $11, $12, $13, $14, $15,
        $16, $16, $31,
        $32, $33, $34,
        $35, $36, $37, $38,
        $39
    FROM ord, sq
),` + saveMessageBlocksSQL

// saveMessageCountersSQL and saveMessageBlocksSQL are the parts the insert and
// the replacement (replaceMessageAtomicSQL) share; both bind the same
// parameters.
//
// win holds the thread's context_window counter, which a compaction raises in
// the transaction that saves its summary, and cur is empty when that counter is
// past the window the message is for ($4). Then no number is taken and no row
// written. The lock is what makes the check true at the commit:
//
//   - A compaction under way is waited for. At READ COMMITTED a locking read
//     then returns the row as it was committed, not as the statement's snapshot
//     has it; a plain read would still find the old window. In a SERIALIZABLE
//     transaction the caller opened, the lock fails with 40001 instead, and
//     that transaction starts over.
//   - A compaction that comes later waits for this message's commit, and sees
//     the message.
//
// SHARE, so that two saves to one thread do not wait for each other here. It
// is taken before the order counters, as a compaction takes them. A transaction
// that saves and also needs this counter exclusively (it replaces a message,
// opens a window or takes unread transcript lines) must take it so before its
// first save, or it can deadlock with another save. messagewrite does not when
// it saves to a thread that has no window yet and opens one, so whatever creates
// a thread creates its first window with it. $40 skips the check, for a caller
// that holds the lock and has looked (windowIsNewest).
const saveMessageCountersSQL = `
WITH
win AS MATERIALIZED (
    SELECT last_assigned FROM message_order_counters
    WHERE counter_kind = 'context_window' AND scope_id = $1
    FOR SHARE
),
cur AS MATERIALIZED (
    SELECT 1 WHERE $40::boolean OR NOT EXISTS (
        SELECT 1 FROM win WHERE last_assigned > (SELECT sequence FROM context_windows WHERE id = $4)
    )
),` + messageOrderCTEs + `,
upd AS (
    INSERT INTO update_stream_counters (stream_kind, stream_id, last_assigned_seq, heads_through_seq)
    SELECT 'chat', $2, 1, 1 FROM cur
    ON CONFLICT (stream_kind, stream_id) DO UPDATE
    SET last_assigned_seq = update_stream_counters.last_assigned_seq + 1,
        heads_through_seq = ` + advanceHeadsThroughSQL + `
    RETURNING last_assigned_seq
),`

const saveMessageBlocksSQL = `
blocks AS (
    INSERT INTO message_content_blocks (
        id, message_id, position, block_type, content,
        tool_name, tool_input, tool_call_id, thought_signature, is_error,
        version, activity_id, workflow_run_id, attempt_number,
        phase,
        created_at, updated_at
    )
    SELECT
        b.id, $3, b.position, b.block_type, b.content,
        b.tool_name, b.tool_input, b.tool_call_id, b.thought_signature, b.is_error,
        b.version, b.activity_id, b.workflow_run_id, b.attempt_number,
        -- NULLIF: the column-major arrays carry "" for an absent value (see
        -- blockColumns), but phase is an enum where "absent" and "empty" are
        -- different answers — a stored "" would be resent to the provider as
        -- an invalid phase. Only this column needs it; the rest are free text.
        NULLIF(b.phase, ''),
        $16, $16
    FROM unnest(
        $17::text[], $18::bigint[], $19::int[], $20::text[],
        $21::text[], $22::text[], $23::text[], $24::text[], $25::boolean[],
        $26::bigint[], $27::text[], $28::text[], $29::bigint[], $30::text[]
    ) AS b(
        id, position, block_type, content,
        tool_name, tool_input, tool_call_id, thought_signature, is_error,
        version, activity_id, workflow_run_id, attempt_number, phase
    )
    WHERE EXISTS (SELECT 1 FROM cur)
)
SELECT ord.last_assigned, sq.last_assigned, upd.last_assigned_seq
FROM ord, sq, upd
`

// replaceMessageAtomicSQL is saveMessageAtomicSQL for a message that takes
// over the row its id already names: every column is written as the insert
// writes it, the thread's next ordinal and the chat's next seq included.
const replaceMessageAtomicSQL = saveMessageCountersSQL + `
msg AS (
    UPDATE messages SET
        ordinal = ord.last_assigned, seq = sq.last_assigned, context_window_id = $4,
        node_id = $5, node_path = $6, role = $7, display_style = $8, model = $9, agent = $10,
        token_count = $11, cost = $12, workflow_id = $13, run_id = $14, activity_id = $15,
        created_at = $16, updated_at = $16, provider_account_id = $31,
        sender_thread_id = $32, sender_kind = $33, sender_subject = $34,
        thinking_level = $35, author_user_id = $36, author_name = $37, sent_at = $38,
        owner_verified = $39
    FROM ord, sq
    WHERE messages.id = $3 AND messages.chat_id = $2 AND messages.thread_id = $1
),` + saveMessageBlocksSQL

// lockMessageOrderSQL takes the counter rows every message writer of the chat
// takes, in the order they take them (saveMessageCountersSQL). While they are
// held no tool result can be saved as a message, so what replaceableMessageSQL
// answers holds until the replacement commits, and no compaction can open a
// window.
const lockMessageOrderSQL = `
SELECT 1 FROM message_order_counters
WHERE (counter_kind IN ('context_window', 'ordinal') AND scope_id = $1) OR (counter_kind = 'seq' AND scope_id = $2)
ORDER BY counter_kind
FOR UPDATE
`

// lockReplacedMessageSQL locks the row to replace.
const lockReplacedMessageSQL = `
SELECT 1 FROM messages
WHERE id = $1 AND chat_id = $2 AND thread_id = $3 AND activity_id = $4
FOR UPDATE
`

// lockForkPointsSQL locks the replaced row and every later message of its
// thread: the fork points whose thread inherits the row. A fork's foreign key
// needs a share lock on its message, so a fork being created is waited for and
// then seen, and a later one starts from the thread as the replacement left it.
const lockForkPointsSQL = `
SELECT 1 FROM messages
WHERE thread_id = $2 AND seq >= (SELECT seq FROM messages WHERE id = $1)
ORDER BY seq
FOR UPDATE
`

// replacedCallsSQL is the ids of the tool calls message $1 of chat $2 made. $3
// is the tool_call block type.
const replacedCallsSQL = `
    SELECT id FROM tool_calls WHERE chat_id = $2 AND message_id = $1
    UNION
    SELECT tool_call_id FROM message_content_blocks
    WHERE message_id = $1 AND block_type = $3 AND COALESCE(tool_call_id, '') <> ''
`

// lockReplacedCallsSQL locks the calls the row made, so none can get a result
// before the replacement commits: a tool_call_results row needs a share lock
// on its call.
const lockReplacedCallsSQL = `
SELECT 1 FROM tool_calls WHERE chat_id = $2 AND id IN (` + replacedCallsSQL + `)
ORDER BY id
FOR UPDATE
`

// replaceableMessageSQL reports whether a locked row may be rewritten: no tool
// call it made has run or has a result (a result is a tool_call_results row, a
// tool_result block, or both), no thread inherited it, and no newer attempt
// wrote it. A thread forked at a message inherits what its parent thread held
// up to there, earlier context windows included. $4 and $5 are the statuses of
// a call that never ran, $6 the tool_result block type, $7 the attempt that
// replaces it.
const replaceableMessageSQL = `
WITH calls AS (` + replacedCallsSQL + `)
SELECT NOT EXISTS (
    SELECT 1 FROM tool_calls tc
    WHERE tc.chat_id = $2 AND tc.id IN (SELECT id FROM calls) AND (
        tc.status NOT IN ($4, $5)
        OR EXISTS (SELECT 1 FROM tool_call_results r WHERE r.tool_call_id = tc.id)
    )
)
AND NOT EXISTS (
    SELECT 1 FROM message_content_blocks b
    JOIN messages m ON m.id = b.message_id
    WHERE b.tool_call_id IN (SELECT id FROM calls) AND b.block_type = $6 AND m.chat_id = $2
)
AND NOT EXISTS (
    SELECT 1 FROM messages replaced
    JOIN messages point ON point.thread_id = replaced.thread_id AND point.seq >= replaced.seq
    JOIN threads fork ON fork.fork_at_message_id = point.id
    WHERE replaced.id = $1
)
AND NOT EXISTS (
    SELECT 1 FROM messages replaced
    JOIN messages point ON point.thread_id = replaced.thread_id AND point.seq >= replaced.seq
    JOIN context_windows fork ON fork.fork_at_message_id = point.id
    WHERE replaced.id = $1
)
AND NOT EXISTS (SELECT 1 FROM message_content_blocks WHERE message_id = $1 AND attempt_number > $7)
`

// windowIsNewest reports whether w's context window is the thread's newest, for
// a caller whose transaction holds the thread's context_window counter: no
// window can be opened until it commits. A statement of its own, because one
// that waited for the lock still reads the windows of before the wait. The
// counter alone does not say: it is ahead of the windows when a compaction of
// an earlier release took a number and opened no window.
func windowIsNewest(ctx context.Context, db orm.Context, w AtomicMessageWrite) (bool, error) {
	var newer bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (
    SELECT 1 FROM context_windows cw JOIN context_windows chosen ON chosen.id = $2
    WHERE cw.thread_id = $1 AND cw.sequence > chosen.sequence)`, w.ThreadID, w.ContextWindowID).Scan(&newer); err != nil {
		return false, fmt.Errorf("check for a newer context window: %w", err)
	}
	return !newer, nil
}

// clearReplacedMessage prepares the row w replaces: it locks the row, answers
// ErrContextWindowMoved when w is not for the thread's newest window and
// ErrMessageNotReplaceable when the row must stay, and removes its content blocks
// and its tool calls, none of which ran. held is the attachment ids its blocks
// named, read under the lock.
func clearReplacedMessage(ctx context.Context, db orm.Context, w AtomicMessageWrite) (held []string, err error) {
	if w.Replace.ActivityID == "" {
		return nil, errors.New("the replaced message's activity ID is required")
	}
	if _, err := db.Exec(ctx, lockMessageOrderSQL, w.ThreadID, w.ChatID); err != nil {
		return nil, fmt.Errorf("lock message order: %w", err)
	}
	if newest, err := windowIsNewest(ctx, db, w); err != nil {
		return nil, err
	} else if !newest {
		return nil, ErrContextWindowMoved
	}
	var one int
	err = db.QueryRow(ctx, lockReplacedMessageSQL, w.MessageID, w.ChatID, w.ThreadID, w.Replace.ActivityID).Scan(&one)
	if isMissing(err) {
		return nil, ErrMessageNotReplaceable
	}
	if err != nil {
		return nil, fmt.Errorf("lock the message to replace: %w", err)
	}
	if _, err := db.Exec(ctx, lockForkPointsSQL, w.MessageID, w.ThreadID); err != nil {
		return nil, fmt.Errorf("lock the messages a fork can start at: %w", err)
	}
	toolCall := int32(reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL)
	if _, err := db.Exec(ctx, lockReplacedCallsSQL, w.MessageID, w.ChatID, toolCall); err != nil {
		return nil, fmt.Errorf("lock the replaced message's tool calls: %w", err)
	}
	var replaceable bool
	if err := db.QueryRow(ctx, replaceableMessageSQL, w.MessageID, w.ChatID, toolCall,
		int32(core.ToolCallStatusPending), int32(core.ToolCallStatusCancelled),
		int32(reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT), w.Replace.Attempt).Scan(&replaceable); err != nil {
		return nil, fmt.Errorf("check the message to replace: %w", err)
	}
	if !replaceable {
		return nil, ErrMessageNotReplaceable
	}
	if _, err := db.Exec(ctx, `DELETE FROM tool_calls WHERE chat_id = $2 AND id IN (`+replacedCallsSQL+`)`,
		w.MessageID, w.ChatID, toolCall); err != nil {
		return nil, fmt.Errorf("remove the replaced message's tool calls: %w", err)
	}
	if w.Rewrite != nil {
		if err := db.Bun().NewRaw(`SELECT content FROM message_content_blocks
			WHERE message_id = ? AND block_type IN (?, ?, ?) AND content <> ''`, w.MessageID,
			int32(reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE),
			int32(reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_DOCUMENT),
			int32(reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_FILE_REFERENCE),
		).Scan(ctx, &held); err != nil {
			return nil, fmt.Errorf("read the replaced message's attachments: %w", err)
		}
	}
	if _, err := db.Exec(ctx, `DELETE FROM message_content_blocks WHERE message_id = $1`, w.MessageID); err != nil {
		return nil, fmt.Errorf("remove the replaced message's blocks: %w", err)
	}
	return held, nil
}

// saveMessageAtomic is SaveMessageAtomic (message_repo_ext.go).
func saveMessageAtomic(ctx context.Context, db orm.Context, w AtomicMessageWrite) (*AtomicMessageResult, error) {
	if w.MessageID == "" {
		return nil, errors.New("message ID is required")
	}
	if w.ChatID == "" {
		return nil, errors.New("chat ID is required")
	}
	if w.ThreadID == "" {
		return nil, errors.New("thread ID is required")
	}
	var result AtomicMessageResult
	err := db.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts), func(txCtx context.Context) error {
		result = AtomicMessageResult{}
		if fence, ok := core.AnswerFenceFrom(txCtx); ok {
			if err := holdAnswerFence(txCtx, db, fence); err != nil {
				return err
			}
		}
		statement, windowChecked := saveMessageAtomicSQL, false
		blocks := w.Blocks
		if w.Replace != nil {
			held, err := clearReplacedMessage(txCtx, db, w)
			if err != nil {
				return err
			}
			statement, windowChecked = replaceMessageAtomicSQL, true
			if w.Rewrite != nil {
				if blocks, err = w.Rewrite(txCtx, held); err != nil {
					return fmt.Errorf("rebuild the replaced message's blocks: %w", err)
				}
			}
		}
		for i := range blocks {
			NormalizeContentBlock(&blocks[i])
		}
		cols := newBlockColumns(blocks)
		written := w
		written.Blocks = blocks
		args := []any{
			w.ThreadID,
			w.ChatID,
			w.MessageID,
			w.ContextWindowID,
			emptyNilPtr(w.NodeID),
			emptyNilPtr(w.NodePath),
			int32(w.Role),
			displayStyleValue(w.DisplayStyle),
			emptyNilPtr(w.Model),
			emptyNilPtr(w.Agent),
			intToInt64Ptr(w.TokenCount),
			w.Cost,
			emptyNilPtr(w.WorkflowID),
			emptyNilPtr(w.RunID),
			emptyNilPtr(w.ActivityID),
			w.CreatedAt,
			cols.ids, cols.positions, cols.blockTypes, cols.contents,
			cols.toolNames, cols.toolInputs, cols.toolCallIDs,
			cols.thoughtSignatures, cols.isErrors,
			cols.versions, cols.activityIDs, cols.workflowRunIDs,
			cols.attemptNumbers, cols.phases,
			emptyNilPtr(w.ProviderAccountID),
			emptyNilPtr(w.SenderThreadID),
			senderKindValue(w.SenderKind),
			emptyNilPtr(w.SenderSubject),
			emptyNilPtr(w.ThinkingLevel),
			emptyNilPtr(w.AuthorUserID),
			emptyNilPtr(validUTF8Ptr(w.AuthorName)),
			w.SentAt,
			w.OwnerVerified,
		}
		write := func(windowChecked bool) error {
			return db.QueryRow(txCtx, statement, append(args, windowChecked)...).Scan(&result.Ordinal, &result.Seq, &result.UpdateSeq)
		}
		err := write(windowChecked)
		if !windowChecked && isMissing(err) {
			newest, checkErr := windowIsNewest(txCtx, db, w)
			if checkErr != nil {
				return checkErr
			}
			if !newest {
				return ErrContextWindowMoved
			}
			err = write(true)
		}
		if err != nil {
			return fmt.Errorf("failed to write message: %w", err)
		}

		data, err := w.ChatUpdateData(result.Ordinal, result.Seq, result.UpdateSeq)
		if err != nil {
			return fmt.Errorf("failed to build chat_update data: %w", err)
		}
		update := &ChatUpdate{
			ID:             fmt.Sprintf("%s-%d", w.ChatID, result.UpdateSeq),
			ChatID:         w.ChatID,
			SequenceNumber: result.UpdateSeq,
			UpdateType:     w.ChatUpdateType,
			EntityID:       w.ChatUpdateEntity,
			Data:           data,
			CreatedAt:      time.Now().UTC(),
		}
		if err := CreateChatUpdate(txCtx, db, update); err != nil {
			return fmt.Errorf("failed to create chat_update: %w", err)
		}
		// saveMessageAtomicSQL advanced the chat's heads watermark with the
		// sequence, so the head (if this type is one) is applied here too.
		if err := ApplyChatUpdateHead(txCtx, db, update); err != nil {
			return err
		}
		// And the run event log, from the write itself: no parse.
		if err := projectSavedMessage(txCtx, db, written, update); err != nil {
			return err
		}
		result.ChatUpdate = core.ChatUpdate{
			ID:             update.ID,
			ChatID:         update.ChatID,
			SequenceNumber: update.SequenceNumber,
			UpdateType:     update.UpdateType,
			EntityID:       update.EntityID,
			Data:           json.RawMessage(data),
			CreatedAt:      update.CreatedAt,
		}
		result.ChatUpdateBytes = data
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// blockColumns is the column-major form of []core.MessageContentBlock that
// unnest() consumes: N blocks become one array per column rather than N
// inserts. An absent text value is "" (see the NULLIF on phase).
type blockColumns struct {
	ids, contents, toolNames, toolInputs, toolCallIDs, thoughtSignatures []string
	activityIDs, workflowRunIDs, phases                                  []string
	positions, versions, attemptNumbers                                  []int64
	blockTypes                                                           []int32
	isErrors                                                             []bool
}

func newBlockColumns(blocks []core.MessageContentBlock) blockColumns {
	n := len(blocks)
	c := blockColumns{
		ids: make([]string, n), contents: make([]string, n), toolNames: make([]string, n),
		toolInputs: make([]string, n), toolCallIDs: make([]string, n), thoughtSignatures: make([]string, n),
		activityIDs: make([]string, n), workflowRunIDs: make([]string, n), phases: make([]string, n),
		positions: make([]int64, n), versions: make([]int64, n), attemptNumbers: make([]int64, n),
		blockTypes: make([]int32, n), isErrors: make([]bool, n),
	}
	for i, b := range blocks {
		c.ids[i] = b.ID
		c.positions[i] = int64(b.Position)
		c.blockTypes[i] = int32(b.BlockType)
		c.contents[i] = deref(b.Content)
		c.toolNames[i] = deref(b.ToolName)
		c.toolInputs[i] = deref(b.ToolInput)
		c.toolCallIDs[i] = deref(b.ToolCallID)
		c.thoughtSignatures[i] = deref(b.ThoughtSignature)
		c.isErrors[i] = b.IsError != nil && *b.IsError
		if b.Version != nil {
			c.versions[i] = int64(*b.Version)
		}
		c.activityIDs[i] = deref(b.ActivityID)
		c.workflowRunIDs[i] = deref(b.WorkflowRunID)
		c.attemptNumbers[i] = int64(b.AttemptNumber)
		c.phases[i] = deref(b.Phase)
	}
	return c
}

// senderKindValue is the sender_kind column value: NULL, or the enum's number.
func senderKindValue(k *reliantv1.AgentMessageKind) *int32 {
	if k == nil {
		return nil
	}
	v := int32(*k)
	return &v
}

// displayStyleValue is the display_style column value: NULL, or the enum's
// number.
func displayStyleValue(d *reliantv1.DisplayStyle) *int32 {
	if d == nil {
		return nil
	}
	v := int32(*d)
	return &v
}

// emptyNilPtr maps nil and "" to SQL NULL, and makes a value valid UTF-8.
func emptyNilPtr(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	return validUTF8Ptr(s)
}
