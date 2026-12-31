// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/store"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/schema"
)

// ============================================================================
// TYPES (strongly typed inputs/outputs)
// ============================================================================

// QuestionCreateInput is the input for the QuestionCreate activity.
type QuestionCreateInput struct {
	ChatID             string `json:"chat_id" reliant:"-"`
	WorkflowID         string `json:"workflow_id" reliant:"-"`
	TemporalWorkflowID string `json:"temporal_workflow_id" reliant:"-"`
	// RunID is the Temporal run that asks, as it was before any reset
	// (stepQuestionID). Empty from workflow code that predates the field.
	RunID string `json:"run_id,omitempty" reliant:"-"`
	// RunStartedAtMs is when that run started, in unix ms: an open question from
	// before it is an earlier run's (abandoned). 0 where RunID is empty.
	RunStartedAtMs int64 `json:"run_started_at_ms,omitempty" reliant:"-"`
	// Position names the asking node's execution within that run
	// (runtime.askPosition). Empty where RunID is, and for an ask_user call.
	Position      string `json:"position,omitempty" reliant:"-"`
	ThreadID      string `json:"thread_id" reliant:"-"`
	StepID        string `json:"step_id" reliant:"-"`
	LoopNodeID    string `json:"loop_node_id,omitempty" reliant:"-"`
	LoopIteration int    `json:"loop_iteration" reliant:"-"`
	// NodePath is the fully-qualified dotted graph position of the
	// ask_question node. Observability only; never persisted (the questions
	// row keys on LoopNodeID, which is loop-scoped identity).
	NodePath   string  `json:"node_path,omitempty" reliant:"-"`
	Metadata   *string `json:"metadata,omitempty" reliant:"-"`
	ToolCallID string  `json:"tool_call_id,omitempty" reliant:"-"`
	// Async records a question asked without waiting (ask_user async:
	// true): nothing in the run waits on it, so it neither marks the chat
	// unread nor records the run as blocked. Its answer is delivered to
	// the thread as a message (research/ASYNC_ASK_USER.md).
	Async bool `json:"async,omitempty" reliant:"-"`
}

// QuestionCreateOutput is the output from the QuestionCreate activity.
type QuestionCreateOutput struct {
	QuestionID      string `json:"question_id"`
	AlreadyResolved bool   `json:"already_resolved"`
	ResponseData    string `json:"response_data"`
}

// QuestionResolveInput is the input for the QuestionResolve activity.
type QuestionResolveInput struct {
	QuestionID   string `json:"question_id" reliant:"-"`
	ResponseData string `json:"response_data" reliant:"-"`
}

// QuestionResolveOutput is the output from the QuestionResolve activity.
type QuestionResolveOutput struct {
	Success bool `json:"success"`
	// AlreadyResolved reports that the question was no longer pending, so it
	// was left as it was: the user's answer, if there was one, is kept and
	// returned in ResponseData rather than overwritten with this resolution.
	AlreadyResolved bool   `json:"already_resolved,omitempty"`
	ResponseData    string `json:"response_data,omitempty"`
}

// ============================================================================
// ACTIVITY: QuestionCreateActivity
// ============================================================================

// QuestionCreateActivity creates a question record in the DB and returns immediately.
// The workflow then waits on a signal channel for resolution — no polling needed.
type QuestionCreateActivity struct {
	repo      QuestionCreateStore
	writer    QuestionWriter
	questions QuestionsByStep
	runEvents runevents.Store
	updates   UserRefetcher
}

// WithUpdates sets what tells the owner's inbox an async question arrived; nil
// announces nothing.
func (a *QuestionCreateActivity) WithUpdates(u UserRefetcher) *QuestionCreateActivity {
	a.updates = u
	return a
}

// NewQuestionCreateActivity creates a new QuestionCreateActivity
func NewQuestionCreateActivity(repo QuestionCreateStore, writer QuestionWriter, questions QuestionsByStep, runEvents runevents.Store) *QuestionCreateActivity {
	return &QuestionCreateActivity{repo: repo, writer: writer, questions: questions, runEvents: runEvents}
}

// Name returns the activity name for registration
func (a *QuestionCreateActivity) Name() string {
	return "QuestionCreate"
}

// DisplayName returns human-readable name for UI
func (a *QuestionCreateActivity) DisplayName() string {
	return "QuestionCreate"
}

// Description returns what the activity does
func (a *QuestionCreateActivity) Description() string {
	return "Create question record for user interaction"
}

// Category returns the activity category for UI grouping
func (a *QuestionCreateActivity) Category() schema.ActivityCategory {
	return schema.CategoryAgentic
}

