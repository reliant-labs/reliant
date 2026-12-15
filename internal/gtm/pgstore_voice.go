// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/store"
)

// The voice tables: style guides, angles and their proof links, and a
// campaign's angle picks (voice.go, angles.go).

var (
	styleGuideUpdateCols = []string{
		store.GtmStyleGuideFieldGuideMd, store.GtmStyleGuideFieldUpdatedBy, store.GtmStyleGuideFieldRevision,
	}
	angleUpdateCols = []string{
		store.GtmAngleFieldName, store.GtmAngleFieldAudienceMd, store.GtmAngleFieldKeyPoints,
		store.GtmAngleFieldDos, store.GtmAngleFieldDonts, store.GtmAngleFieldStatus,
		store.GtmAngleFieldUpdatedBy, store.GtmAngleFieldRevision,
	}
	campaignAngleUpdateCols = []string{
		store.GtmCampaignAngleFieldAngleID, store.GtmCampaignAngleFieldCleared, store.GtmCampaignAngleFieldUpdatedBy, store.GtmCampaignAngleFieldRevision,
	}
)

// --- style guides ---

func (p pgStore) ListStyleGuides(ctx context.Context, orgID string, scope StyleScope, limit int) ([]*store.GtmStyleGuide, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmStyleGuideFieldOrgID, orgID)}
	if scope != "" {
		opts = append(opts, orm.WhereEq(store.GtmStyleGuideFieldScope, string(scope)))
	}
	opts = append(opts, orm.WithOrderBy("scope ASC, scope_ref ASC", orm.Asc), pageOpts(limit, 0))
	rows, err := store.ListGtmStyleGuide(ctx, p.db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list gtm style guides: %w", err)
	}
	return rows, nil
}

func (p pgStore) GetStyleGuide(ctx context.Context, orgID string, scope StyleScope, ref string) (*store.GtmStyleGuide, error) {
	rows, err := store.ListGtmStyleGuide(ctx, p.db,
		orm.WhereEq(store.GtmStyleGuideFieldOrgID, orgID),
		orm.WhereEq(store.GtmStyleGuideFieldScope, string(scope)),
		orm.WhereEq(store.GtmStyleGuideFieldScopeRef, ref), orm.WithLimit(1))
	return one(rows, err, "gtm style guide")
}

func (p pgStore) CreateStyleGuide(ctx context.Context, row *store.GtmStyleGuide) error {
	return classifyVoice(store.CreateGtmStyleGuide(ctx, p.db, row), "create gtm style guide")
}

func (p pgStore) UpdateStyleGuide(ctx context.Context, row *store.GtmStyleGuide, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmStyleGuideWhere(ctx, p.db, &v, styleGuideUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	if err != nil {
		return classifyVoice(err, "update gtm style guide")
	}
	return updated(n, nil, "update gtm style guide")
}

// --- angles ---

func (p pgStore) ListAngles(ctx context.Context, orgID string, status AngleStatus, limit int) ([]*store.GtmAngle, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmAngleFieldOrgID, orgID)}
	if status != "" {
		opts = append(opts, orm.WhereEq(store.GtmAngleFieldStatus, string(status)))
	}
	opts = append(opts, orm.WithOrderBy("key ASC, id ASC", orm.Asc), pageOpts(limit, 0))
	rows, err := store.ListGtmAngle(ctx, p.db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list gtm angles: %w", err)
	}
	return rows, nil
}

func (p pgStore) CountAngles(ctx context.Context, orgID string) (int64, error) {
	n, err := store.CountGtmAngle(ctx, p.db, orm.WhereEq(store.GtmAngleFieldOrgID, orgID))
	if err != nil {
		return 0, fmt.Errorf("count gtm angles: %w", err)
	}
	return n, nil
}

