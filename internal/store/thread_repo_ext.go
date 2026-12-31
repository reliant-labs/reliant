// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for Thread. The generated thread_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: threadRepo (a *crud.Repo[Thread]) and the
//     package-level GetThreadByID / ListThread / CreateThread / UpdateThread / DeleteThread
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     Thread struct (or your own row type).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Example (uncomment and adapt):
//
//	func FindThreadBy(ctx context.Context, db orm.Context, /* args */) ([]*Thread, error) {
//		var rows []*Thread
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("chat_id = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveThreads(ctx context.Context, db orm.Context) ([]*Thread, error) {
//		return ListThread(ctx, db, orm.WhereEq("chat_id", true))
//	}
package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun/dialect/pgdialect"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// The threads queries (P5b L1b). A by-key miss is reported as a wrapped
// missing(entity): svcerr.NotFound for a handler, and still
// errors.Is(err, sql.ErrNoRows), the answer the original queries gave:
// internal/threads tells a missing thread or context window from a failed read
// with it.

// noRows wraps err under what, classifying a by-key miss (every generated
// miss, and a raw Scan's sql.ErrNoRows) as missing(entity).
func noRows(what, entity string, err error) error {
	return fmt.Errorf("%s: %w", what, classifyMissing(err, entity))
}

// InsertThread stores a new thread and returns it as stored. An unset origin
// is inferred (origin is NOT NULL: a thread with a parent is far more likely a
// spawn than a root), and an unset status is running.
func InsertThread(ctx context.Context, db orm.Context, t *core.Thread) (*core.Thread, error) {
	row := threadToRow(t)
	if err := CreateThread(ctx, db, row); err != nil {
		return nil, fmt.Errorf("failed to create thread: %w", err)
	}
	return threadFromRow(row), nil
}

// GetThread returns the thread; a miss is a wrapped sql.ErrNoRows.
func GetThread(ctx context.Context, db orm.Context, id string) (*core.Thread, error) {
	row, err := GetThreadByID(ctx, db, id)
	if err != nil {
		return nil, noRows("failed to get thread", "thread", err)
	}
	return threadFromRow(row), nil
}

// RequireThreadInChat refuses a thread id that names no thread of chatID. One
// of another chat is the same miss as one that does not exist.
func RequireThreadInChat(ctx context.Context, db orm.Context, chatID, threadID string) error {
	thread, err := GetThread(ctx, db, threadID)
	if err != nil {
		return err
	}
	if thread.ChatID != chatID {
		return noRows("failed to get thread", "thread", sql.ErrNoRows)
	}
	return nil
}

// threadSourceGone reports, over threads aliased t, whether t is a branch whose
// source chat has been deleted: its chat's main thread, forked from a thread
// that no longer exists. A fork that is not its chat's main thread was made
// inside the chat, and its missing parent is a broken lineage instead.
const threadSourceGone = `(t.origin = '` + core.ThreadOriginFork + `' AND t.parent_thread_id IS NOT NULL
 AND NOT EXISTS (SELECT 1 FROM threads p WHERE p.id = t.parent_thread_id)
 AND EXISTS (SELECT 1 FROM chats c WHERE c.id = t.chat_id AND c.workflow_id = t.id))`

// BranchSourceGone reports whether the thread is a branch whose source chat has
// been deleted (threadSourceGone). A thread that does not exist is none.
func BranchSourceGone(ctx context.Context, db orm.Context, threadID string) (bool, error) {
	var gone bool
	if err := db.Bun().NewRaw(`SELECT EXISTS (SELECT 1 FROM threads t WHERE t.id = ?0 AND `+threadSourceGone+`)`, threadID).Scan(ctx, &gone); err != nil {
		return false, fmt.Errorf("read whether thread %s has lost its source: %w", threadID, err)
	}
	return gone, nil
}

// ThreadExcludesAmbientMemory reports whether the thread works without ambient
// memory, by the rule ResolveThreadAmbientMemoryExclusion follows, and writes
// nothing. An error is returned: falling back to false would disclose memories.
func ThreadExcludesAmbientMemory(ctx context.Context, db orm.Context, chatID, threadID string) (bool, error) {
	excluded, _, err := readThreadMemoryExclusion(ctx, db, chatID, threadID)
	return excluded, err
}

// readThreadMemoryExclusion reads the durable monotonic policy along the
// thread's lineage, and whether an exclusion is latched on the thread itself.
// A lineage that ends at a branch whose source chat has been deleted is
// excluded: the policy of the source can no longer be read.
func readThreadMemoryExclusion(ctx context.Context, db orm.Context, chatID, threadID string) (excluded, latched bool, err error) {
	var row struct {
		Excluded        bool `bun:"excluded"`
		CurrentExcluded bool `bun:"current_excluded"`
		Complete        bool `bun:"complete"`
		Count           int  `bun:"count"`
	}
	// A chain is proved only when it reaches a real root, or a branch whose
	// source is gone (threadSourceGone), which excludes. Any other missing
	// parent (there is no parent FK), cycle or depth cutoff must never look like
	// a default-false ancestor. Bound both traversal and cycles explicitly.
	// Cross-chat ancestors are intentional: a conversation fork retains its
	// source thread's policy, while the starting thread stays chat-scoped.
	err = db.Bun().NewRaw(`WITH RECURSIVE lineage AS (
 SELECT t.id, t.parent_thread_id, t.exclude_ambient_memory, `+threadSourceGone+` AS source_gone, ARRAY[t.id] AS visited
 FROM threads t WHERE t.id = ?0 AND t.chat_id = ?1
 UNION ALL
 SELECT t.id, t.parent_thread_id, t.exclude_ambient_memory, `+threadSourceGone+`, l.visited || t.id
 FROM threads t JOIN lineage l ON t.id = l.parent_thread_id
 WHERE cardinality(l.visited) < 256 AND NOT (t.id = ANY(l.visited))
 ) SELECT COALESCE(bool_or(exclude_ambient_memory OR source_gone), false) AS excluded,
 COALESCE(bool_or(id = ?0 AND exclude_ambient_memory), false) AS current_excluded,
 COALESCE(bool_or(parent_thread_id IS NULL OR source_gone), false) AS complete,
 count(*) AS count FROM lineage`, threadID, chatID).Scan(ctx, &row)
	if err != nil {
		return false, false, fmt.Errorf("read thread memory exclusion: %w", err)
	}
	if row.Count == 0 {
		return false, false, fmt.Errorf("read thread memory exclusion: thread not found")
	}
	if !row.Complete {
		return false, false, fmt.Errorf("read thread memory exclusion: incomplete lineage (missing ancestor, cycle or depth limit)")
	}
	return row.Excluded, row.CurrentExcluded, nil
}

// ResolveThreadAmbientMemoryExclusion reads the durable monotonic policy along
// the thread's lineage, then latches an exclusion before any provider request.
// A read/write error is returned: falling back to false would disclose memories.
func ResolveThreadAmbientMemoryExclusion(ctx context.Context, db orm.Context, chatID, threadID string, requested bool) (bool, error) {
	excluded, latched, err := readThreadMemoryExclusion(ctx, db, chatID, threadID)
	if err != nil {
		return false, err
	}
	if latched {
		return true, nil // Already durable; avoid a redundant write each turn.
	}
	if !requested && !excluded {
		return false, nil
	}
	result, err := db.Bun().NewRaw(`UPDATE threads SET exclude_ambient_memory = true WHERE id = ?0 AND chat_id = ?1`, threadID, chatID).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("persist thread memory exclusion: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if count != 1 {
		return false, fmt.Errorf("persist thread memory exclusion: thread not found")
	}
	return true, nil
}

// RecordThreadMemoryRepos adds repos to the thread's set of nested repos whose
// memory its turns carry in full, and returns the whole set, sorted. The set
// only grows: there is deliberately no way to remove a repo from it. It writes
// only when repos holds one the set lacks, so a turn that touched nothing new
// is one read.
func RecordThreadMemoryRepos(ctx context.Context, db orm.Context, chatID, threadID string, repos []string) ([]string, error) {
	if repos == nil {
		repos = []string{}
	}
	var found bool
	var all []string
	err := db.Bun().NewRaw(`WITH cur AS (
 SELECT memory_repos FROM threads WHERE id = ?0 AND chat_id = ?1
), upd AS (
 UPDATE threads SET memory_repos = ARRAY(SELECT DISTINCT r FROM unnest(threads.memory_repos || ?2::text[]) AS r ORDER BY r)
 WHERE id = ?0 AND chat_id = ?1 AND NOT (threads.memory_repos @> ?2::text[])
 RETURNING memory_repos
) SELECT EXISTS (SELECT 1 FROM cur) AS found,
 COALESCE((SELECT memory_repos FROM upd), (SELECT memory_repos FROM cur), '{}'::text[]) AS memory_repos`,
		threadID, chatID, pgdialect.Array(repos)).Scan(ctx, &found, pgdialect.Array(&all))
	if err != nil {
		return nil, fmt.Errorf("record thread memory repos: %w", err)
	}
	if !found {
		return nil, fmt.Errorf("record thread memory repos: thread not found")
	}
	return all, nil
}

// ThreadCacheState is what decides which of Anthropic's prompt caches a
// thread's next request uses.
type ThreadCacheState struct {
	// ExtendedSince is when the thread moved to the 1-hour cache; nil while it
	// is on the 5-minute one.
	ExtendedSince *time.Time `bun:"extended_since"`
	// PreviousStart is when the thread's previous successful chat request to
	// one of the asked providers started. It is nil when none completed since
	// the asked time, and is not read once ExtendedSince is set.
	PreviousStart *time.Time `bun:"previous_start"`
}

// GetThreadCacheState reads the thread's prompt-cache state. The previous
// request comes from the usage ledger, whose created_at is the completion: a
// request that started since `since` also completed since, so the bound loses
// none and keeps the read to that much of the chat on (chat_id, created_at).
func GetThreadCacheState(ctx context.Context, db orm.Context, chatID, threadID string, providers []string, since time.Time) (ThreadCacheState, error) {
	var state ThreadCacheState
	err := db.Bun().NewRaw(`SELECT t.extended_cache_since AS extended_since, (
 SELECT u.created_at - u.latency_ms * interval '1 millisecond' FROM llm_call_usage u
 WHERE t.extended_cache_since IS NULL AND u.chat_id = ?1 AND u.created_at >= ?3
 AND u.thread_id = ?0 AND u.purpose = ?4 AND u.outcome = ?5 AND u.provider = ANY(?2::text[])
 ORDER BY u.created_at DESC LIMIT 1
) AS previous_start FROM threads t WHERE t.id = ?0 AND t.chat_id = ?1`,
		threadID, chatID, pgdialect.Array(providers), since.UTC(), LLMPurposeChat, LLMOutcomeSuccess).Scan(ctx, &state)
	if err != nil {
		return ThreadCacheState{}, noRows("read thread cache state", "thread", err)
	}
	return state, nil
}

// MarkThreadExtendedCache moves the thread to the 1-hour prompt cache. The
// first mark stands: an overlapping or retried call changes nothing.
func MarkThreadExtendedCache(ctx context.Context, db orm.Context, chatID, threadID string, at time.Time) error {
	if _, err := db.Bun().NewRaw(`UPDATE threads SET extended_cache_since = ?2 WHERE id = ?0 AND chat_id = ?1 AND extended_cache_since IS NULL`,
		threadID, chatID, at.UTC()).Exec(ctx); err != nil {
		return fmt.Errorf("mark thread extended cache: %w", err)
	}
	return nil
}

// SetThreadWaitReleaseKey names the execute_tools dispatch of the thread whose
// waiting calls must end now (runtime/wait_release.go). The latest key stands.
func SetThreadWaitReleaseKey(ctx context.Context, db orm.Context, chatID, threadID, key string) error {
	if _, err := db.Bun().NewRaw(`UPDATE threads SET wait_release_key = ?2 WHERE id = ?0 AND chat_id = ?1`,
		threadID, chatID, key).Exec(ctx); err != nil {
		return fmt.Errorf("set thread wait release key: %w", err)
	}
	return nil
}

// GetThreadWaitReleaseKey returns the thread's wait release key, "" when none
// was ever set. A missing thread is a wrapped sql.ErrNoRows.
func GetThreadWaitReleaseKey(ctx context.Context, db orm.Context, chatID, threadID string) (string, error) {
	var key string
	err := db.Bun().NewRaw(`SELECT COALESCE(wait_release_key, '') FROM threads WHERE id = ?0 AND chat_id = ?1`,
		threadID, chatID).Scan(ctx, &key)
	if err != nil {
		return "", noRows("read thread wait release key", "thread", err)
	}
	return key, nil
}

// GetRootThread returns the chat's root thread (the first with no parent); a
// miss is a wrapped sql.ErrNoRows.
func GetRootThread(ctx context.Context, db orm.Context, chatID string) (*core.Thread, error) {
	row := new(Thread)
	err := db.Bun().NewSelect().Model(row).
		Where("chat_id = ?", chatID).
		Where("parent_thread_id IS NULL").
		OrderExpr("created_at ASC").
		Limit(1).
		Scan(ctx)
	if err != nil {
		return nil, noRows("failed to get root thread", "thread", err)
	}
	return threadFromRow(row), nil
}

var getThreadWithParentSQL = `
SELECT ` + columnsOf[Thread]("t") + `, pt.chat_id AS parent_chat_id
FROM threads t
LEFT JOIN threads pt ON t.parent_thread_id = pt.id
WHERE t.id = ?0`

// GetThreadWithParent returns the thread and its parent thread's chat id (nil
// without a parent), for fork chain resolution.
func GetThreadWithParent(ctx context.Context, db orm.Context, id string) (*core.Thread, *string, error) {
	var row struct {
		Thread
		ParentChatID *string `bun:"parent_chat_id"`
	}
	err := db.Bun().NewRaw(getThreadWithParentSQL, id).Scan(ctx, &row)
	if err != nil {
		return nil, nil, noRows("failed to get thread with parent", "thread", err)
	}
	return threadFromRow(&row.Thread), row.ParentChatID, nil
}

// The thread lists below have no natural bound.

// ListThreadsByConversation returns the chat's threads, oldest first.
func ListThreadsByConversation(ctx context.Context, db orm.Context, chatID string) ([]*core.Thread, error) {
	var rows []*Thread
	err := db.Bun().NewSelect().Model(&rows).Where("chat_id = ?", chatID).OrderExpr("created_at ASC").Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list threads: %w", err)
	}
	return threadsFromRows(rows), nil
}

