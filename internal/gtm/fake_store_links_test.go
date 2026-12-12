// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"sort"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

func (f *fakeStore) utmKeys() map[[2]string]*store.GtmCampaignUtmKey {
	if f.utmKeyRows == nil {
		f.utmKeyRows = map[[2]string]*store.GtmCampaignUtmKey{}
	}
	return f.utmKeyRows
}

func (f *fakeStore) GetCampaignUTMKey(_ context.Context, orgID, key string) (*store.GtmCampaignUtmKey, error) {
	r, ok := f.utmKeys()[[2]string{orgID, key}]
	if !ok {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

// SetCampaignUTMKey leaves the revision alone, as the raw statement does.
func (f *fakeStore) SetCampaignUTMKey(ctx context.Context, orgID, campaignID, key string, at time.Time) error {
	c, ok := f.campaigns[campaignID]
	if !ok || c.OrgID != orgID || c.UtmCampaign != "" {
		return ErrRevisionConflict
	}
	c.UtmCampaign = key
	return f.RecordCampaignUTMKey(ctx, &store.GtmCampaignUtmKey{OrgID: orgID, UtmCampaign: key, CampaignID: campaignID, CreatedAt: at})
}

func (f *fakeStore) RecordCampaignUTMKey(_ context.Context, row *store.GtmCampaignUtmKey) error {
	k := [2]string{row.OrgID, row.UtmCampaign}
	if _, ok := f.utmKeys()[k]; ok {
		return nil
	}
	c := *row
	f.utmKeys()[k] = &c
	return nil
}

func (f *fakeStore) ListCampaignUTMKeys(_ context.Context, orgID, campaignID string) ([]string, error) {
	var rows []*store.GtmCampaignUtmKey
	for _, r := range f.utmKeys() {
		if r.OrgID == orgID && r.CampaignID == campaignID {
			rows = append(rows, r)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].CreatedAt.Equal(rows[j].CreatedAt) {
			return rows[i].CreatedAt.Before(rows[j].CreatedAt)
		}
		return rows[i].UtmCampaign < rows[j].UtmCampaign
	})
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.UtmCampaign)
	}
	return out, nil
}
