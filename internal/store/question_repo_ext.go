// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for Question. The generated question_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: questionRepo (a *crud.Repo[Question]) and the
//     package-level GetQuestionByID / ListQuestion / CreateQuestion / UpdateQuestion / DeleteQuestion
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     Question struct (or your own row type).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Example (uncomment and adapt):
//
//	func FindQuestionBy(ctx context.Context, db orm.Context, /* args */) ([]*Question, error) {
//		var rows []*Question
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("chat_id = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveQuestions(ctx context.Context, db orm.Context) ([]*Question, error) {
//		return ListQuestion(ctx, db, orm.WhereEq("chat_id", true))
//	}
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// The questions queries (P5b L1b). A question is a gate a workflow step
// raised; status 1 is pending, 2 resolved (core.QuestionStatus*).

// InsertQuestion stores a new question. questions has no updated_at, so the
// generated Create writes every caller-set column as given.
func InsertQuestion(ctx context.Context, db orm.Context, q *core.Question) error {
	if err := CreateQuestion(ctx, db, questionToRow(q)); err != nil {
		return fmt.Errorf("failed to create question: %w", err)
	}
	return nil
}

// GetQuestion returns the question, or nil with no error when there is none.
func GetQuestion(ctx context.Context, db orm.Context, id string) (*core.Question, error) {
	row, err := GetQuestionByID(ctx, db, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get question: %w", err)
	}
	return questionFromRow(row), nil
}

// ListQuestionsByWorkflowStepIteration returns the questions one step raised
// in one loop iteration of a workflow. A step raises a handful at most, well
// under the generated List's default cap.
func ListQuestionsByWorkflowStepIteration(ctx context.Context, db orm.Context, workflowID, stepID string, iteration int) ([]*core.Question, error) {
	rows, err := ListQuestion(ctx, db,
		orm.WhereEq(QuestionFieldWorkflowID, workflowID),
		orm.WhereEq(QuestionFieldStepID, stepID),
		orm.WhereEq(QuestionFieldLoopIteration, iteration))
	if err != nil {
		return nil, fmt.Errorf("failed to get questions by workflow step iteration: %w", err)
	}
	return questionsFromRows(rows), nil
}

// ListQuestionsByChat returns every question raised in a chat, in creation
// order: the gate history run analysis reconstructs. Read through the
// builder rather than the generated List, which caps a limit-less list at
// its default page.
func ListQuestionsByChat(ctx context.Context, db orm.Context, chatID string) ([]*core.Question, error) {
	if chatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	var rows []*Question
	err := db.Bun().NewSelect().Model(&rows).
		Where("chat_id = ?", chatID).
		OrderExpr("created_at ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list questions by chat: %w", err)
	}
	return questionsFromRows(rows), nil
}

// ListPendingQuestionsByChat returns a chat's pending blocking questions,
// oldest first: the ones a thread is waiting on. An async question (asked
// without waiting) is no gate, so it is not listed; ListAsyncQuestionsByChat
// lists those.
func ListPendingQuestionsByChat(ctx context.Context, db orm.Context, chatID string) ([]*core.Question, error) {
	if chatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	rows, err := ListQuestion(ctx, db,
		orm.WhereEq(QuestionFieldChatID, chatID),
		orm.WhereEq(QuestionFieldStatus, core.QuestionStatusPending),
		orm.WhereEq(QuestionFieldAsync, false),
		orm.WithOrderBy(QuestionFieldCreatedAt, orm.Asc))
	if err != nil {
		return nil, fmt.Errorf("failed to list pending questions by chat: %w", err)
	}
	return questionsFromRows(rows), nil
}

