// Copyright (c) 2026 Reliant Labs
package store

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// An on_answer: continue question's answer is a message to its chat that is
// owed from the moment it is recorded until the chat accepts it
// (questions.answer_delivery_due_at). An answer a run waits for is owed the same
// way until the run is sent it. These are the debt's writes; the question
// handler sends the message (internal/handlers/question/node_answer.go) and the
// signal (waiting_answer.go).
//
// resolved_at names the answer a debt is for: a refused answer is forgotten and
// another may be recorded on the same question, so every write here says which
// one it means and leaves any other alone.

// answerDeliveryRetryMin and answerDeliveryRetryMax bound the wait between two
// attempts of one owed answer: as long as it has been owed, within these.
const (
	answerDeliveryRetryMin = time.Minute
	answerDeliveryRetryMax = time.Hour
	// waitingAnswerRetryMax is the longest wait for an answer a run waits for:
	// short, because a person may continue a run that had ended and the run
	// then waits for the answer again.
	waitingAnswerRetryMax = 5 * time.Minute
)

// DueAnswer is one recorded answer still to be sent.
type DueAnswer struct {
	QuestionID string `bun:"id"`
	// ByPerson: the answer was given by a person signed in to the app.
	ByPerson bool `bun:"by_person"`
	// RecordedAt is when the answer was recorded (resolved_at).
	RecordedAt time.Time `bun:"recorded_at"`
	// AfterRun is the chat's run when the answer's message was last offered to
	// one (RecordAnswerDeliveryRun), "" when there was none, nil when it has
	// not been offered.
	AfterRun *string `bun:"after_run"`
}

