// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for Message: the message reads and writes
// internal/db's deleted Repository used to run (P5b lane L1a). Every function
// takes and returns internal/db/core types; the generated Message row stays
// inside this package (internal/db/SCHEMA.md, "Porting onto the forge ORM").
//
// The building blocks, in the order SCHEMA.md prefers them: the generated
// delegates (CreateMessage, GetMessageByID, ListMessage, CountMessage, …)
// with orm.QueryOption filters; the bun builder off db.Bun() where a
// predicate or a join is composed; and NewRaw for the statements whose value
// is that they are one hand-tuned statement (the transcript windows,
// SaveMessageAtomic). Every function takes no transaction parameter: called
// with a ctx that carries a transaction (Repo.RunTx or orm RunTx), it joins
// it.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reliant-labs/forge/pkg/crud"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// SaveMessageAtomic performs the whole message write: the durable rows in one
// round trip (saveMessageAtomicSQL), then the chat_update ledger row through
// the generated CreateChatUpdate. The ledger insert is a second statement only
// because its payload embeds the ordinal and seq the first one allocates; it
// is a plain INSERT with no reads, so it takes no predicate locks and cannot
// raise a serialization conflict.
//
// It runs in a READ COMMITTED transaction (see saveMessageAtomicSQL for why
// that is safe), or joins the one ctx carries. The block contents of w are
// made valid UTF-8 in place. Publishing the chat_update is the caller's, after
// the commit: a notification from inside would announce a sequence number a
// reader could not yet SELECT.
func SaveMessageAtomic(ctx context.Context, db orm.Context, w AtomicMessageWrite) (*AtomicMessageResult, error) {
	return saveMessageAtomic(ctx, db, w)
}

// InsertMessage writes msg as a new row. The caller allocates ordinal and
// seq; a collision on either is a unique violation the caller's transaction
// retries.
//
// The row carries the ordinal and seq the caller chose, so it first raises
// the thread's ordinal counter and the chat's seq counter to them
// (message_order_counter_repo_ext.go): a counter is never behind a row. Run
// it in the transaction that allocated the numbers, or in one of its own.
func InsertMessage(ctx context.Context, db orm.Context, msg *core.Message) error {
	return withAnswerFence(ctx, db, func(ctx context.Context) error {
		if err := raiseMessageOrder(ctx, db, msg); err != nil {
			return err
		}
		return CreateMessage(ctx, db, messageRow(msg))
	})
}

// raiseMessageOrder raises msg's thread ordinal and chat seq counters to the
// numbers msg carries.
func raiseMessageOrder(ctx context.Context, db orm.Context, msg *core.Message) error {
	if err := raiseCounter(ctx, db, CounterOrdinal, msg.ThreadID, msg.Ordinal); err != nil {
		return err
	}
	return raiseCounter(ctx, db, CounterSeq, msg.ChatID, msg.Seq)
}

// InsertMessageOnce writes msg unless a row already holds its id, and
// reports which happened. ON CONFLICT (id) DO NOTHING is the arbiter between
// two writers of one message (a client-named send repeated, an activity
// retried): exactly one inserts. Only the id conflict is absorbed; any other
// unique violation (messages_chat_seq_key: two different writes racing for
// one seq) still raises, and the caller's transaction retries. The row is
// written exactly as given — created_at and updated_at included.
//
// Like InsertMessage it raises the counters to the row's numbers (before the
// insert: a raise for a row the conflict then absorbed is harmless, the
// numbers were the caller's to spend).
func InsertMessageOnce(ctx context.Context, db orm.Context, msg *core.Message) (bool, error) {
	var inserted bool
	err := withAnswerFence(ctx, db, func(ctx context.Context) error {
		if err := raiseMessageOrder(ctx, db, msg); err != nil {
			return err
		}
		res, err := db.Bun().NewInsert().Model(messageRow(msg)).On("CONFLICT (id) DO NOTHING").Exec(ctx)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		inserted = n > 0
		return err
	})
	return inserted, err
}

// FindMessage reads one message by id, or nil when no row holds it.
func FindMessage(ctx context.Context, db orm.Context, id string) (*core.Message, error) {
	if id == "" {
		return nil, fmt.Errorf("message ID cannot be empty")
	}
	row, err := GetMessageByID(ctx, db, id)
	if err != nil {
		if isMissing(err) {
			return nil, nil
		}
		return nil, err
	}
	return messageFromRow(row), nil
}

// ListMessagesByIDs reads messages by primary key, in one query. An id no
// row holds is simply absent from the result; order is unspecified.
func ListMessagesByIDs(ctx context.Context, db orm.Context, ids []string) ([]*core.Message, error) {
	if len(ids) == 0 {
		return []*core.Message{}, nil
	}
	rows, err := ListMessage(ctx, db, orm.WhereIn(MessageFieldID, ids))
	if err != nil {
		return nil, fmt.Errorf("failed to list messages by id: %w", err)
	}
	return messagesFromRows(rows), nil
}

// FindMessageByActivity reads the message a Temporal activity wrote into a
// chat — the idempotency key of an activity retry — or nil. workflowID
// narrows it to one workflow's activity ("" means any): child workflows of
// one chat reuse activity ids.
func FindMessageByActivity(ctx context.Context, db orm.Context, chatID, workflowID, activityID string) (*core.Message, error) {
	if chatID == "" {
		return nil, fmt.Errorf("chatID cannot be empty")
	}
	if activityID == "" {
		return nil, fmt.Errorf("activityID cannot be empty")
	}
	opts := []orm.QueryOption{
		orm.WhereEq(MessageFieldChatID, chatID),
		orm.WhereEq(MessageFieldActivityID, activityID),
	}
	if workflowID != "" {
		opts = append(opts, orm.WhereEq(MessageFieldWorkflowID, workflowID))
	}
	return firstMessage(ListMessage(ctx, db, append(opts, orm.WithLimit(1))...))
}

