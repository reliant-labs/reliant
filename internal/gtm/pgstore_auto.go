// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/store"
)

// autoRuleUpdateCols are the columns UpdateAutoRule writes. updated_at is
// not one: the ORM stamps it on every write, and refuses it in a mask.
var autoRuleUpdateCols = []string{
	store.GtmAutoRuleFieldName, store.GtmAutoRuleFieldEnabled, store.GtmAutoRuleFieldAllCampaigns,
	store.GtmAutoRuleFieldCampaignIds, store.GtmAutoRuleFieldFormats, store.GtmAutoRuleFieldAllowAnyRecipient,
	store.GtmAutoRuleFieldAllowedDomains, store.GtmAutoRuleFieldAllowedAddresses, store.GtmAutoRuleFieldHourlyCap,
	store.GtmAutoRuleFieldDailyCap, store.GtmAutoRuleFieldConnectionID, store.GtmAutoRuleFieldSenderAddress,
	store.GtmAutoRuleFieldSendFromReview, store.GtmAutoRuleFieldFromAddress, store.GtmAutoRuleFieldUpdatedBy, store.GtmAutoRuleFieldRevision,
	store.GtmAutoRuleFieldPausedReason, store.GtmAutoRuleFieldPausedItemID,
	store.GtmAutoRuleFieldPausedAt,
}

func (p pgStore) AutoHoldItemSend(ctx context.Context, orgID, id string, revision int32, hash string, at time.Time) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_items SET status = $1, approval_hash = $2, updated_at = $3
		WHERE org_id = $4 AND id = $5 AND revision = $6 AND status IN ($7, $1) AND approval_hash = ''`,
		string(ItemApproved), hash, at, orgID, id, revision, string(ItemReview))
	return execUpdated(res, err, "auto-hold gtm item send")
}

// --- settings (the kill switch) ---

func (p pgStore) GetAutoSettings(ctx context.Context, orgID string) (*store.GtmAutoSetting, error) {
	rows, err := store.ListGtmAutoSetting(ctx, p.db, orm.WhereEq(store.GtmAutoSettingFieldOrgID, orgID), orm.WithLimit(1))
	if err != nil {
		return nil, fmt.Errorf("get gtm auto settings: %w", err)
	}
	if len(rows) == 0 {
		return &store.GtmAutoSetting{OrgID: orgID, HourlyCap: DefaultAutoHourlyCap, DailyCap: DefaultAutoDailyCap}, nil
	}
	return rows[0], nil
}

func (p pgStore) LockAutoSettings(ctx context.Context, orgID string) (*store.GtmAutoSetting, error) {
	if _, err := p.db.Exec(ctx, `INSERT INTO gtm_auto_settings (org_id) VALUES ($1) ON CONFLICT (org_id) DO NOTHING`, orgID); err != nil {
		return nil, classify(err, "create gtm auto settings")
	}
	row := &store.GtmAutoSetting{}
	err := p.db.Bun().NewSelect().Model(row).Where("org_id = ?", orgID).For("UPDATE").Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("lock gtm auto settings: %w", err)
	}
	return row, nil
}

func (p pgStore) PutAutoSettings(ctx context.Context, row *store.GtmAutoSetting) error {
	_, err := p.db.Exec(ctx, `INSERT INTO gtm_auto_settings (org_id, paused, hourly_cap, daily_cap, updated_by, revision, updated_at)
		VALUES ($1, $2, $3, $4, $5, 1, $6)
		ON CONFLICT (org_id) DO UPDATE SET paused = EXCLUDED.paused, hourly_cap = EXCLUDED.hourly_cap,
			daily_cap = EXCLUDED.daily_cap, updated_by = EXCLUDED.updated_by,
			revision = gtm_auto_settings.revision + 1, updated_at = EXCLUDED.updated_at`,
		row.OrgID, row.Paused, row.HourlyCap, row.DailyCap, row.UpdatedBy, row.UpdatedAt)
	return classify(err, "put gtm auto settings")
}

// --- rules ---

func (p pgStore) ListAutoRules(ctx context.Context, orgID string, kind AutoRuleKind) ([]*store.GtmAutoRule, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmAutoRuleFieldOrgID, orgID)}
	if kind != "" {
		opts = append(opts, orm.WhereEq(store.GtmAutoRuleFieldKind, string(kind)))
	}
	opts = append(opts, orm.WithOrderBy("created_at ASC, id ASC", orm.Asc))
	rows, err := store.ListGtmAutoRule(ctx, p.db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list gtm auto rules: %w", err)
	}
	return rows, nil
}

func (p pgStore) GetAutoRule(ctx context.Context, orgID, id string) (*store.GtmAutoRule, error) {
	rows, err := store.ListGtmAutoRule(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm auto rule")
}

func (p pgStore) CreateAutoRule(ctx context.Context, row *store.GtmAutoRule) error {
	return classify(store.CreateGtmAutoRule(ctx, p.db, row), "create gtm auto rule")
}

func (p pgStore) UpdateAutoRule(ctx context.Context, row *store.GtmAutoRule, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmAutoRuleWhere(ctx, p.db, &v, autoRuleUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	return updated(n, err, "update gtm auto rule")
}

func (p pgStore) PauseAutoRule(ctx context.Context, orgID, id string, revision int32, at time.Time, itemID, reason string) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_auto_rules SET enabled = false, revision = revision + 1, updated_at = $1,
		paused_reason = $2, paused_item_id = $3, paused_at = $1
		WHERE org_id = $4 AND id = $5 AND revision = $6`, at, reason, itemID, orgID, id, revision)
	return deleted(res, err, "pause gtm auto rule")
}

