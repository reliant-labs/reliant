// Copyright (c) 2026 Reliant Labs
//
// The queries of a workflow's memory consolidation step
// (internal/memory: PrepareConsolidation and ApplyConsolidation;
// MEMORY_DESIGN.md §5.4): which of the owner's threads to learn from, what
// they said, the episodes they become, the consolidation watermark, and the
// deterministic maintenance (expiry preview, corroboration, near-duplicate
// flags).
//
// As in memory_repo_ext.go, EVERY exported function here takes a
// memscope.ReadScope (TestMemoryRepoExtTakesAReadScope reads this file too).
// The thread and message queries are not memory rows, so the scope cannot be
// applied as memoryScopePredicate: they demand the owner scope ScopeFor builds
// in Review mode (OwnedOnly) and read only the threads of chats its actor
// owns. internal/memory still asks ScopeFor about each chat before it learns
// from one or writes anything learned in it.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/memory/memscope"
)

// memoryOwnerMessage is a message its chat's owner typed: a user message, not
// written by another person (author_user_id) or another agent
// (sender_thread_id), and not one hidden from the chat (display_style 4,
// DISPLAY_STYLE_HIDDEN: workflow-injected context such as a digest's facts)
// or a voice call's spoken turn (5, DISPLAY_STYLE_TRANSCRIPT: never model
// input, so never learned from). Over messages aliased m.
const memoryOwnerMessage = "m.role = 1 AND m.author_user_id IS NULL AND m.sender_thread_id IS NULL AND COALESCE(m.display_style, 0) NOT IN (4, 5)"

// memoryOwnerScope refuses a scope that is not one owner's (ScopeFor's Review
// mode): the consolidation queries act for exactly one person.
func memoryOwnerScope(scope memscope.ReadScope) error {
	if err := scope.Check(); err != nil {
		return err
	}
	if !scope.OwnedOnly() {
		return svcerr.InvalidArgument("memory consolidation reads for one owner")
	}
	return nil
}

// MemoryLearnableThread is one of the owner's threads the consolidation step
// may learn from, as of a cut.
type MemoryLearnableThread struct {
	ThreadID  string  `bun:"thread_id"`
	ChatID    string  `bun:"chat_id"`
	ProjectID string  `bun:"project_id"`
	OrgID     *string `bun:"org_id"`
	// Origin is chats.origin (reliantv1.ChatOrigin); nil before it was
	// recorded.
	Origin *int32 `bun:"origin"`
	// UserMessages counts the owner's messages in the thread up to the cut.
	UserMessages int `bun:"user_messages"`
	// LastUserAt is the owner's newest message up to the cut.
	LastUserAt time.Time `bun:"last_user_at"`
	// ThroughSeq is the thread's newest messages.seq up to the cut: what an
	// episode written now summarises through.
	ThroughSeq int64     `bun:"through_seq"`
	StartedAt  time.Time `bun:"started_at"`
	EndedAt    time.Time `bun:"ended_at"`
}

// MemoryLearnableFilter selects learnable threads.
type MemoryLearnableFilter struct {
	// Since and Cut bound the owner's activity: a thread qualifies when the
	// owner wrote in it after Since and at or before Cut.
	Since, Cut time.Time
	// MinUserMessages is the least owner messages a thread needs.
	MinUserMessages int
	// ThreadIDs narrows to these threads; nil is every thread.
	ThreadIDs []string
	Limit     int
}

