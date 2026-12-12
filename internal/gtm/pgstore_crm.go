// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/store"
)

// --- CRM outbox ---

func (p pgStore) CreateCRMOutbox(ctx context.Context, row *store.GtmCrmOutbox) error {
	return classifyCRM(store.CreateGtmCrmOutbox(ctx, p.db, row), "create gtm crm outbox row")
}

func (p pgStore) ListCRMOutbox(ctx context.Context, orgID string, status CRMOutboxStatus, limit, offset int) ([]*store.GtmCrmOutbox, error) {
	rows, err := store.ListGtmCrmOutbox(ctx, p.db,
		orm.WhereEq(store.GtmCrmOutboxFieldOrgID, orgID),
		orm.WhereEq(store.GtmCrmOutboxFieldStatus, string(status)),
		orm.WithOrderBy("created_at ASC, id ASC", orm.Asc), pageOpts(limit, offset))
	if err != nil {
		return nil, fmt.Errorf("list gtm crm outbox: %w", err)
	}
	return rows, nil
}

func (p pgStore) GetCRMOutbox(ctx context.Context, orgID, id string) (*store.GtmCrmOutbox, error) {
	rows, err := store.ListGtmCrmOutbox(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm crm outbox row")
}

// SettleCRMOutbox writes row's sync state while the stored row is still in
// status from at attempts (ErrRevisionConflict otherwise).
func (p pgStore) SettleCRMOutbox(ctx context.Context, row *store.GtmCrmOutbox, from CRMOutboxStatus, attempts int32) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_crm_outbox
		SET status = $1, attempts = $2, last_error = $3, crm_system = $4, crm_ref = $5, done_at = $6, updated_at = $7, skipped_by = $12
		WHERE org_id = $8 AND id = $9 AND status = $10 AND attempts = $11`,
		row.Status, row.Attempts, row.LastError, row.CrmSystem, row.CrmRef, row.DoneAt, row.UpdatedAt,
		row.OrgID, row.ID, string(from), attempts, row.SkippedBy)
	if err != nil {
		return classifyCRM(err, "settle gtm crm outbox row")
	}
	n, err := res.RowsAffected()
	return updated(n, err, "settle gtm crm outbox row")
}

func (p pgStore) HasPendingCRMOutbox(ctx context.Context, orgID string, kind CRMOutboxKind, contactID string) (bool, error) {
	n, err := store.CountGtmCrmOutbox(ctx, p.db,
		orm.WhereEq(store.GtmCrmOutboxFieldOrgID, orgID),
		orm.WhereEq(store.GtmCrmOutboxFieldKind, string(kind)),
		orm.WhereEq(store.GtmCrmOutboxFieldContactID, contactID),
		orm.WhereEq(store.GtmCrmOutboxFieldStatus, string(CRMPending)))
	if err != nil {
		return false, fmt.Errorf("count gtm crm outbox: %w", err)
	}
	return n > 0, nil
}

func (p pgStore) ListCRMOutboxFor(ctx context.Context, orgID string, status CRMOutboxStatus, contactID, accountID string, limit int) ([]*store.GtmCrmOutbox, error) {
	var rows []*store.GtmCrmOutbox
	q := p.db.Bun().NewSelect().Model(&rows).Where("org_id = ?", orgID).Where("status = ?", string(status))
	switch {
	case contactID != "":
		q = q.Where("contact_id = ?", contactID)
	case accountID != "":
		q = q.Where("(account_id = ? OR contact_id IN (SELECT id FROM gtm_contacts WHERE org_id = ? AND account_id = ?))", accountID, orgID, accountID)
	default:
		return nil, nil
	}
	if err := q.OrderExpr("created_at ASC, id ASC").Limit(int64(limit)).Scan(ctx); err != nil {
		return nil, fmt.Errorf("list gtm crm outbox for a record: %w", err)
	}
	return rows, nil
}

// SetContactCRMID records a contact's CRM record id; no revision, no
// updated_at (it is the CRM's id, not an edit).
func (p pgStore) SetContactCRMID(ctx context.Context, orgID, id, system, crmID string) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_contacts SET crm_system = $1, crm_id = $2 WHERE org_id = $3 AND id = $4`,
		system, crmID, orgID, id)
	return deleted(res, err, "set gtm contact crm id")
}

