// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/store"
)

// The linked-workflow tables: gtm_campaign_workflows, gtm_workflow_templates.

var workflowTemplateUpdateCols = []string{
	store.GtmWorkflowTemplateFieldName, store.GtmWorkflowTemplateFieldPurpose, store.GtmWorkflowTemplateFieldDescriptionMd,
	store.GtmWorkflowTemplateFieldDefinition, store.GtmWorkflowTemplateFieldSource, store.GtmWorkflowTemplateFieldNeedsMCP,
	store.GtmWorkflowTemplateFieldNeedsMachine,
	store.GtmWorkflowTemplateFieldDefaultMachinePoolID, store.GtmWorkflowTemplateFieldUpdatedBy,
	store.GtmWorkflowTemplateFieldRevision,
}

// --- campaign workflows ---

func (p pgStore) ListCampaignWorkflows(ctx context.Context, orgID, campaignID string) ([]*store.GtmCampaignWorkflow, error) {
	rows, err := store.ListGtmCampaignWorkflow(ctx, p.db,
		orm.WhereEq(store.GtmCampaignWorkflowFieldOrgID, orgID),
		orm.WhereEq(store.GtmCampaignWorkflowFieldCampaignID, campaignID),
		orm.WithOrderBy("created_at ASC, id ASC", orm.Asc),
		orm.WithLimit(MaxCampaignWorkflows))
	if err != nil {
		return nil, fmt.Errorf("list gtm campaign workflows: %w", err)
	}
	return rows, nil
}

func (p pgStore) ListWorkflowLinks(ctx context.Context, orgID string, limit int) ([]WorkflowLink, error) {
	var rows []WorkflowLink
	if err := p.db.Bun().NewRaw(`SELECT l.workflow_id, l.campaign_id, c.name AS campaign_name, l.purpose, l.label
		FROM gtm_campaign_workflows l
		JOIN gtm_campaigns c ON c.org_id = l.org_id AND c.id = l.campaign_id
		WHERE l.org_id = ?
		ORDER BY l.created_at DESC, l.id DESC
		LIMIT ?`, orgID, limit).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("list gtm workflow links: %w", err)
	}
	return rows, nil
}

func (p pgStore) CampaignNames(ctx context.Context, orgID string, ids []string) (map[string]string, error) {
	var rows []struct {
		ID   string `bun:"id"`
		Name string `bun:"name"`
	}
	if err := p.db.Bun().NewRaw(`SELECT id, name FROM gtm_campaigns WHERE org_id = ? AND id = ANY(?::text[])`,
		orgID, orm.Arg(ids)).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("list gtm campaign names: %w", err)
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.ID] = r.Name
	}
	return out, nil
}

func (p pgStore) CountCampaignWorkflows(ctx context.Context, orgID, campaignID string) (int64, error) {
	n, err := store.CountGtmCampaignWorkflow(ctx, p.db,
		orm.WhereEq(store.GtmCampaignWorkflowFieldOrgID, orgID),
		orm.WhereEq(store.GtmCampaignWorkflowFieldCampaignID, campaignID))
	if err != nil {
		return 0, fmt.Errorf("count gtm campaign workflows: %w", err)
	}
	return n, nil
}

func (p pgStore) GetCampaignWorkflow(ctx context.Context, orgID, campaignID, workflowID string) (*store.GtmCampaignWorkflow, error) {
	rows, err := store.ListGtmCampaignWorkflow(ctx, p.db,
		orm.WhereEq(store.GtmCampaignWorkflowFieldOrgID, orgID),
		orm.WhereEq(store.GtmCampaignWorkflowFieldCampaignID, campaignID),
		orm.WhereEq(store.GtmCampaignWorkflowFieldWorkflowID, workflowID),
		orm.WithLimit(1))
	return one(rows, err, "gtm campaign workflow")
}

func (p pgStore) CreateCampaignWorkflow(ctx context.Context, row *store.GtmCampaignWorkflow) error {
	return classifyWorkflow(store.CreateGtmCampaignWorkflow(ctx, p.db, row), "create gtm campaign workflow")
}