func (p pgStore) RecordSentFrom(ctx context.Context, orgID, id, from, note string) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_items SET sent_from = $1, sent_note = $2
		WHERE org_id = $3 AND id = $4 AND status = $5`, from, note, orgID, id, string(ItemSent))
	return deleted(res, err, "record gtm item sent_from")
}

func (p pgStore) DeleteAutoRule(ctx context.Context, orgID, id string) error {
	res, err := p.db.Exec(ctx, `DELETE FROM gtm_auto_rules WHERE org_id = $1 AND id = $2`, orgID, id)
	return deleted(res, err, "delete gtm auto rule")
}

// --- suppressions ---

// ListSuppressions returns all entries when limit is zero. Send enforcement
// must never use a truncated list, including entries stored before normalization.
func (p pgStore) ListSuppressions(ctx context.Context, orgID string, limit int) ([]*store.GtmSuppression, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmSuppressionFieldOrgID, orgID), orm.WithOrderBy("entry ASC", orm.Asc)}
	if limit > 0 {
		opts = append(opts, orm.WithLimit(limit))
	}
	rows, err := store.ListGtmSuppression(ctx, p.db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list gtm suppressions: %w", err)
	}
	return rows, nil
}

func (p pgStore) AddSuppression(ctx context.Context, row *store.GtmSuppression) error {
	_, err := p.db.Exec(ctx, `INSERT INTO gtm_suppressions (org_id, entry, created_by, created_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (org_id, entry) DO NOTHING`, row.OrgID, row.Entry, row.CreatedBy, row.CreatedAt)
	return classify(err, "add gtm suppression")
}

func (p pgStore) RemoveSuppression(ctx context.Context, orgID, entry string) error {
	res, err := p.db.Exec(ctx, `DELETE FROM gtm_suppressions WHERE org_id = $1 AND entry = $2`, orgID, entry)
	return deleted(res, err, "remove gtm suppression")
}

// --- audit ---

func (p pgStore) CreateAutoAction(ctx context.Context, row *store.GtmAutoAction) error {
	return classify(store.CreateGtmAutoAction(ctx, p.db, row), "create gtm auto action")
}

func (p pgStore) SettleAutoAction(ctx context.Context, orgID, id string, outcome AutoActionOutcome, gmailMessageID string, at time.Time) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_auto_actions SET outcome = $1,
			gmail_message_id = CASE WHEN $2::text = '' THEN gmail_message_id ELSE $2::text END, updated_at = $3
		WHERE org_id = $4 AND id = $5`, string(outcome), gmailMessageID, at, orgID, id)
	return deleted(res, err, "settle gtm auto action")
}