// Execute creates the question record, or returns the one this request already
// has (find). If that one is resolved, AlreadyResolved=true is returned so the
// workflow can skip signal waiting.
func (a *QuestionCreateActivity) Execute(ctx context.Context, input QuestionCreateInput) (QuestionCreateOutput, error) {
	logger := activity.GetLogger(ctx)

	logger.Debug("[QuestionCreate] Creating question record",
		"chatID", input.ChatID,
		"workflowID", input.WorkflowID,
		"stepID", input.StepID,
		"loopIteration", input.LoopIteration)

	questionID := questionCreateID(ctx, input)
	existing, err := a.find(ctx, questionID, input)
	if err != nil {
		return QuestionCreateOutput{}, err
	}
	if existing != nil {
		logger.Debug("[QuestionCreate] Found existing question",
			"questionID", existing.ID,
			"status", existing.Status)
		return questionCreateOutput(existing), nil
	}

	// Resolve temporal workflow ID: use provided value, fall back to WorkflowID
	temporalWorkflowID := input.TemporalWorkflowID
	if temporalWorkflowID == "" {
		temporalWorkflowID = input.WorkflowID
	}

	// Build the question record
	var loopNodeID *string
	if input.LoopNodeID != "" {
		loopNodeID = &input.LoopNodeID
	}
	loopIteration := input.LoopIteration

	var toolCallID *string
	if input.ToolCallID != "" {
		toolCallID = &input.ToolCallID
	}

	question := &db.Question{
		ID:                 questionID,
		ChatID:             input.ChatID,
		WorkflowID:         input.WorkflowID,
		TemporalWorkflowID: temporalWorkflowID,
		ThreadID:           input.ThreadID,
		StepID:             input.StepID,
		LoopNodeID:         loopNodeID,
		LoopIteration:      &loopIteration,
		Status:             db.QuestionStatusPending,
		Metadata:           input.Metadata,
		ToolCallID:         toolCallID,
		Async:              input.Async,
		CreatedAt:          time.Now().UTC(),
	}

	// Dual-write: create question record + mark chat unread + emit update atomically.
	//
	// READ COMMITTED, for the reason ApprovalCreateActivity.Execute gives: a
	// turn that asks several questions at once runs one of these per question
	// on one chat, and under SERIALIZABLE each commit on the chats row or the
	// update counters aborts the others with 40001. The correctness argument
	// is the same lock-based one (counter row locks, an idempotent unread
	// UPDATE that skips a chat already unread, EmitBlocked's count after its
	// advisory lock on the chat's run events). The idempotency read is
	// outside the transaction, so the level never protected it: the primary
	// key does.
	err = a.repo.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts).WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		if err := a.closeReplaced(txCtx, question, input.RunStartedAtMs); err != nil {
			return err
		}
		if err := a.writer.CreateQuestion(txCtx, question); err != nil {
			return fmt.Errorf("failed to create question: %w", err)
		}

		// Mark chat as unread so UI shows notification badge. An async
		// question waits on no one in the chat: the inbox is its notice.
		if !input.Async {
			// A failed write has aborted this transaction, so it is returned for
			// RunTx to retry the whole question: a serialization failure on the
			// user's update counter is the expected one (reliant #2393).
			if err := a.repo.UpdateChatUnread(txCtx, input.ChatID, true, "question_pending"); err != nil {
				return fmt.Errorf("failed to mark chat unread: %w", err)
			}
		}

		// An async question blocks nothing: the run goes on. It is an item
		// in the user's inbox, which no activity change announces, so the
		// inbox is told to re-read.
		if input.Async {
			if chat, err := chatviews.Of(a.repo).GetChat(txCtx, input.ChatID); err == nil && chat != nil && a.updates != nil {
				if err := a.updates.EmitUserRefetch(txCtx, chat.UserID, db.RefetchInbox, db.RefetchOpts{ChatID: &input.ChatID}); err != nil {
					logger.Warn("[QuestionCreate] Failed to announce an async question to the inbox", "error", err, "chatID", input.ChatID)
				}
			}
			return nil
		}

		// The run is now waiting on a human: a workflow-event "blocked"
		// transition, recorded with the question it is blocked on.
		if _, err := runevents.EmitBlocked(txCtx, a.runEvents, runevents.Blocked{
			ChatID:      input.ChatID,
			WorkflowID:  input.WorkflowID,
			BlockerID:   questionID,
			BlockerKind: "question",
			Prompt:      runevents.QuestionPrompt(input.Metadata),
		}, question.CreatedAt); err != nil {
			return fmt.Errorf("failed to record run event: %w", err)
		}

		return nil
	})
	if err != nil {
		// An attempt that timed out can still commit its question after the
		// lookup above. That one is announced already, and the run waits on it.
		if orm.IsUniqueViolation(err) {
			winner, ferr := a.questions.GetQuestion(ctx, questionID)
			if ferr != nil {
				return QuestionCreateOutput{}, fmt.Errorf("failed to read the question another attempt asked: %w", ferr)
			}
			if winner != nil {
				return questionCreateOutput(winner), nil
			}
		}
		return QuestionCreateOutput{}, err
	}

	logger.Info("[QuestionCreate] Question created successfully",
		"questionID", questionID,
		"chatID", input.ChatID)

	return QuestionCreateOutput{
		QuestionID:      questionID,
		AlreadyResolved: false,
	}, nil
}

