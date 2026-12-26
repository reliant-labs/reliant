// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/store"
)

// The prospects tables: accounts, contacts and campaign contacts
// (prospects.go).

var (
	accountUpdateCols = []string{
		store.GtmAccountFieldName, store.GtmAccountFieldDomain, store.GtmAccountFieldWebsite,
		store.GtmAccountFieldNotesMd, store.GtmAccountFieldResearchMd, store.GtmAccountFieldSource,
		store.GtmAccountFieldSourceRef, store.GtmAccountFieldSourceURL, store.GtmAccountFieldCrmSystem,
		store.GtmAccountFieldCrmID, store.GtmAccountFieldUpdatedBy, store.GtmAccountFieldRevision,
	}
	contactUpdateCols = []string{
		store.GtmContactFieldAccountID, store.GtmContactFieldName, store.GtmContactFieldTitle, store.GtmContactFieldEmail,
		store.GtmContactFieldLinkedinURL, store.GtmContactFieldSegment, store.GtmContactFieldNotesMd,
		store.GtmContactFieldResearchMd, store.GtmContactFieldSource, store.GtmContactFieldSourceRef,
		store.GtmContactFieldSourceURL, store.GtmContactFieldCrmSystem, store.GtmContactFieldCrmID,
		store.GtmContactFieldUpdatedBy, store.GtmContactFieldRevision,
	}
	campaignContactUpdateCols = []string{
		store.GtmCampaignContactFieldStatus, store.GtmCampaignContactFieldStatusReason,
		store.GtmCampaignContactFieldLastItemID, store.GtmCampaignContactFieldStatusChangedBy,
		store.GtmCampaignContactFieldStatusChangedByKind, store.GtmCampaignContactFieldStatusChangedAt,
		store.GtmCampaignContactFieldRevision,
	}
)

// --- accounts ---

func (p pgStore) ListAccounts(ctx context.Context, f AccountFilter) ([]*store.GtmAccount, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmAccountFieldOrgID, f.OrgID)}
	if f.Search != "" {
		opts = append(opts, orm.WhereILikeAny([]string{store.GtmAccountFieldName, store.GtmAccountFieldDomain}, "%"+orm.EscapeLike(f.Search)+"%"))
	}
	opts = append(opts, newestFirst, pageOpts(f.Limit, f.Offset))
	rows, err := store.ListGtmAccount(ctx, p.db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list gtm accounts: %w", err)
	}
	return rows, nil
}

func (p pgStore) GetAccount(ctx context.Context, orgID, id string) (*store.GtmAccount, error) {
	rows, err := store.ListGtmAccount(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm account")
}

func (p pgStore) GetAccountsByID(ctx context.Context, orgID string, ids []string) ([]*store.GtmAccount, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := store.ListGtmAccount(ctx, p.db, orm.WhereEq(store.GtmAccountFieldOrgID, orgID), orm.WhereIn(store.GtmAccountFieldID, ids))
	if err != nil {
		return nil, fmt.Errorf("get gtm accounts: %w", err)
	}
	return rows, nil
}

func (p pgStore) GetAccountByDomain(ctx context.Context, orgID, domain string) (*store.GtmAccount, error) {
	rows, err := store.ListGtmAccount(ctx, p.db,
		orm.WhereEq(store.GtmAccountFieldOrgID, orgID), orm.WhereEq(store.GtmAccountFieldDomain, domain), orm.WithLimit(1))
	return one(rows, err, "gtm account")
}

func (p pgStore) FindAccountByName(ctx context.Context, orgID, name string) (*store.GtmAccount, error) {
	rows, err := store.ListGtmAccount(ctx, p.db,
		orm.WhereEq(store.GtmAccountFieldOrgID, orgID), orm.WhereEq(store.GtmAccountFieldDomain, ""),
		sameName(store.GtmAccountFieldName, name), oldestFirst, orm.WithLimit(1))
	return one(rows, err, "gtm account")
}

func (p pgStore) CreateAccount(ctx context.Context, row *store.GtmAccount) error {
	return classifyProspectInsert(ctx, store.CreateGtmAccount(ctx, p.db, row), "create gtm account")
}

func (p pgStore) UpdateAccount(ctx context.Context, row *store.GtmAccount, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmAccountWhere(ctx, p.db, &v, accountUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	if err != nil {
		return classifyProspects(err, "update gtm account")
	}
	return updated(n, nil, "update gtm account")
}

// --- contacts ---

func (p pgStore) ListContacts(ctx context.Context, f ContactFilter) ([]*store.GtmContact, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmContactFieldOrgID, f.OrgID)}
	if f.CampaignID != "" {
		campaignID, status := f.CampaignID, string(f.Status)
		opts = append(opts, func(q *bun.SelectQuery) {
			q.Where(`EXISTS (SELECT 1 FROM gtm_campaign_contacts cc
				WHERE cc.org_id = gtm_contacts.org_id AND cc.contact_id = gtm_contacts.id AND cc.campaign_id = ?
				AND (? = '' OR cc.status = ?))`, campaignID, status, status)
		})
	}
	if f.Segment != nil {
		opts = append(opts, orm.WhereEq(store.GtmContactFieldSegment, *f.Segment))
	}
	if f.AccountID != "" {
		opts = append(opts, orm.WhereEq(store.GtmContactFieldAccountID, f.AccountID))
	}
	if f.SourceRef != "" {
		opts = append(opts, orm.WhereEq(store.GtmContactFieldSourceRef, f.SourceRef))
	}
	if f.Search != "" {
		opts = append(opts, orm.WhereILikeAny([]string{store.GtmContactFieldName, store.GtmContactFieldEmail, store.GtmContactFieldTitle},
			"%"+orm.EscapeLike(f.Search)+"%"))
	}
	opts = append(opts, newestFirst, pageOpts(f.Limit, f.Offset))
	rows, err := store.ListGtmContact(ctx, p.db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list gtm contacts: %w", err)
	}
	return rows, nil
}