// ListThreadsByIDs returns the threads with the given ids, in no particular
// order; an id that names no thread is simply absent.
func ListThreadsByIDs(ctx context.Context, db orm.Context, ids []string) ([]*core.Thread, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := ListThread(ctx, db, orm.WhereIn(ThreadFieldID, ids))
	if err != nil {
		return nil, fmt.Errorf("failed to list threads by id: %w", err)
	}
	return threadsFromRows(rows), nil
}

// SenderTitlesByThreadIDs maps each sender thread id to the heading a message
// from it is shown under: the thread's own title, or, for a chat's untitled
// main thread (a run messaging another run), the chat's title. A thread with
// neither is absent.
func SenderTitlesByThreadIDs(ctx context.Context, db orm.Context, ids []string) (map[string]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var rows []struct {
		ID    string `bun:"id"`
		Title string `bun:"title"`
	}
	err := db.Bun().NewRaw(`SELECT t.id, COALESCE(NULLIF(t.title, ''),
	        CASE WHEN t.parent_thread_id IS NULL THEN NULLIF(c.title, '') END, '') AS title
	    FROM threads t JOIN chats c ON c.id = t.chat_id
	    WHERE t.id = ANY(?::text[])`, pgdialect.Array(ids)).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("failed to list sender titles: %w", err)
	}
	titles := make(map[string]string, len(rows))
	for _, row := range rows {
		if row.Title != "" {
			titles[row.ID] = row.Title
		}
	}
	return titles, nil
}