// ListMessages reads a chat's messages in seq order, narrowed by opts: one
// context window (ContextWindowID, which wins), one thread at one context
// sequence (Thread + ContextSequence), or every context window of one thread
// (Thread). Offset and Limit page the result; a zero Limit is unbounded.
func ListMessages(ctx context.Context, db orm.Context, chatID string, opts core.MessageListOptions) ([]*core.Message, error) {
	var rows []*Message
	q := db.Bun().NewSelect().Model(&rows)
	switch {
	case opts.ContextWindowID != nil:
		q = q.Where("messages.context_window_id = ?", *opts.ContextWindowID)
	case opts.Thread != nil && opts.ContextSequence != nil:
		q = q.Join("JOIN context_windows AS cw ON cw.id = messages.context_window_id").
			Where("cw.thread_id = ?", *opts.Thread).
			Where("cw.sequence = ?", int64(*opts.ContextSequence))
	default:
		q = q.Where("messages.chat_id = ?", chatID)
		if opts.Thread != nil {
			q = q.Where("messages.context_window_id IN (?)",
				db.Bun().NewSelect().Model((*ContextWindow)(nil)).Column("id").Where("thread_id = ?", *opts.Thread))
		}
	}
	q = q.OrderExpr("messages.seq ASC")
	if opts.Offset > 0 {
		q = q.Offset(int64(opts.Offset))
	}
	if opts.Limit > 0 {
		q = q.Limit(int64(opts.Limit))
	}
	if err := q.Scan(ctx); err != nil {
		return nil, fmt.Errorf("failed to list messages: %w", err)
	}
	return messagesFromRows(rows), nil
}

// transcriptSiblingMessages selects the messages of a chat that belong to
// neither the main thread (read separately, through its context-window chain)
// nor any spawn thread, at or above fromSeq.
//
// Spawn threads are excluded outright. A spawn renders as one tool-call card
// in its parent's transcript, and the card reads its child thread when it is
// expanded (ListMessages with thread_id), so spawn rows in a transcript page
// are never rendered from. They were also most of it: spawn threads out-write
// the main thread by an order of magnitude (636KB of a 2.3MB snapshot on a
// real 55k-message chat). What remains are the threads the transcript renders
// inline (workflow-node and fork threads).
//
// HIDDEN rows are left out too (notTranscriptHidden), so a sibling-only page
// is sized on rows the transcript renders.
func transcriptSiblingMessages(db orm.Context, chatID, mainThreadID string, fromSeq int64, rows *[]*Message) *bun.SelectQuery {
	spawnThreads := db.Bun().NewSelect().Model((*Thread)(nil)).Column("id").
		Where("chat_id = ?", chatID).
		Where("origin = ?", "spawn")
	q := db.Bun().NewSelect().Model(rows).
		Where("chat_id = ?", chatID).
		Where("thread_id <> ?", mainThreadID).
		Where("seq >= ?", fromSeq).
		Where("thread_id NOT IN (?)", spawnThreads)
	notTranscriptHidden(q)
	return q
}

// notTranscriptHidden leaves out the DISPLAY_STYLE_HIDDEN rows: LLM-only
// messages (mailbox envelopes, sub-agent result bodies, run-to-run
// deliveries, system notes, compaction summaries) that reach the model
// through the history load but are never part of the transcript --
// messageproto.Assemble drops them from every display response. A display
// read that sized its page on them returned short pages, and a page of
// nothing but hidden rows came back empty while has_more said there was more.
// display_style is nullable, hence IS DISTINCT FROM.
func notTranscriptHidden(q *bun.SelectQuery) {
	q.Where("? IS DISTINCT FROM ?", bun.Ident(MessageFieldDisplayStyle), int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN))
}

// notTranscriptOnly leaves out the DISPLAY_STYLE_TRANSCRIPT rows: a voice
// call's spoken turns, shown to people and never sent to a model
// (core.Message.TranscriptOnly). A read about what a model saw or said must
// not mistake one for a turn of its conversation.
func notTranscriptOnly(q *bun.SelectQuery) {
	q.Where("? IS DISTINCT FROM ?", bun.Ident(MessageFieldDisplayStyle), int32(reliantv1.DisplayStyle_DISPLAY_STYLE_TRANSCRIPT))
}

// ListRecentTranscriptSiblingMessages is the chat snapshot's sibling-thread
// rows, ascending: the newest limit messages at or above fromSeq that belong
// to neither the main thread nor any spawn thread (see
// transcriptSiblingMessages), bounded so a node-heavy chat cannot balloon the
// payload. Read DESC, against messages_chat_seq_key walked backward, so the
// LIMIT keeps the newest rows.
func ListRecentTranscriptSiblingMessages(ctx context.Context, db orm.Context, chatID, mainThreadID string, fromSeq int64, limit int) ([]*core.Message, error) {
	if chatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	if mainThreadID == "" {
		return nil, fmt.Errorf("main thread ID cannot be empty")
	}
	if limit <= 0 {
		return []*core.Message{}, nil
	}
	var rows []*Message
	err := transcriptSiblingMessages(db, chatID, mainThreadID, fromSeq, &rows).
		OrderExpr("seq DESC").
		Limit(int64(limit)).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list recent transcript sibling messages: %w", err)
	}
	slices.Reverse(rows)
	return messagesFromRows(rows), nil
}

// ListTranscriptSiblingMessagesInRange is the same sibling set as
// ListRecentTranscriptSiblingMessages, for a ListMessages page: every such
// message with seq >= fromSeq and, when toSeq is set, seq < toSeq, ascending.
// A page whose main-thread window bounds the range passes limit 0: capping
// inside that range would lose siblings no later page returns (the next cursor
// is the page's oldest seq). A page with no main-thread window passes a limit,
// and gets the newest limit rows of the range.
func ListTranscriptSiblingMessagesInRange(ctx context.Context, db orm.Context, chatID, mainThreadID string, fromSeq int64, toSeq *int64, limit int) ([]*core.Message, error) {
	var rows []*Message
	q := transcriptSiblingMessages(db, chatID, mainThreadID, fromSeq, &rows)
	if toSeq != nil {
		q = q.Where("seq < ?", *toSeq)
	}
	if limit > 0 {
		q = q.OrderExpr("seq DESC").Limit(int64(limit))
	} else {
		q = q.OrderExpr("seq ASC")
	}
	if err := q.Scan(ctx); err != nil {
		return nil, fmt.Errorf("failed to list transcript sibling messages in range: %w", err)
	}
	if limit > 0 {
		slices.Reverse(rows)
	}
	return messagesFromRows(rows), nil
}