// memoryLearnableQuery is the learnable-thread selection, as a statement
// whose rows are MemoryLearnableThread: the owner's threads with activity in
// (Since, Cut], not excluded from ambient memory (the thread or any ancestor
// latched exclude_ambient_memory or is a branch whose source chat is gone, as
// ResolveThreadAmbientMemoryExclusion reads it), not an app's end-user chat,
// with at least MinUserMessages owner messages, and not already summarised
// through their newest message.
func memoryLearnableQuery(scope memscope.ReadScope, f MemoryLearnableFilter, q *memQ) string {
	actor, cut := q.arg(scope.Actor()), q.arg(f.Cut)
	only := ""
	if f.ThreadIDs != nil {
		only = " AND m.thread_id = ANY(" + q.arr(f.ThreadIDs) + ")"
	}
	return `WITH cand AS (
  SELECT DISTINCT m.thread_id FROM chats c JOIN messages m ON m.chat_id = c.id
  WHERE c.user_id = ` + actor + ` AND ` + memoryOwnerMessage + `
    AND m.created_at > ` + q.arg(f.Since) + ` AND m.created_at <= ` + cut + only + `
), t AS (
  SELECT th.id AS thread_id, th.chat_id, c.project_id, c.org_id, c.origin, th.created_at AS started_at,
    (SELECT count(*) FROM messages m WHERE m.thread_id = th.id AND ` + memoryOwnerMessage + ` AND m.created_at <= ` + cut + `) AS user_messages,
    (SELECT max(m.created_at) FROM messages m WHERE m.thread_id = th.id AND ` + memoryOwnerMessage + ` AND m.created_at <= ` + cut + `) AS last_user_at,
    (SELECT max(m.seq) FROM messages m WHERE m.thread_id = th.id AND m.created_at <= ` + cut + `) AS through_seq,
    (SELECT max(m.created_at) FROM messages m WHERE m.thread_id = th.id AND m.created_at <= ` + cut + `) AS ended_at
  FROM cand JOIN threads th ON th.id = cand.thread_id JOIN chats c ON c.id = th.chat_id
  WHERE c.user_id = ` + actor + ` AND c.end_user_id IS NULL AND c.engine_app_id IS NULL
    AND NOT EXISTS (
      WITH RECURSIVE lineage(id, parent, excluded, depth) AS (
          SELECT t.id, t.parent_thread_id, t.exclude_ambient_memory OR ` + threadSourceGone + `, 0 FROM threads t WHERE t.id = th.id
        UNION ALL
          SELECT t.id, t.parent_thread_id, t.exclude_ambient_memory OR ` + threadSourceGone + `, l.depth + 1
          FROM threads t JOIN lineage l ON t.id = l.parent WHERE l.depth < 64)
      SELECT 1 FROM lineage WHERE excluded)
)
SELECT t.thread_id, t.chat_id, t.project_id, t.org_id, t.origin, t.user_messages, t.last_user_at, t.through_seq,
  t.started_at, t.ended_at
FROM t LEFT JOIN memory_episodes e ON e.chat_id = t.chat_id AND e.thread_id = t.thread_id
WHERE t.user_messages >= ` + q.arg(max(f.MinUserMessages, 1)) + `
  AND (e.summarised_through_seq IS NULL OR e.summarised_through_seq < t.through_seq)`
}

// ListLearnableMemoryThreads returns the owner's learnable threads (see
// memoryLearnableQuery), the most owner messages first.
func ListLearnableMemoryThreads(ctx context.Context, db orm.Context, scope memscope.ReadScope, f MemoryLearnableFilter) ([]*MemoryLearnableThread, error) {
	if err := memoryOwnerScope(scope); err != nil {
		return nil, err
	}
	if scope.Empty() {
		return nil, nil
	}
	q := &memQ{}
	text := memoryLearnableQuery(scope, f, q) + " ORDER BY t.user_messages DESC, t.last_user_at DESC, t.thread_id LIMIT " +
		q.arg(memoryLimit(f.Limit, 40, 500))
	var rows []*MemoryLearnableThread
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list learnable threads: %w", err)
	}
	return rows, nil
}

// OldestUnlearnedMemoryActivity is the earliest LastUserAt among the owner's
// threads still learnable (f.Limit ignored), or nil when none is: the
// consolidation watermark may not pass it, or that thread would never be
// selected again.
func OldestUnlearnedMemoryActivity(ctx context.Context, db orm.Context, scope memscope.ReadScope, f MemoryLearnableFilter) (*time.Time, error) {
	if err := memoryOwnerScope(scope); err != nil {
		return nil, err
	}
	if scope.Empty() {
		return nil, nil
	}
	q := &memQ{}
	text := "SELECT min(u.last_user_at) AS oldest FROM (" + memoryLearnableQuery(scope, f, q) + ") u"
	var row struct {
		Oldest *time.Time `bun:"oldest"`
	}
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &row); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("oldest unlearned thread: %w", err)
	}
	return row.Oldest, nil
}

