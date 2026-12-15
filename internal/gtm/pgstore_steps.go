// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/store"
)

// The campaign steps tables: templates and steps (steps.go, templates.go).

var (
	campaignTemplateUpdateCols = []string{
		store.GtmCampaignTemplateFieldName, store.GtmCampaignTemplateFieldDescriptionMd,
		store.GtmCampaignTemplateFieldSteps, store.GtmCampaignTemplateFieldDefaultFormats,
		store.GtmCampaignTemplateFieldUpdatedBy, store.GtmCampaignTemplateFieldRevision,
	}
	campaignStepUpdateCols = []string{
		store.GtmCampaignStepFieldPosition, store.GtmCampaignStepFieldTitle, store.GtmCampaignStepFieldDescriptionMd,
		store.GtmCampaignStepFieldKind, store.GtmCampaignStepFieldStatus, store.GtmCampaignStepFieldNote,
		store.GtmCampaignStepFieldDoneBy, store.GtmCampaignStepFieldDoneAt, store.GtmCampaignStepFieldUpdatedBy,
		store.GtmCampaignStepFieldRevision,
	}
)

// --- templates ---

func (p pgStore) ListCampaignTemplates(ctx context.Context, orgID string, limit int) ([]*store.GtmCampaignTemplate, error) {
	rows, err := store.ListGtmCampaignTemplate(ctx, p.db,
		orm.WhereEq(store.GtmCampaignTemplateFieldOrgID, orgID),
		orm.WithOrderBy("key ASC, id ASC", orm.Asc), pageOpts(limit, 0))
	if err != nil {
		return nil, fmt.Errorf("list gtm campaign templates: %w", err)
	}
	return rows, nil
}

func (p pgStore) CountCampaignTemplates(ctx context.Context, orgID string) (int64, error) {
	n, err := store.CountGtmCampaignTemplate(ctx, p.db, orm.WhereEq(store.GtmCampaignTemplateFieldOrgID, orgID))
	if err != nil {
		return 0, fmt.Errorf("count gtm campaign templates: %w", err)
	}
	return n, nil
}

func (p pgStore) GetCampaignTemplateByKey(ctx context.Context, orgID, key string) (*store.GtmCampaignTemplate, error) {
	rows, err := store.ListGtmCampaignTemplate(ctx, p.db,
		orm.WhereEq(store.GtmCampaignTemplateFieldOrgID, orgID),
		orm.WhereEq(store.GtmCampaignTemplateFieldKey, key), orm.WithLimit(1))
	return one(rows, err, "gtm campaign template")
}

func (p pgStore) SeedCampaignTemplates(ctx context.Context, rows []*store.GtmCampaignTemplate) error {
	if len(rows) == 0 {
		return nil
	}
	_, err := p.db.Bun().NewInsert().Model(&rows).On("CONFLICT (org_id, key) DO NOTHING").Exec(ctx)
	return classifySteps(err, "seed gtm campaign templates")
}

func (p pgStore) CreateCampaignTemplate(ctx context.Context, row *store.GtmCampaignTemplate) error {
	return classifySteps(store.CreateGtmCampaignTemplate(ctx, p.db, row), "create gtm campaign template")
}

func (p pgStore) UpdateCampaignTemplate(ctx context.Context, row *store.GtmCampaignTemplate, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmCampaignTemplateWhere(ctx, p.db, &v, campaignTemplateUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	if err != nil {
		return classifySteps(err, "update gtm campaign template")
	}
	return updated(n, nil, "update gtm campaign template")
}

// --- steps ---

func (p pgStore) ListCampaignSteps(ctx context.Context, orgID, campaignID string) ([]*store.GtmCampaignStep, error) {
	rows, err := store.ListGtmCampaignStep(ctx, p.db,
		orm.WhereEq(store.GtmCampaignStepFieldOrgID, orgID),
		orm.WhereEq(store.GtmCampaignStepFieldCampaignID, campaignID),
		orm.WithOrderBy("position ASC, id ASC", orm.Asc))
	if err != nil {
		return nil, fmt.Errorf("list gtm campaign steps: %w", err)
	}
	return rows, nil
}

func (p pgStore) CountCampaignSteps(ctx context.Context, orgID, campaignID string) (int64, error) {
	n, err := store.CountGtmCampaignStep(ctx, p.db,
		orm.WhereEq(store.GtmCampaignStepFieldOrgID, orgID),
		orm.WhereEq(store.GtmCampaignStepFieldCampaignID, campaignID))
	if err != nil {
		return 0, fmt.Errorf("count gtm campaign steps: %w", err)
	}
	return n, nil
}

func (p pgStore) GetCampaignStep(ctx context.Context, orgID, id string) (*store.GtmCampaignStep, error) {
	rows, err := store.ListGtmCampaignStep(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm campaign step")
}

func (p pgStore) CreateCampaignSteps(ctx context.Context, rows []*store.GtmCampaignStep) error {
	if len(rows) == 0 {
		return nil
	}
	_, err := p.db.Bun().NewInsert().Model(&rows).Exec(ctx)
	return classifySteps(err, "create gtm campaign steps")
}

func (p pgStore) UpdateCampaignStep(ctx context.Context, row *store.GtmCampaignStep, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmCampaignStepWhere(ctx, p.db, &v, campaignStepUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	if err != nil {
		return classifySteps(err, "update gtm campaign step")
	}
	return updated(n, nil, "update gtm campaign step")
}

// classifySteps is classify for these tables: a step of a campaign the org
// does not have is a *LinkError, and a template key the org already holds
// (a create that lost a race) is ErrRevisionConflict, as a positioning's.
func classifySteps(err error, op string) error {
	if err == nil {
		return nil
	}
	switch orm.ConstraintName(err) {
	case store.GtmCampaignStepConstraintCampaignSameOrgFkey:
		return &LinkError{Field: "campaign_id"}
	case store.GtmCampaignTemplateConstraintOrgIDKeyKey:
		return ErrRevisionConflict
	}
	return classify(err, op)
}