// find is the question this very request already has, or nil. An answer counts
// for the run it was given to and no other: the runs of a chat share its
// workflow id, so a step's answered question may be an earlier run's.
//
//   - The question under this request's own id, whatever its status.
//   - An ask_user call's question by its tool call, which a continued run
//     carries with it.
//
// A step's same question that another run left open is not this request's:
// nothing would tie the two together once it is answered, and a retry would ask
// again. closeReplaced closes it instead.
//
// A failed lookup says nothing about whether there is one: it is returned, and
// the activity is retried.
func (a *QuestionCreateActivity) find(ctx context.Context, id string, input QuestionCreateInput) (*db.Question, error) {
	own, err := a.questions.GetQuestion(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("failed to look up the question: %w", err)
	}
	if own != nil {
		return own, nil
	}
	if input.ToolCallID == "" {
		return nil, nil
	}
	asked, err := a.questions.ListQuestionsByWorkflowStepIteration(ctx, input.WorkflowID, input.StepID, input.LoopIteration)
	if err != nil {
		return nil, fmt.Errorf("failed to look up the tool call's question: %w", err)
	}
	for _, q := range asked {
		if containsToolCallID(q.Metadata, input.ToolCallID) {
			return q, nil
		}
	}
	return nil, nil
}

// closeReplaced closes, without an answer, the open question that a step's new
// one replaces: the same question of the same step, which no run waits on any
// more (abandoned). The person would see the question twice, and an answer to
// the old one would reach nobody. One that is answered meanwhile keeps its
// answer.
func (a *QuestionCreateActivity) closeReplaced(ctx context.Context, question *db.Question, runStartedAtMs int64) error {
	if question.ToolCallID != nil {
		return nil
	}
	pending, err := a.questions.ListPendingQuestionsByWorkflowStepIteration(ctx, question.WorkflowID, question.StepID, *question.LoopIteration)
	if err != nil {
		return fmt.Errorf("failed to look up the step's pending question: %w", err)
	}
	for _, q := range pending {
		if q.Async || q.ToolCallID != nil || q.TemporalWorkflowID != question.TemporalWorkflowID || q.ThreadID != question.ThreadID ||
			derefString(q.LoopNodeID) != derefString(question.LoopNodeID) || derefString(q.Metadata) != derefString(question.Metadata) ||
			!abandoned(q, question.ID, runStartedAtMs, activity.GetInfo(ctx)) {
			continue
		}
		err := a.writer.ResolveQuestion(ctx, q.ID, nil)
		if reason, _ := svcerr.ReasonOf(err); err != nil && reason != "question_not_pending" {
			return fmt.Errorf("failed to close the question this one replaces: %w", err)
		}
	}
	return nil
}

// abandoned reports whether no run waits on q, the same open question as the
// one a step is about to ask under id.
//
//   - An earlier run asked it: the runs of one Temporal workflow id follow each
//     other, so that run is over. Not a question of this run, which parallel
//     items ask side by side in rows that differ in nothing but their id; and
//     not one asked since this run started, which may be a later run's when
//     this is a late attempt of a run that is itself over.
//   - Or an earlier attempt of this activity asked it and its result was lost.
//     The previous release's attempts did so under a random id, which does not
//     tell a parallel item's question of the same run apart.
func abandoned(q *db.Question, id string, runStartedAtMs int64, info activity.Info) bool {
	if runStartedAtMs != 0 && !sameRun(q.ID, id) && q.CreatedAt.Before(time.UnixMilli(runStartedAtMs)) {
		return true
	}
	asked, err := uuid.Parse(q.ID)
	return err == nil && asked.Version() == 4 && info.Attempt > 1 && !q.CreatedAt.Before(info.ScheduledTime)
}

// questionCreateID is the id of the question input asks: the same on every
// attempt. An ask_user call is known by its tool call, in whichever run; a
// step's question by the run and the place in it that ask.
func questionCreateID(ctx context.Context, input QuestionCreateInput) string {
	if input.ToolCallID != "" {
		return questionID("tool call", input.WorkflowID, input.StepID, strconv.Itoa(input.LoopIteration), input.ToolCallID)
	}
	return stepQuestionID(ctx, input.RunID, input.Position, input.WorkflowID, input.StepID, input.LoopIteration, derefString(input.Metadata))
}

