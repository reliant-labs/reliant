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

// The columns a monitor update writes: everything but the key, the org,
// its creator and the creation stamp. A signal update writes a person's
// decision and the links; what was found is never rewritten.
var (
	signalMonitorUpdateCols = []string{
		store.GtmSignalMonitorFieldName, store.GtmSignalMonitorFieldBriefMd, store.GtmSignalMonitorFieldQueries,
		store.GtmSignalMonitorFieldExcludeTerms, store.GtmSignalMonitorFieldMinScore, store.GtmSignalMonitorFieldCampaignID,
		store.GtmSignalMonitorFieldStatus, store.GtmSignalMonitorFieldUpdatedBy, store.GtmSignalMonitorFieldUpdatedByKind,
		store.GtmSignalMonitorFieldRevision,
	}
	signalUpdateCols = []string{
		store.GtmSignalFieldStatus, store.GtmSignalFieldRepliedURL, store.GtmSignalFieldDecidedBy,
		store.GtmSignalFieldDecidedAt, store.GtmSignalFieldDismissReason, store.GtmSignalFieldContactID,
		store.GtmSignalFieldItemID, store.GtmSignalFieldRevision,
	}
)

// monitorOrder is oldest first.
var monitorOrder = orm.QueryOption(func(q *bun.SelectQuery) {
	q.OrderExpr("? ASC, ? ASC", bun.Ident(store.GtmSignalMonitorFieldCreatedAt), bun.Ident(store.GtmSignalMonitorFieldID))
})

// signalOrder is best score first (unscored last), then newest.
var signalOrder = orm.QueryOption(func(q *bun.SelectQuery) {
	q.OrderExpr("? DESC NULLS LAST, ? DESC, ? DESC",
		bun.Ident(store.GtmSignalFieldScore), bun.Ident(store.GtmSignalFieldCreatedAt), bun.Ident(store.GtmSignalFieldID))
})

// --- monitors ---

func (p pgStore) ListSignalMonitors(ctx context.Context, orgID string, statuses []SignalMonitorStatus) ([]*store.GtmSignalMonitor, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmSignalMonitorFieldOrgID, orgID)}
	if len(statuses) > 0 {
		names := make([]string, len(statuses))
		for i, s := range statuses {
			names[i] = string(s)
		}
		opts = append(opts, orm.WhereIn(store.GtmSignalMonitorFieldStatus, names))
	}
	rows, err := store.ListGtmSignalMonitor(ctx, p.db, append(opts, monitorOrder)...)
	if err != nil {
		return nil, fmt.Errorf("list gtm signal monitors: %w", err)
	}
	return rows, nil
}

func (p pgStore) CountSignalMonitors(ctx context.Context, orgID string) (int64, error) {
	n, err := store.CountGtmSignalMonitor(ctx, p.db, orm.WhereEq(store.GtmSignalMonitorFieldOrgID, orgID))
	if err != nil {
		return 0, fmt.Errorf("count gtm signal monitors: %w", err)
	}
	return n, nil
}