// MemoryThreadMessage is one message's text.
type MemoryThreadMessage struct {
	ID   string `bun:"id"`
	Seq  int64  `bun:"seq"`
	Text string `bun:"text"`
}

// MemoryThreadText is what a thread said, up to a cut, for the consolidation
// step's model call: the newest compaction summary, the owner's messages
// after it (the newest maxUser, oldest first), and the final assistant reply.
type MemoryThreadText struct {
	Summary        string
	SummarySeq     int64
	UserMessages   []*MemoryThreadMessage
	FinalAssistant string
}

// memoryMessageText is a message's text blocks (CONTENT_BLOCK_TYPE_TEXT = 1),
// in order. Over messages aliased m.
const memoryMessageText = "(SELECT string_agg(b.content, E'\\n' ORDER BY b.position) FROM message_content_blocks b " +
	"WHERE b.message_id = m.id AND b.block_type = 1 AND b.content IS NOT NULL)"

// GetMemoryThreadText reads threadID of chatID up to cut, if the scope's
// owner owns the chat; NotFound otherwise.
func GetMemoryThreadText(ctx context.Context, db orm.Context, scope memscope.ReadScope, chatID, threadID string, cut time.Time, maxUser int) (*MemoryThreadText, error) {
	if err := memoryOwnerScope(scope); err != nil {
		return nil, err
	}
	var owned bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM threads t JOIN chats c ON c.id = t.chat_id
WHERE t.id = $1 AND c.id = $2 AND c.user_id = $3)`, threadID, chatID, scope.Actor()).Scan(&owned); err != nil {
		return nil, fmt.Errorf("thread owner: %w", err)
	}
	if !owned || scope.Empty() {
		return nil, svcerr.NotFound("thread")
	}
	out := &MemoryThreadText{}
	var summary []*MemoryThreadMessage
	if err := db.Bun().NewRaw(`SELECT m.id, m.seq, COALESCE(`+memoryMessageText+`, '') AS text
FROM context_windows w JOIN messages m ON m.id = w.compaction_summary_message_id
WHERE w.thread_id = ?0 AND m.chat_id = ?1 AND m.created_at <= ?2
ORDER BY w.sequence DESC LIMIT 1`, threadID, chatID, cut).Scan(ctx, &summary); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("thread summary: %w", err)
	}
	if len(summary) == 1 {
		out.Summary, out.SummarySeq = summary[0].Text, summary[0].Seq
	}
	var users []*MemoryThreadMessage
	if err := db.Bun().NewRaw(`SELECT m.id, m.seq, `+memoryMessageText+` AS text FROM messages m
WHERE m.thread_id = ?0 AND m.chat_id = ?1 AND `+memoryOwnerMessage+` AND m.created_at <= ?2 AND m.seq > ?3
  AND `+memoryMessageText+` IS NOT NULL
ORDER BY m.seq DESC LIMIT ?4`, threadID, chatID, cut, out.SummarySeq, memoryLimit(maxUser, 40, 200)).Scan(ctx, &users); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("thread user messages: %w", err)
	}
	for i := len(users) - 1; i >= 0; i-- {
		out.UserMessages = append(out.UserMessages, users[i])
	}
	var final []*MemoryThreadMessage
	if err := db.Bun().NewRaw(`SELECT m.id, m.seq, `+memoryMessageText+` AS text FROM messages m