func (p pgStore) GetContact(ctx context.Context, orgID, id string) (*store.GtmContact, error) {
	rows, err := store.ListGtmContact(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm contact")
}

func (p pgStore) GetContactsByID(ctx context.Context, orgID string, ids []string) ([]*store.GtmContact, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := store.ListGtmContact(ctx, p.db, orm.WhereEq(store.GtmContactFieldOrgID, orgID), orm.WhereIn(store.GtmContactFieldID, ids))
	if err != nil {
		return nil, fmt.Errorf("get gtm contacts: %w", err)
	}
	return rows, nil
}

func (p pgStore) GetContactByEmail(ctx context.Context, orgID, email string) (*store.GtmContact, error) {
	rows, err := store.ListGtmContact(ctx, p.db,
		orm.WhereEq(store.GtmContactFieldOrgID, orgID), orm.WhereEq(store.GtmContactFieldEmail, email), orm.WithLimit(1))
	return one(rows, err, "gtm contact")
}

func (p pgStore) FindContactBySourceRef(ctx context.Context, orgID string, source ProspectSource, ref string) (*store.GtmContact, error) {
	rows, err := store.ListGtmContact(ctx, p.db,
		orm.WhereEq(store.GtmContactFieldOrgID, orgID), orm.WhereEq(store.GtmContactFieldSource, string(source)),
		orm.WhereEq(store.GtmContactFieldSourceRef, ref), oldestFirst, orm.WithLimit(1))
	return one(rows, err, "gtm contact")
}

func (p pgStore) StoredContactSourceRefs(ctx context.Context, orgID string, source ProspectSource, refs []string) ([]string, error) {
	var out []string
	err := p.db.Bun().NewSelect().Model((*store.GtmContact)(nil)).Distinct().
		Column(store.GtmContactFieldSourceRef).
		Where("? = ?", bun.Ident(store.GtmContactFieldOrgID), orgID).
		Where("? = ?", bun.Ident(store.GtmContactFieldSource), string(source)).
		Where("? IN (?)", bun.Ident(store.GtmContactFieldSourceRef), bun.List(refs)).
		Scan(ctx, &out)
	if err != nil {
		return nil, fmt.Errorf("stored gtm contact source refs: %w", err)
	}
	return out, nil
}

func (p pgStore) FindContactByName(ctx context.Context, orgID, accountID, name string) (*store.GtmContact, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmContactFieldOrgID, orgID), sameName(store.GtmContactFieldName, name)}
	if accountID == "" {
		opts = append(opts, orm.WhereIsNull(store.GtmContactFieldAccountID))
	} else {
		opts = append(opts, orm.WhereEq(store.GtmContactFieldAccountID, accountID))
	}
	rows, err := store.ListGtmContact(ctx, p.db, append(opts, oldestFirst, orm.WithLimit(1))...)
	return one(rows, err, "gtm contact")
}

func (p pgStore) CreateContact(ctx context.Context, row *store.GtmContact) error {
	return classifyProspectInsert(ctx, store.CreateGtmContact(ctx, p.db, row), "create gtm contact")
}

