// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/askuser"
	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/schema"
)

// An async ask_question node (async: true) posts its question to the run
// owner's Inbox and completes at once, in an unattended run too. Its key, when
// it has one, names the question for the owner across runs and chats: a later
// run of the same automation asks with the same key and reads the question's
// state instead of asking again, or withdraws it. With on_answer: record (the
// default) its answer is recorded on the row and messaged to no thread
// (record_answer_only): a message would restart the automation's finished
// chat run. With on_answer: continue the answer is also delivered to the
// asking chat, which acts on it. See the question service's ResolveQuestion.

// Modes of QuestionAsyncInput.Mode.
const (
	AsyncQuestionModeAsk      = "ask"
	AsyncQuestionModeGet      = "get"
	AsyncQuestionModeWithdraw = "withdraw"
)

// Values of QuestionAsyncInput.OnAnswer.
const (
	AsyncQuestionOnAnswerRecord   = "record"
	AsyncQuestionOnAnswerContinue = "continue"
)

// States of QuestionAsyncOutput.Status.
const (
	AsyncQuestionStatusNone      = "none"
	AsyncQuestionStatusPending   = "pending"
	AsyncQuestionStatusAnswered  = "answered"
	AsyncQuestionStatusWithdrawn = "withdrawn"
)

// MaxAsyncQuestionKeyLen bounds an ask_question key.
const MaxAsyncQuestionKeyLen = 256

// defaultWithdrawReason is recorded when a withdraw gives no reason.
const defaultWithdrawReason = "Withdrawn by the workflow that asked it."

// QuestionAsyncInput is the input for the QuestionAsync activity.
type QuestionAsyncInput struct {
	ChatID             string `json:"chat_id" reliant:"-"`
	WorkflowID         string `json:"workflow_id" reliant:"-"`
	TemporalWorkflowID string `json:"temporal_workflow_id" reliant:"-"`
	// RunID and Position are QuestionCreateInput's.
	RunID         string `json:"run_id,omitempty" reliant:"-"`
	Position      string `json:"position,omitempty" reliant:"-"`
	ThreadID      string `json:"thread_id" reliant:"-"`
	StepID        string `json:"step_id" reliant:"-"`
	LoopNodeID    string `json:"loop_node_id,omitempty" reliant:"-"`
	LoopIteration int    `json:"loop_iteration" reliant:"-"`
	// NodePath is the ask_question node's dotted graph position.
	// Observability (and scenario mocks) only.
	NodePath       string `json:"node_path,omitempty" reliant:"-"`
	Metadata       string `json:"metadata,omitempty" reliant:"-"`
	Key            string `json:"key,omitempty" reliant:"-"`
	Mode           string `json:"mode,omitempty" reliant:"-"`
	WithdrawReason string `json:"withdraw_reason,omitempty" reliant:"-"`
	// OnAnswer is read when the question is posted, and fixed with it: a
	// later ask by the same key reports the question as it was posted.
	OnAnswer string `json:"on_answer,omitempty" reliant:"-"`
	// ActingIdentity and Automation are the asking run's, kept with the
	// question for the run that acts on its answer (core.Question). nil from a
	// worker that does not send them.
	ActingIdentity *string `json:"acting_identity,omitempty" reliant:"-"`
	Automation     *string `json:"automation,omitempty" reliant:"-"`
}

// QuestionAsyncOutput is the question's state after the activity: Status is
// one of AsyncQuestionStatus*, ResponseData the stored answer.
type QuestionAsyncOutput struct {
	QuestionID   string `json:"question_id"`
	Status       string `json:"status"`
	ResponseData string `json:"response_data,omitempty"`
	AnsweredBy   string `json:"answered_by,omitempty"`
	AnsweredAt   string `json:"answered_at,omitempty"`
	// Dismissed: the question is pending, and its owner dismissed it from their
	// Inbox without answering. Never set with another status: a dismissed
	// question can still be answered, and then reads answered.
	Dismissed bool `json:"dismissed,omitempty"`
	// Questions is the posted card: what the owner was shown, whatever the
	// status.
	Questions []AsyncQuestionCard `json:"questions,omitempty"`
}

// AsyncQuestionCard is one question of a posted card, and
// AsyncQuestionOption one of its options. Every key is written, empty ones
// included, so a workflow reads them without has().
type AsyncQuestionCard struct {
	Question      string                `json:"question"`
	Options       []AsyncQuestionOption `json:"options"`
	AllowMultiple bool                  `json:"allow_multiple"`
}

// AsyncQuestionOption is one option of an AsyncQuestionCard.
type AsyncQuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
	Preview     string `json:"preview"`
}

