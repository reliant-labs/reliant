// Copyright (c) 2027 Reliant Labs
package store

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// A saved decision is owed to the run that waits for it until the run has been
// sent it (approvals.decision_delivery_due_at). These are the debt's writes; the
// approval handler sends the decision (internal/handlers/approval/decision_delivery.go).

// decisionDeliveryRetryMin and decisionDeliveryRetryMax bound the wait between
// two attempts: as long as the decision has been owed, within these. The longest
// is short, because a person may continue a run that had ended and the run then
// waits for the decision again.
const (
	decisionDeliveryRetryMin = time.Minute
	decisionDeliveryRetryMax = 5 * time.Minute
)

// OweDecisionDelivery records that the decision just saved on the approval id is
// still to be sent, due at due. Called in the transaction that saves it.
func OweDecisionDelivery(ctx context.Context, db orm.Context, id string, due time.Time) error {
	if _, err := db.Bun().NewUpdate().Model((*Approval)(nil)).
		Set("decision_delivery_due_at = ?", due).
		Where("id = ?", id).
		Exec(ctx); err != nil {
		return fmt.Errorf("failed to record approval %s's decision as owed: %w", id, err)
	}
	return nil
}

// SettleDecisionDelivery records that nothing is owed any more for the approval
// id's decision.
func SettleDecisionDelivery(ctx context.Context, db orm.Context, id string) error {
	if _, err := db.Bun().NewUpdate().Model((*Approval)(nil)).
		Set("decision_delivery_due_at = NULL").
		Where("id = ?", id).
		Exec(ctx); err != nil {
		return fmt.Errorf("failed to record approval %s's decision as sent: %w", id, err)
	}
	return nil
}

// claimDueDecisionDeliveriesSQL takes the owed decisions that are due, oldest
// first, and moves each one's next attempt on, in one statement: of two
// replicas sweeping at once each decision is taken by one, and one whose
// attempt dies is due again without anything releasing it.
//
// A held chat's decision (chat_holds) is taken only if it was saved before the
// hold began: nothing is decided in a held chat, and a decision that slipped in
// beside the hold is not sent.
const claimDueDecisionDeliveriesSQL = `
UPDATE approvals SET decision_delivery_due_at = ?0::timestamptz
    + LEAST(GREATEST(?0::timestamptz - resolved_at, make_interval(secs => ?1)), make_interval(secs => ?2))
WHERE id IN (
    SELECT a.id FROM approvals a
    WHERE a.decision_delivery_due_at IS NOT NULL AND a.decision_delivery_due_at <= ?0::timestamptz
      AND NOT EXISTS (SELECT 1 FROM chat_holds h WHERE h.chat_id = a.chat_id AND h.created_at <= a.resolved_at)
    ORDER BY a.decision_delivery_due_at
    LIMIT ?3
    FOR UPDATE SKIP LOCKED)
RETURNING id, chat_id, approval_type, entity_id, status, denial_reason, title, metadata,
    created_at, resolved_at, action_taken, temporal_workflow_id, thread_id`

// ClaimDueDecisionDeliveries claims up to limit of the decisions due at now.
func ClaimDueDecisionDeliveries(ctx context.Context, db orm.Context, now time.Time, limit int) ([]*core.Approval, error) {
	var rows []*Approval
	if err := db.Bun().NewRaw(claimDueDecisionDeliveriesSQL, now,
		decisionDeliveryRetryMin.Seconds(), decisionDeliveryRetryMax.Seconds(), limit).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to claim the decisions due to be sent: %w", err)
	}
	return approvalsToCore(rows), nil
}
