// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/store"
)

// The columns an event update writes: everything but the key, the org, its
// source kind and ref (its identity in a feed), its creator, the creation
// stamp and the generated name_norm.
var (
	eventUpdateCols = []string{
		store.GtmEventFieldName, store.GtmEventFieldStartsOn, store.GtmEventFieldEndsOn,
		store.GtmEventFieldStartsAt, store.GtmEventFieldEndsAt, store.GtmEventFieldOnline,
		store.GtmEventFieldCity, store.GtmEventFieldCountry, store.GtmEventFieldVenue,
		store.GtmEventFieldLatitude, store.GtmEventFieldLongitude, store.GtmEventFieldURL,
		store.GtmEventFieldCostMinor, store.GtmEventFieldCurrency, store.GtmEventFieldCostNote,
		store.GtmEventFieldPlacement, store.GtmEventFieldPlacementReason,
		store.GtmEventFieldAudienceFit, store.GtmEventFieldFitReason, store.GtmEventFieldSizeNote,
		store.GtmEventFieldCfpURL, store.GtmEventFieldCfpDeadline,
		store.GtmEventFieldStatus, store.GtmEventFieldStatusReason, store.GtmEventFieldStatusChangedBy,
		store.GtmEventFieldStatusChangedByKind, store.GtmEventFieldStatusChangedAt,
		store.GtmEventFieldCampaignID, store.GtmEventFieldNotesMd, store.GtmEventFieldSourceID,
		store.GtmEventFieldUpdatedBy, store.GtmEventFieldUpdatedByKind, store.GtmEventFieldRevision,
	}
	eventContactUpdateCols = []string{
		store.GtmEventContactFieldRole, store.GtmEventContactFieldNoteMd, store.GtmEventContactFieldFollowUpItemID,
		store.GtmEventContactFieldUpdatedBy, store.GtmEventContactFieldRevision,
	}
	eventSourceUpdateCols = []string{
		store.GtmEventSourceFieldKind, store.GtmEventSourceFieldURL, store.GtmEventSourceFieldLabel,
		store.GtmEventSourceFieldEnabled, store.GtmEventSourceFieldUpdatedBy, store.GtmEventSourceFieldRevision,
	}
	eventPreferenceCols = []string{
		store.GtmOrgSettingFieldEventHomeLabel, store.GtmOrgSettingFieldEventHomeCities,
		store.GtmOrgSettingFieldEventHomeLat, store.GtmOrgSettingFieldEventHomeLon,
		store.GtmOrgSettingFieldEventHomeRadiusKm, store.GtmOrgSettingFieldEventHomeTimeZone,
		store.GtmOrgSettingFieldEventElsewhereRuleMd, store.GtmOrgSettingFieldEventFlagships,
		store.GtmOrgSettingFieldEventTopics,
		store.GtmOrgSettingFieldUpdatedBy, store.GtmOrgSettingFieldRevision,
	}
)

// dateOf is t's calendar day as a DATE literal: the days are compared as
// dates, never as instants in the session's zone.
func dateOf(t time.Time) string { return t.Format(time.DateOnly) }

// sameDay reports whether a and b fall on the same calendar date.
func sameDay(a, b time.Time) bool { return dateOf(a) == dateOf(b) }

// eventOrder is by first day, then name, then id.
var eventOrder = orm.QueryOption(func(q *bun.SelectQuery) {
	q.OrderExpr("? ASC, ? ASC, ? ASC",
		bun.Ident(store.GtmEventFieldStartsOn), bun.Ident(store.GtmEventFieldName), bun.Ident(store.GtmEventFieldID))
})

// --- event preferences ---

