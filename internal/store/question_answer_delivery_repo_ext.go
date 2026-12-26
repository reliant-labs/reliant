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
// (questions.answer_delivery_due_at). These are the debt's writes; the
// question handler sends the message (internal/handlers/question/node_answer.go).

// answerDeliveryRetryMin and answerDeliveryRetryMax bound the wait between two
// attempts of one owed answer: as long as it has been owed, within these.
const (
	answerDeliveryRetryMin = time.Minute
	answerDeliveryRetryMax = time.Hour
)

// DueAnswer is one recorded answer still to be sent.
type DueAnswer struct {
	QuestionID string `bun:"id"`
	// ByPerson: the answer was given by a person signed in to the app.
	ByPerson bool `bun:"by_person"`
	// AfterRun is the chat's run that was current when the answer was
	// recorded, "" when there was none.
	AfterRun string `bun:"after_run"`
}

// AnswerPendingQuestionOwingDelivery records answeredBy's answer on the pending
// question id ("" for the chat's owner) together with the debt to send it (to
// be sent as byPerson says, while afterRun is the chat's run), due at due, and
// reports whether it did: of two answers exactly one is recorded.
func AnswerPendingQuestionOwingDelivery(ctx context.Context, db orm.Context, id string, responseData *string, answeredBy string, byPerson bool, afterRun string, answeredAt, due time.Time) (bool, error) {
	var answeredByCol, afterRunCol *string
	if answeredBy != "" {
		answeredByCol = &answeredBy
	}
	if afterRun != "" {
		afterRunCol = &afterRun
	}
	res, err := db.Bun().NewUpdate().Model((*Question)(nil)).
		Set("status = ?", int32(core.QuestionStatusResolved)).
		Set("response_data = ?", responseData).
		Set("answered_by = ?", answeredByCol).
		Set("resolved_at = ?", answeredAt).
		Set("answer_delivery_due_at = ?", due).
		Set("answer_delivery_by_person = ?", byPerson).
		Set("answer_delivery_after_run = ?", afterRunCol).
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

// ReopenUndeliveredAnswer makes the question id pending again, its answer
// forgotten, while that answer is still owed: the send was refused, so nothing
// carries it. An answer already sent is left alone, and reports false.
func ReopenUndeliveredAnswer(ctx context.Context, db orm.Context, id string) (bool, error) {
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
		Where("answer_delivery_due_at IS NOT NULL").
		Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to reopen question %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SettleAnswerDelivery records that nothing is owed for the question id any
// more.
func SettleAnswerDelivery(ctx context.Context, db orm.Context, id string) error {
	if _, err := db.Bun().NewUpdate().Model((*Question)(nil)).
		Set("answer_delivery_due_at = NULL").
		Set("answer_delivery_by_person = NULL").
		Set("answer_delivery_after_run = NULL").
		Where("id = ?", id).
		Exec(ctx); err != nil {
		return fmt.Errorf("failed to record question %s's answer as sent: %w", id, err)
	}
	return nil
}

// RetryAnswerDeliveryAt brings an owed answer's next attempt to due.
func RetryAnswerDeliveryAt(ctx context.Context, db orm.Context, id string, due time.Time) error {
	if _, err := db.Bun().NewUpdate().Model((*Question)(nil)).
		Set("answer_delivery_due_at = ?", due).
		Where("id = ?", id).
		Where("answer_delivery_due_at IS NOT NULL").
		Exec(ctx); err != nil {
		return fmt.Errorf("failed to reschedule question %s's answer: %w", id, err)
	}
	return nil
}

const getOwedAnswerSQL = `
SELECT id, COALESCE(answer_delivery_by_person, false) AS by_person, COALESCE(answer_delivery_after_run, '') AS after_run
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
const claimDueAnswerDeliveriesSQL = `
UPDATE questions SET answer_delivery_due_at = ?0::timestamptz
    + LEAST(GREATEST(?0::timestamptz - resolved_at, make_interval(secs => ?1)), make_interval(secs => ?2))
WHERE id IN (
    SELECT id FROM questions
    WHERE answer_delivery_due_at IS NOT NULL AND answer_delivery_due_at <= ?0::timestamptz
    ORDER BY answer_delivery_due_at
    LIMIT ?3
    FOR UPDATE SKIP LOCKED)
RETURNING id, COALESCE(answer_delivery_by_person, false) AS by_person, COALESCE(answer_delivery_after_run, '') AS after_run`

// ClaimDueAnswerDeliveries claims up to limit of the answers due at now.
func ClaimDueAnswerDeliveries(ctx context.Context, db orm.Context, now time.Time, limit int) ([]DueAnswer, error) {
	var due []DueAnswer
	if err := db.Bun().NewRaw(claimDueAnswerDeliveriesSQL, now,
		answerDeliveryRetryMin.Seconds(), answerDeliveryRetryMax.Seconds(), limit).Scan(ctx, &due); err != nil {
		return nil, fmt.Errorf("failed to claim the answers due to be sent: %w", err)
	}
	return due, nil
}