func (p pgStore) DeleteCampaignWorkflow(ctx context.Context, orgID, campaignID, workflowID string) (bool, error) {
	res, err := p.db.Exec(ctx, `DELETE FROM gtm_campaign_workflows WHERE org_id = $1 AND campaign_id = $2 AND workflow_id = $3`,
		orgID, campaignID, workflowID)
	if err != nil {
		return false, fmt.Errorf("delete gtm campaign workflow: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("delete gtm campaign workflow: %w", err)
	}
	return n > 0, nil
}

// --- workflow templates ---

func (p pgStore) ListWorkflowTemplates(ctx context.Context, orgID string) ([]*store.GtmWorkflowTemplate, error) {
	rows, err := store.ListGtmWorkflowTemplate(ctx, p.db,
		orm.WhereEq(store.GtmWorkflowTemplateFieldOrgID, orgID),
		orm.WithOrderBy("key ASC, id ASC", orm.Asc),
		orm.WithLimit(MaxWorkflowTemplates+len(defaultWorkflowTemplates)))
	if err != nil {
		return nil, fmt.Errorf("list gtm workflow templates: %w", err)
	}
	return rows, nil
}

func (p pgStore) GetWorkflowTemplate(ctx context.Context, orgID, id string) (*store.GtmWorkflowTemplate, error) {
	rows, err := store.ListGtmWorkflowTemplate(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm workflow template")
}

func (p pgStore) GetWorkflowTemplateByKey(ctx context.Context, orgID, key string) (*store.GtmWorkflowTemplate, error) {
	rows, err := store.ListGtmWorkflowTemplate(ctx, p.db,
		orm.WhereEq(store.GtmWorkflowTemplateFieldOrgID, orgID),
		orm.WhereEq(store.GtmWorkflowTemplateFieldKey, key),
		orm.WithLimit(1))
	return one(rows, err, "gtm workflow template")
}

func (p pgStore) SeedWorkflowTemplates(ctx context.Context, rows []*store.GtmWorkflowTemplate) error {
	if len(rows) == 0 {
		return nil
	}
	_, err := p.db.Bun().NewInsert().Model(&rows).On("CONFLICT (org_id, key) DO NOTHING").Exec(ctx)
	return classifyWorkflow(err, "seed gtm workflow templates")
}

// RefreshSeededWorkflowTemplate rewrites the seeded content of row's key
// while the stored row is still SEED and of an older seed_version. The
// default machine pool a person set is kept.
func (p pgStore) RefreshSeededWorkflowTemplate(ctx context.Context, row *store.GtmWorkflowTemplate) error {
	_, err := p.db.Exec(ctx, `UPDATE gtm_workflow_templates
		SET name = $1, purpose = $2, description_md = $3, definition = $4, needs_mcp = $5, needs_machine = $11,
		    seed_version = $6, revision = revision + 1, updated_at = $7
		WHERE org_id = $8 AND key = $9 AND source = $10 AND seed_version < $6`,
		row.Name, row.Purpose, row.DescriptionMd, row.Definition, row.NeedsMCP,
		row.SeedVersion, row.UpdatedAt, row.OrgID, row.Key, string(WorkflowTemplateSeed), row.NeedsMachine)
	return classifyWorkflow(err, "refresh gtm workflow template")
}

func (p pgStore) CreateWorkflowTemplate(ctx context.Context, row *store.GtmWorkflowTemplate) error {
	return classifyWorkflow(store.CreateGtmWorkflowTemplate(ctx, p.db, row), "create gtm workflow template")
}

func (p pgStore) UpdateWorkflowTemplate(ctx context.Context, row *store.GtmWorkflowTemplate, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmWorkflowTemplateWhere(ctx, p.db, &v, workflowTemplateUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	if err != nil {
		return classifyWorkflow(err, "update gtm workflow template")
	}
	return updated(n, nil, "update gtm workflow template")
}

// classifyWorkflow is classify for the linked-workflow tables.
func classifyWorkflow(err error, op string) error {
	switch orm.ConstraintName(err) {
	case store.GtmCampaignWorkflowConstraintCampaignSameOrgFkey:
		return &LinkError{Field: "campaign_id"}
	case store.GtmWorkflowTemplateConstraintOrgIDKeyKey:
		return ErrWorkflowTemplateExists
	}
	return classify(err, op)
}