WHERE m.thread_id = ?0 AND m.chat_id = ?1 AND m.role = 2 AND COALESCE(m.display_style, 0) <> 5 AND m.created_at <= ?2 AND `+memoryMessageText+` IS NOT NULL
ORDER BY m.seq DESC LIMIT 1`, threadID, chatID, cut).Scan(ctx, &final); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("thread final reply: %w", err)
	}
	if len(final) == 1 {
		out.FinalAssistant = final[0].Text
	}
	return out, nil
}

// MemoryThreadQuotes reports whether the scope's owner wrote quote, verbatim
// up to case and whitespace, in one of their own messages of threadID (of a
// chat they own) up to cut. It is how the consolidation step checks that a
// preference really is the person's own words before activating it.
func MemoryThreadQuotes(ctx context.Context, db orm.Context, scope memscope.ReadScope, chatID, threadID string, cut time.Time, quote string) (bool, error) {
	if err := memoryOwnerScope(scope); err != nil {
		return false, err
	}
	quote = strings.Join(strings.Fields(strings.ToLower(quote)), " ")
	if quote == "" || scope.Empty() {
		return false, nil
	}
	var found bool
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM messages m JOIN chats c ON c.id = m.chat_id
  JOIN message_content_blocks b ON b.message_id = m.id AND b.block_type = 1
WHERE m.thread_id = $1 AND m.chat_id = $2 AND c.user_id = $3 AND `+memoryOwnerMessage+` AND m.created_at <= $4
  AND strpos(regexp_replace(lower(b.content), '\s+', ' ', 'g'), $5) > 0)`,
		threadID, chatID, scope.Actor(), cut, quote).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("thread quote: %w", err)
	}
	return found, nil
}

// MemoryToolCall is one tool call a thread made: its tool and JSON input.
type MemoryToolCall struct {
	Name  string `bun:"name"`
	Input string `bun:"input"`
}

// MemoryThreadTouches is what a thread and the sub-agent threads it spawned
// did, up to a cut, as an episode's refs are derived from it: the calls of
// the named tools that did not fail (newest first), and the pull request
// URLs its messages and tool results name.
type MemoryThreadTouches struct {
	Calls []*MemoryToolCall
	PRs   []string
}

// memoryPRURL is a GitHub pull request URL, as a POSIX regex.
const memoryPRURL = `https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/pull/[0-9]+`

// memoryThreadTree is the thread ?0 of chat ?1 (owned by ?2) and the threads
// it spawned in that chat, at most 8 deep, as a CTE named tree. Excluded
// threads and their subtrees contribute no references.
const memoryThreadTree = `WITH RECURSIVE tree(id, depth) AS (
    SELECT t.id, 0 FROM threads t JOIN chats c ON c.id = t.chat_id WHERE t.id = ?0 AND c.id = ?1 AND c.user_id = ?2 AND NOT t.exclude_ambient_memory
  UNION ALL
    SELECT x.id, tree.depth + 1 FROM threads x JOIN tree ON x.parent_thread_id = tree.id WHERE x.chat_id = ?1 AND tree.depth < 8 AND NOT x.exclude_ambient_memory)`

// memoryTouchedMessages is how many of a thread's and its sub-agents' newest
// messages ListMemoryThreadTouches reads. An episode keeps 50 refs, the newest
// files first, so what a long thread touched before these is left out. Without
// a bound the consolidation step reads every block of every thread it offers,
// large tool results included, however long the thread ran.
const memoryTouchedMessages = 1000

// memoryRecentMessages is memoryThreadTree and, as a CTE named recent, the
// newest ?4 messages of its threads, without those saved after ?3. The threads
// are all of one chat, whose seq numbers its messages in the order they were
// saved, so idx_messages_thread_seq finds the newest eligible messages, at most
// ?4 of each thread. The cutoff is checked before either limit, so messages
// saved after the cut cannot evict the batch's references. The scalar SELECT
// in the per-thread limit keeps the planner from choosing a bitmap scan and
// sorting the entire history of smaller sub-agent threads to check the cutoff.
// The rows are looked up by messages_chat_seq_key and nothing else (OFFSET 0):
// given the thread too, Postgres can read the whole thread for each row. A
// message's time is taken just before its seq, so two saved at the same moment
// can disagree; what reads recent orders by the time. MATERIALIZED, so the
// bound applies before any block is read.
const memoryRecentMessages = memoryThreadTree + `, recent AS MATERIALIZED (
    SELECT m.id, m.created_at FROM (
      SELECT tree.id AS thread_id, s.seq FROM tree CROSS JOIN LATERAL (
        SELECT x.seq FROM messages x WHERE x.thread_id = tree.id AND x.created_at <= ?3
        ORDER BY x.seq DESC LIMIT (SELECT ?4)) s
      ORDER BY s.seq DESC LIMIT ?4) n
    CROSS JOIN LATERAL (
      SELECT x.id, x.thread_id, x.created_at FROM messages x WHERE x.chat_id = ?1 AND x.seq = n.seq OFFSET 0) m
    WHERE m.thread_id = n.thread_id AND m.created_at <= ?3)`

