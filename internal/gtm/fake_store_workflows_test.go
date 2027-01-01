// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"sort"

	"github.com/reliant-labs/reliant/internal/store"
)

// The linked-workflow half of fakeStore.

type fakeWorkflows struct {
	links     []*store.GtmCampaignWorkflow
	templates map[string]*store.GtmWorkflowTemplate
}

func (f *fakeStore) wf() *fakeWorkflows {
	if f.wfs == nil {
		f.wfs = &fakeWorkflows{templates: map[string]*store.GtmWorkflowTemplate{}}
	}
	return f.wfs
}

func (f *fakeStore) ListCampaignWorkflows(_ context.Context, orgID, campaignID string) ([]*store.GtmCampaignWorkflow, error) {
	var out []*store.GtmCampaignWorkflow
	for _, l := range f.wf().links {
		if l.OrgID == orgID && l.CampaignID == campaignID {
			c := *l
			out = append(out, &c)
		}
	}
	return out, nil
}

func (f *fakeStore) ListWorkflowLinks(_ context.Context, orgID string, limit int) ([]WorkflowLink, error) {
	var out []WorkflowLink
	for _, l := range f.wf().links {
		if l.OrgID == orgID && len(out) < limit {
			out = append(out, WorkflowLink{WorkflowID: l.WorkflowID, CampaignID: l.CampaignID, CampaignName: f.campaigns[l.CampaignID].Name, Purpose: WorkflowPurpose(l.Purpose), Label: l.Label})
		}
	}
	return out, nil
}

func (f *fakeStore) CampaignNames(_ context.Context, orgID string, ids []string) (map[string]string, error) {
	out := map[string]string{}
	for _, id := range ids {
		if c, ok := f.campaigns[id]; ok && c.OrgID == orgID {
			out[id] = c.Name
		}
	}
	return out, nil
}

func (f *fakeStore) CountCampaignWorkflows(ctx context.Context, orgID, campaignID string) (int64, error) {
	rows, _ := f.ListCampaignWorkflows(ctx, orgID, campaignID)
	return int64(len(rows)), nil
}

func (f *fakeStore) GetCampaignWorkflow(ctx context.Context, orgID, campaignID, workflowID string) (*store.GtmCampaignWorkflow, error) {
	rows, _ := f.ListCampaignWorkflows(ctx, orgID, campaignID)
	for _, r := range rows {
		if r.WorkflowID == workflowID {
			return r, nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeStore) CreateCampaignWorkflow(_ context.Context, row *store.GtmCampaignWorkflow) error {
	if c, ok := f.campaigns[row.CampaignID]; !ok || c.OrgID != row.OrgID {
		return &LinkError{Field: "campaign_id"}
	}
	c := *row
	f.wf().links = append(f.wf().links, &c)
	return nil
}

func (f *fakeStore) DeleteCampaignWorkflow(_ context.Context, orgID, campaignID, workflowID string) (bool, error) {
	w := f.wf()
	for i, l := range w.links {
		if l.OrgID == orgID && l.CampaignID == campaignID && l.WorkflowID == workflowID {
			w.links = append(w.links[:i], w.links[i+1:]...)
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeStore) ListWorkflowTemplates(_ context.Context, orgID string) ([]*store.GtmWorkflowTemplate, error) {
	var out []*store.GtmWorkflowTemplate
	for _, t := range f.wf().templates {
		if t.OrgID == orgID {
			c := *t
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (f *fakeStore) GetWorkflowTemplate(_ context.Context, orgID, id string) (*store.GtmWorkflowTemplate, error) {
	t, ok := f.wf().templates[id]
	if !ok || t.OrgID != orgID {
		return nil, ErrNotFound
	}
	c := *t
	return &c, nil
}

func (f *fakeStore) GetWorkflowTemplateByKey(ctx context.Context, orgID, key string) (*store.GtmWorkflowTemplate, error) {
	rows, _ := f.ListWorkflowTemplates(ctx, orgID)
	for _, r := range rows {
		if r.Key == key {
			return r, nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeStore) SeedWorkflowTemplates(ctx context.Context, rows []*store.GtmWorkflowTemplate) error {
	for _, r := range rows {
		if _, err := f.GetWorkflowTemplateByKey(ctx, r.OrgID, r.Key); err == nil {
			continue
		}
		c := *r
		f.wf().templates[c.ID] = &c
	}
	return nil
}

func (f *fakeStore) RefreshSeededWorkflowTemplate(ctx context.Context, row *store.GtmWorkflowTemplate) error {
	for _, t := range f.wf().templates {
		if t.OrgID == row.OrgID && t.Key == row.Key && t.Source == string(WorkflowTemplateSeed) && t.SeedVersion < row.SeedVersion {
			t.Name, t.Purpose, t.DescriptionMd, t.Definition, t.NeedsMCP = row.Name, row.Purpose, row.DescriptionMd, row.Definition, row.NeedsMCP
			t.SeedVersion, t.Revision, t.UpdatedAt = row.SeedVersion, t.Revision+1, row.UpdatedAt
		}
	}
	return nil
}

func (f *fakeStore) CreateWorkflowTemplate(ctx context.Context, row *store.GtmWorkflowTemplate) error {
	if _, err := f.GetWorkflowTemplateByKey(ctx, row.OrgID, row.Key); err == nil {
		return ErrWorkflowTemplateExists
	}
	c := *row
	f.wf().templates[c.ID] = &c
	return nil
}

func (f *fakeStore) UpdateWorkflowTemplate(_ context.Context, row *store.GtmWorkflowTemplate, expected int32) error {
	t, ok := f.wf().templates[row.ID]
	if !ok || t.OrgID != row.OrgID || t.Revision != expected {
		return ErrRevisionConflict
	}
	c := *row
	c.Key, c.CreatedAt, c.SeedVersion = t.Key, t.CreatedAt, t.SeedVersion
	c.Revision = expected + 1
	f.wf().templates[row.ID] = &c
	return nil
}