// AsyncQuestionCards is the questions of a card's stored metadata, nil when it
// is not an ask_user card (which the app shows no options for).
func AsyncQuestionCards(metadata string) []AsyncQuestionCard {
	md, ok := askuser.ParseMetadata(metadata)
	if !ok {
		return nil
	}
	cards := make([]AsyncQuestionCard, 0, len(md.Questions))
	for _, q := range md.Questions {
		card := AsyncQuestionCard{Question: q.Question, AllowMultiple: q.AllowMultiple, Options: []AsyncQuestionOption{}}
		for _, o := range q.Options {
			card.Options = append(card.Options, AsyncQuestionOption{Label: o.Label, Description: o.Description, Preview: o.Preview})
		}
		cards = append(cards, card)
	}
	return cards
}

// QuestionAsyncDeps is what QuestionAsyncActivity uses. Store's chats are read
// through chatviews.Of.
type QuestionAsyncDeps struct {
	Store     QuestionCreateStore
	Writer    AsyncQuestionWriter
	Questions AsyncQuestionReader
	// Dismissals says whether the owner dismissed a pending question.
	Dismissals InboxDismissalReader
	// Updates tells the owner's inbox to re-read; nil announces nothing.
	Updates UserRefetcher
}

// QuestionAsyncActivity asks, reads or withdraws an async ask_question node's
// question.
type QuestionAsyncActivity struct {
	deps QuestionAsyncDeps
}

// NewQuestionAsyncActivity creates a QuestionAsyncActivity.
func NewQuestionAsyncActivity(deps QuestionAsyncDeps) *QuestionAsyncActivity {
	return &QuestionAsyncActivity{deps: deps}
}

// Name returns the activity name for registration.
func (a *QuestionAsyncActivity) Name() string { return "QuestionAsync" }

// DisplayName returns human-readable name for UI.
func (a *QuestionAsyncActivity) DisplayName() string { return "QuestionAsync" }

// Description returns what the activity does.
func (a *QuestionAsyncActivity) Description() string {
	return "Ask, read or withdraw an async ask_question node's question"
}

// Category returns the activity category for UI grouping.
func (a *QuestionAsyncActivity) Category() schema.ActivityCategory {
	return schema.CategoryAgentic
}

// Execute runs the input's mode and returns the question's state. It is
// idempotent, so a retry after a lost completion reports the same question: a
// keyed question is found by its key, an unkeyed one by the step that asked.
func (a *QuestionAsyncActivity) Execute(ctx context.Context, input QuestionAsyncInput) (QuestionAsyncOutput, error) {
	logger := activity.GetLogger(ctx)
	mode := input.Mode
	if mode == "" {
		mode = AsyncQuestionModeAsk
	}
	if err := ValidateAsyncQuestionArgs(mode, input.Key); err != nil {
		return QuestionAsyncOutput{}, temporal.NewNonRetryableApplicationError(err.Error(), "InvalidAskQuestionArgs", nil)
	}

	chat, err := chatviews.Of(a.deps.Store).GetChat(ctx, input.ChatID)
	if err != nil {
		return QuestionAsyncOutput{}, fmt.Errorf("failed to read the asking chat: %w", err)
	}
	if chat == nil {
		return QuestionAsyncOutput{}, temporal.NewNonRetryableApplicationError("the asking chat does not exist", "ChatNotFound", nil)
	}
	owner := chat.UserID

	existing, err := a.find(ctx, owner, input)
	if err != nil {
		return QuestionAsyncOutput{}, err
	}

	switch mode {
	case AsyncQuestionModeGet:
		return a.state(ctx, owner, existing)
	case AsyncQuestionModeWithdraw:
		if existing == nil || existing.Status != db.QuestionStatusPending {
			return AsyncQuestionState(existing), nil
		}
		reason := input.WithdrawReason
		if reason == "" {
			reason = defaultWithdrawReason
		}
		if _, err := a.deps.Writer.WithdrawQuestion(ctx, existing.ID, reason); err != nil {
			return QuestionAsyncOutput{}, fmt.Errorf("failed to withdraw question: %w", err)
		}
		a.refetchInbox(ctx, owner, existing.ChatID)
		// Read back: an answer that landed first is kept, and reported.
		after, err := a.deps.Questions.GetQuestion(ctx, existing.ID)
		if err != nil {
			return QuestionAsyncOutput{}, fmt.Errorf("failed to read the withdrawn question: %w", err)
		}
		logger.Info("[QuestionAsync] Withdrew a keyed question", "questionID", existing.ID, "key", input.Key)
		return AsyncQuestionState(after), nil
	}

	// mode ask
	if existing != nil {
		return a.state(ctx, owner, existing)
	}
	created, err := a.create(ctx, owner, input)
	if err != nil {
		return QuestionAsyncOutput{}, err
	}
	logger.Info("[QuestionAsync] Posted an async question", "questionID", created.ID, "chatID", input.ChatID, "key", input.Key)
	return AsyncQuestionState(created), nil
}