// ListMemoryThreadTouches reads what threadID of chatID (a chat the scope's
// owner owns) and its sub-agents touched up to cut, in their newest
// memoryTouchedMessages messages: at most maxCalls calls of tools, and at most
// maxPRs pull request URLs. A thread of another person's chat reads as nothing.
func ListMemoryThreadTouches(ctx context.Context, db orm.Context, scope memscope.ReadScope, chatID, threadID string, cut time.Time, tools []string, maxCalls, maxPRs int) (*MemoryThreadTouches, error) {
	if err := memoryOwnerScope(scope); err != nil {
		return nil, err
	}
	out := &MemoryThreadTouches{}
	if scope.Empty() {
		return out, nil
	}
	if len(tools) > 0 && maxCalls > 0 {
		if err := db.Bun().NewRaw(memoryRecentMessages+`
SELECT b.tool_name AS name, b.tool_input AS input
FROM recent m JOIN message_content_blocks b ON b.message_id = m.id
WHERE b.block_type = 2 AND b.tool_name = ANY(?5::text[]) AND b.tool_input IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM message_content_blocks r WHERE r.tool_call_id = b.tool_call_id AND r.block_type = 3 AND r.is_error)
ORDER BY m.created_at DESC, b.position DESC LIMIT ?6`, threadID, chatID, scope.Actor(), cut, memoryTouchedMessages, orm.Arg(tools), maxCalls).
			Scan(ctx, &out.Calls); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("thread tool calls: %w", err)
		}
	}
	if maxPRs > 0 {
		var prs []struct {
			URL string `bun:"url"`
		}
		// Text (1) and tool results (3) that did not fail; the LIKE keeps the
		// regex off every block that cannot match.
		if err := db.Bun().NewRaw(memoryRecentMessages+`
SELECT u.url FROM (
  SELECT DISTINCT ON (x.url) x.url, x.at FROM (
    SELECT mt[1] AS url, m.created_at AS at
    FROM recent m JOIN message_content_blocks b ON b.message_id = m.id
      CROSS JOIN LATERAL regexp_matches(b.content, '`+memoryPRURL+`', 'g') AS mt
    WHERE b.block_type IN (1, 3) AND NOT COALESCE(b.is_error, false)
      AND b.content LIKE '%github.com/%/pull/%') x
  ORDER BY x.url, x.at) u
ORDER BY u.at, u.url LIMIT ?5`, threadID, chatID, scope.Actor(), cut, memoryTouchedMessages, maxPRs).Scan(ctx, &prs); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("thread pull requests: %w", err)
		}
		for _, p := range prs {
			out.PRs = append(out.PRs, p.URL)
		}
	}
	return out, nil
}