// LatestMessageInThread is the thread's newest message by seq, or nil.
func LatestMessageInThread(ctx context.Context, db orm.Context, threadID string) (*core.Message, error) {
	return firstMessage(ListMessage(ctx, db,
		orm.WhereEq(MessageFieldThreadID, threadID),
		orm.WithOrderBy(MessageFieldSeq, orm.Desc),
		orm.WithLimit(1)))
}

// LatestTurnInThread is the thread's newest TURN — its newest message that
// is not a system note — or nil. Notes the server posts about a run, and the
// hidden "params changed" note a send can write after the user's message,
// are not turns, so they never make an unanswered message look answered.
// Nor is a voice call's spoken turn (TRANSCRIPT): the thread's agent never
// reads one, so one saved after a message does not answer it.
func LatestTurnInThread(ctx context.Context, db orm.Context, threadID string) (*core.Message, error) {
	if threadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}
	return firstMessage(ListMessage(ctx, db,
		orm.WhereEq(MessageFieldThreadID, threadID),
		orm.WhereNotEq(MessageFieldRole, reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM),
		notTranscriptOnly,
		orm.WithOrderBy(MessageFieldSeq, orm.Desc),
		orm.WithLimit(1)))
}

// ListUnansweredTurns lists, oldest first, the user-role messages of threadID
// that no reply has followed: those after its newest assistant or tool
// message. Like LatestTurnInThread it leaves out system notes and a voice
// call's spoken turns, and it is empty exactly when the latest turn is a reply.
// replied says that the thread has a reply at all; without one the first turn
// is what started the thread.
func ListUnansweredTurns(ctx context.Context, db orm.Context, threadID string) (turns []*core.Message, replied bool, err error) {
	if threadID == "" {
		return nil, false, fmt.Errorf("thread ID cannot be empty")
	}
	opts := []orm.QueryOption{
		orm.WhereEq(MessageFieldThreadID, threadID),
		orm.WhereEq(MessageFieldRole, reliantv1.MessageRole_MESSAGE_ROLE_USER),
		notTranscriptOnly,
		orm.WithOrderBy(MessageFieldSeq, orm.Asc),
	}
	reply, err := firstMessage(ListMessage(ctx, db,
		orm.WhereEq(MessageFieldThreadID, threadID),
		orm.WhereIn(MessageFieldRole, []reliantv1.MessageRole{reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT, reliantv1.MessageRole_MESSAGE_ROLE_TOOL}),
		notTranscriptOnly,
		orm.WithOrderBy(MessageFieldSeq, orm.Desc),
		orm.WithLimit(1)))
	if err != nil {
		return nil, false, fmt.Errorf("failed to find the thread's latest reply: %w", err)
	}
	if reply != nil {
		opts = append(opts, orm.WhereGt(MessageFieldSeq, reply.Seq))
	}
	rows, err := ListMessage(ctx, db, opts...)
	if err != nil {
		return nil, false, fmt.Errorf("failed to list the thread's unanswered turns: %w", err)
	}
	return messagesFromRows(rows), reply != nil, nil
}