func (p pgStore) PutEventPreferences(ctx context.Context, row *store.GtmOrgSetting, expected int32) error {
	v := *row
	if expected == 0 {
		v = store.GtmOrgSetting{
			OrgID:          row.OrgID,
			EventHomeLabel: row.EventHomeLabel, EventHomeCities: row.EventHomeCities,
			EventHomeLat: row.EventHomeLat, EventHomeLon: row.EventHomeLon,
			EventHomeRadiusKm: row.EventHomeRadiusKm, EventHomeTimeZone: row.EventHomeTimeZone,
			EventElsewhereRuleMd: row.EventElsewhereRuleMd,
			EventFlagships:       row.EventFlagships, EventTopics: row.EventTopics,
			UpdatedBy: row.UpdatedBy, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, Revision: 1,
		}
		err := store.CreateGtmOrgSetting(ctx, p.db, &v)
		if orm.IsUniqueViolation(err) {
			// The org's row appeared since the read: someone else wrote first.
			return ErrRevisionConflict
		}
		return classify(err, "create gtm org settings")
	}
	v.Revision = expected + 1
	n, err := store.UpdateGtmOrgSettingWhere(ctx, p.db, &v, eventPreferenceCols,
		orm.WhereEq(store.GtmOrgSettingFieldOrgID, row.OrgID),
		orm.WhereEq(store.GtmOrgSettingFieldRevision, expected))
	return updated(n, err, "update gtm event preferences")
}

// --- events ---

func (p pgStore) ListEvents(ctx context.Context, f EventFilter) ([]*store.GtmEvent, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmEventFieldOrgID, f.OrgID)}
	if len(f.Statuses) > 0 {
		names := make([]string, len(f.Statuses))
		for i, s := range f.Statuses {
			names[i] = string(s)
		}
		opts = append(opts, orm.WhereIn(store.GtmEventFieldStatus, names))
	}
	if f.From != nil {
		from := dateOf(*f.From)
		opts = append(opts, func(q *bun.SelectQuery) { q.Where("? >= ?::date", bun.Ident(store.GtmEventFieldEndsOn), from) })
	}
	if f.To != nil {
		to := dateOf(*f.To)
		opts = append(opts, func(q *bun.SelectQuery) { q.Where("? < ?::date", bun.Ident(store.GtmEventFieldStartsOn), to) })
	}
	opts = append(opts, linkFilter(store.GtmEventFieldCampaignID, f.CampaignID)...)
	if f.Placement != "" {
		opts = append(opts, orm.WhereEq(store.GtmEventFieldPlacement, string(f.Placement)))
	}
	if f.CFPBefore != nil {
		before := dateOf(*f.CFPBefore)
		opts = append(opts, func(q *bun.SelectQuery) { q.Where("? < ?::date", bun.Ident(store.GtmEventFieldCfpDeadline), before) })
	}
	opts = append(opts, eventOrder, pageOpts(f.Limit, f.Offset))
	rows, err := store.ListGtmEvent(ctx, p.db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list gtm events: %w", err)
	}
	return rows, nil
}

