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
func (p pgStore) CountAttention(ctx context.Context, orgID string, heldBefore time.Time, notReviewers []string) (Attention, error) {
	var a Attention
	err := p.db.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM gtm_items WHERE org_id = $1 AND status = $2 AND (reviewer_user_id IS NULL OR reviewer_user_id <> ALL($9::text[]))),
		(SELECT count(*) FROM gtm_items WHERE org_id = $1 AND status = $3 AND needs_response AND (reviewer_user_id IS NULL OR reviewer_user_id <> ALL($9::text[]))),
		(SELECT count(*) FROM gtm_items WHERE org_id = $1 AND status = $4 AND approval_hash <> '' AND updated_at <= $5
			AND (reviewer_user_id IS NULL OR reviewer_user_id <> ALL($9::text[]))),
		(SELECT count(*) FROM gtm_strategies WHERE org_id = $1 AND status IN ($6, $7)),
		(SELECT count(*) FROM gtm_signals WHERE org_id = $1 AND status = $8)`,
		orgID, string(ItemReview), string(ItemSent), string(ItemApproved), heldBefore,
		string(StrategyProposed), string(StrategyLegacyDraft), string(SignalNew), notReviewers,
	).Scan(&a.InReview, &a.NeedsResponse, &a.SendsInDoubt, &a.ProposedStrategies, &a.NewSignals)
	if err != nil {
		return Attention{}, fmt.Errorf("count gtm attention: %w", err)
	}
	return a, nil
}

func (p pgStore) ListReviewers(ctx context.Context, orgID string) ([]string, error) {
	rows, err := p.db.Query(ctx, `SELECT DISTINCT reviewer_user_id FROM gtm_items WHERE org_id = $1 AND reviewer_user_id IS NOT NULL`, orgID)
	if err != nil {
		return nil, fmt.Errorf("list gtm reviewers: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("list gtm reviewers: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list gtm reviewers: %w", err)
	}
	return ids, nil
}

func (p pgStore) ReviewQueues(ctx context.Context, orgID string, now time.Time, doubtAfter time.Duration) (map[string]ReviewQueue, error) {
	rows, err := p.db.Query(ctx, `SELECT reviewer, sum(waits), max(at), min(taken) FROM (
			SELECT coalesce(i.reviewer_user_id, '') AS reviewer, 1 AS waits,
				CASE WHEN a.item_id IS NULL THEN i.created_at END AS at, NULL::timestamptz AS taken
				FROM gtm_items i LEFT JOIN gtm_review_arrivals a
					ON a.org_id = i.org_id AND a.item_id = i.id AND a.reviewer_user_id = coalesce(i.reviewer_user_id, '')
				WHERE i.org_id = $1 AND i.status = $2
			UNION ALL SELECT coalesce(reviewer_user_id, ''), 1, updated_at + ($5::timestamptz - $4::timestamptz), NULL
				FROM gtm_items WHERE org_id = $1 AND status = $3 AND approval_hash <> '' AND updated_at <= $4
			UNION ALL SELECT reviewer_user_id, 0, max(arrived_at) FILTER (WHERE NOT taken_over), min(arrived_at) FILTER (WHERE taken_over)
				FROM gtm_review_arrivals WHERE org_id = $1 GROUP BY reviewer_user_id
		) q GROUP BY reviewer`, orgID, string(ItemReview), string(ItemApproved), now.Add(-doubtAfter), now)
	if err != nil {
		return nil, fmt.Errorf("read gtm review queues: %w", err)
	}
	defer rows.Close()
	out := map[string]ReviewQueue{}
	for rows.Next() {
		var id string
		var q ReviewQueue
		var newest, taken *time.Time
		if err := rows.Scan(&id, &q.Count, &newest, &taken); err != nil {
			return nil, fmt.Errorf("read gtm review queues: %w", err)
		}
		if newest != nil {
			q.Newest = newest.UTC()
		}
		if taken != nil {
			q.taken = taken.UTC()
		}
		out[id] = q
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read gtm review queues: %w", err)
	}
	return out, nil
}

func (p pgStore) RecordArrival(ctx context.Context, orgID, itemID, reviewer string, at time.Time) error {
	_, err := p.db.Exec(ctx, `INSERT INTO gtm_review_arrivals (org_id, item_id, reviewer_user_id, arrived_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (org_id, item_id, reviewer_user_id) DO UPDATE SET arrived_at = EXCLUDED.arrived_at, taken_over = false
		WHERE gtm_review_arrivals.arrived_at < EXCLUDED.arrived_at`, orgID, itemID, reviewer, at)
	return classify(err, "record gtm review arrival")
}

func (p pgStore) RecordTakeover(ctx context.Context, orgID, itemID, reviewer string, at time.Time) error {
	_, err := p.db.Exec(ctx, `INSERT INTO gtm_review_arrivals (org_id, item_id, reviewer_user_id, arrived_at, taken_over) VALUES ($1, $2, $3, $4, true)
		ON CONFLICT (org_id, item_id, reviewer_user_id) DO NOTHING`, orgID, itemID, reviewer, at)
	return classify(err, "record gtm review takeover")
}
