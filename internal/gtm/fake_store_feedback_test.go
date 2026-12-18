// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"github.com/reliant-labs/reliant/internal/store"
)

// The learning-capture half of fakeStore: gtm_draft_feedback rows, in
// insertion order, refused for an item the org does not hold.

func (f *fakeStore) CreateDraftFeedback(_ context.Context, row *store.GtmDraftFeedback) error {
	if it, ok := f.items[row.ItemID]; !ok || it.OrgID != row.OrgID {
		return &LinkError{Field: "item_id", ID: row.ItemID}
	}
	c := *row
	f.feedback = append(f.feedback, &c)
	return nil
}

func (f *fakeStore) ListDraftFeedbackReasons(_ context.Context, orgID, campaignID string, limit int) ([]*store.GtmDraftFeedback, error) {
	var out []*store.GtmDraftFeedback
	for i := len(f.feedback) - 1; i >= 0 && len(out) < limit; i-- {
		r := f.feedback[i]
		if r.OrgID == orgID && r.Reason != "" && (campaignID == "" || deref(r.CampaignID) == campaignID) {
			c := *r
			out = append(out, &c)
		}
	}
	return out, nil
}

// feedbackOf is the feedback rows written for itemID, oldest first.
func (f *fakeStore) feedbackOf(itemID string) []*store.GtmDraftFeedback {
	var out []*store.GtmDraftFeedback
	for _, r := range f.feedback {
		if r.ItemID == itemID {
			out = append(out, r)
		}
	}
	return out
}
