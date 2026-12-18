// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/store"
)

// The learning-capture table: gtm_draft_feedback (feedback.go).

func (p pgStore) CreateDraftFeedback(ctx context.Context, row *store.GtmDraftFeedback) error {
	return classifyFeedback(store.CreateGtmDraftFeedback(ctx, p.db, row), "create gtm draft feedback")
}

func (p pgStore) ListDraftFeedbackReasons(ctx context.Context, orgID, campaignID string, limit int) ([]*store.GtmDraftFeedback, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmDraftFeedbackFieldOrgID, orgID), orm.WhereNotEq(store.GtmDraftFeedbackFieldReason, "")}
	if campaignID != "" {
		opts = append(opts, orm.WhereEq(store.GtmDraftFeedbackFieldCampaignID, campaignID))
	}
	opts = append(opts, newestFirst, orm.WithLimit(limit))
	rows, err := store.ListGtmDraftFeedback(ctx, p.db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list gtm draft feedback reasons: %w", err)
	}
	return rows, nil
}

// classifyFeedback is classify for gtm_draft_feedback: a link to an item,
// campaign, channel or angle the org does not have is a *LinkError.
func classifyFeedback(err error, op string) error {
	if err == nil {
		return nil
	}
	switch orm.ConstraintName(err) {
	case store.GtmDraftFeedbackConstraintGtmDraftFeedbackItemSameOrgFkey:
		return &LinkError{Field: "item_id"}
	case store.GtmDraftFeedbackConstraintGtmDraftFeedbackCampaignSameOrgFkey:
		return &LinkError{Field: "campaign_id"}
	case store.GtmDraftFeedbackConstraintGtmDraftFeedbackChannelSameOrgFkey:
		return &LinkError{Field: "channel_id"}
	case store.GtmDraftFeedbackConstraintGtmDraftFeedbackAngleSameOrgFkey:
		return &LinkError{Field: "angle_id"}
	}
	return classify(err, op)
}