// ListAnswerablePendingQuestionsByChat returns a chat's pending questions that
// can still be answered, oldest first, across every thread. It is the inbox's
// rule (ListInboxPending): a question whose asking run — pending_input_gates
// names it — completed or was cancelled can never be answered, since nothing
// expires the row when its run stops, so it is not listed. A failed or paused
// run resumes into the same wait and keeps its question. An async question is
// not listed: nothing waits on it, so it must not take over the composer.
func ListAnswerablePendingQuestionsByChat(ctx context.Context, db orm.Context, chatID string) ([]*core.Question, error) {
	if chatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	return listAnswerablePendingQuestions(ctx, db, "questions.chat_id = ?", chatID)
}

// ListAnswerablePendingQuestionsByUser is ListAnswerablePendingQuestionsByChat
// across every chat the user owns, oldest first.
func ListAnswerablePendingQuestionsByUser(ctx context.Context, db orm.Context, userID string) ([]*core.Question, error) {
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	return listAnswerablePendingQuestions(ctx, db,
		"questions.chat_id IN (SELECT c.id FROM chats c WHERE c.user_id = ?)", userID)
}

func listAnswerablePendingQuestions(ctx context.Context, db orm.Context, scope string, arg string) ([]*core.Question, error) {
	var rows []*Question
	err := db.Bun().NewSelect().Model(&rows).
		Where(scope, arg).
		Where("questions.status = ?", core.QuestionStatusPending).
		Where("NOT questions.async").
		Where(`NOT EXISTS (
            SELECT 1 FROM pending_input_gates g
            WHERE g.kind = 'question' AND g.id = questions.id
              AND g.run_state = 3 AND g.run_stop_reason IN (1, 4))`).
		OrderExpr("questions.created_at ASC, questions.id ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list answerable pending questions: %w", err)
	}
	return questionsFromRows(rows), nil
}

// PendingQuestionsByThread returns each thread's newest PENDING blocking
// question for a chat, keyed by the question's thread id, which is a workflow
// row's `thread` column, so the result joins straight onto workflow rows.
//
// A newest-pending-per-chat lookup cannot answer "which thread is waiting?":
// in a chat with several spawned threads it hands back the newest question
// from ANY thread, and a caller that reports per thread would stamp one
// thread's gate onto siblings that are genuinely executing. Keying by thread
// here makes that smear impossible at the source. Chat-wide questions are
// ListPendingQuestionsByChat's.
func PendingQuestionsByThread(ctx context.Context, db orm.Context, chatID string) (map[string]*core.Question, error) {
	pending, err := ListPendingQuestionsByChat(ctx, db, chatID)
	if err != nil {
		return nil, err
	}
	byThread := make(map[string]*core.Question, len(pending))
	for _, q := range pending {
		// Oldest first, so a later row is the newer question for its thread.
		byThread[q.ThreadID] = q
	}
	return byThread, nil
}

// ListAsyncQuestionsByChat returns every async question in a chat (asked
// without waiting), pending and resolved alike, oldest first: what the chat
// timeline renders them from. Read through the builder rather than the
// generated List, which caps a limit-less list at its default page.
func ListAsyncQuestionsByChat(ctx context.Context, db orm.Context, chatID string) ([]*core.Question, error) {
	if chatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	var rows []*Question
	err := db.Bun().NewSelect().Model(&rows).
		Where("chat_id = ?", chatID).
		Where("async").
		OrderExpr("created_at ASC, id ASC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list async questions by chat: %w", err)
	}
	return questionsFromRows(rows), nil
}

// ResolveQuestion marks the question answered with responseData at
// resolvedAt. Resolving one that does not exist is a no-op.
func ResolveQuestion(ctx context.Context, db orm.Context, id string, responseData *string, resolvedAt time.Time) error {
	status := int32(core.QuestionStatusResolved)
	result, err := db.Bun().NewUpdate().Model((*Question)(nil)).
		Set("status = ?", status).
		Set("response_data = ?", responseData).
		Set("resolved_at = ?", resolvedAt).
		Where("id = ?", id).
		Where("status = ?", int32(core.QuestionStatusPending)).Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to resolve question: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		exists, err := db.Bun().NewSelect().Model((*Question)(nil)).Where("id = ?", id).Exists(ctx)
		if err != nil {
			return err
		}
		if !exists {
			return nil // Preserve ResolveQuestion's missing-row no-op.
		}
		return svcerr.WithReason(svcerr.FailedPrecondition("question already answered or closed"), "question_not_pending")
	}
	return nil
}