// FirstAssistantMessageInWindow is the first assistant message (lowest seq)
// of threadID in chatID created in [from, to], or nil: the reply one LLM
// call produced, found from its span's time window. A non-empty runID or
// nodeID also keeps out a message that names another run or node; a message
// that names none still matches. Hidden rows are not left out: the caller
// decides on the message the call produced, not on a later one. TRANSCRIPT
// rows are: no LLM call produced one. Read against
// idx_messages_chat_created_at: the window is bounded (an hour and a minute
// at most), so it is a short range of the chat whatever its thread's length.
func FirstAssistantMessageInWindow(ctx context.Context, db orm.Context, chatID, threadID, runID, nodeID string, from, to time.Time) (*core.Message, error) {
	if chatID == "" || threadID == "" {
		return nil, fmt.Errorf("chat ID and thread ID cannot be empty")
	}
	var rows []*Message
	q := db.Bun().NewSelect().Model(&rows).
		Where("chat_id = ?", chatID).
		Where("thread_id = ?", threadID).
		Where("role = ?", reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT).
		Where("display_style IS DISTINCT FROM ?", int32(reliantv1.DisplayStyle_DISPLAY_STYLE_TRANSCRIPT)).
		Where("created_at >= ?", from).
		Where("created_at <= ?", to)
	if runID != "" {
		q = q.Where("(run_id IS NULL OR run_id = '' OR run_id = ?)", runID)
	}
	if nodeID != "" {
		q = q.Where("(node_id IS NULL OR node_id = '' OR node_id = ?)", nodeID)
	}
	if err := q.OrderExpr("seq ASC").Limit(1).Scan(ctx); err != nil {
		return nil, fmt.Errorf("failed to find the assistant message in a window: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return messageFromRow(rows[0]), nil
}

// ListRecentTurnsBeforeSeq is the newest limit user and assistant messages
// of threadID strictly before beforeSeq that the transcript renders (no
// HIDDEN rows) and the model read (no TRANSCRIPT rows), newest first: the
// conversation that led to one reply. Read
// against idx_messages_thread_seq walked backward.
func ListRecentTurnsBeforeSeq(ctx context.Context, db orm.Context, threadID string, beforeSeq int64, limit int) ([]*core.Message, error) {
	if threadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}
	if limit <= 0 {
		return []*core.Message{}, nil
	}
	rows, err := ListMessage(ctx, db,
		orm.WhereEq(MessageFieldThreadID, threadID),
		orm.WhereLt(MessageFieldSeq, beforeSeq),
		orm.WhereIn(MessageFieldRole, []reliantv1.MessageRole{reliantv1.MessageRole_MESSAGE_ROLE_USER, reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT}),
		notTranscriptHidden,
		notTranscriptOnly,
		orm.WithOrderBy(MessageFieldSeq, orm.Desc),
		orm.WithLimit(limit))
	if err != nil {
		return nil, fmt.Errorf("failed to list the turns before a message: %w", err)
	}
	return messagesFromRows(rows), nil
}

// LatestMessageWithTokens is the newest message carrying token data in the
// thread's context window at contextSequence, at or before maxSeq when it is
// set, or nil. Its token_count is the context size the LLM last reported,
// which is how the thread's token count is read; maxSeq is a fork cursor
// (the fork message's seq), bounding how much of the parent's history a fork
// inherited.
func LatestMessageWithTokens(ctx context.Context, db orm.Context, threadID string, contextSequence int64, maxSeq *int64) (*core.Message, error) {
	row := new(Message)
	q := db.Bun().NewSelect().Model(row).
		Join("JOIN context_windows AS cw ON cw.id = messages.context_window_id").
		Where("cw.thread_id = ?", threadID).
		Where("cw.sequence = ?", contextSequence).
		Where("messages.token_count IS NOT NULL")
	if maxSeq != nil {
		q = q.Where("messages.seq <= ?", *maxSeq)
	}
	err := q.OrderExpr("messages.seq DESC").Limit(1).Scan(ctx)
	if err != nil {
		if isMissing(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get latest message with tokens: %w", err)
	}
	return messageFromRow(row), nil
}

// ListRecentTranscriptMessagesInContextWindowBeforeSeq is the newest limit
// transcript messages of one context window strictly before beforeSeq (0
// means unbounded: the newest page), ascending. Bounded in SQL for the common
// (unforked) case instead of fetching the whole context window.
//
// Transcript means every row but the HIDDEN ones (notTranscriptHidden): the
// limit counts rows the transcript renders, so a page is as full as asked
// for and is never empty while older transcript remains.
func ListRecentTranscriptMessagesInContextWindowBeforeSeq(ctx context.Context, db orm.Context, contextWindowID string, beforeSeq int64, limit int) ([]*core.Message, error) {
	if limit <= 0 {
		return []*core.Message{}, nil
	}
	opts := []orm.QueryOption{orm.WhereEq(MessageFieldContextWindowID, contextWindowID), notTranscriptHidden}
	if beforeSeq != 0 {
		opts = append(opts, orm.WhereLt(MessageFieldSeq, beforeSeq))
	}
	rows, err := ListMessage(ctx, db, append(opts, orm.WithOrderBy(MessageFieldSeq, orm.Desc), orm.WithLimit(limit))...)
	if err != nil {
		return nil, fmt.Errorf("failed to list recent messages in context window before seq: %w", err)
	}
	slices.Reverse(rows)
	return messagesFromRows(rows), nil
}

// CountMessagesOutsideThreadSQL is CountMessagesInChatOutsideThread's
// fallback statement, exported so the index test
// (internal/db/messages_chat_thread_index_test.go) plans exactly what runs.
// It takes the chat id and the thread id.
//
// It is an index-only scan of idx_messages_chat_thread: thread_id is in the
// index, so no heap row is read to test it. Without that index it read every
// one of the chat's rows from the heap (prod: p50 3.9s on long chats, ~95% of
// a slow ListMessages). It is still one index entry per message, which is
// why the counts are read from chat_thread_message_counts first.
const CountMessagesOutsideThreadSQL = `SELECT count(*) FROM messages WHERE chat_id = ? AND thread_id <> ?`

// chatMessageCountsSQL reads a chat's message counts from
// chat_thread_message_counts (migration 20261119173231), which triggers on
// messages move in the transaction of every message write: whether the chat
// is still pending (its rows are then only the change since the triggers were
// installed, not counts), the chat's total, and the count on thread $2. It is
// one row per thread of the chat, not one per message, and one snapshot for
// the pending flag and the rows.
//
// It runs through the raw passthrough with bound $N parameters rather than
// NewRaw, which would format the ids into the text: it runs on every
// ListMessages page and every chat snapshot, and a bound statement is
// prepared once per connection.
const chatMessageCountsSQL = `SELECT EXISTS (SELECT 1 FROM chat_message_counts_pending WHERE chat_id = $1),
       COALESCE(sum(message_count), 0),
       COALESCE(sum(message_count) FILTER (WHERE thread_id = $2), 0)
FROM chat_thread_message_counts
WHERE chat_id = $1`

// initChatMessageCountsSQL turns a pending chat's rows from "the change since
// the triggers were installed" into counts, once. In one statement, so in one
// snapshot, it claims the chat's pending row and adds to each thread's row
// its count(*) less its change. That difference is the thread's count when
// the triggers were installed — a constant: every later write moves count(*)
// and the change alike — so the row ends up the thread's count whatever
// commits concurrently, and the ON CONFLICT add lands on the row as it is
// when it is written. The pending row makes it happen once:
// a second initializer waits on the claim, then finds it gone and adds
// nothing.
//
// It costs one count over the chat's messages, the cost every read paid
// before, once per chat, on its first read after the migration.
const initChatMessageCountsSQL = `WITH claimed AS (
    DELETE FROM chat_message_counts_pending WHERE chat_id = $1 RETURNING chat_id
),
counted AS MATERIALIZED (
    SELECT thread_id, count(*) AS n
    FROM messages
    WHERE chat_id = $1 AND EXISTS (SELECT 1 FROM claimed)
    GROUP BY thread_id
),
changed AS MATERIALIZED (
    SELECT thread_id, message_count AS n
    FROM chat_thread_message_counts
    WHERE chat_id = $1 AND EXISTS (SELECT 1 FROM claimed)
)
INSERT INTO chat_thread_message_counts AS c (chat_id, thread_id, message_count)
SELECT $1::text, thread_id, COALESCE(counted.n, 0) - COALESCE(changed.n, 0)
FROM counted FULL JOIN changed USING (thread_id)
WHERE COALESCE(counted.n, 0) <> COALESCE(changed.n, 0)
ORDER BY thread_id
ON CONFLICT (chat_id, thread_id) DO UPDATE
SET message_count = c.message_count + EXCLUDED.message_count`

// clearZeroChatMessageCountsSQL removes the rows of a chat an initialization
// brought to zero (a missing row is zero; the triggers keep it that way).
const clearZeroChatMessageCountsSQL = `DELETE FROM chat_thread_message_counts WHERE chat_id = $1 AND message_count = 0`

// chatMessageCounts returns the chat's total and the count on threadID from
// chat_thread_message_counts. A chat the migration left pending is
// initialized first (initChatMessageCountsSQL), unless ctx carries a
// transaction: a write and a count over the chat do not belong inside a
// caller's transaction, so that read counts instead, and a later one
// initializes. counted is false when the counts cannot answer — the chat is
// still pending — and the caller then counts the messages, exactly as every
// read did before the counts existed.
//
// A failed initialization is not the read's failure: it is rolled back
// whole, the chat stays pending, and the read counts.
func chatMessageCounts(ctx context.Context, db orm.Context, chatID, threadID string) (total, onThread int, counted bool, err error) {
	read := func() (pending bool, err error) {
		if err := db.QueryRow(ctx, chatMessageCountsSQL, chatID, threadID).Scan(&pending, &total, &onThread); err != nil {
			return false, fmt.Errorf("failed to read chat message counts: %w", err)
		}
		return pending, nil
	}
	pending, err := read()
	if err != nil || !pending {
		return total, onThread, err == nil, err
	}
	if orm.InTx(ctx) {
		return 0, 0, false, nil
	}
	if err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if _, err := db.Exec(ctx, initChatMessageCountsSQL, chatID); err != nil {
			return err
		}
		_, err := db.Exec(ctx, clearZeroChatMessageCountsSQL, chatID)
		return err
	}); err != nil {
		logging.WarnContext(ctx, "Initializing a chat's message counts failed; counting its messages instead", "chat_id", chatID, "error", err)
		return 0, 0, false, nil
	}
	if pending, err = read(); err != nil || pending {
		return 0, 0, false, err
	}
	return total, onThread, true, nil
}