// stepQuestionID is the id of the question an ask_question node asks at
// position in runID, the run's id from before any reset: a run that is reset
// and replayed finds its own question, and its answer. The text is part of it,
// because the replayed run may have something else to ask there. Workflow code
// that sends neither is known by the running activity.
//
// Its first half names the run (sameRun), its second the place and the text.
func stepQuestionID(ctx context.Context, runID, position, workflowID, stepID string, iteration int, metadata string) string {
	info := activity.GetInfo(ctx)
	if runID == "" {
		runID = info.WorkflowExecution.RunID
	}
	if position == "" {
		position = "activity " + info.ActivityID
	}
	run := uuid.MustParse(questionID("run", workflowID, runID))
	id := uuid.MustParse(questionID("step", workflowID, runID, position, stepID, strconv.Itoa(iteration), metadata))
	copy(id[:8], run[:8])
	return id.String()
}

// sameRun reports whether one run asked the step questions a and b.
func sameRun(a, b string) bool {
	x, errA := uuid.Parse(a)
	y, errB := uuid.Parse(b)
	return errA == nil && errB == nil && [8]byte(x[:8]) == [8]byte(y[:8])
}

func questionID(parts ...string) string {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("question %q", parts))).String()
}

func questionCreateOutput(q *db.Question) QuestionCreateOutput {
	if q.Status != db.QuestionStatusResolved {
		return QuestionCreateOutput{QuestionID: q.ID}
	}
	return QuestionCreateOutput{QuestionID: q.ID, AlreadyResolved: true, ResponseData: derefString(q.ResponseData)}
}

// ============================================================================
// ACTIVITY: QuestionResolveActivity
// ============================================================================

// QuestionResolveActivity resolves a question record in the DB. Used by the workflow
// when it stops waiting on a question without an answer: the signal timer
// expired, or (ask_user) the asking thread was messaged or interrupted.
type QuestionResolveActivity struct {
	repo   QuestionResolveStore
	writer QuestionWriter
}

// NewQuestionResolveActivity creates a new QuestionResolveActivity
func NewQuestionResolveActivity(repo QuestionResolveStore, writer QuestionWriter) *QuestionResolveActivity {
	return &QuestionResolveActivity{repo: repo, writer: writer}
}

// Name returns the activity name for registration
func (a *QuestionResolveActivity) Name() string {
	return "QuestionResolve"
}

// DisplayName returns human-readable name for UI
func (a *QuestionResolveActivity) DisplayName() string {
	return "QuestionResolve"
}

// Description returns what the activity does
func (a *QuestionResolveActivity) Description() string {
	return "Resolve a question record in the database (timeout cleanup)"
}

// Category returns the activity category for UI grouping
func (a *QuestionResolveActivity) Category() schema.ActivityCategory {
	return schema.CategoryAgentic
}

// Execute resolves the question record with the given response data.
func (a *QuestionResolveActivity) Execute(ctx context.Context, input QuestionResolveInput) (QuestionResolveOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("[QuestionResolve] Resolving question",
		"questionID", input.QuestionID)

	var responseData *string
	if input.ResponseData != "" {
		responseData = &input.ResponseData
	}

	// Read the row before resolving: the emit below needs its chat/thread/step
	// scoping, and after ResolveQuestion the lookup would still work but the
	// ordering keeps the emit honest about what was actually closed.
	question, err := a.repo.GetQuestionByID(ctx, input.QuestionID)
	if err != nil {
		logger.Warn("[QuestionResolve] Failed to load question for update emission",
			"questionID", input.QuestionID, "error", err)
	}

	// The workflow resolves a question it stopped waiting on (timeout, or new
	// input for the asking thread). If the user answered it first, keep that
	// answer: overwriting it would erase the one record of what they chose.
	if question != nil && question.Status != db.QuestionStatusPending {
		logger.Info("[QuestionResolve] Question already resolved; keeping its answer",
			"questionID", input.QuestionID)
		out := QuestionResolveOutput{Success: true, AlreadyResolved: true}
		if question.ResponseData != nil {
			out.ResponseData = *question.ResponseData
		}
		return out, nil
	}

	if err := a.writer.ResolveQuestion(ctx, input.QuestionID, responseData); err != nil {
		return QuestionResolveOutput{}, fmt.Errorf("failed to resolve question: %w", err)
	}

	return QuestionResolveOutput{Success: true}, nil
}

// ============================================================================
// HELPERS
// ============================================================================

// containsToolCallID checks if the metadata JSON contains a matching tool_call_id.
func containsToolCallID(metadata *string, toolCallID string) bool {
	if metadata == nil || toolCallID == "" {
		return false
	}
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(*metadata), &m); err != nil {
		return false
	}
	if id, ok := m["tool_call_id"].(string); ok {
		return id == toolCallID
	}
	return false
}