func (p pgStore) GetSignalMonitor(ctx context.Context, orgID, id string) (*store.GtmSignalMonitor, error) {
	rows, err := store.ListGtmSignalMonitor(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm signal monitor")
}

func (p pgStore) CreateSignalMonitor(ctx context.Context, row *store.GtmSignalMonitor) error {
	return classifySignals(store.CreateGtmSignalMonitor(ctx, p.db, row), "create gtm signal monitor")
}

func (p pgStore) UpdateSignalMonitor(ctx context.Context, row *store.GtmSignalMonitor, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmSignalMonitorWhere(ctx, p.db, &v, signalMonitorUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	if err != nil {
		return classifySignals(err, "update gtm signal monitor")
	}
	return updated(n, nil, "update gtm signal monitor")
}

func (p pgStore) DeleteSignalMonitor(ctx context.Context, orgID, id string) error {
	res, err := p.db.Exec(ctx, `DELETE FROM gtm_signal_monitors WHERE org_id = $1 AND id = $2`, orgID, id)
	return deleted(res, err, "delete gtm signal monitor")
}

// --- signals ---

func (p pgStore) ListSignals(ctx context.Context, f SignalFilter) ([]*store.GtmSignal, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmSignalFieldOrgID, f.OrgID)}
	if len(f.Statuses) > 0 {
		names := make([]string, len(f.Statuses))
		for i, s := range f.Statuses {
			names[i] = string(s)
		}
		opts = append(opts, orm.WhereIn(store.GtmSignalFieldStatus, names))
	}
	if len(f.Sources) > 0 {
		names := make([]string, len(f.Sources))
		for i, s := range f.Sources {
			names[i] = string(s)
		}
		opts = append(opts, orm.WhereIn(store.GtmSignalFieldSource, names))
	}
	if f.MonitorID != "" {
		opts = append(opts, orm.WhereEq(store.GtmSignalFieldMonitorID, f.MonitorID))
	}
	if f.MinScore != nil {
		minScore := *f.MinScore
		opts = append(opts, func(q *bun.SelectQuery) { q.Where("? >= ?", bun.Ident(store.GtmSignalFieldScore), minScore) })
	}
	if f.Since != nil {
		since := *f.Since
		opts = append(opts, func(q *bun.SelectQuery) { q.Where("? >= ?", bun.Ident(store.GtmSignalFieldCreatedAt), since) })
	}
	if f.Undigested {
		opts = append(opts, orm.WhereIsNull(store.GtmSignalFieldDigestedAt))
	}
	opts = append(opts, signalOrder, pageOpts(f.Limit, f.Offset))
	rows, err := store.ListGtmSignal(ctx, p.db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list gtm signals: %w", err)
	}
	return rows, nil
}

func (p pgStore) CountSignals(ctx context.Context, orgID string, status SignalStatus) (int64, error) {
	n, err := store.CountGtmSignal(ctx, p.db,
		orm.WhereEq(store.GtmSignalFieldOrgID, orgID), orm.WhereEq(store.GtmSignalFieldStatus, string(status)))
	if err != nil {
		return 0, fmt.Errorf("count gtm signals: %w", err)
	}
	return n, nil
}

