// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"sort"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// The ads half of fakeStore: gtm_ad_specs, gtm_ad_actions, gtm_ad_results
// and gtm_ad_caps.
type fakeAds struct {
	specs   map[string]*store.GtmAdSpec
	actions []*store.GtmAdAction
	results map[string]map[string]*store.GtmAdResult // ad -> day -> row
	caps    map[string]*store.GtmAdCap
}

func (f *fakeStore) ads() *fakeAds {
	if f.adsS == nil {
		f.adsS = &fakeAds{specs: map[string]*store.GtmAdSpec{}, results: map[string]map[string]*store.GtmAdResult{}, caps: map[string]*store.GtmAdCap{}}
	}
	return f.adsS
}

func (f *fakeStore) GetAdSpec(_ context.Context, orgID, id string) (*store.GtmAdSpec, error) {
	r, ok := f.ads().specs[id]
	if !ok || r.OrgID != orgID {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) GetAdSpecByItem(_ context.Context, orgID, itemID string) (*store.GtmAdSpec, error) {
	for _, r := range f.ads().specs {
		if r.OrgID == orgID && r.ItemID == itemID {
			c := *r
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeStore) ListAdSpecs(_ context.Context, orgID string, campaignID, itemID *string, limit int) ([]*store.GtmAdSpec, error) {
	var out []*store.GtmAdSpec
	for _, r := range f.ads().specs {
		if r.OrgID != orgID || (campaignID != nil && deref(r.CampaignID) != *campaignID) || (itemID != nil && r.ItemID != *itemID) {
			continue
		}
		c := *r
		out = append(out, &c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeStore) ListAdSpecsToSync(_ context.Context, orgID string, endedSince time.Time) ([]*store.GtmAdSpec, error) {
	var out []*store.GtmAdSpec
	for _, r := range f.ads().specs {
		st := AdStatus(r.Status)
		if r.OrgID != orgID || r.PlatformCampaignID == "" {
			continue
		}
		if st == AdPaused || st == AdUpdating || st == AdActive || st == AdFailed || (st == AdEnded && !r.UpdatedAt.Before(endedSince)) {
			c := *r
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (f *fakeStore) CreateAdSpec(_ context.Context, row *store.GtmAdSpec) error {
	for _, r := range f.ads().specs {
		if r.ItemID == row.ItemID {
			return ErrRevisionConflict
		}
	}
	if it, ok := f.items[row.ItemID]; !ok || it.OrgID != row.OrgID {
		return &LinkError{Field: "item_id"}
	}
	c := *row
	f.ads().specs[row.ID] = &c
	return nil
}

func (f *fakeStore) UpdateAdSpec(_ context.Context, row *store.GtmAdSpec, expected int32) error {
	cur, ok := f.ads().specs[row.ID]
	if !ok || cur.OrgID != row.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	c := *row
	c.Revision = expected + 1
	c.CreatedAt, c.CreatedBy, c.ItemID = cur.CreatedAt, cur.CreatedBy, cur.ItemID
	f.ads().specs[row.ID] = &c
	row.Revision = c.Revision
	return nil
}

func (f *fakeStore) InsertAdAction(_ context.Context, row *store.GtmAdAction) error {
	c := *row
	f.ads().actions = append(f.ads().actions, &c)
	return nil
}

func (f *fakeStore) FinishAdAction(_ context.Context, orgID, id, result, errText string, at time.Time) error {
	for _, a := range f.ads().actions {
		if a.ID == id && a.OrgID == orgID {
			a.Result, a.Error, a.FinishedAt = result, errText, &at
			return nil
		}
	}
	return ErrRevisionConflict
}

func (f *fakeStore) ListAdActions(_ context.Context, orgID, adID string) ([]*store.GtmAdAction, error) {
	var out []*store.GtmAdAction
	for _, a := range f.ads().actions {
		if a.OrgID == orgID && a.AdID == adID {
			c := *a
			out = append(out, &c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].DecidedAt.Before(out[j].DecidedAt) })
	return out, nil
}

func (f *fakeStore) UpsertAdResults(_ context.Context, rows []*store.GtmAdResult) error {
	for _, r := range rows {
		m := f.ads().results[r.AdID]
		if m == nil {
			m = map[string]*store.GtmAdResult{}
			f.ads().results[r.AdID] = m
		}
		c := *r
		m[r.Day.Format(time.DateOnly)] = &c
	}
	return nil
}

func (f *fakeStore) AdSpendTotals(_ context.Context, orgID string, adIDs []string, from, to time.Time) (map[string]AdSpend, error) {
	out := map[string]AdSpend{}
	for _, id := range adIDs {
		for _, r := range f.ads().results[id] {
			if r.OrgID != orgID || (!from.IsZero() && r.Day.Before(from)) || (!to.IsZero() && !r.Day.Before(to)) {
				continue
			}
			s := out[id]
			s.SpendMinor += r.SpendMinor
			s.Impressions += r.Impressions
			s.Clicks += r.Clicks
			s.PlatformConversions += r.PlatformConversions
			d := r.Day.Format(time.DateOnly)
			if s.FirstDay == "" || d < s.FirstDay {
				s.FirstDay = d
			}
			if d > s.LastDay {
				s.LastDay = d
			}
			out[id] = s
		}
	}
	return out, nil
}

func (f *fakeStore) AdDailySpend(_ context.Context, orgID, adID string, from, to time.Time) ([]*store.GtmAdResult, error) {
	var out []*store.GtmAdResult
	for _, r := range f.ads().results[adID] {
		if r.OrgID == orgID && !r.Day.Before(from) && r.Day.Before(to) {
			c := *r
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day.Before(out[j].Day) })
	return out, nil
}

func (f *fakeStore) GetAdCaps(_ context.Context, orgID string) (*store.GtmAdCap, error) {
	c, ok := f.ads().caps[orgID]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *c
	return &cp, nil
}

func (f *fakeStore) PutAdCaps(_ context.Context, row *store.GtmAdCap) error {
	c := *row
	f.ads().caps[row.OrgID] = &c
	return nil
}