// AnswerPendingQuestionOwingDelivery records answeredBy's answer on the pending
// question id ("" for the chat's owner) together with the debt to send it (to
// be sent as byPerson says), due at due, and reports whether it did: of two
// answers exactly one is recorded.
func AnswerPendingQuestionOwingDelivery(ctx context.Context, db orm.Context, id string, responseData *string, answeredBy string, byPerson bool, answeredAt, due time.Time) (bool, error) {
	var answeredByCol *string
	if answeredBy != "" {
		answeredByCol = &answeredBy
	}
	res, err := db.Bun().NewUpdate().Model((*Question)(nil)).
		Set("status = ?", int32(core.QuestionStatusResolved)).
		Set("response_data = ?", responseData).
		Set("answered_by = ?", answeredByCol).
		Set("resolved_at = ?", answeredAt).
		Set("answer_delivery_due_at = ?", due).
		Set("answer_delivery_by_person = ?", byPerson).
		Set("answer_delivery_after_run = NULL").
		Where("id = ?", id).
		Where("status = ?", int32(core.QuestionStatusPending)).
		Where("answer_claim_token IS NULL").
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to answer question %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ReopenUndeliveredAnswer makes the question id pending again, the answer
// recorded at recordedAt forgotten, while it is still owed: the send was
// refused, so nothing carries it. An answer already sent, or another one, is
// left alone, and reports false.
func ReopenUndeliveredAnswer(ctx context.Context, db orm.Context, id string, recordedAt time.Time) (bool, error) {
	res, err := db.Bun().NewUpdate().Model((*Question)(nil)).
		Set("status = ?", int32(core.QuestionStatusPending)).
		Set("response_data = NULL").
		Set("answered_by = NULL").
		Set("resolved_at = NULL").
		Set("answer_delivery_due_at = NULL").
		Set("answer_delivery_by_person = NULL").
		Set("answer_delivery_after_run = NULL").
		Where("id = ?", id).
		Where("status = ?", int32(core.QuestionStatusResolved)).
		Where("resolved_at = ?", recordedAt).
		Where("answer_delivery_due_at IS NOT NULL").
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to reopen question %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SettleAnswerDelivery records that nothing is owed any more for the answer
// recorded at recordedAt on the question id.
func SettleAnswerDelivery(ctx context.Context, db orm.Context, id string, recordedAt time.Time) error {
	if _, err := db.Bun().NewUpdate().Model((*Question)(nil)).
		Set("answer_delivery_due_at = NULL").
		Set("answer_delivery_by_person = NULL").
		Set("answer_delivery_after_run = NULL").
		Where("id = ?", id).
		Where("resolved_at = ?", recordedAt).
		Exec(ctx); err != nil {
		return fmt.Errorf("failed to record question %s's answer as sent: %w", id, err)
	}
	return nil
}

// RecordAnswerDeliveryRun records runID as the chat's run when the owed
// answer's message was offered to one, "" when there was none; nil forgets an
// offer nobody received.
func RecordAnswerDeliveryRun(ctx context.Context, db orm.Context, id string, recordedAt time.Time, runID *string) error {
	if _, err := db.Bun().NewUpdate().Model((*Question)(nil)).
		Set("answer_delivery_after_run = ?", runID).
		Where("id = ?", id).
		Where("resolved_at = ?", recordedAt).
		Where("answer_delivery_due_at IS NOT NULL").
		Exec(ctx); err != nil {
		return fmt.Errorf("failed to record the run question %s's answer was offered after: %w", id, err)
	}
	return nil
}

// RetryAnswerDeliveryAt brings an owed answer's next attempt to due.
func RetryAnswerDeliveryAt(ctx context.Context, db orm.Context, id string, recordedAt, due time.Time) error {
	if _, err := db.Bun().NewUpdate().Model((*Question)(nil)).
		Set("answer_delivery_due_at = ?", due).
		Where("id = ?", id).
		Where("resolved_at = ?", recordedAt).
		Where("answer_delivery_due_at IS NOT NULL").
		Exec(ctx); err != nil {
		return fmt.Errorf("failed to reschedule question %s's answer: %w", id, err)
	}
	return nil
}

const getOwedAnswerSQL = `
SELECT id, COALESCE(answer_delivery_by_person, false) AS by_person, resolved_at AS recorded_at, answer_delivery_after_run AS after_run
FROM questions
WHERE id = ?0 AND answer_delivery_due_at IS NOT NULL`

// GetOwedAnswer is the question id's answer still to be sent, or nil with no
// error when nothing is owed.
func GetOwedAnswer(ctx context.Context, db orm.Context, id string) (*DueAnswer, error) {
	var owed []DueAnswer
	if err := db.Bun().NewRaw(getOwedAnswerSQL, id).Scan(ctx, &owed); err != nil {
		return nil, fmt.Errorf("failed to read whether question %s's answer is owed: %w", id, err)
	}
	if len(owed) == 0 {
		return nil, nil
	}
	return &owed[0], nil
}

// claimDueAnswerDeliveriesSQL takes the owed answers that are due, oldest
// first, and moves each one's next attempt on, in one statement: of two
// replicas sweeping at once each answer is taken by one, and one whose attempt
// dies is due again without anything releasing it.
//
// Of a held chat (chat_holds), an answer a run waits for is taken only if it was
// saved before the hold began: nothing is answered in a held chat, and an answer
// that slipped in beside the hold is not sent. One sent as a message (async) is
// refused by the send itself.
const claimDueAnswerDeliveriesSQL = `
UPDATE questions SET answer_delivery_due_at = ?0::timestamptz
    + LEAST(GREATEST(?0::timestamptz - resolved_at, make_interval(secs => ?1)), make_interval(secs => CASE WHEN async THEN ?2 ELSE ?4 END))
WHERE id IN (
    SELECT q.id FROM questions q
    WHERE q.answer_delivery_due_at IS NOT NULL AND q.answer_delivery_due_at <= ?0::timestamptz
      AND (q.async OR NOT EXISTS (SELECT 1 FROM chat_holds h WHERE h.chat_id = q.chat_id AND h.created_at <= q.resolved_at))
    ORDER BY q.answer_delivery_due_at
    LIMIT ?3
    FOR UPDATE SKIP LOCKED)
RETURNING id, COALESCE(answer_delivery_by_person, false) AS by_person, resolved_at AS recorded_at, answer_delivery_after_run AS after_run`

// ClaimDueAnswerDeliveries claims up to limit of the answers due at now.
func ClaimDueAnswerDeliveries(ctx context.Context, db orm.Context, now time.Time, limit int) ([]DueAnswer, error) {
	var due []DueAnswer
	if err := db.Bun().NewRaw(claimDueAnswerDeliveriesSQL, now,
		answerDeliveryRetryMin.Seconds(), answerDeliveryRetryMax.Seconds(), limit, waitingAnswerRetryMax.Seconds()).Scan(ctx, &due); err != nil {
		return nil, fmt.Errorf("failed to claim the answers due to be sent: %w", err)
	}
	return due, nil
}