// CountMessagesInChat is how many messages the chat holds — exactly
// `count(*) FROM messages WHERE chat_id = chatID` — read from the maintained
// counts rather than counted.
func CountMessagesInChat(ctx context.Context, db orm.Context, chatID string) (int, error) {
	total, _, counted, err := chatMessageCounts(ctx, db, chatID, "")
	if err != nil {
		return 0, err
	}
	if counted {
		return total, nil
	}
	n, err := CountMessage(ctx, db, orm.WhereEq(MessageFieldChatID, chatID))
	if err != nil {
		return 0, fmt.Errorf("failed to count messages: %w", err)
	}
	return int(n), nil
}

// CountMessagesInThread is how many messages threadID holds, counted.
func CountMessagesInThread(ctx context.Context, db orm.Context, threadID string) (int, error) {
	return countMessages(ctx, db, orm.WhereEq(MessageFieldThreadID, threadID))
}

// HighestMessageSeqInThread is the highest seq of threadID's messages, that of
// exceptID ("" for none) left out, or -1 when there is none.
func HighestMessageSeqInThread(ctx context.Context, db orm.Context, threadID, exceptID string) (int64, error) {
	var seq int64
	if err := db.Bun().NewRaw(`SELECT COALESCE(MAX(seq), -1) FROM messages WHERE thread_id = ? AND id <> ?`, threadID, exceptID).Scan(ctx, &seq); err != nil {
		return 0, fmt.Errorf("failed to read the highest message seq: %w", err)
	}
	return seq, nil
}

// CountMessagesInContextWindow is how many messages one context window holds,
// counted: the window-chain totals add these up without fetching rows.
func CountMessagesInContextWindow(ctx context.Context, db orm.Context, contextWindowID string) (int, error) {
	return countMessages(ctx, db, orm.WhereEq(MessageFieldContextWindowID, contextWindowID))
}

// CountMessagesInContextWindowUpToSeq is how many messages of one context
// window have seq <= maxSeq: the count-only mirror of the fork filter that
// resolves inherited messages.
func CountMessagesInContextWindowUpToSeq(ctx context.Context, db orm.Context, contextWindowID string, maxSeq int64) (int, error) {
	return countMessages(ctx, db, orm.WhereEq(MessageFieldContextWindowID, contextWindowID), orm.WhereLte(MessageFieldSeq, maxSeq))
}

func countMessages(ctx context.Context, db orm.Context, opts ...orm.QueryOption) (int, error) {
	n, err := CountMessage(ctx, db, opts...)
	if err != nil {
		return 0, fmt.Errorf("failed to count messages: %w", err)
	}
	return int(n), nil
}

// CountMessagesInChatOutsideThread is how many messages of the chat sit on
// threads other than threadID — exactly CountMessagesOutsideThreadSQL's
// count: the chat's total less that thread's, from the maintained counts.
// With a thread's own resolved count, it is the chat's total.
func CountMessagesInChatOutsideThread(ctx context.Context, db orm.Context, chatID, threadID string) (int, error) {
	total, onThread, counted, err := chatMessageCounts(ctx, db, chatID, threadID)
	if err != nil {
		return 0, err
	}
	if counted {
		return total - onThread, nil
	}
	var n int
	if err := db.Bun().NewRaw(CountMessagesOutsideThreadSQL, chatID, threadID).Scan(ctx, &n); err != nil {
		return 0, fmt.Errorf("failed to count messages outside thread: %w", err)
	}
	return n, nil
}