func (p pgStore) GetSignal(ctx context.Context, orgID, id string) (*store.GtmSignal, error) {
	rows, err := store.ListGtmSignal(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm signal")
}

func (p pgStore) FindSignal(ctx context.Context, orgID string, source SignalSource, externalID string) (*store.GtmSignal, error) {
	rows, err := store.ListGtmSignal(ctx, p.db,
		orm.WhereEq(store.GtmSignalFieldOrgID, orgID), orm.WhereEq(store.GtmSignalFieldSource, string(source)),
		orm.WhereEq(store.GtmSignalFieldExternalID, externalID), orm.WithLimit(1))
	return one(rows, err, "gtm signal")
}

func (p pgStore) StoredSignalIDs(ctx context.Context, orgID string, source SignalSource, externalIDs []string) ([]string, error) {
	if len(externalIDs) == 0 {
		return nil, nil
	}
	var ids []string
	err := p.db.Bun().NewSelect().Model((*store.GtmSignal)(nil)).Column(store.GtmSignalFieldExternalID).
		Where("? = ?", bun.Ident(store.GtmSignalFieldOrgID), orgID).
		Where("? = ?", bun.Ident(store.GtmSignalFieldSource), string(source)).
		Where("? IN (?)", bun.Ident(store.GtmSignalFieldExternalID), bun.List(externalIDs)).
		Scan(ctx, &ids)
	if err != nil {
		return nil, fmt.Errorf("read stored gtm signal ids: %w", err)
	}
	return ids, nil
}

// InsertSignals is one INSERT ... ON CONFLICT DO NOTHING on the dedupe
// index: the unique index is the seen-state, so a retried save, or a row
// another run stored first, inserts nothing.
func (p pgStore) InsertSignals(ctx context.Context, rows []*store.GtmSignal) ([]string, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	var ids []string
	_, err := p.db.Bun().NewInsert().Model(&rows).
		On("CONFLICT (org_id, source, external_id) DO NOTHING").
		Returning("?", bun.Ident(store.GtmSignalFieldID)).
		Exec(ctx, &ids)
	if err != nil {
		return nil, classifySignals(err, "insert gtm signals")
	}
	return ids, nil
}

func (p pgStore) UpdateSignal(ctx context.Context, row *store.GtmSignal, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmSignalWhere(ctx, p.db, &v, signalUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	if err != nil {
		return classifySignals(err, "update gtm signal")
	}
	return updated(n, nil, "update gtm signal")
}

func (p pgStore) MarkSignalsDigested(ctx context.Context, orgID string, ids []string, at time.Time) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	res, err := p.db.Bun().NewUpdate().Model((*store.GtmSignal)(nil)).
		Set("? = ?", bun.Ident(store.GtmSignalFieldDigestedAt), at).
		Where("? = ?", bun.Ident(store.GtmSignalFieldOrgID), orgID).
		Where("? IN (?)", bun.Ident(store.GtmSignalFieldID), bun.List(ids)).
		Where("? IS NULL", bun.Ident(store.GtmSignalFieldDigestedAt)).
		Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("mark gtm signals digested: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("mark gtm signals digested: %w", err)
	}
	return n, nil
}

// SweepSignals is three set-based statements over the org's rows (the
// (org_id, status, created_at) index): delete old BELOW_THRESHOLD rows,
// strip old DISMISSED ones, expire old NEW ones. A row's revision moves
// when its content does.
func (p pgStore) SweepSignals(ctx context.Context, orgID string, now time.Time) (SignalSweep, error) {
	var out SignalSweep
	steps := []struct {
		n    *int64
		sql  string
		args []any
	}{
		{&out.Deleted, `DELETE FROM gtm_signals WHERE org_id = $1 AND status = $2 AND created_at < $3`,
			[]any{orgID, string(SignalBelowThreshold), now.Add(-SignalBelowThresholdTTL)}},
		{&out.Stripped, `UPDATE gtm_signals SET excerpt = '', author = '', draft_md = '', revision = revision + 1, updated_at = $4
			WHERE org_id = $1 AND status = $2 AND COALESCE(decided_at, created_at) < $3
			AND (excerpt <> '' OR author <> '' OR draft_md <> '')`,
			[]any{orgID, string(SignalDismissed), now.Add(-SignalDismissedTextTTL), now}},
		{&out.Expired, `UPDATE gtm_signals SET status = $2, dismiss_reason = $5, decided_by = '', decided_at = $4,
			revision = revision + 1, updated_at = $4
			WHERE org_id = $1 AND status = $6 AND created_at < $3`,
			[]any{orgID, string(SignalDismissed), now.Add(-SignalNewTTL), now, SignalExpiredReason, string(SignalNew)}},
	}
	for _, st := range steps {
		res, err := p.db.Exec(ctx, st.sql, st.args...)
		if err != nil {
			return SignalSweep{}, fmt.Errorf("sweep gtm signals: %w", err)
		}
		if *st.n, err = res.RowsAffected(); err != nil {
			return SignalSweep{}, fmt.Errorf("sweep gtm signals: %w", err)
		}
	}
	return out, nil
}

// classifySignals is classify for the signal tables: a link to a row the
// org does not have is a *LinkError.
func classifySignals(err error, op string) error {
	if err == nil {
		return nil
	}
	switch orm.ConstraintName(err) {
	case store.GtmSignalMonitorConstraintCampaignSameOrgFkey:
		return &LinkError{Field: "campaign_id"}
	case store.GtmSignalConstraintMonitorSameOrgFkey:
		return &LinkError{Field: "monitor_id"}
	case store.GtmSignalConstraintContactSameOrgFkey:
		return &LinkError{Field: "contact_id"}
	case store.GtmSignalConstraintItemSameOrgFkey:
		return &LinkError{Field: "item_id"}
	}
	return classify(err, op)
}