// GetQuestionByOwnerKey returns the question an async ask_question node asked
// under key for ownerID, whatever its status, or nil with no error when there
// is none. The (owner_id, dedupe_key) unique index holds at most one.
func GetQuestionByOwnerKey(ctx context.Context, db orm.Context, ownerID, key string) (*core.Question, error) {
	if ownerID == "" || key == "" {
		return nil, fmt.Errorf("owner ID and key are required")
	}
	var rows []*Question
	err := db.Bun().NewSelect().Model(&rows).
		Where("owner_id = ?", ownerID).
		Where("dedupe_key = ?", key).
		Limit(1).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get question by key: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return questionFromRow(rows[0]), nil
}

// AnswerPendingQuestion records answeredBy's answer on the question if it is
// still pending, and reports whether it was: an answer that lost a race with
// another answer or a withdrawal changes nothing.
func AnswerPendingQuestion(ctx context.Context, db orm.Context, id string, responseData *string, answeredBy string, answeredAt time.Time) (bool, error) {
	var answeredByCol *string
	if answeredBy != "" {
		answeredByCol = &answeredBy
	}
	res, err := db.Bun().NewUpdate().Model((*Question)(nil)).
		Set("status = ?", int32(core.QuestionStatusResolved)).
		Set("response_data = ?", responseData).
		Set("answered_by = ?", answeredByCol).
		Set("resolved_at = ?", answeredAt).
		Where("id = ?", id).
		Where("status = ?", int32(core.QuestionStatusPending)).
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to answer question: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("failed to answer question: %w", err)
	}
	return n > 0, nil
}

// WithdrawPendingAsyncQuestion withdraws the async question id with reason if
// it is still pending — resolved with no answer — and reports whether it
// was: an answer the user sent first is kept, and a blocking question is never
// touched.
func WithdrawPendingAsyncQuestion(ctx context.Context, db orm.Context, id, reason string) (bool, error) {
	var closed []ClosedQuestion
	if err := db.Bun().NewRaw(withdrawAsyncQuestionSQL,
		int32(core.QuestionStatusResolved), reason, id, int32(core.QuestionStatusPending),
	).Scan(ctx, &closed); err != nil {
		return false, fmt.Errorf("failed to withdraw question %s: %w", id, err)
	}
	return len(closed) > 0, nil
}

func questionToRow(q *core.Question) *Question {
	status := int32(q.Status)
	row := &Question{
		ID:                 q.ID,
		ChatID:             q.ChatID,
		WorkflowID:         q.WorkflowID,
		TemporalWorkflowID: q.TemporalWorkflowID,
		ThreadID:           q.ThreadID,
		StepID:             q.StepID,
		LoopNodeID:         q.LoopNodeID,
		Status:             &status,
		Metadata:           q.Metadata,
		ResponseData:       q.ResponseData,
		CreatedAt:          q.CreatedAt,
		ResolvedAt:         q.ResolvedAt,
		ToolCallID:         q.ToolCallID,
		Async:              q.Async,
		WithdrawnReason:    q.WithdrawnReason,
		AnsweredBy:         q.AnsweredBy,
		OwnerID:            q.OwnerID,
		DedupeKey:          q.DedupeKey,
		RecordAnswerOnly:   q.RecordAnswerOnly,
	}
	if q.LoopIteration != nil {
		it := int64(*q.LoopIteration)
		row.LoopIteration = &it
	}
	return row
}

