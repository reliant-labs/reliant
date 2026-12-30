package core

import "time"

// QuestionStatus values, stored as INTEGER in questions.status.
const (
	QuestionStatusPending  = 1 // QUESTION_STATUS_PENDING
	QuestionStatusResolved = 2 // QUESTION_STATUS_RESOLVED
)

// Question is a gate a workflow raised for the user to answer (the questions
// table). It lives in core, not internal/db, so internal/store can return it.
type Question struct {
	ID                 string
	ChatID             string
	WorkflowID         string
	TemporalWorkflowID string
	ThreadID           string
	StepID             string
	LoopNodeID         *string
	LoopIteration      *int
	Status             int
	Metadata           *string
	ResponseData       *string
	CreatedAt          time.Time
	ResolvedAt         *time.Time
	ToolCallID         *string
	// Async marks a question asked without waiting (ask_user without blocking: true):
	// the asking thread carried on, and the answer is delivered to it later
	// as a message from the user. It is never a gate on the chat, and its
	// thread ending does not close it (research/ASYNC_ASK_USER.md).
	Async bool
	// WithdrawnReason is set when the agent withdrew the question
	// (withdraw_question) instead of the user answering it.
	WithdrawnReason *string
	// AnsweredBy is the person who answered; nil on an answered row means
	// the chat's owner (every row answered before the column), and it is nil
	// while pending or when the system resolved it.
	AnsweredBy *string
	// OwnerID is the run owner an async ask_question node's question is
	// scoped to (the chat's user); nil on every other question.
	OwnerID *string
	// DedupeKey is an async ask_question node's key: unique per OwnerID,
	// across chats, so a later run finds the same question. nil when the
	// node gave none, and on every other question.
	DedupeKey *string
	// RecordAnswerOnly marks an async ask_question node's question: its answer
	// is recorded on the row and messaged to no thread, since the node reads
	// it (by key) on a later run. An ask_user async question has it false,
	// and its answer is delivered to the thread that asked.
	RecordAnswerOnly bool
	// ActingIdentity is who the run that asked an async ask_question node's
	// question acted as (Trigger.ActingIdentity; "" for its owner), and
	// Automation the automation it belonged to: an unattended run that
	// continues for the answer acts the same. The server writes them from the
	// run's inputs, never from model or client input. ActingIdentity is nil
	// when it was not recorded, and on every other question.
	ActingIdentity *string
	Automation     *string
}