// state is AsyncQuestionState of the owner's question q, with whether they
// dismissed it.
func (a *QuestionAsyncActivity) state(ctx context.Context, owner string, q *db.Question) (QuestionAsyncOutput, error) {
	out := AsyncQuestionState(q)
	if out.Status != AsyncQuestionStatusPending {
		return out, nil
	}
	itemID := core.InboxQuestionItemPrefix + q.ID
	dismissed, err := a.deps.Dismissals.ListDismissedInboxItemIDs(ctx, owner, []string{itemID})
	if err != nil {
		return QuestionAsyncOutput{}, fmt.Errorf("failed to read whether the question was dismissed: %w", err)
	}
	out.Dismissed = dismissed[itemID]
	return out, nil
}

// find is the question this node asked before: by key, in whichever run, or —
// unkeyed — the one this run asked. Unkeyed, an earlier run's same question
// counts only while nobody has answered it: it is in the inbox already, and
// posting it again would only double it (QuestionCreateActivity.find).
func (a *QuestionAsyncActivity) find(ctx context.Context, owner string, input QuestionAsyncInput) (*db.Question, error) {
	if input.Key != "" {
		q, err := a.deps.Questions.GetQuestionByOwnerKey(ctx, owner, input.Key)
		if err != nil {
			return nil, fmt.Errorf("failed to find the question by key: %w", err)
		}
		return q, nil
	}
	own, err := a.deps.Questions.GetQuestion(ctx, unkeyedQuestionID(ctx, input))
	if err != nil {
		return nil, fmt.Errorf("failed to find the step's question: %w", err)
	}
	if own != nil {
		return own, nil
	}
	pending, err := a.deps.Questions.ListPendingQuestionsByWorkflowStepIteration(ctx, input.WorkflowID, input.StepID, input.LoopIteration)
	if err != nil {
		return nil, fmt.Errorf("failed to find the step's pending question: %w", err)
	}
	for _, q := range pending {
		// A node's question: the only kind with an owner.
		if q.Async && q.OwnerID != nil && q.DedupeKey == nil && sameUnkeyedQuestion(q, input) {
			return q, nil
		}
	}
	return nil, nil
}

// unkeyedQuestionID is the id of the question an unkeyed ask posts.
func unkeyedQuestionID(ctx context.Context, input QuestionAsyncInput) string {
	return stepQuestionID(ctx, input.RunID, input.Position, input.WorkflowID, input.StepID, input.LoopIteration, input.Metadata)
}

// sameUnkeyedQuestion reports whether q asks what input asks, and its answer
// goes where input's would: to the same thread, handled the same way, by a run
// acting as the same one.
func sameUnkeyedQuestion(q *db.Question, input QuestionAsyncInput) bool {
	return q.ThreadID == input.ThreadID &&
		derefString(q.LoopNodeID) == input.LoopNodeID &&
		derefString(q.Metadata) == input.Metadata &&
		q.RecordAnswerOnly == (input.OnAnswer != AsyncQuestionOnAnswerContinue) &&
		derefString(q.ActingIdentity) == derefString(input.ActingIdentity) &&
		derefString(q.Automation) == derefString(input.Automation)
}