func questionFromRow(row *Question) *core.Question {
	q := &core.Question{
		ID:                 row.ID,
		ChatID:             row.ChatID,
		WorkflowID:         row.WorkflowID,
		TemporalWorkflowID: row.TemporalWorkflowID,
		ThreadID:           row.ThreadID,
		StepID:             row.StepID,
		LoopNodeID:         row.LoopNodeID,
		Metadata:           row.Metadata,
		ResponseData:       row.ResponseData,
		CreatedAt:          row.CreatedAt,
		ResolvedAt:         row.ResolvedAt,
		ToolCallID:         row.ToolCallID,
		Async:              row.Async,
		WithdrawnReason:    row.WithdrawnReason,
		AnsweredBy:         row.AnsweredBy,
		OwnerID:            row.OwnerID,
		DedupeKey:          row.DedupeKey,
		RecordAnswerOnly:   row.RecordAnswerOnly,
	}
	if row.Status != nil {
		q.Status = int(*row.Status)
	}
	if row.LoopIteration != nil {
		it := int(*row.LoopIteration)
		q.LoopIteration = &it
	}
	return q
}

func questionsFromRows(rows []*Question) []*core.Question {
	out := make([]*core.Question, len(rows))
	for i, row := range rows {
		out[i] = questionFromRow(row)
	}
	return out
}

// QuestionExtra carries fields on Question that are NOT columns — computed
// values, transient state, anything derived rather than stored. Question is
// embedded on QuestionExtra (see question_orm.go), so a field added here is a field on
// every Question value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type QuestionExtra struct {
}

// An agent's questions are the ones asked on its own thread or on any
// sub-agent below it, recursively (threads.parent_thread_id): what it is
// responsible for, and never a sibling's business. list_pending_questions
// lists them and withdraw_question retracts one, both through this walk.
//
// The walk follows the thread tree rather than the workflows tree the
// terminal cascade walks: a thread is the agent, while a workflows row is one
// run of it (a resumed sub-agent gets a new row on the same thread), and the
// question rows name their thread. UNION, not UNION ALL, so a malformed cycle
// ends the walk instead of looping; the chat scope keeps it inside the chat.
const threadSubtreeCTE = `
WITH RECURSIVE subtree AS (
    SELECT ?0::text AS id
    UNION
    SELECT t.id FROM threads t JOIN subtree s ON t.parent_thread_id = s.id
    WHERE t.chat_id = ?1
)`

// SubtreeQuestion is a pending question in a thread subtree, with the title
// of the thread that asked it.
type SubtreeQuestion struct {
	ID          string    `bun:"id"`
	ChatID      string    `bun:"chat_id"`
	WorkflowID  string    `bun:"workflow_id"`
	ThreadID    string    `bun:"thread_id"`
	StepID      string    `bun:"step_id"`
	Async       bool      `bun:"async"`
	Metadata    *string   `bun:"metadata"`
	ToolCallID  *string   `bun:"tool_call_id"`
	CreatedAt   time.Time `bun:"created_at"`
	ThreadTitle *string   `bun:"thread_title"`
}

const listPendingQuestionsInThreadSubtreeSQL = threadSubtreeCTE + `
SELECT q.id, q.chat_id, q.workflow_id, q.thread_id, q.step_id, q.async,
       q.metadata, q.tool_call_id, q.created_at, t.title AS thread_title
FROM questions q
LEFT JOIN threads t ON t.id = q.thread_id
WHERE q.chat_id = ?1
  AND q.status = ?2::int
  AND q.thread_id IN (SELECT id FROM subtree)
ORDER BY q.created_at ASC, q.id ASC`

// ListPendingQuestionsInThreadSubtree returns the pending questions — async
// and blocking — asked on threadID or any thread below it in chatID, oldest
// first.
func ListPendingQuestionsInThreadSubtree(ctx context.Context, db orm.Context, chatID, threadID string) ([]SubtreeQuestion, error) {
	var rows []SubtreeQuestion
	if err := db.Bun().NewRaw(listPendingQuestionsInThreadSubtreeSQL,
		threadID, chatID, int32(core.QuestionStatusPending)).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to list pending questions in thread subtree: %w", err)
	}
	return rows, nil
}