func (p pgStore) ListAutoActions(ctx context.Context, orgID string, since time.Time, limit int) ([]*store.GtmAutoAction, error) {
	rows, err := store.ListGtmAutoAction(ctx, p.db, orm.WhereEq(store.GtmAutoActionFieldOrgID, orgID),
		orm.WhereGte(store.GtmAutoActionFieldCreatedAt, since), newestFirst, orm.WithLimit(limit))
	if err != nil {
		return nil, fmt.Errorf("list gtm auto actions: %w", err)
	}
	return rows, nil
}

func (p pgStore) CountAutoSends(ctx context.Context, orgID string, since time.Time) (int, error) {
	var n int
	err := p.db.QueryRow(ctx, `SELECT count(*) FROM gtm_auto_actions
		WHERE org_id = $1 AND action = $2 AND outcome <> $3 AND created_at >= $4`,
		orgID, string(AutoActionSend), string(AutoOutcomeNotSent), since).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count gtm auto sends: %w", err)
	}
	return n, nil
}

// --- grants ---

func (p pgStore) PutAutoSendGrant(ctx context.Context, row *store.GtmAutoSendGrant) error {
	_, err := p.db.Exec(ctx, `INSERT INTO gtm_auto_send_grants
			(org_id, run_id, tool_call_id, item_id, item_revision, rule_id, rule_revision, card_hash, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (org_id, run_id, tool_call_id) DO UPDATE SET item_id = EXCLUDED.item_id,
			item_revision = EXCLUDED.item_revision, rule_id = EXCLUDED.rule_id, rule_revision = EXCLUDED.rule_revision,
			card_hash = EXCLUDED.card_hash, created_at = EXCLUDED.created_at`,
		row.OrgID, row.RunID, row.ToolCallID, row.ItemID, row.ItemRevision, row.RuleID, row.RuleRevision, row.CardHash, row.CreatedAt)
	return classify(err, "put gtm auto send grant")
}

func (p pgStore) GetAutoSendGrant(ctx context.Context, orgID, runID, toolCallID string) (*store.GtmAutoSendGrant, error) {
	rows, err := store.ListGtmAutoSendGrant(ctx, p.db, orm.WhereEq(store.GtmAutoSendGrantFieldOrgID, orgID),
		orm.WhereEq(store.GtmAutoSendGrantFieldRunID, runID), orm.WhereEq(store.GtmAutoSendGrantFieldToolCallID, toolCallID), orm.WithLimit(1))
	return one(rows, err, "gtm auto send grant")
}

func (p pgStore) PruneAutoSendGrants(ctx context.Context, orgID string, before time.Time, limit int) (int, error) {
	res, err := p.db.Exec(ctx, `DELETE FROM gtm_auto_send_grants WHERE (org_id, run_id, tool_call_id) IN (
		SELECT org_id, run_id, tool_call_id FROM gtm_auto_send_grants WHERE org_id = $1 AND created_at < $2 LIMIT $3)`,
		orgID, before, limit)
	if err != nil {
		return 0, classify(err, "prune gtm auto send grants")
	}
	n, err := res.RowsAffected()
	return int(n), err
}

func (p pgStore) LatestAutoSend(ctx context.Context, orgID, itemID, contentHash string) (*store.GtmAutoAction, error) {
	rows, err := store.ListGtmAutoAction(ctx, p.db, orm.WhereEq(store.GtmAutoActionFieldOrgID, orgID),
		orm.WhereEq(store.GtmAutoActionFieldItemID, itemID), orm.WhereEq(store.GtmAutoActionFieldAction, string(AutoActionSend)),
		orm.WhereEq(store.GtmAutoActionFieldContentHash, contentHash), newestFirst, orm.WithLimit(1))
	return one(rows, err, "gtm auto action")
}

// deleted is a DELETE (or keyed UPDATE) that must touch a row: none is
// ErrNotFound.
func deleted(res interface{ RowsAffected() (int64, error) }, err error, op string) error {
	if err != nil {
		return classify(err, op)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