// UpsertMemoryEpisode writes the digest of one of the owner's threads, or
// replaces the one already written for it. A thread of a chat the owner does
// not own is NotFound.
func UpsertMemoryEpisode(ctx context.Context, db orm.Context, scope memscope.ReadScope, e *MemoryEpisode) error {
	if err := memoryOwnerScope(scope); err != nil {
		return err
	}
	if scope.Empty() {
		return svcerr.FailedPrecondition("memory is turned off")
	}
	if e.OwnerUserID != scope.Actor() {
		return svcerr.PermissionDenied("an episode is written for its own owner")
	}
	refs := e.Refs
	if len(refs) == 0 {
		refs = []byte("[]")
	}
	openEnds := e.OpenEnds
	if openEnds == nil {
		openEnds = []string{}
	}
	res, err := db.Exec(ctx, `INSERT INTO memory_episodes (id, chat_id, thread_id, namespace, owner_user_id, org_id, project_id,
  title, summary, outcome, refs, started_at, ended_at, summarised_through_seq, goal, open_ends)
SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, $12, $13, $14, $15, $16
WHERE EXISTS (SELECT 1 FROM threads t JOIN chats c ON c.id = t.chat_id WHERE t.id = $3 AND c.id = $2 AND c.user_id = $5)
ON CONFLICT (chat_id, thread_id) DO UPDATE SET namespace = EXCLUDED.namespace, org_id = EXCLUDED.org_id,
  project_id = EXCLUDED.project_id, title = EXCLUDED.title, summary = EXCLUDED.summary, outcome = EXCLUDED.outcome,
  refs = EXCLUDED.refs, started_at = EXCLUDED.started_at, ended_at = EXCLUDED.ended_at,
  summarised_through_seq = EXCLUDED.summarised_through_seq, goal = EXCLUDED.goal, open_ends = EXCLUDED.open_ends,
  updated_at = now()
WHERE memory_episodes.owner_user_id = EXCLUDED.owner_user_id`,
		e.ID, e.ChatID, e.ThreadID, deref(e.Namespace), e.OwnerUserID, e.OrgID, e.ProjectID, e.Title, e.Summary, e.Outcome,
		string(refs), e.StartedAt, e.EndedAt, e.SummarisedThroughSeq, e.Goal, orm.StringArray(openEnds))
	if err != nil {
		return fmt.Errorf("upsert memory episode: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return svcerr.NotFound("thread")
	}
	return nil
}

// GetMemoryConsolidationState reads the owner's consolidation watermark and
// spend; nil when the step never ran for them.
func GetMemoryConsolidationState(ctx context.Context, db orm.Context, scope memscope.ReadScope) (*MemoryConsolidationState, error) {
	if err := memoryOwnerScope(scope); err != nil {
		return nil, err
	}
	var rows []*MemoryConsolidationState
	if err := db.Bun().NewRaw(`SELECT `+columnsOf[MemoryConsolidationState]("s")+` FROM memory_consolidation_state s
WHERE s.owner_user_id = ?0`, scope.Actor()).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("memory consolidation state: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return rows[0], nil
}

// RecordMemoryConsolidation records one run of the owner's consolidation
// step: the watermark (never moved back), when it ran, the model step's cost
// as the run reported it, and its error ("" clears it).
func RecordMemoryConsolidation(ctx context.Context, db orm.Context, scope memscope.ReadScope, watermark time.Time, costUSD *float64, lastError string) error {
	if err := memoryOwnerScope(scope); err != nil {
		return err
	}
	var errText *string
	if lastError != "" {
		errText = &lastError
	}
	if _, err := db.Exec(ctx, `INSERT INTO memory_consolidation_state (owner_user_id, watermark, last_run_at, last_cost_usd, last_error)
VALUES ($1, $2, now(), $3, $4)
ON CONFLICT (owner_user_id) DO UPDATE SET watermark = GREATEST(memory_consolidation_state.watermark, EXCLUDED.watermark),
  last_run_at = now(), last_cost_usd = EXCLUDED.last_cost_usd, last_error = EXCLUDED.last_error`,
		scope.Actor(), watermark, costUSD, errText); err != nil {
		return fmt.Errorf("record memory consolidation: %w", err)
	}
	return nil
}

// CountDueMemoryItems counts the owner's active facts whose expiry has passed:
// what ExpireDueMemoryItems would retire now.
func CountDueMemoryItems(ctx context.Context, db orm.Context, scope memscope.ReadScope) (int, error) {
	if err := memoryOwnerScope(scope); err != nil {
		return 0, err
	}
	q := &memQ{}
	text := `SELECT count(*) AS n FROM memory_items m WHERE m.owner_user_id = ` + q.arg(scope.Actor()) + ` AND m.status = 'active'
  AND m.expires_at IS NOT NULL AND m.expires_at <= now() AND ` + memoryScopePredicate(scope, q)
	var row struct {
		N int `bun:"n"`
	}
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &row); err != nil {
		return 0, fmt.Errorf("count due memory: %w", err)
	}
	return row.N, nil
}

// MemorySourceExists reports whether a source with this id is recorded on a
// fact the scope may read. The consolidation step names each decision's
// source deterministically, so this is how a re-run knows it already applied
// one.
func MemorySourceExists(ctx context.Context, db orm.Context, scope memscope.ReadScope, id string) (bool, error) {
	if err := scope.Check(); err != nil {
		return false, err
	}
	q := &memQ{}
	text := `SELECT EXISTS (SELECT 1 FROM memory_sources s JOIN memory_items m ON m.id = s.memory_id
WHERE s.id = ` + q.arg(id) + ` AND ` + memoryScopePredicate(scope, q) + `) AS found`
	var row struct {
		Found bool `bun:"found"`
	}
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &row); err != nil {
		return false, fmt.Errorf("memory source exists: %w", err)
	}
	return row.Found, nil
}