// ClaimUserActivation records messageID as userID's activation (their first
// typed message ever) and reports whether this call did. The message must be
// the user's own: user-role, on a chat's main thread (the root workflow's
// thread, chats.workflow_id: a launched chat's root thread is recorded with
// origin node, not main, so origin cannot say which it is), in a chat a person
// started (the prompts automations and agents seed, and the ones workflow
// nodes write on their own threads, are not), with no such message of theirs
// before it. One statement checks that and inserts the user's
// user_activations row, whose key makes the first claim the only one: a
// retried or replayed send, another replica, or a later message all find the
// row and claim nothing, and since the row references no message, deleting
// the user's history cannot reset it.
func ClaimUserActivation(ctx context.Context, db orm.Context, userID, chatID, messageID string) (bool, error) {
	if userID == "" || chatID == "" || messageID == "" {
		return false, fmt.Errorf("user, chat and message IDs are required")
	}
	role := int32(reliantv1.MessageRole_MESSAGE_ROLE_USER)
	auto, agent := int32(core.ChatOriginAutomation), int32(core.ChatOriginAgent)
	var claimed []string
	err := db.Bun().NewRaw(`INSERT INTO user_activations (user_id, message_id, chat_id)
SELECT c.user_id, m.id, m.chat_id
FROM messages m
JOIN chats c ON c.id = m.chat_id AND m.thread_id = c.workflow_id
WHERE m.id = ?0 AND m.chat_id = ?1 AND c.user_id = ?2 AND m.role = ?3
  AND (c.origin IS NULL OR c.origin NOT IN (?4, ?5))
  AND NOT EXISTS (
    SELECT 1 FROM messages m2
    JOIN chats c2 ON c2.id = m2.chat_id AND m2.thread_id = c2.workflow_id
    WHERE c2.user_id = ?2 AND m2.role = ?3 AND m2.id <> m.id AND m2.created_at < m.created_at
      AND (c2.origin IS NULL OR c2.origin NOT IN (?4, ?5)))
ON CONFLICT (user_id) DO NOTHING
RETURNING user_id`, messageID, chatID, userID, role, auto, agent).Scan(ctx, &claimed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("failed to claim the user's activation: %w", err)
	}
	return len(claimed) == 1, nil
}

// UpdateMessageUsage records what a message cost: the context size the LLM
// reported (token_count) and its price. A message that does not exist is
// not an error.
func UpdateMessageUsage(ctx context.Context, db orm.Context, id string, tokenCount *int, cost *float64) error {
	row := &Message{ID: id, TokenCount: intToInt64Ptr(tokenCount), Cost: cost}
	err := UpdateMessageMasked(ctx, db, row, []string{MessageFieldTokenCount, MessageFieldCost}, crud.NoReadBack())
	if errors.Is(err, orm.ErrNoRows) {
		return nil
	}
	return err
}

// RemoveMessage deletes one message; its content blocks go with it (ON
// DELETE CASCADE). A message that does not exist is not an error.
func RemoveMessage(ctx context.Context, db orm.Context, id string) error {
	err := DeleteMessage(ctx, db, id)
	if errors.Is(err, orm.ErrNoRows) {
		return nil
	}
	return err
}

// LastThreadActivityByChat maps every thread of a chat to the timestamp of
// its newest message: messages are the only durable per-thread progress
// evidence the schema has (step executions and checkpoints exist for the
// ROOT run only), so this is how a quiet thread is told from a working one.
func LastThreadActivityByChat(ctx context.Context, db orm.Context, chatID string) (map[string]time.Time, error) {
	var rows []struct {
		ThreadID string    `bun:"thread_id"`
		Last     time.Time `bun:"last"`
	}
	err := db.Bun().NewSelect().Model((*Message)(nil)).
		Column("thread_id").
		ColumnExpr("MAX(created_at) AS last").
		Where("chat_id = ?", chatID).
		Group("thread_id").
		Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("failed to read thread activity: %w", err)
	}
	activity := make(map[string]time.Time, len(rows))
	for _, r := range rows {
		activity[r.ThreadID] = r.Last
	}
	return activity, nil
}

// isMissing reports a read or write that found no row: sql.ErrNoRows from a
// scan or a zero-row write, or the generated Get's svcerr.NotFound.
func isMissing(err error) bool {
	return errors.Is(err, orm.ErrNoRows) || svcerr.IsNotFound(err)
}

// firstMessage maps the first row of a ListMessage result, or nil.
func firstMessage(rows []*Message, err error) (*core.Message, error) {
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return messageFromRow(rows[0]), nil
}

// messageRow is msg as a messages row. Free text is made valid UTF-8 on the
// way in (see validUTF8).
func messageRow(msg *core.Message) *Message {
	return &Message{
		ID:                msg.ID,
		ChatID:            msg.ChatID,
		Ordinal:           msg.Ordinal,
		Seq:               msg.Seq,
		ThreadID:          msg.ThreadID,
		ContextWindowID:   msg.ContextWindowID,
		Role:              msg.Role,
		DisplayStyle:      msg.DisplayStyle,
		Model:             validUTF8Ptr(msg.Model),
		Agent:             validUTF8Ptr(msg.Agent),
		TokenCount:        intToInt64Ptr(msg.TokenCount),
		Cost:              msg.Cost,
		WorkflowID:        validUTF8Ptr(msg.WorkflowID),
		RunID:             validUTF8Ptr(msg.RunID),
		NodeID:            validUTF8Ptr(msg.NodeID),
		NodePath:          validUTF8Ptr(msg.NodePath),
		ActivityID:        validUTF8Ptr(msg.ActivityID),
		ProviderAccountID: msg.ProviderAccountID,
		ThinkingLevel:     validUTF8Ptr(msg.ThinkingLevel),
		SenderThreadID:    msg.SenderThreadID,
		SenderKind:        msg.SenderKind,
		SenderSubject:     msg.SenderSubject,
		AuthorUserID:      msg.AuthorUserID,
		AuthorName:        validUTF8Ptr(msg.AuthorName),
		SentAt:            msg.SentAt,
		OwnerVerified:     msg.OwnerVerified,
		CreatedAt:         msg.CreatedAt,
		UpdatedAt:         msg.UpdatedAt,
	}
}