func (p pgStore) GetEvent(ctx context.Context, orgID, id string) (*store.GtmEvent, error) {
	rows, err := store.ListGtmEvent(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm event")
}

func (p pgStore) GetEventsByID(ctx context.Context, orgID string, ids []string) ([]*store.GtmEvent, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := store.ListGtmEvent(ctx, p.db, orm.WhereEq(store.GtmEventFieldOrgID, orgID), orm.WhereIn(store.GtmEventFieldID, ids), eventOrder)
	if err != nil {
		return nil, fmt.Errorf("get gtm events: %w", err)
	}
	return rows, nil
}

func (p pgStore) FindEventBySourceRef(ctx context.Context, orgID string, kind EventSourceKind, ref string) (*store.GtmEvent, error) {
	rows, err := store.ListGtmEvent(ctx, p.db,
		orm.WhereEq(store.GtmEventFieldOrgID, orgID), orm.WhereEq(store.GtmEventFieldSourceKind, string(kind)),
		orm.WhereEq(store.GtmEventFieldSourceRef, ref), orm.WithLimit(1))
	return one(rows, err, "gtm event")
}

func (p pgStore) FindEventByNameDay(ctx context.Context, orgID, name string, day time.Time) (*store.GtmEvent, error) {
	d := dateOf(day)
	rows, err := store.ListGtmEvent(ctx, p.db,
		orm.WhereEq(store.GtmEventFieldOrgID, orgID),
		func(q *bun.SelectQuery) {
			// The column's own expression (20261210171629_gtm_events), so the
			// unique index answers it.
			q.Where(`? = lower(regexp_replace(btrim(?), '\s+', ' ', 'g'))`, bun.Ident(store.GtmEventFieldNameNorm), name).
				Where("? = ?::date", bun.Ident(store.GtmEventFieldStartsOn), d)
		},
		orm.WithLimit(1))
	return one(rows, err, "gtm event")
}

func (p pgStore) CreateEvent(ctx context.Context, row *store.GtmEvent) error {
	return classifyEvents(store.CreateGtmEvent(ctx, p.db, row), "create gtm event")
}

func (p pgStore) UpdateEvent(ctx context.Context, row *store.GtmEvent, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmEventWhere(ctx, p.db, &v, eventUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	if err != nil {
		return classifyEvents(err, "update gtm event")
	}
	return updated(n, nil, "update gtm event")
}

func (p pgStore) DeleteEvent(ctx context.Context, orgID, id string) error {
	res, err := p.db.Exec(ctx, `DELETE FROM gtm_events WHERE org_id = $1 AND id = $2`, orgID, id)
	return deleted(res, err, "delete gtm event")
}

// --- event contacts ---

func (p pgStore) ListEventContacts(ctx context.Context, f EventContactFilter) ([]*store.GtmEventContact, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmEventContactFieldOrgID, f.OrgID)}
	if f.EventID != "" {
		opts = append(opts, orm.WhereEq(store.GtmEventContactFieldEventID, f.EventID))
	}
	if f.ContactID != "" {
		opts = append(opts, orm.WhereEq(store.GtmEventContactFieldContactID, f.ContactID))
	}
	if f.FollowUpItemID != "" {
		opts = append(opts, orm.WhereEq(store.GtmEventContactFieldFollowUpItemID, f.FollowUpItemID))
	}
	opts = append(opts, orm.QueryOption(func(q *bun.SelectQuery) {
		q.OrderExpr("? ASC, ? ASC, ? ASC", bun.Ident(store.GtmEventContactFieldEventID),
			bun.Ident(store.GtmEventContactFieldCreatedAt), bun.Ident(store.GtmEventContactFieldContactID))
	}), pageOpts(f.Limit, f.Offset))
	rows, err := store.ListGtmEventContact(ctx, p.db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list gtm event contacts: %w", err)
	}
	return rows, nil
}

func (p pgStore) GetEventContact(ctx context.Context, orgID, eventID, contactID string) (*store.GtmEventContact, error) {
	rows, err := store.ListGtmEventContact(ctx, p.db,
		orm.WhereEq(store.GtmEventContactFieldOrgID, orgID), orm.WhereEq(store.GtmEventContactFieldEventID, eventID),
		orm.WhereEq(store.GtmEventContactFieldContactID, contactID), orm.WithLimit(1))
	return one(rows, err, "gtm event contact")
}

func (p pgStore) CreateEventContact(ctx context.Context, row *store.GtmEventContact) error {
	err := store.CreateGtmEventContact(ctx, p.db, row)
	if orm.IsUniqueViolation(err) {
		// The primary key, the table's one unique: the contact was linked
		// to the event since the read.
		return ErrRevisionConflict
	}
	return classifyEvents(err, "create gtm event contact")
}

func (p pgStore) UpdateEventContact(ctx context.Context, row *store.GtmEventContact, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmEventContactWhere(ctx, p.db, &v, eventContactUpdateCols,
		orm.WhereEq(store.GtmEventContactFieldOrgID, row.OrgID), orm.WhereEq(store.GtmEventContactFieldEventID, row.EventID),
		orm.WhereEq(store.GtmEventContactFieldContactID, row.ContactID), orm.WhereEq(store.GtmEventContactFieldRevision, expected))
	if err != nil {
		return classifyEvents(err, "update gtm event contact")
	}
	return updated(n, nil, "update gtm event contact")
}