// SetAccountCRMID is SetContactCRMID for an account.
func (p pgStore) SetAccountCRMID(ctx context.Context, orgID, id, system, crmID string) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_accounts SET crm_system = $1, crm_id = $2 WHERE org_id = $3 AND id = $4`,
		system, crmID, orgID, id)
	return deleted(res, err, "set gtm account crm id")
}

// --- CRM connectors ---

func (p pgStore) ListCRMConnectors(ctx context.Context, orgID string) ([]*store.GtmCrmConnector, error) {
	rows, err := store.ListGtmCrmConnector(ctx, p.db,
		orm.WhereEq(store.GtmCrmConnectorFieldOrgID, orgID),
		orm.WithOrderBy("name ASC, id ASC", orm.Asc),
		orm.WithLimit(MaxCRMConnectors+len(defaultCRMConnectors)))
	if err != nil {
		return nil, fmt.Errorf("list gtm crm connectors: %w", err)
	}
	return rows, nil
}

func (p pgStore) GetCRMConnector(ctx context.Context, orgID, id string) (*store.GtmCrmConnector, error) {
	rows, err := store.ListGtmCrmConnector(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm crm connector")
}

func (p pgStore) GetEnabledCRMConnector(ctx context.Context, orgID string) (*store.GtmCrmConnector, error) {
	rows, err := store.ListGtmCrmConnector(ctx, p.db,
		orm.WhereEq(store.GtmCrmConnectorFieldOrgID, orgID),
		orm.WhereEq(store.GtmCrmConnectorFieldEnabled, true),
		orm.WithLimit(1))
	return one(rows, err, "gtm crm connector")
}

// SeedCRMConnector inserts a seeded row unless the org holds its seed key
// or its name already.
func (p pgStore) SeedCRMConnector(ctx context.Context, row *store.GtmCrmConnector) error {
	_, err := p.db.Bun().NewInsert().Model(row).On("CONFLICT DO NOTHING").Exec(ctx)
	return classifyCRM(err, "seed gtm crm connector")
}

// RefreshSeededCRMConnector rewrites a seeded row's content while it is
// still SEED and of an older seed_version; whether it is enabled is kept.
func (p pgStore) RefreshSeededCRMConnector(ctx context.Context, row *store.GtmCrmConnector) error {
	_, err := p.db.Exec(ctx, `UPDATE gtm_crm_connectors
		SET name = $1, kind = $2, server_or_integration = $3, crm_system = $4, mapping = $5, instructions_md = $6,
		    seed_version = $7, revision = revision + 1, updated_at = $8
		WHERE org_id = $9 AND seed_key = $10 AND source = $11 AND seed_version < $7`,
		row.Name, row.Kind, row.ServerOrIntegration, row.CrmSystem, string(row.Mapping), row.InstructionsMd,
		row.SeedVersion, row.UpdatedAt, row.OrgID, row.SeedKey, string(CRMConnectorSeed))
	return classifyCRM(err, "refresh gtm crm connector")
}

func (p pgStore) CreateCRMConnector(ctx context.Context, row *store.GtmCrmConnector) error {
	return classifyCRM(store.CreateGtmCrmConnector(ctx, p.db, row), "create gtm crm connector")
}

// crmConnectorUpdateCols are a person's edit's columns: updated_at is
// stamped by the write (the ORM refuses it in a mask), and setup_state is
// the setup's alone.
var crmConnectorUpdateCols = []string{
	store.GtmCrmConnectorFieldName, store.GtmCrmConnectorFieldKind, store.GtmCrmConnectorFieldServerOrIntegration,
	store.GtmCrmConnectorFieldCrmSystem, store.GtmCrmConnectorFieldMapping, store.GtmCrmConnectorFieldInstructionsMd,
	store.GtmCrmConnectorFieldEnabled, store.GtmCrmConnectorFieldSource, store.GtmCrmConnectorFieldRevision,
	store.GtmCrmConnectorFieldUpdatedBy,
}

func (p pgStore) UpdateCRMConnector(ctx context.Context, row *store.GtmCrmConnector, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmCrmConnectorWhere(ctx, p.db, &v, crmConnectorUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	if err != nil {
		return classifyCRM(err, "update gtm crm connector")
	}
	return updated(n, nil, "update gtm crm connector")
}

// DisableOtherCRMConnectors turns off the org's enabled connector but
// keepID, so keepID can be the one.
func (p pgStore) DisableOtherCRMConnectors(ctx context.Context, orgID, keepID string) error {
	_, err := p.db.Exec(ctx, `UPDATE gtm_crm_connectors SET enabled = false, revision = revision + 1
		WHERE org_id = $1 AND enabled AND id <> $2`, orgID, keepID)
	return classifyCRM(err, "disable gtm crm connectors")
}

// SetCRMConnectorSetupState writes a connector's setup_state alone: no
// revision, since it is the CRM's state, not a person's edit.
func (p pgStore) SetCRMConnectorSetupState(ctx context.Context, orgID, id string, state json.RawMessage) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_crm_connectors SET setup_state = $1 WHERE org_id = $2 AND id = $3`,
		string(state), orgID, id)
	if err != nil {
		return classifyCRM(err, "set gtm crm connector setup state")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return classifyCRM(err, "set gtm crm connector setup state")
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- org settings ---

func (p pgStore) GetOrgSettings(ctx context.Context, orgID string) (*store.GtmOrgSetting, error) {
	rows, err := store.ListGtmOrgSetting(ctx, p.db, orm.WhereEq(store.GtmOrgSettingFieldOrgID, orgID), orm.WithLimit(1))
	return one(rows, err, "gtm org settings")
}

// orgSettingCols are what PutOrgSettings writes: every setting but the
// event preferences (PutEventPreferences').
var orgSettingCols = []string{
	store.GtmOrgSettingFieldCrmIncludeBodies, store.GtmOrgSettingFieldUtmTaggingEnabled,
	store.GtmOrgSettingFieldUtmSkipChannelTypes, store.GtmOrgSettingFieldUtmEmailContent,
	store.GtmOrgSettingFieldUpdatedBy, store.GtmOrgSettingFieldRevision,
}

// PutOrgSettings inserts the org's settings (expected 0) or rewrites them
// at revision expected; either finding another is ErrRevisionConflict.
func (p pgStore) PutOrgSettings(ctx context.Context, row *store.GtmOrgSetting, expected int32) error {
	if expected == 0 {
		v := store.GtmOrgSetting{
			OrgID: row.OrgID, CrmIncludeBodies: row.CrmIncludeBodies,
			UtmTaggingEnabled: row.UtmTaggingEnabled, UtmSkipChannelTypes: nonNil(row.UtmSkipChannelTypes), UtmEmailContent: utmEmailContent(row),
			UpdatedBy: row.UpdatedBy, CreatedAt: row.UpdatedAt, UpdatedAt: row.UpdatedAt, Revision: 1,
			EventHomeCities: []string{}, EventFlagships: []string{}, EventTopics: []string{},
		}
		err := store.CreateGtmOrgSetting(ctx, p.db, &v)
		if orm.IsUniqueViolation(err) {
			// The org's row appeared since the read: someone else wrote first.
			return ErrRevisionConflict
		}
		return classifyCRM(err, "create gtm org settings")
	}
	v := *row
	v.UtmSkipChannelTypes, v.UtmEmailContent = nonNil(row.UtmSkipChannelTypes), utmEmailContent(row)
	v.Revision = expected + 1
	n, err := store.UpdateGtmOrgSettingWhere(ctx, p.db, &v, orgSettingCols,
		orm.WhereEq(store.GtmOrgSettingFieldOrgID, row.OrgID),
		orm.WhereEq(store.GtmOrgSettingFieldRevision, expected))
	return updated(n, err, "update gtm org settings")
}

// utmEmailContent is row's utm_email_content, the default for a row that
// names none.
func utmEmailContent(row *store.GtmOrgSetting) string {
	if row.UtmEmailContent == "" {
		return string(UTMEmailContentCampaign)
	}
	return row.UtmEmailContent
}

// classifyCRM is classify for the CRM tables: a link to a row the org
// does not have is a *LinkError, a connector name it holds
// ErrCRMConnectorExists.
func classifyCRM(err error, op string) error {
	if err == nil {
		return nil
	}
	switch orm.ConstraintName(err) {
	case store.GtmCrmOutboxConstraintGtmCrmOutboxContactSameOrgFkey:
		return &LinkError{Field: "contact_id"}
	case store.GtmCrmOutboxConstraintGtmCrmOutboxAccountSameOrgFkey:
		return &LinkError{Field: "account_id"}
	case store.GtmCrmOutboxConstraintGtmCrmOutboxItemSameOrgFkey:
		return &LinkError{Field: "item_id"}
	case store.GtmCrmOutboxConstraintGtmCrmOutboxCampaignSameOrgFkey:
		return &LinkError{Field: "campaign_id"}
	case store.GtmCrmConnectorConstraintOrgIDNameKey:
		return ErrCRMConnectorExists
	case store.GtmCrmConnectorConstraintOrgIDEnabledKey:
		return ErrRevisionConflict
	}
	return classify(err, op)
}