// ReinforceMemoryItem records src as one more independent source of a live
// fact the scope may read and raises its confidence by delta (at most 0.95);
// an expiring fact that is not a person's own has its expiry renewed to
// renewTo. A source id already recorded changes nothing (reinforced false).
func ReinforceMemoryItem(ctx context.Context, db orm.Context, scope memscope.ReadScope, id string, src *MemorySource, delta float64, renewTo time.Time) (*MemoryItem, bool, error) {
	if src == nil || src.ID == "" {
		return nil, false, svcerr.InvalidArgument("memory: a reinforcement names its source")
	}
	var out *MemoryItem
	var reinforced bool
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if _, err := getMemoryItem(ctx, db, scope, id, true); err != nil {
			return err
		}
		s := *src
		s.MemoryID = id
		res, err := db.Bun().NewInsert().Model(&s).On("CONFLICT (id) DO NOTHING").Exec(ctx)
		if err != nil {
			return fmt.Errorf("insert memory source: %w", err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			reinforced = true
			if _, err := db.Exec(ctx, `UPDATE memory_items SET updated_at = now(),
  confidence = LEAST(0.95, GREATEST(0, confidence + $2)),
  expires_at = CASE WHEN author_kind <> 'user' AND expires_at IS NOT NULL THEN GREATEST(expires_at, $3) ELSE expires_at END
WHERE id = $1`, id, delta, renewTo); err != nil {
				return fmt.Errorf("reinforce memory: %w", err)
			}
		}
		out, err = GetMemoryItemScoped(ctx, db, scope, id)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return out, reinforced, nil
}

// ActivateCorroboratedMemoryItem makes a consolidator's candidate active once
// at least minThreads distinct threads taught it (§5.4's "Activate" rule (a)).
// Org proposals and untrusted facts are never activated here: a person
// approves those.
func ActivateCorroboratedMemoryItem(ctx context.Context, db orm.Context, scope memscope.ReadScope, id string, minThreads int) (bool, error) {
	if _, err := GetMemoryItemScoped(ctx, db, scope, id); err != nil {
		return false, err
	}
	res, err := db.Exec(ctx, `UPDATE memory_items m SET status = 'active', updated_at = now()
WHERE m.id = $1 AND m.status = 'candidate' AND m.author_kind = 'consolidator' AND m.scope <> 'org' AND NOT m.untrusted_source
  AND (SELECT count(DISTINCT s.thread_id) FROM memory_sources s WHERE s.memory_id = m.id AND s.thread_id IS NOT NULL) >= $2`,
		id, max(minThreads, 2))
	if err != nil {
		return false, fmt.Errorf("activate memory: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// memoryLexemes is a fact's distinct English lexemes, over memory_items
// aliased by alias.
func memoryLexemes(alias string) string {
	return "tsvector_to_array(to_tsvector('english'::regconfig, " + alias + ".subject || ' ' || " + alias + ".body))"
}

// memoryJaccard is the share of lexemes two lexeme arrays have in common.
func memoryJaccard(a, b string) string {
	return "(cardinality(ARRAY(SELECT unnest(" + a + ") INTERSECT SELECT unnest(" + b + ")))::float8 / " +
		"GREATEST(cardinality(ARRAY(SELECT unnest(" + a + ") UNION SELECT unnest(" + b + "))), 1))"
}

// FindMemoryNearDuplicate returns the live fact the scope may read that is
// closest to id (same scope, namespace and scope keys, any author) when their
// lexeme overlap is at least minOverlap, else "".
func FindMemoryNearDuplicate(ctx context.Context, db orm.Context, scope memscope.ReadScope, id string, minOverlap float64) (string, error) {
	if _, err := GetMemoryItemScoped(ctx, db, scope, id); err != nil {
		return "", err
	}
	q := &memQ{}
	idArg := q.arg(id)
	text := `SELECT m.id, ` + memoryJaccard(memoryLexemes("x"), memoryLexemes("m")) + ` AS overlap
FROM memory_items x JOIN memory_items m ON m.id <> x.id AND m.scope = x.scope AND m.namespace = x.namespace
  AND COALESCE(m.project_id, '') = COALESCE(x.project_id, '') AND COALESCE(m.repo_key, '') = COALESCE(x.repo_key, '')
  AND COALESCE(m.org_id, '') = COALESCE(x.org_id, '')
WHERE x.id = ` + idArg + ` AND m.status IN ('candidate', 'active') AND ` + memoryLiveAndUnexpired + `
  AND ` + memoryScopePredicate(scope, q) + `
ORDER BY overlap DESC, m.id LIMIT 1`
	var rows []struct {
		ID      string  `bun:"id"`
		Overlap float64 `bun:"overlap"`
	}
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("find memory near duplicate: %w", err)
	}
	if len(rows) == 0 || rows[0].Overlap < minOverlap {
		return "", nil
	}
	return rows[0].ID, nil
}

// SweepMemoryNearDuplicates flags pairs of the owner's active facts (same
// scope, namespace and scope keys) whose lexeme overlap is at least
// minOverlap, at least one of them written since since, and never flagged as
// duplicates before (open or resolved): at most limit new flags, the closest
// first. It returns how many it wrote. No model is involved.
func SweepMemoryNearDuplicates(ctx context.Context, db orm.Context, scope memscope.ReadScope, since time.Time, minOverlap float64, limit int) (int, error) {
	if err := memoryOwnerScope(scope); err != nil {
		return 0, err
	}
	if scope.Empty() || limit <= 0 {
		return 0, nil
	}
	q := &memQ{}
	actor := q.arg(scope.Actor())
	text := `WITH f AS (
  SELECT m.id, m.scope, m.namespace, COALESCE(m.project_id, '') AS p, COALESCE(m.repo_key, '') AS r,
    COALESCE(m.org_id, '') AS o, m.created_at, ` + memoryLexemes("m") + ` AS lx
  FROM memory_items m WHERE m.owner_user_id = ` + actor + ` AND m.status = 'active' AND ` + memoryLiveAndUnexpired + `
    AND ` + memoryScopePredicate(scope, q) + `
), pairs AS (
  SELECT a.id AS a_id, b.id AS b_id, ` + memoryJaccard("a.lx", "b.lx") + ` AS overlap
  FROM f a JOIN f b ON a.id < b.id AND a.scope = b.scope AND a.namespace = b.namespace AND a.p = b.p AND a.r = b.r AND a.o = b.o
  WHERE (a.created_at >= ` + q.arg(since) + ` OR b.created_at >= ` + q.arg(since) + `)
)
INSERT INTO memory_review_flags (id, kind, a_id, b_id, detail, detected_by)
SELECT 'memdup:' || p.a_id || ':' || p.b_id, 'duplicate', p.a_id, p.b_id,
  'near-duplicate wording (' || round((p.overlap * 100)::numeric) || '% shared words)', 'consolidator'
FROM pairs p
WHERE p.overlap >= ` + q.arg(minOverlap) + `
  AND NOT EXISTS (SELECT 1 FROM memory_review_flags x WHERE x.kind = 'duplicate'
    AND LEAST(x.a_id, x.b_id) = p.a_id AND GREATEST(x.a_id, x.b_id) = p.b_id)
ORDER BY p.overlap DESC, p.a_id, p.b_id LIMIT ` + q.arg(limit) + `
ON CONFLICT DO NOTHING`
	res, err := db.Bun().NewRaw(text, q.args...).Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("sweep memory near duplicates: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}