func (p pgStore) DeleteEventContact(ctx context.Context, orgID, eventID, contactID string) (bool, error) {
	res, err := p.db.Exec(ctx, `DELETE FROM gtm_event_contacts WHERE org_id = $1 AND event_id = $2 AND contact_id = $3`,
		orgID, eventID, contactID)
	if err != nil {
		return false, fmt.Errorf("delete gtm event contact: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("delete gtm event contact: %w", err)
	}
	return n > 0, nil
}

// --- event sources ---

func (p pgStore) ListEventSources(ctx context.Context, orgID string) ([]*store.GtmEventSource, error) {
	rows, err := store.ListGtmEventSource(ctx, p.db, orm.WhereEq(store.GtmEventSourceFieldOrgID, orgID),
		orm.WithOrderBy("created_at ASC, id ASC", orm.Asc))
	if err != nil {
		return nil, fmt.Errorf("list gtm event sources: %w", err)
	}
	return rows, nil
}

func (p pgStore) GetEventSource(ctx context.Context, orgID, id string) (*store.GtmEventSource, error) {
	rows, err := store.ListGtmEventSource(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm event source")
}

func (p pgStore) CountEventSources(ctx context.Context, orgID string) (int64, error) {
	n, err := store.CountGtmEventSource(ctx, p.db, orm.WhereEq(store.GtmEventSourceFieldOrgID, orgID))
	if err != nil {
		return 0, fmt.Errorf("count gtm event sources: %w", err)
	}
	return n, nil
}

func (p pgStore) SeedEventSources(ctx context.Context, rows []*store.GtmEventSource) error {
	if len(rows) == 0 {
		return nil
	}
	_, err := p.db.Bun().NewInsert().Model(&rows).On("CONFLICT (org_id, url) DO NOTHING").Exec(ctx)
	return classifyEvents(err, "seed gtm event sources")
}

func (p pgStore) CreateEventSource(ctx context.Context, row *store.GtmEventSource) error {
	return classifyEvents(store.CreateGtmEventSource(ctx, p.db, row), "create gtm event source")
}

func (p pgStore) UpdateEventSource(ctx context.Context, row *store.GtmEventSource, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmEventSourceWhere(ctx, p.db, &v, eventSourceUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	if err != nil {
		return classifyEvents(err, "update gtm event source")
	}
	return updated(n, nil, "update gtm event source")
}

func (p pgStore) RecordEventSourceRead(ctx context.Context, orgID, id string, read EventSourceRead) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_event_sources SET last_read_at = $1, last_count = $2, last_error = $3
		WHERE org_id = $4 AND id = $5`, read.At, read.Count, read.Error, orgID, id)
	return deleted(res, err, "record gtm event source read")
}

func (p pgStore) DeleteEventSource(ctx context.Context, orgID, id string) error {
	res, err := p.db.Exec(ctx, `DELETE FROM gtm_event_sources WHERE org_id = $1 AND id = $2`, orgID, id)
	return deleted(res, err, "delete gtm event source")
}

// classifyEvents is classify for the event tables: a link to a row the org
// does not have is a *LinkError, an event the org holds ErrEventExists, a
// source URL it reads ErrEventSourceExists.
func classifyEvents(err error, op string) error {
	if err == nil {
		return nil
	}
	switch orm.ConstraintName(err) {
	case store.GtmEventConstraintOrgNameDayKey, store.GtmEventConstraintOrgSourceRefKey:
		return ErrEventExists
	case store.GtmEventSourceConstraintOrgIDURLKey:
		return ErrEventSourceExists
	case store.GtmEventConstraintCampaignSameOrgFkey:
		return &LinkError{Field: "campaign_id"}
	case store.GtmEventConstraintSourceSameOrgFkey:
		return &LinkError{Field: "source_id"}
	case store.GtmEventContactConstraintEventSameOrgFkey:
		return &LinkError{Field: "event_id"}
	case store.GtmEventContactConstraintContactSameOrgFkey:
		return &LinkError{Field: "contact_id"}
	case store.GtmEventContactConstraintFollowUpSameOrgFkey:
		return &LinkError{Field: "follow_up_item_id"}
	}
	return classify(err, op)
}
