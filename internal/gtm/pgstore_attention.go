// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"
	"time"
)

// CountAttention is one statement of index scans on (org_id, status): the
// nav asks it for every member, so it reads no list. A proposal is stored as
// DRAFT (StrategyFilter.Status).
func (p pgStore) CountAttention(ctx context.Context, orgID string, heldBefore time.Time) (Attention, error) {
	var a Attention
	err := p.db.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM gtm_items WHERE org_id = $1 AND status = $2),
		(SELECT count(*) FROM gtm_items WHERE org_id = $1 AND status = $3 AND needs_response),
		(SELECT count(*) FROM gtm_items WHERE org_id = $1 AND status = $4 AND approval_hash <> '' AND updated_at <= $5),
		(SELECT count(*) FROM gtm_strategies WHERE org_id = $1 AND status IN ($6, $7)),
		(SELECT count(*) FROM gtm_signals WHERE org_id = $1 AND status = $8)`,
		orgID, string(ItemReview), string(ItemSent), string(ItemApproved), heldBefore,
		string(StrategyProposed), string(StrategyLegacyDraft), string(SignalNew),
	).Scan(&a.InReview, &a.NeedsResponse, &a.SendsInDoubt, &a.ProposedStrategies, &a.NewSignals)
	if err != nil {
		return Attention{}, fmt.Errorf("count gtm attention: %w", err)
	}
	return a, nil
}
