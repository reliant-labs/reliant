// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/store"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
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
	ThreadID           string `json:"thread_id" reliant:"-"`
	StepID             string `json:"step_id" reliant:"-"`
	LoopNodeID         string `json:"loop_node_id,omitempty" reliant:"-"`
	LoopIteration      int    `json:"loop_iteration" reliant:"-"`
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
	// Answer is the same answer, set only when there was one. A wait that
	// reached its time limit goes on with it; histories recorded before it
	// have the two fields above and went on without.
	Answer *string `json:"answer,omitempty"`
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

// Execute creates the question record. If a question already exists for this
// workflow+step+iteration (idempotency), it returns the existing one. If the
// existing question is already resolved, AlreadyResolved=true is returned so
// the workflow can skip signal waiting.
func (a *QuestionCreateActivity) Execute(ctx context.Context, input QuestionCreateInput) (QuestionCreateOutput, error) {
	logger := activity.GetLogger(ctx)

	logger.Debug("[QuestionCreate] Creating question record",
		"chatID", input.ChatID,
		"workflowID", input.WorkflowID,
		"stepID", input.StepID,
		"loopIteration", input.LoopIteration)

	// IDEMPOTENCY: Check if we already created a question for this workflow+step+iteration.
	existingQuestions, err := a.questions.ListQuestionsByWorkflowStepIteration(ctx, input.WorkflowID, input.StepID, input.LoopIteration)
	if err == nil && len(existingQuestions) > 0 {
		// If tool_call_id is set, find the matching question
		var match *db.Question
		if input.ToolCallID != "" {
			for _, q := range existingQuestions {
				if containsToolCallID(q.Metadata, input.ToolCallID) {
					match = q
					break
				}
			}
		} else {
			match = existingQuestions[0]
		}

		if match != nil {
			logger.Debug("[QuestionCreate] Found existing question",
				"questionID", match.ID,
				"status", match.Status)

			if match.Status == db.QuestionStatusResolved {
				responseData := ""
				if match.ResponseData != nil {
					responseData = *match.ResponseData
				}
				if err := a.writer.EnsureReply(ctx, match); err != nil {
					return QuestionCreateOutput{}, err
				}
				return QuestionCreateOutput{
					QuestionID:      match.ID,
					AlreadyResolved: true,
					ResponseData:    responseData,
				}, nil
			}

			// Still pending — return question ID so workflow waits on signal
			return QuestionCreateOutput{
				QuestionID:      match.ID,
				AlreadyResolved: false,
			}, nil
		}
	}

	// Generate question ID and create record
	questionID := uuid.New().String()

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
	// advisory lock on the chat's run events). The idempotency read was
	// already outside the transaction, so the level
	// never protected it.
	err = a.repo.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts).WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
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

// ============================================================================
// ACTIVITY: QuestionResolveActivity
// ============================================================================

// QuestionResolveActivity resolves a question record in the DB. Used by the workflow
// when it stops waiting on a question without an answer: the signal timer
// expired, or (ask_user) the asking thread was messaged or interrupted. An
// answer saved first is kept and handed back, with its message in the thread. A
// failure is always tried again (cardCloseError): until one attempt succeeds
// nobody knows whether there is an answer.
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
		return QuestionResolveOutput{}, cardNotClosed(ctx, input.QuestionID, fmt.Errorf("failed to read question: %w", err))
	}

	// The workflow resolves a question it stopped waiting on (timeout, or new
	// input for the asking thread). If the user answered it first, keep that
	// answer: overwriting it would erase the one record of what they chose.
	if question != nil && question.Status != db.QuestionStatusPending {
		logger.Info("[QuestionResolve] Question already resolved; keeping its answer",
			"questionID", input.QuestionID)
		if err := a.writer.EnsureReply(ctx, question); err != nil {
			return QuestionResolveOutput{}, cardNotClosed(ctx, input.QuestionID, err)
		}
		out := QuestionResolveOutput{Success: true, AlreadyResolved: true}
		if question.ResponseData != nil {
			out.ResponseData = *question.ResponseData
			out.Answer = question.ResponseData
		}
		return out, nil
	}

	if err := a.writer.ResolveQuestion(ctx, input.QuestionID, responseData); err != nil {
		return QuestionResolveOutput{}, cardNotClosed(ctx, input.QuestionID, fmt.Errorf("failed to resolve question: %w", err))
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