// ListChildThreads returns the threads forked directly from parentThreadID,
// oldest first.
func ListChildThreads(ctx context.Context, db orm.Context, parentThreadID string) ([]*core.Thread, error) {
	var rows []*Thread
	err := db.Bun().NewSelect().Model(&rows).Where("parent_thread_id = ?", parentThreadID).OrderExpr("created_at ASC").Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list child threads: %w", err)
	}
	return threadsFromRows(rows), nil
}

// ListThreadsByOrigin returns the chat's threads of one origin (every spawn
// thread, say), oldest first.
func ListThreadsByOrigin(ctx context.Context, db orm.Context, chatID string, origin core.ThreadOrigin) ([]*core.Thread, error) {
	var rows []*Thread
	err := db.Bun().NewSelect().Model(&rows).
		Where("chat_id = ?", chatID).
		Where("origin = ?", origin).
		OrderExpr("created_at ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list threads by origin: %w", err)
	}
	return threadsFromRows(rows), nil
}

// CountThreadsInConversation counts the chat's threads.
func CountThreadsInConversation(ctx context.Context, db orm.Context, chatID string) (int64, error) {
	return CountThread(ctx, db, orm.WhereEq(ThreadFieldChatID, chatID))
}

// updateThread writes the named columns of the thread row and returns the
// stored row (the masked update reads back every column it did not write); a
// miss is a wrapped sql.ErrNoRows.
func updateThread(ctx context.Context, db orm.Context, row *Thread, what string, fields ...string) (*core.Thread, error) {
	if err := UpdateThreadMasked(ctx, db, row, fields); err != nil {
		return nil, noRows(what, "thread", err)
	}
	return threadFromRow(row), nil
}