// WithdrawOutcome is what WithdrawAsyncQuestion did.
type WithdrawOutcome int

const (
	// Withdrawn: the question was pending and async, and is now resolved
	// with the reason.
	Withdrawn WithdrawOutcome = iota
	// WithdrawNotFound: no pending question by that id in the subtree —
	// none at all, someone else's, or already answered or closed.
	WithdrawNotFound
	// WithdrawBlocking: the question is a blocking one. Its agent is parked
	// on it, and only the user's answer (or that agent ending) closes it.
	WithdrawBlocking
)

const findPendingQuestionInThreadSubtreeSQL = threadSubtreeCTE + `
SELECT q.async
FROM questions q
WHERE q.id = ?2
  AND q.chat_id = ?1
  AND q.status = ?3::int
  AND q.thread_id IN (SELECT id FROM subtree)`

// withdrawAsyncQuestionSQL resolves the question with no answer and the
// reason, guarded by status = pending and async: an answer the user sent
// first is kept, and a blocking question is never touched.
const withdrawAsyncQuestionSQL = `
UPDATE questions AS q
SET status = ?0::int,
    withdrawn_reason = ?1,
    resolved_at = NOW()
WHERE q.id = ?2
  AND q.status = ?3::int
  AND q.async
RETURNING q.id, q.chat_id, q.workflow_id, q.thread_id, q.step_id`

// WithdrawAsyncQuestion withdraws the pending async question questionID if
// it was asked on threadID or below it in chatID. The closed row is returned
// when it was withdrawn.
func WithdrawAsyncQuestion(ctx context.Context, db orm.Context, chatID, threadID, questionID, reason string) (WithdrawOutcome, *ClosedQuestion, error) {
	var async bool
	err := db.Bun().NewRaw(findPendingQuestionInThreadSubtreeSQL,
		threadID, chatID, questionID, int32(core.QuestionStatusPending)).Scan(ctx, &async)
	if errors.Is(err, sql.ErrNoRows) {
		return WithdrawNotFound, nil, nil
	}
	if err != nil {
		return 0, nil, fmt.Errorf("failed to find question %s: %w", questionID, err)
	}
	if !async {
		return WithdrawBlocking, nil, nil
	}

	var closed []ClosedQuestion
	if err := db.Bun().NewRaw(withdrawAsyncQuestionSQL,
		int32(core.QuestionStatusResolved), reason, questionID, int32(core.QuestionStatusPending),
	).Scan(ctx, &closed); err != nil {
		return 0, nil, fmt.Errorf("failed to withdraw question %s: %w", questionID, err)
	}
	if len(closed) == 0 {
		// Answered between the read and the write: the answer stands.
		return WithdrawNotFound, nil, nil
	}
	return Withdrawn, &closed[0], nil
}

// The bulk closes of the questions a finished thread leaves pending; their
// statements are in question_close_ext.go.

// ClosePendingQuestionsForThreads resolves, with responseData, every pending
// question asked on one of threadIDs.
func ClosePendingQuestionsForThreads(ctx context.Context, db orm.Context, threadIDs []string, responseData *string) ([]ClosedQuestion, error) {
	if len(threadIDs) == 0 {
		return nil, nil
	}
	return closeQuestions(ctx, db, closePendingQuestionsForThreadsSQL, responseData, bun.List(threadIDs))
}

// ClosePendingQuestionsInWorkflowSubtree resolves, with responseData, every
// pending question of workflowID's subtree.
func ClosePendingQuestionsInWorkflowSubtree(ctx context.Context, db orm.Context, workflowID string, responseData *string) ([]ClosedQuestion, error) {
	return closeQuestions(ctx, db, closePendingQuestionsInWorkflowSubtreeSQL, responseData, workflowID)
}