func messageFromRow(row *Message) *core.Message {
	return &core.Message{
		ID:                row.ID,
		ChatID:            row.ChatID,
		Ordinal:           row.Ordinal,
		Seq:               row.Seq,
		ThreadID:          row.ThreadID,
		ContextWindowID:   row.ContextWindowID,
		Role:              row.Role,
		DisplayStyle:      row.DisplayStyle,
		Model:             row.Model,
		Agent:             row.Agent,
		TokenCount:        int64ToIntPtr(row.TokenCount),
		Cost:              row.Cost,
		WorkflowID:        row.WorkflowID,
		RunID:             row.RunID,
		NodeID:            row.NodeID,
		NodePath:          row.NodePath,
		ActivityID:        row.ActivityID,
		ProviderAccountID: row.ProviderAccountID,
		ThinkingLevel:     row.ThinkingLevel,
		SenderThreadID:    row.SenderThreadID,
		SenderKind:        row.SenderKind,
		SenderSubject:     row.SenderSubject,
		AuthorUserID:      row.AuthorUserID,
		AuthorName:        row.AuthorName,
		SentAt:            row.SentAt,
		OwnerVerified:     row.OwnerVerified,
		CreatedAt:         row.CreatedAt,
		UpdatedAt:         row.UpdatedAt,
	}
}

func messagesFromRows(rows []*Message) []*core.Message {
	out := make([]*core.Message, len(rows))
	for i, row := range rows {
		out[i] = messageFromRow(row)
	}
	return out
}

// validUTF8 protects the database boundary from raw subprocess and provider
// bytes that reached a Go string without being valid text. PostgreSQL text
// rejects malformed UTF-8 and the NUL byte (valid UTF-8, but not storable in a
// text column: "invalid byte sequence for encoding \"UTF8\": 0x00"), so one
// bad byte must not make an entire message write fail — in prod a NUL in a
// tool result exhausted a sub-agent's save_message retries and ended the
// agent (2026-10-19). Both become U+FFFD. Storable text returns unchanged.
func validUTF8(text string) string {
	if storableText(text) {
		return text
	}
	return strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\x00", "\uFFFD")
}

// validUTF8Ptr is validUTF8 through a pointer, keeping a storable value's
// pointer as it is.
func validUTF8Ptr(text *string) *string {
	if text == nil || storableText(*text) {
		return text
	}
	v := validUTF8(*text)
	return &v
}

// StorableText is text as a message save stores it (validUTF8), for comparing
// a message with its saved row.
func StorableText(text string) string { return validUTF8(text) }

// storableText reports whether PostgreSQL text accepts text as it is.
func storableText(text string) bool {
	return utf8.ValidString(text) && strings.IndexByte(text, 0) < 0
}

func intToInt64Ptr(i *int) *int64 {
	if i == nil {
		return nil
	}
	v := int64(*i)
	return &v
}

func int64ToIntPtr(i *int64) *int {
	if i == nil {
		return nil
	}
	v := int(*i)
	return &v
}

// MessageExtra carries fields on Message that are NOT columns — computed
// values, transient state, anything derived rather than stored. Message is
// embedded on MessageExtra (see message_orm.go), so a field added here is a field on
// every Message value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type MessageExtra struct {
}

// LatestHumanTurnAuthor is who took chatID's latest human turn
// (control-plane docs/design/chat-collaboration.md §5.3), and whether anyone
// has. Each kind of turn is placed at the time that keeps a chat member's
// span from ending early:
//
//   - the owner's own message (author_user_id NULL, author_name set) at
//     sent_at, when the owner sent it. A message the owner queued into a
//     running thread is written only when the thread drains it, so its
//     created_at, the delivery, can follow a member's later turn; the send
//     never does. An owner's row with no sent_at (written before the column,
//     or drained by an older worker during a rollout) is no turn: it never
//     ends a member's span;
//   - a chat member's message (author_user_id set) at created_at, when it
//     was delivered: the calls that answer it run from then, so an owner's
//     message sent between a member's send and its delivery does not end the
//     span those calls are in;
//   - a chat member's answer to one of the chat's questions
//     (questions.answered_by set) at resolved_at. A member's answer resumes
//     the owner's run whether or not it saves a message (a bare Continue
//     saves none), and it is committed before the run it resumes is
//     signalled.
//
// So only an owner's message SENT after a member's turn ends the member's
// span. Deliberately, a member's message and an owner's message drained in
// one batch keep the span until the owner's next message: the batch's calls
// answer the member too. On equal times a member's turn wins, so a tie never
// ends a span.
//
// author is the member's id, or "" for the owner's own message; stamped is
// false when the chat has no human turn at all. An owner's answer that saves
// no message (answered_by NULL) is not a turn here: NULL also means a
// question nobody answered as a person, so only the owner's message ends a
// member's span. Model output, tool results, agent and workflow messages
// carry no stamp and are never a turn. One probe each of
// idx_messages_chat_author and idx_messages_chat_owner_turn, whose
// predicates the message branches repeat, and one of the chat's questions
// (idx_questions_chat_id).
func LatestHumanTurnAuthor(ctx context.Context, db orm.Context, chatID string) (author string, stamped bool, err error) {
	author, _, stamped, err = LatestHumanTurn(ctx, db, chatID)
	return author, stamped, err
}

// LatestHumanTurn is LatestHumanTurnAuthor with the time the turn is placed
// at: created_at for a member's message, sent_at for the owner's, resolved_at
// for a member's answer. at is zero when stamped is false.
func LatestHumanTurn(ctx context.Context, db orm.Context, chatID string) (author string, at time.Time, stamped bool, err error) {
	if chatID == "" {
		return "", time.Time{}, false, fmt.Errorf("chat ID cannot be empty")
	}
	var by sql.NullString
	err = db.QueryRow(ctx, `SELECT author_user_id, at FROM (
	(SELECT author_user_id, created_at AS at FROM messages
	 WHERE chat_id = $1 AND author_user_id IS NOT NULL
	 ORDER BY created_at DESC LIMIT 1)
	UNION ALL
	(SELECT author_user_id, sent_at FROM messages
	 WHERE chat_id = $1 AND author_user_id IS NULL AND author_name IS NOT NULL AND sent_at IS NOT NULL
	 ORDER BY sent_at DESC LIMIT 1)
	UNION ALL
	(SELECT answered_by, resolved_at FROM questions
	 WHERE chat_id = $1 AND answered_by IS NOT NULL AND resolved_at IS NOT NULL
	 ORDER BY resolved_at DESC LIMIT 1)
) turns
ORDER BY at DESC, (author_user_id IS NULL) ASC LIMIT 1`, chatID).Scan(&by, &at)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, orm.ErrNoRows) {
		return "", time.Time{}, false, nil
	}
	if err != nil {
		return "", time.Time{}, false, fmt.Errorf("read the chat's latest human turn: %w", err)
	}
	return by.String, at, true, nil
}