// create posts the question. Two runs asking with one key at once race on the
// (owner_id, dedupe_key) index, two attempts of an unkeyed ask on the primary
// key: the loser reads and reports the winner's row.
func (a *QuestionAsyncActivity) create(ctx context.Context, owner string, input QuestionAsyncInput) (*db.Question, error) {
	temporalWorkflowID := input.TemporalWorkflowID
	if temporalWorkflowID == "" {
		temporalWorkflowID = input.WorkflowID
	}
	var loopNodeID *string
	if input.LoopNodeID != "" {
		loopNodeID = &input.LoopNodeID
	}
	loopIteration := input.LoopIteration
	var metadata *string
	if input.Metadata != "" {
		metadata = &input.Metadata
	}
	id := uuid.New().String()
	var key *string
	if input.Key != "" {
		key = &input.Key
	} else {
		id = unkeyedQuestionID(ctx, input)
	}
	question := &db.Question{
		ID:                 id,
		ChatID:             input.ChatID,
		WorkflowID:         input.WorkflowID,
		TemporalWorkflowID: temporalWorkflowID,
		ThreadID:           input.ThreadID,
		StepID:             input.StepID,
		LoopNodeID:         loopNodeID,
		LoopIteration:      &loopIteration,
		Status:             db.QuestionStatusPending,
		Metadata:           metadata,
		Async:              true,
		OwnerID:            &owner,
		DedupeKey:          key,
		RecordAnswerOnly:   input.OnAnswer != AsyncQuestionOnAnswerContinue,
		ActingIdentity:     input.ActingIdentity,
		Automation:         input.Automation,
		CreatedAt:          time.Now().UTC(),
	}

	// READ COMMITTED for QuestionCreateActivity.Execute's reason. An async
	// question blocks nothing, so the chat is not marked unread and no
	// blocked run event is recorded: the inbox is its notice.
	err := a.deps.Store.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts).WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		if err := a.deps.Writer.CreateQuestion(txCtx, question); err != nil {
			return fmt.Errorf("failed to create question: %w", err)
		}
		a.refetchInbox(txCtx, owner, input.ChatID)
		return nil
	})
	if err != nil {
		if key != nil && orm.ConstraintName(err) == store.QuestionConstraintOwnerDedupeKey {
			winner, ferr := a.deps.Questions.GetQuestionByOwnerKey(ctx, owner, input.Key)
			if ferr != nil {
				return nil, fmt.Errorf("failed to read the question another run asked under the key: %w", ferr)
			}
			if winner != nil {
				return winner, nil
			}
		}
		if key == nil && orm.IsUniqueViolation(err) {
			winner, ferr := a.deps.Questions.GetQuestion(ctx, id)
			if ferr != nil {
				return nil, fmt.Errorf("failed to read the question another attempt asked: %w", ferr)
			}
			if winner != nil {
				return winner, nil
			}
		}
		return nil, err
	}
	return question, nil
}

// refetchInbox tells the owner's inbox to re-read. Best-effort: the row is
// what the inbox reads.
func (a *QuestionAsyncActivity) refetchInbox(ctx context.Context, owner, chatID string) {
	if a.deps.Updates == nil {
		return
	}
	if err := a.deps.Updates.EmitUserRefetch(ctx, owner, db.RefetchInbox, db.RefetchOpts{ChatID: &chatID}); err != nil {
		activity.GetLogger(ctx).Warn("[QuestionAsync] Failed to tell the inbox to re-read", "error", err, "chatID", chatID)
	}
}

// ValidateAsyncQuestionArgs checks an async ask_question's mode and key: mode
// is ask, get or withdraw; get and withdraw need a key; a key is at most
// MaxAsyncQuestionKeyLen characters.
func ValidateAsyncQuestionArgs(mode, key string) error {
	switch mode {
	case "", AsyncQuestionModeAsk:
	case AsyncQuestionModeGet, AsyncQuestionModeWithdraw:
		if key == "" {
			return fmt.Errorf("ask_question mode %s needs a key", mode)
		}
	default:
		return fmt.Errorf("ask_question mode %q is not one of ask, get, withdraw", mode)
	}
	if len(key) > MaxAsyncQuestionKeyLen {
		return fmt.Errorf("ask_question key is %d characters; at most %d", len(key), MaxAsyncQuestionKeyLen)
	}
	return nil
}

// AsyncQuestionState is q's state as the node reports it; a nil q is status
// none.
func AsyncQuestionState(q *db.Question) QuestionAsyncOutput {
	if q == nil {
		return QuestionAsyncOutput{Status: AsyncQuestionStatusNone}
	}
	out := QuestionAsyncOutput{QuestionID: q.ID, Status: AsyncQuestionStatusPending}
	if q.Metadata != nil {
		out.Questions = AsyncQuestionCards(*q.Metadata)
	}
	if q.Status == db.QuestionStatusPending {
		return out
	}
	if q.ResolvedAt != nil {
		out.AnsweredAt = q.ResolvedAt.UTC().Format(time.RFC3339)
	}
	if q.WithdrawnReason != nil {
		out.Status = AsyncQuestionStatusWithdrawn
		return out
	}
	out.Status = AsyncQuestionStatusAnswered
	if q.ResponseData != nil {
		out.ResponseData = *q.ResponseData
	}
	// NULL on an answered row means the owner (questions.answered_by).
	switch {
	case q.AnsweredBy != nil:
		out.AnsweredBy = *q.AnsweredBy
	case q.OwnerID != nil:
		out.AnsweredBy = *q.OwnerID
	}
	return out
}