// UpdateThreadWorkflow points the thread at workflowID ("" clears it).
func UpdateThreadWorkflow(ctx context.Context, db orm.Context, threadID, workflowID string) (*core.Thread, error) {
	row := &Thread{ID: threadID}
	if workflowID != "" {
		row.WorkflowID = &workflowID
	}
	return updateThread(ctx, db, row, "failed to update thread workflow", ThreadFieldWorkflowID)
}

// UpdateThreadStatus records the thread's lifecycle. completedAt is only
// meaningful for a terminal status; a caller moving a thread back to running
// passes nil, which clears it.
func UpdateThreadStatus(ctx context.Context, db orm.Context, threadID string, status core.ThreadStatus, completedAt *time.Time) (*core.Thread, error) {
	row := &Thread{ID: threadID, Status: &status, CompletedAt: completedAt}
	return updateThread(ctx, db, row, "failed to update thread status", ThreadFieldStatus, ThreadFieldCompletedAt)
}

// reviveThreadSQL moves a thread back to running because a new run has
// started on it: the exact inverse of the terminal cascade below.
//
// A chat's MAIN thread is reused for every turn: SendMessage starts a fresh
// Temporal run under the same workflow ID and the same thread ID. The end of
// turn N stamps the thread terminal, and WorkflowStatusActivity's "started"
// arm moves the WORKFLOW row back to running for turn N+1 — but nothing moved
// the THREAD, so from the second turn onward every chat ran with a live
// workflow behind a thread row still reading completed. That is what made
// SendAgentMessage refuse a live agent with "This agent has already finished".
//
// completed_at goes back to NULL with the status: a revived thread that keeps
// the completion time of a turn that already ended reads as finished while it
// is executing. Guarded to terminal statuses (3,4,5, and the retired 7), so it
// is a no-op for a thread already running or paused rather than a write that
// clears a live thread's bookkeeping.
const reviveThreadSQL = `
UPDATE threads
SET status = 2, completed_at = NULL
WHERE id = ?0
  AND status IN (3, 4, 5, 7)`