func (p pgStore) UpdateContact(ctx context.Context, row *store.GtmContact, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmContactWhere(ctx, p.db, &v, contactUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	if err != nil {
		return classifyProspects(err, "update gtm contact")
	}
	return updated(n, nil, "update gtm contact")
}

// DeleteContact deletes the contact; its campaign rows go with it
// (CASCADE) and its items are unlinked (SET NULL (contact_id)).
func (p pgStore) DeleteContact(ctx context.Context, orgID, id string) error {
	res, err := p.db.Exec(ctx, `DELETE FROM gtm_contacts WHERE org_id = $1 AND id = $2`, orgID, id)
	return deleted(res, err, "delete gtm contact")
}

// --- campaign contacts ---

func (p pgStore) GetCampaignContact(ctx context.Context, orgID, campaignID, contactID string) (*store.GtmCampaignContact, error) {
	rows, err := store.ListGtmCampaignContact(ctx, p.db,
		orm.WhereEq(store.GtmCampaignContactFieldOrgID, orgID), orm.WhereEq(store.GtmCampaignContactFieldCampaignID, campaignID),
		orm.WhereEq(store.GtmCampaignContactFieldContactID, contactID), orm.WithLimit(1))
	return one(rows, err, "gtm campaign contact")
}

func (p pgStore) ListCampaignContacts(ctx context.Context, orgID, campaignID string, contactIDs []string) ([]*store.GtmCampaignContact, error) {
	if len(contactIDs) == 0 {
		return nil, nil
	}
	rows, err := store.ListGtmCampaignContact(ctx, p.db,
		orm.WhereEq(store.GtmCampaignContactFieldOrgID, orgID), orm.WhereEq(store.GtmCampaignContactFieldCampaignID, campaignID),
		orm.WhereIn(store.GtmCampaignContactFieldContactID, contactIDs))
	if err != nil {
		return nil, fmt.Errorf("list gtm campaign contacts: %w", err)
	}
	return rows, nil
}

// gtmCampaignContactsPkey is gtm_campaign_contacts' primary key, Postgres's
// default name (the generated constants name no primary key).
const gtmCampaignContactsPkey = "gtm_campaign_contacts_pkey"

func (p pgStore) CreateCampaignContact(ctx context.Context, row *store.GtmCampaignContact) error {
	err := store.CreateGtmCampaignContact(ctx, p.db, row)
	if batch, _ := ctx.Value(prospectBatchKey{}).(bool); batch && orm.IsUniqueViolation(err) {
		// A batch save's lost race to join the contact: kept for its
		// InTx to re-run (classifyProspectInsert).
		return fmt.Errorf("create gtm campaign contact: %w", err)
	}
	if orm.IsUniqueViolation(err) {
		// The primary key, the table's one unique: the contact joined the
		// campaign since the read.
		return ErrRevisionConflict
	}
	return classifyProspects(err, "create gtm campaign contact")
}

func (p pgStore) UpdateCampaignContact(ctx context.Context, row *store.GtmCampaignContact, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmCampaignContactWhere(ctx, p.db, &v, campaignContactUpdateCols,
		orm.WhereEq(store.GtmCampaignContactFieldOrgID, row.OrgID), orm.WhereEq(store.GtmCampaignContactFieldCampaignID, row.CampaignID),
		orm.WhereEq(store.GtmCampaignContactFieldContactID, row.ContactID), orm.WhereEq(store.GtmCampaignContactFieldRevision, expected))
	if err != nil {
		return classifyProspects(err, "update gtm campaign contact")
	}
	return updated(n, nil, "update gtm campaign contact")
}

func (p pgStore) CampaignContactCounts(ctx context.Context, orgID, campaignID string) ([]ContactCount, error) {
	rows, err := p.db.Query(ctx, `SELECT status, count(*) FROM gtm_campaign_contacts
		WHERE org_id = $1 AND campaign_id = $2 GROUP BY 1 ORDER BY 1`, orgID, campaignID)
	if err != nil {
		return nil, fmt.Errorf("count gtm campaign contacts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []ContactCount
	for rows.Next() {
		var c ContactCount
		var status string
		if err := rows.Scan(&status, &c.Count); err != nil {
			return nil, fmt.Errorf("count gtm campaign contacts: %w", err)
		}
		c.Status = ProspectStatus(status)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count gtm campaign contacts: %w", err)
	}
	return out, nil
}

// --- query pieces ---

var oldestFirst = orm.WithOrderBy("created_at ASC, id ASC", orm.Asc)

// sameName matches col against name, trimmed and case-insensitively.
func sameName(col, name string) orm.QueryOption {
	return func(q *bun.SelectQuery) {
		q.Where("lower(btrim(?)) = lower(btrim(?))", bun.Ident(col), name)
	}
}

// Keep the database diagnostic until the batch transaction's retry boundary.
// Direct writes retain their public duplicate-error classification.
func classifyProspectInsert(ctx context.Context, err error, op string) error {
	if batch, _ := ctx.Value(prospectBatchKey{}).(bool); batch && orm.IsUniqueViolation(err) {
		return fmt.Errorf("%s: %w", op, err)
	}
	return classifyProspects(err, op)
}

// classifyProspects is classify for these tables: a link to an account,
// campaign, contact or item the org does not have is a *LinkError, and a
// domain or an address the org already holds is ErrAccountExists or
// ErrContactExists.
func classifyProspects(err error, op string) error {
	if err == nil {
		return nil
	}
	switch orm.ConstraintName(err) {
	case store.GtmContactConstraintAccountSameOrgFkey:
		return &LinkError{Field: "account_id"}
	case store.GtmCampaignContactConstraintCampaignSameOrgFkey:
		return &LinkError{Field: "campaign_id"}
	case store.GtmCampaignContactConstraintContactSameOrgFkey:
		return &LinkError{Field: "contact_id"}
	case store.GtmCampaignContactConstraintLastItemSameOrgFkey:
		return &LinkError{Field: "last_item_id"}
	case store.GtmAccountConstraintOrgIDDomainKey:
		return ErrAccountExists
	case store.GtmContactConstraintOrgIDEmailKey:
		return ErrContactExists
	case store.GtmContactConstraintOrgIDSourceRefKey:
		return ErrContactSourceRefExists
	}
	return classify(err, op)
}
