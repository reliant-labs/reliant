// Copyright (c) 2026 Reliant Labs
package questions

import (
	"context"
	"errors"
	"time"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

// An answer a chat must be told (an ask_question node's on_answer: continue)
// is recorded together with the debt to send it, so a run the message starts
// or wakes reads the question answered. See store.AnswerPendingQuestionOwingDelivery.

// answerDeliveries are the debt's writes. store.QuestionAnswerDeliveryExtStore
// satisfies it.
type answerDeliveries interface {
	AnswerPendingQuestionOwingDelivery(ctx context.Context, id string, responseData *string, answeredBy string, byPerson bool, answeredAt, due time.Time) (bool, error)
	ReopenUndeliveredAnswer(ctx context.Context, id string, recordedAt time.Time) (bool, error)
	SettleAnswerDelivery(ctx context.Context, id string, recordedAt time.Time) error
	RecordAnswerDeliveryRun(ctx context.Context, id string, recordedAt time.Time, runID *string) error
	RetryAnswerDeliveryAt(ctx context.Context, id string, recordedAt, due time.Time) error
	GetOwedAnswer(ctx context.Context, id string) (*store.DueAnswer, error)
	ClaimDueAnswerDeliveries(ctx context.Context, now time.Time, limit int) ([]store.DueAnswer, error)
}

var errNoAnswerDeliveries = errors.New("questions: this service has no store for owed answers")

// AnswerQuestionOwingDelivery records answeredBy's answer on the pending
// question id with the debt to send it, due after lease, and reports whether
// it did; then, like AnswerQuestion, announces the chat's activity and puts the
// resolved question on its feed. The caller sends the answer.
func (s *Service) AnswerQuestionOwingDelivery(ctx context.Context, id string, responseData *string, answeredBy string, byPerson bool, lease time.Duration) (bool, error) {
	if s.answers == nil {
		return false, errNoAnswerDeliveries
	}
	now := s.now()
	answered, err := s.answers.AnswerPendingQuestionOwingDelivery(ctx, id, responseData, answeredBy, byPerson, now, now.Add(lease))
	if err != nil || !answered {
		return answered, err
	}
	s.announce(ctx, id, "resolved")
	return true, nil
}

// ReopenUndeliveredAnswer puts back the question whose owed answer a send
// refused: pending again, in the Inbox and on its chat's feed.
func (s *Service) ReopenUndeliveredAnswer(ctx context.Context, id string, recordedAt time.Time) (bool, error) {
	if s.answers == nil {
		return false, errNoAnswerDeliveries
	}
	reopened, err := s.answers.ReopenUndeliveredAnswer(ctx, id, recordedAt)
	if err != nil || !reopened {
		return reopened, err
	}
	s.announce(ctx, id, "pending")
	return true, nil
}

// SettleAnswerDelivery records the answer recorded at recordedAt as sent.
func (s *Service) SettleAnswerDelivery(ctx context.Context, id string, recordedAt time.Time) error {
	if s.answers == nil {
		return errNoAnswerDeliveries
	}
	return s.answers.SettleAnswerDelivery(ctx, id, recordedAt)
}

// RecordAnswerDeliveryRun records the run an owed answer was offered after,
// nil to forget it (store.RecordAnswerDeliveryRun).
func (s *Service) RecordAnswerDeliveryRun(ctx context.Context, id string, recordedAt time.Time, runID *string) error {
	if s.answers == nil {
		return errNoAnswerDeliveries
	}
	return s.answers.RecordAnswerDeliveryRun(ctx, id, recordedAt, runID)
}

// RetryAnswerDeliveryIn brings the question's next attempt to delay from now.
func (s *Service) RetryAnswerDeliveryIn(ctx context.Context, id string, recordedAt time.Time, delay time.Duration) error {
	if s.answers == nil {
		return errNoAnswerDeliveries
	}
	return s.answers.RetryAnswerDeliveryAt(ctx, id, recordedAt, s.now().Add(delay))
}

// OwedAnswer is the question's answer still to be sent, or nil when nothing is
// owed.
func (s *Service) OwedAnswer(ctx context.Context, id string) (*store.DueAnswer, error) {
	if s.answers == nil {
		return nil, errNoAnswerDeliveries
	}
	return s.answers.GetOwedAnswer(ctx, id)
}

// ClaimDueAnswerDeliveries claims up to limit of the answers due to be sent.
func (s *Service) ClaimDueAnswerDeliveries(ctx context.Context, limit int) ([]store.DueAnswer, error) {
	if s.answers == nil {
		return nil, errNoAnswerDeliveries
	}
	return s.answers.ClaimDueAnswerDeliveries(ctx, s.now(), limit)
}

// announce tells the chat's watchers that question id now reads status. Best
// effort: the row is what the gates read, the feed is what clients render.
func (s *Service) announce(ctx context.Context, id, status string) {
	q, err := s.store.GetQuestion(ctx, id)
	if err != nil || q == nil {
		return
	}
	_ = s.activity.EmitChatActivityIfChanged(ctx, q.ChatID)
	update := questionUpdate(q, status)
	if status == "pending" && q.Metadata != nil {
		update.Metadata = *q.Metadata
	}
	if err := s.updates.EmitQuestionUpdate(ctx, q.ChatID, update); err != nil {
		logging.WarnContext(ctx, "Failed to announce a question's status", "questionID", id, "status", status, "error", err)
	}
}