func (p pgStore) GetAngle(ctx context.Context, orgID, id string) (*store.GtmAngle, error) {
	rows, err := store.ListGtmAngle(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm angle")
}

func (p pgStore) CreateAngle(ctx context.Context, row *store.GtmAngle) error {
	return classifyVoice(store.CreateGtmAngle(ctx, p.db, row), "create gtm angle")
}

func (p pgStore) UpdateAngle(ctx context.Context, row *store.GtmAngle, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmAngleWhere(ctx, p.db, &v, angleUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	if err != nil {
		return classifyVoice(err, "update gtm angle")
	}
	return updated(n, nil, "update gtm angle")
}

func (p pgStore) ListAngleClaims(ctx context.Context, orgID string, angleIDs []string) ([]*store.GtmAngleClaim, error) {
	if len(angleIDs) == 0 {
		return nil, nil
	}
	rows, err := store.ListGtmAngleClaim(ctx, p.db,
		orm.WhereEq(store.GtmAngleClaimFieldOrgID, orgID),
		orm.WhereIn(store.GtmAngleClaimFieldAngleID, angleIDs),
		orm.WithOrderBy("angle_id ASC, position ASC", orm.Asc))
	if err != nil {
		return nil, fmt.Errorf("list gtm angle claims: %w", err)
	}
	return rows, nil
}

func (p pgStore) ReplaceAngleClaims(ctx context.Context, orgID, angleID string, rows []*store.GtmAngleClaim) error {
	if _, err := p.db.Bun().NewDelete().Model((*store.GtmAngleClaim)(nil)).
		Where("? = ?", bun.Ident(store.GtmAngleClaimFieldOrgID), orgID).
		Where("? = ?", bun.Ident(store.GtmAngleClaimFieldAngleID), angleID).
		Exec(ctx); err != nil {
		return classifyVoice(err, "replace gtm angle claims")
	}
	if len(rows) == 0 {
		return nil
	}
	_, err := p.db.Bun().NewInsert().Model(&rows).Exec(ctx)
	return classifyVoice(err, "replace gtm angle claims")
}

func (p pgStore) ListClaimsByID(ctx context.Context, orgID string, ids []string) ([]*store.GtmClaim, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := store.ListGtmClaim(ctx, p.db,
		orm.WhereEq(store.GtmClaimFieldOrgID, orgID),
		orm.WhereIn(store.GtmClaimFieldID, ids))
	if err != nil {
		return nil, fmt.Errorf("list gtm claims by id: %w", err)
	}
	return rows, nil
}

// --- campaign angle picks ---

func (p pgStore) GetCampaignAngle(ctx context.Context, orgID, campaignID, segment string) (*store.GtmCampaignAngle, error) {
	rows, err := store.ListGtmCampaignAngle(ctx, p.db,
		orm.WhereEq(store.GtmCampaignAngleFieldOrgID, orgID),
		orm.WhereEq(store.GtmCampaignAngleFieldCampaignID, campaignID),
		orm.WhereEq(store.GtmCampaignAngleFieldSegment, segment), orm.WithLimit(1))
	return one(rows, err, "gtm campaign angle")
}

func (p pgStore) CreateCampaignAngle(ctx context.Context, row *store.GtmCampaignAngle) error {
	return classifyVoice(store.CreateGtmCampaignAngle(ctx, p.db, row), "create gtm campaign angle")
}

func (p pgStore) UpdateCampaignAngle(ctx context.Context, row *store.GtmCampaignAngle, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmCampaignAngleWhere(ctx, p.db, &v, campaignAngleUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	if err != nil {
		return classifyVoice(err, "update gtm campaign angle")
	}
	return updated(n, nil, "update gtm campaign angle")
}

func (p pgStore) DeleteCampaignAngle(ctx context.Context, orgID, campaignID, segment string, expected int32) error {
	res, err := p.db.Bun().NewDelete().Model((*store.GtmCampaignAngle)(nil)).
		Where("? = ?", bun.Ident(store.GtmCampaignAngleFieldOrgID), orgID).
		Where("? = ?", bun.Ident(store.GtmCampaignAngleFieldCampaignID), campaignID).
		Where("? = ?", bun.Ident(store.GtmCampaignAngleFieldSegment), segment).
		Where("? = ?", bun.Ident(store.GtmCampaignAngleFieldRevision), expected).
		Exec(ctx)
	if err != nil {
		return classifyVoice(err, "delete gtm campaign angle")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete gtm campaign angle: %w", err)
	}
	return updated(n, nil, "delete gtm campaign angle")
}

// classifyVoice is classify for these tables: a link to an angle, claim or
// campaign the org does not have is a *LinkError; an angle key the org
// holds is ErrAngleExists; a scope the org holds a guide for (a create that
// lost a race) is ErrRevisionConflict, as a positioning's.
func classifyVoice(err error, op string) error {
	if err == nil {
		return nil
	}
	switch orm.ConstraintName(err) {
	case store.GtmAngleClaimConstraintAngleSameOrgFkey, store.GtmCampaignAngleConstraintAngleSameOrgFkey:
		return &LinkError{Field: "angle_id"}
	case store.GtmAngleClaimConstraintClaimSameOrgFkey:
		return &LinkError{Field: "claim_ids"}
	case store.GtmCampaignAngleConstraintCampaignSameOrgFkey:
		return &LinkError{Field: "campaign_id"}
	case store.GtmAngleConstraintOrgIDKeyKey:
		return ErrAngleExists
	case store.GtmStyleGuideConstraintOrgIDScopeScopeRefKey, store.GtmCampaignAngleConstraintOrgIDCampaignIDSegmentKey:
		return ErrRevisionConflict
	}
	return classify(err, op)
}