// ReviveThread moves a terminal thread back to running and reports the rows
// it moved, so the caller can log a real revival without a second read.
func ReviveThread(ctx context.Context, db orm.Context, threadID string) (int64, error) {
	res, err := db.Bun().NewRaw(reviveThreadSQL, threadID).Exec(ctx)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// cascadeTerminalStatusToThreadSubtreeSQL is the thread half of the terminal
// cascade, the counterpart of the workflow cascade (CascadeTerminalStatusTo
// Descendants). threads.status is otherwise written only by
// ThreadStatusActivity on the live path, so an abnormal exit (terminate, reap,
// a status write that races past the thread's own "completed" call) left the
// thread running forever, with completed_at NULL — 288 such threads measured
// on the live DB (dev-docs/incidents/2026-08-12-spawn-history-cap.md). It is
// not cosmetic: ListThreadsWithOrphanedAgentMessages only matches threads
// already terminal, so a thread stuck at running hides its own orphaned
// mailbox from that sweep.
//
// Every caller pairs the workflow's own status write with the descendant
// cascade; this mirrors that pair in one statement. The subtree starts AT the
// workflow (its own thread closes too) and walks parent_id recursively.
// status IN (2, 6) is the workflow cascade's fail-closed guard: an
// already-terminal thread is left alone.
const cascadeTerminalStatusToThreadSubtreeSQL = `
WITH RECURSIVE subtree AS (
    SELECT ?0::text AS id
    UNION ALL
    SELECT c.id FROM workflows c JOIN subtree s ON c.parent_id = s.id
)
UPDATE threads AS t
SET status = ?1::int,
    completed_at = NOW()
FROM subtree
WHERE t.workflow_id = subtree.id
  AND t.status IN (2, 6)`

// CascadeTerminalStatusToThreadSubtree closes every live thread owned by
// workflowID or any of its descendants at status.
func CascadeTerminalStatusToThreadSubtree(ctx context.Context, db orm.Context, workflowID string, status core.ThreadStatus) error {
	_, err := db.Bun().NewRaw(cascadeTerminalStatusToThreadSubtreeSQL, workflowID, status).Exec(ctx)
	return err
}

// NoteUnreadTranscript records that threadID holds a voice-call line at seq
// its agent has not been given (threads.unread_transcript_seq keeps the
// oldest). Called in the transaction that writes the line, after it took the
// line's numbers, so it holds the counters TakeUnreadTranscript locks.
func NoteUnreadTranscript(ctx context.Context, db orm.Context, threadID string, seq int64) error {
	// The row is written even when the marker would not move: a writer whose
	// snapshot predates a take still sees the old marker, and only this write
	// makes it conflict and retry. Skipped, its line would never be given.
	_, err := db.Bun().NewRaw(`UPDATE threads SET unread_transcript_seq = LEAST(unread_transcript_seq, ?1) WHERE id = ?0`, threadID, seq).Exec(ctx)
	if err != nil {
		return fmt.Errorf("note unread transcript: %w", err)
	}
	return nil
}

// TakeUnreadTranscript hands over the voice-call lines of chatID's thread
// that its agent has not been given, the newest limit of them, and marks
// every one given; nil when there are none. Called in the transaction that
// writes them into the agent's history, so a rollback leaves them unread.
//
// It takes the thread's message counters first, in the order every message
// write takes them (AllocateMessageOrder): a line being written commits
// before the read and is included, or waits and is noted for the next take.
// The context window's counter comes before them, as in a compaction: the save
// that follows in this transaction needs it too (saveMessageCountersSQL).
func TakeUnreadTranscript(ctx context.Context, db orm.Context, chatID, threadID string, limit int) (*core.UnreadTranscript, error) {
	// The common answer, on the thread's own row and with no lock: no call
	// was ever made, or everything said was given.
	var unread bool
	if err := db.Bun().NewRaw(`SELECT EXISTS (SELECT 1 FROM threads WHERE id = ?0 AND chat_id = ?1 AND unread_transcript_seq IS NOT NULL)`,
		threadID, chatID).Scan(ctx, &unread); err != nil {
		return nil, fmt.Errorf("read unread transcript: %w", err)
	}
	if !unread {
		return nil, nil
	}
	if _, err := db.Bun().NewRaw(`SELECT 1 FROM message_order_counters
WHERE (counter_kind IN (?0, ?1) AND scope_id = ?2) OR (counter_kind = ?3 AND scope_id = ?4)
ORDER BY counter_kind FOR UPDATE`, CounterContextWindow, CounterOrdinal, threadID, CounterSeq, chatID).Exec(ctx); err != nil {
		return nil, fmt.Errorf("lock message counters: %w", err)
	}
	var from []int64
	if err := db.Bun().NewRaw(`WITH taken AS (
    SELECT id, unread_transcript_seq AS seq FROM threads
    WHERE id = ?0 AND chat_id = ?1 AND unread_transcript_seq IS NOT NULL FOR UPDATE
)
UPDATE threads t SET unread_transcript_seq = NULL FROM taken WHERE t.id = taken.id RETURNING taken.seq`,
		threadID, chatID).Scan(ctx, &from); err != nil {
		return nil, fmt.Errorf("take unread transcript: %w", err)
	}
	if len(from) == 0 {
		return nil, nil // Another writer took them while this one waited.
	}
	var rows []struct {
		Role  int32  `bun:"role"`
		Text  string `bun:"text"`
		Total int    `bun:"total"`
	}
	if err := db.Bun().NewRaw(`SELECT m.role, COALESCE(string_agg(b.content, ' ' ORDER BY b.position), '') AS text, m.total
FROM (
    SELECT id, role, seq, count(*) OVER () AS total FROM messages
    WHERE thread_id = ?0 AND seq >= ?1 AND display_style = ?2
    ORDER BY seq DESC LIMIT ?3
) m LEFT JOIN message_content_blocks b ON b.message_id = m.id AND b.block_type = ?4
GROUP BY m.id, m.role, m.seq, m.total ORDER BY m.seq`,
		threadID, from[0], int32(reliantv1.DisplayStyle_DISPLAY_STYLE_TRANSCRIPT), limit,
		int32(reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT)).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("read unread transcript lines: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	out := &core.UnreadTranscript{Earlier: rows[0].Total - len(rows)}
	for _, row := range rows {
		out.Lines = append(out.Lines, core.TranscriptLine{
			Person: reliantv1.MessageRole(row.Role) == reliantv1.MessageRole_MESSAGE_ROLE_USER, Text: row.Text,
		})
	}
	return out, nil
}

// reapOrphanedThreadsSQL enforces the invariant the cascade asserts from the
// other direction: a thread whose WORKFLOW is terminal is not running. The
// thread-status mirror of ReapOrphanedWorkflowDescendants: the cascade runs
// only when the write path that ended a workflow remembers to call it, and a
// forgotten one strands the thread forever, because nothing else revisits a
// threads row.
//
// Fails CLOSED: a thread whose workflow is still LIVE — active, or stopped
// only because it is paused — is never touched, because inventing a terminal
// status for live work is unrecoverable (it would mark an in-flight agent's
// mailbox resolvable and its conversation finished), while a thread that
// stays stranded a little longer is not.
//
// The same holds one level up: a thread is never reaped while any ANCESTOR
// of its workflow is live. A sub-agent whose own spawn row completed can still
// be given a turn by its live parent run — a message to the agent revives its
// thread (ReviveThread) and the root drives the turn, without reviving the
// spawn's row. Reaping then marked a thread finished mid-turn and paged as a
// missed cascade (prod 179b8343, 2026-11-23: chat 21c602e2, thread f1149bae
// reaped one and five seconds after each message to it, its root run still
// running). Nothing is stranded by waiting: the live ancestor's own end
// cascades its whole subtree (cascadeTerminalStatusToThreadSubtreeSQL), and
// a root that ends without cascading leaves the thread for this reap.
//
// The thread inherits the workflow's stop REASON in the thread vocabulary,
// the SQL twin of core.ThreadStatusForStopReason: a repaired cancel must not
// read as a repaired success. It returns each thread it moved and the
// workflow that owns it: a reap is evidence that some write path ended a
// workflow without cascading, and the reconciler needs the ids to ask
// Temporal and to log something actionable.
const reapOrphanedThreadsSQL = `
UPDATE threads AS t
SET status = CASE w.stop_reason
        WHEN 1 THEN 3  -- COMPLETED -> thread completed
        WHEN 2 THEN 4  -- FAILED    -> thread failed
        WHEN 4 THEN 5  -- CANCELLED -> thread cancelled
    END,
    completed_at = NOW()
FROM workflows w
WHERE t.workflow_id = w.id
  AND w.state = 3 AND w.stop_reason IN (1, 2, 4)
  AND t.status IN (2, 6)
  AND NOT EXISTS (
      WITH RECURSIVE ancestors AS (
          SELECT p.id, p.parent_id, p.state, p.stop_reason
          FROM workflows p WHERE p.id = w.parent_id
          UNION
          SELECT p.id, p.parent_id, p.state, p.stop_reason
          FROM workflows p JOIN ancestors a ON p.id = a.parent_id
      )
      SELECT 1 FROM ancestors
      WHERE ancestors.state = 2 OR (ancestors.state = 3 AND ancestors.stop_reason = 3)
  )
RETURNING t.id AS thread_id, t.chat_id, w.id AS workflow_id, t.status`

// ReapOrphanedThreads ends running/paused threads whose workflow is already
// terminal, at the workflow's own status, returning the rows repaired.
func ReapOrphanedThreads(ctx context.Context, db orm.Context) ([]core.ReapedThread, error) {
	var rows []struct {
		ThreadID   string            `bun:"thread_id"`
		ChatID     string            `bun:"chat_id"`
		WorkflowID string            `bun:"workflow_id"`
		Status     core.ThreadStatus `bun:"status"`
	}
	if err := db.Bun().NewRaw(reapOrphanedThreadsSQL).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	reaped := make([]core.ReapedThread, len(rows))
	for i, row := range rows {
		reaped[i] = core.ReapedThread{ThreadID: row.ThreadID, ChatID: row.ChatID, WorkflowID: row.WorkflowID, Status: row.Status}
	}
	return reaped, nil
}

// threadToRow maps a core.Thread onto the row InsertThread writes.
func threadToRow(t *core.Thread) *Thread {
	origin := t.Origin
	if origin == "" {
		origin = core.ThreadOriginNode
		if t.ParentThreadID == nil {
			origin = core.ThreadOriginMain
		}
	}
	status := t.Status
	if status == 0 {
		status = core.ThreadStatusRunning
	}
	return &Thread{
		ID:                   t.ID,
		ChatID:               t.ChatID,
		ParentThreadID:       t.ParentThreadID,
		WorkflowID:           t.WorkflowID,
		CreatedAt:            t.CreatedAt,
		Title:                t.Title,
		Origin:               origin,
		OriginNodeID:         t.OriginNodeID,
		Status:               &status,
		CompletedAt:          t.CompletedAt,
		ForkAtMessageID:      t.ForkAtMessageID,
		WorktreeID:           t.WorktreeID,
		ExcludeAmbientMemory: t.ExcludeAmbientMemory,
		MemoryRepos:          []string{},
	}
}

func threadFromRow(row *Thread) *core.Thread {
	t := &core.Thread{
		ID:                   row.ID,
		ChatID:               row.ChatID,
		ParentThreadID:       row.ParentThreadID,
		ForkAtMessageID:      row.ForkAtMessageID,
		WorkflowID:           row.WorkflowID,
		Title:                row.Title,
		CreatedAt:            row.CreatedAt,
		Origin:               row.Origin,
		OriginNodeID:         row.OriginNodeID,
		CompletedAt:          row.CompletedAt,
		WorktreeID:           row.WorktreeID,
		ExcludeAmbientMemory: row.ExcludeAmbientMemory,
	}
	if row.Status != nil {
		t.Status = *row.Status
	}
	return t
}

func threadsFromRows(rows []*Thread) []*core.Thread {
	out := make([]*core.Thread, len(rows))
	for i, row := range rows {
		out[i] = threadFromRow(row)
	}
	return out
}

// ThreadExtra carries fields on Thread that are NOT columns — computed
// values, transient state, anything derived rather than stored. Thread is
// embedded on ThreadExtra (see thread_orm.go), so a field added here is a field on
// every Thread value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type ThreadExtra struct {
}