// OwnerPromptedLast reports whether chatID's owner, checked by the send path
// (owner_verified), prompted it and nobody else has since: no other prompt
// was delivered (created_at) at or after the owner's latest checked send
// (sent_at). A tie counts as someone else's, and so does a message drained in
// one batch with the owner's.
//
// Another prompt is any user-role message that is not a checked owner's: a
// machine's own credential's, a trigger's, another run's (send_to_run), a
// member's, or one with only the owner's name on it, which releases before
// owner_verified gave a machine's send too. Not counted, because the owner's
// turn led to them: unattributed rows that the chat's workflow wrote
// (activity_id set), that the server added for the model alone or from a
// voice call (display_style HIDDEN and TRANSCRIPT, which no client can ask
// for on a send), or that came from the chat's own agents and waits
// (sender_thread_id set, by any kind but a run's).
//
// A member's answer to a question saves no message, so it is not seen here:
// LatestHumanTurnAuthor has it. One probe of idx_messages_chat_owner_turn and
// a scan of idx_messages_chat_created_at back to that send.
func OwnerPromptedLast(ctx context.Context, db orm.Context, chatID string) (bool, error) {
	if chatID == "" {
		return false, fmt.Errorf("chat ID cannot be empty")
	}
	var last bool
	err := db.QueryRow(ctx, `WITH owner_turn AS (
	SELECT sent_at FROM messages
	WHERE chat_id = $1 AND author_user_id IS NULL AND author_name IS NOT NULL AND sent_at IS NOT NULL
	  AND owner_verified
	ORDER BY sent_at DESC LIMIT 1
)
SELECT EXISTS (SELECT 1 FROM owner_turn) AND NOT EXISTS (
	SELECT 1 FROM messages
	WHERE chat_id = $1 AND created_at >= (SELECT sent_at FROM owner_turn)
	  AND role = $2 AND owner_verified IS NOT TRUE
	  AND NOT (author_user_id IS NULL AND author_name IS NULL AND (
		COALESCE(activity_id, '') <> ''
		OR COALESCE(display_style, 0) IN ($3, $4)
		OR (sender_thread_id IS NOT NULL AND sender_kind IS DISTINCT FROM $5))))`,
		chatID, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER),
		int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN), int32(reliantv1.DisplayStyle_DISPLAY_STYLE_TRANSCRIPT),
		int32(core.AgentMessageKindRunMessage)).Scan(&last)
	if err != nil {
		return false, fmt.Errorf("read whether the chat's owner prompted it last: %w", err)
	}
	return last, nil
}

// PromptedFromOutsideSQL is PromptedFromOutside's query, for its plan test.
// $1 the chat, $2 the user role, $3 the seed message, $4 HIDDEN, $5 the run
// message kind, $6 the resolved question status.
const PromptedFromOutsideSQL = `SELECT EXISTS (
	SELECT 1 FROM messages
	WHERE chat_id = $1 AND author_user_id IS NOT NULL AND role = $2 AND id <> $3
) OR EXISTS (
	SELECT 1 FROM messages
	WHERE chat_id = $1 AND author_user_id IS NULL AND author_name IS NOT NULL AND sent_at IS NOT NULL
	  AND role = $2 AND id <> $3
) OR EXISTS (
	SELECT 1 FROM messages
	WHERE chat_id = $1 AND (activity_id IS NULL OR activity_id = '') AND role = $2 AND id <> $3
	  AND NOT (author_user_id IS NULL AND author_name IS NULL AND (
		COALESCE(display_style, 0) = $4
		OR (sender_thread_id IS NOT NULL AND sender_kind IS DISTINCT FROM $5)))
) OR EXISTS (
	SELECT 1 FROM questions
	WHERE chat_id = $1 AND status = $6 AND withdrawn_reason IS NULL
)`

// PromptedFromOutside reports whether anything outside chatID's run has
// prompted it since it was launched: the half of work.Actor.MayAccept that the
// launch event cannot answer. seedMessageID is the launch's own user message
// (core.TriggerPayloadSeedMessageID), "" when it saved none.
//
// It has when either of these holds:
//   - the chat has a user-role message, other than the seed, that the run did
//     not write for itself. The run's own are unattributed rows of the kinds
//     OwnerPromptedLast passes over too: its workflow's (activity_id set), ones
//     the server added for the model alone (display_style HIDDEN) and its own
//     agents' and waits' (sender_thread_id set, by any kind but a run's).
//     Every other row counts, a voice call's transcript (a person speaking)
//     and any shape not listed here included;
//   - a question of the chat was resolved and not withdrawn. An answer need
//     not save a message, and a person's cannot be told from a close without
//     one.
//
// The attributed rows are one probe each of idx_messages_chat_author and
// idx_messages_chat_owner_turn; the rest are read by (chat_id, activity_id)
// through idx_messages_chat_activity, which skips the workflow's rows, nearly
// all of a long run's; the questions by idx_questions_chat_id.
func PromptedFromOutside(ctx context.Context, db orm.Context, chatID, seedMessageID string) (bool, error) {
	if chatID == "" {
		return false, fmt.Errorf("chat ID cannot be empty")
	}
	var prompted bool
	err := db.QueryRow(ctx, PromptedFromOutsideSQL,
		chatID, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), seedMessageID,
		int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN),
		int32(core.AgentMessageKindRunMessage), core.QuestionStatusResolved).Scan(&prompted)
	if err != nil {
		return false, fmt.Errorf("read whether the chat was prompted from outside its run: %w", err)
	}
	return prompted, nil
}
