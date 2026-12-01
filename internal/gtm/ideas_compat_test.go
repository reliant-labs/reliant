package gtm

import (
	"context"

	"github.com/reliant-labs/reliant/internal/store"
)

func (f *fakeStore) ListIdeas(_ context.Context, flt IdeaFilter) ([]*store.GtmIdea, error) {
	return sortedPage(f.ideas, func(r *store.GtmIdea) bool {
		return r.OrgID == flt.OrgID && (flt.Kind == "" || r.Kind == string(flt.Kind)) && (flt.Status == "" || r.Status == string(flt.Status)) && (flt.CampaignID == nil || deref(r.CampaignID) == *flt.CampaignID)
	}, func(r *store.GtmIdea) string { return r.ID }, flt.Limit, flt.Offset), nil
}
func (f *fakeStore) GetIdea(_ context.Context, orgID, id string) (*store.GtmIdea, error) {
	r, ok := f.ideas[id]
	if !ok || r.OrgID != orgID {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}
func (f *fakeStore) CreateIdea(_ context.Context, r *store.GtmIdea) error {
	if r.ID == "" {
		r.ID = f.nextID()
	}
	c := *r
	f.ideas[r.ID] = &c
	return nil
}
func (f *fakeStore) UpdateIdea(_ context.Context, r *store.GtmIdea, expected int32) error {
	cur, ok := f.ideas[r.ID]
	if !ok || cur.OrgID != r.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	c := *r
	c.Revision = expected + 1
	f.ideas[r.ID] = &c
	return nil
}
