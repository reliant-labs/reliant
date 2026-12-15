// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"sort"

	"github.com/reliant-labs/reliant/internal/store"
)

// The campaign steps half of fakeStore: templates and steps.

type fakeSteps struct {
	templates map[string]*store.GtmCampaignTemplate
	steps     map[string]*store.GtmCampaignStep
	// seeds counts SeedCampaignTemplates calls.
	seeds int
}

func (f *fakeStore) st() *fakeSteps {
	if f.stepsS == nil {
		f.stepsS = &fakeSteps{
			templates: map[string]*store.GtmCampaignTemplate{},
			steps:     map[string]*store.GtmCampaignStep{},
		}
	}
	return f.stepsS
}

func (f *fakeStore) ListCampaignTemplates(_ context.Context, orgID string, limit int) ([]*store.GtmCampaignTemplate, error) {
	var out []*store.GtmCampaignTemplate
	for _, r := range f.st().templates {
		if r.OrgID == orgID {
			c := *r
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeStore) CountCampaignTemplates(_ context.Context, orgID string) (int64, error) {
	var n int64
	for _, r := range f.st().templates {
		if r.OrgID == orgID {
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) GetCampaignTemplateByKey(_ context.Context, orgID, key string) (*store.GtmCampaignTemplate, error) {
	for _, r := range f.st().templates {
		if r.OrgID == orgID && r.Key == key {
			c := *r
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeStore) SeedCampaignTemplates(ctx context.Context, rows []*store.GtmCampaignTemplate) error {
	f.st().seeds++
	for _, r := range rows {
		if _, err := f.GetCampaignTemplateByKey(ctx, r.OrgID, r.Key); err == nil {
			continue
		}
		c := *r
		f.st().templates[r.ID] = &c
	}
	return nil
}

func (f *fakeStore) CreateCampaignTemplate(ctx context.Context, row *store.GtmCampaignTemplate) error {
	if _, err := f.GetCampaignTemplateByKey(ctx, row.OrgID, row.Key); err == nil {
		return ErrRevisionConflict
	}
	if row.ID == "" {
		row.ID = f.nextID()
	}
	c := *row
	f.st().templates[row.ID] = &c
	return nil
}

func (f *fakeStore) UpdateCampaignTemplate(_ context.Context, row *store.GtmCampaignTemplate, expected int32) error {
	cur, ok := f.st().templates[row.ID]
	if !ok || cur.OrgID != row.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	c := *row
	c.Key = cur.Key
	c.Revision = expected + 1
	f.st().templates[row.ID] = &c
	return nil
}

func (f *fakeStore) ListCampaignSteps(_ context.Context, orgID, campaignID string) ([]*store.GtmCampaignStep, error) {
	var out []*store.GtmCampaignStep
	for _, r := range f.st().steps {
		if r.OrgID == orgID && r.CampaignID == campaignID {
			c := *r
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Position < out[j].Position })
	return out, nil
}

func (f *fakeStore) CountCampaignSteps(ctx context.Context, orgID, campaignID string) (int64, error) {
	rows, err := f.ListCampaignSteps(ctx, orgID, campaignID)
	return int64(len(rows)), err
}

func (f *fakeStore) GetCampaignStep(_ context.Context, orgID, id string) (*store.GtmCampaignStep, error) {
	r, ok := f.st().steps[id]
	if !ok || r.OrgID != orgID {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

// CreateCampaignSteps refuses a step of a campaign the org does not have, as
// the composite foreign key does.
func (f *fakeStore) CreateCampaignSteps(_ context.Context, rows []*store.GtmCampaignStep) error {
	for _, r := range rows {
		if c, ok := f.campaigns[r.CampaignID]; !ok || c.OrgID != r.OrgID {
			return &LinkError{Field: "campaign_id"}
		}
	}
	for _, r := range rows {
		if r.ID == "" {
			r.ID = f.nextID()
		}
		c := *r
		f.st().steps[r.ID] = &c
	}
	return nil
}

func (f *fakeStore) UpdateCampaignStep(_ context.Context, row *store.GtmCampaignStep, expected int32) error {
	cur, ok := f.st().steps[row.ID]
	if !ok || cur.OrgID != row.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	c := *row
	c.CampaignID = cur.CampaignID
	c.Revision = expected + 1
	f.st().steps[row.ID] = &c
	return nil
}
