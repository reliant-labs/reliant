// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/store"
)

// --- ads ---

// adSpecUpdateCols are what an ad's update writes: everything but its key,
// org, item and creation stamps.
var adSpecUpdateCols = []string{
	store.GtmAdSpecFieldCampaignID, store.GtmAdSpecFieldPlatform, store.GtmAdSpecFieldAccountID,
	store.GtmAdSpecFieldConnectionID, store.GtmAdSpecFieldCreateAction, store.GtmAdSpecFieldCreateArgs,
	store.GtmAdSpecFieldBudgetAction, store.GtmAdSpecFieldBudgetArgs, store.GtmAdSpecFieldCurrency,
	store.GtmAdSpecFieldDailyCapMinor, store.GtmAdSpecFieldLifetimeCapMinor, store.GtmAdSpecFieldStartsOn,
	store.GtmAdSpecFieldEndsOn, store.GtmAdSpecFieldFinalURL, store.GtmAdSpecFieldStatus,
	store.GtmAdSpecFieldPlatformCampaignID, store.GtmAdSpecFieldAutoPauseHash, store.GtmAdSpecFieldAutoPauseUsedAt,
	store.GtmAdSpecFieldLastError, store.GtmAdSpecFieldRevision, store.GtmAdSpecFieldUpdatedBy,
	store.GtmAdSpecFieldActivatedBy, store.GtmAdSpecFieldActivatedAt,
}

func (p pgStore) GetAdSpec(ctx context.Context, orgID, id string) (*store.GtmAdSpec, error) {
	rows, err := store.ListGtmAdSpec(ctx, p.db, orm.WhereEq(store.GtmAdSpecFieldOrgID, orgID), orm.WhereEq(store.GtmAdSpecFieldID, id), orm.WithLimit(1))
	return one(rows, err, "gtm ad")
}

func (p pgStore) GetAdSpecByItem(ctx context.Context, orgID, itemID string) (*store.GtmAdSpec, error) {
	rows, err := store.ListGtmAdSpec(ctx, p.db, orm.WhereEq(store.GtmAdSpecFieldOrgID, orgID), orm.WhereEq(store.GtmAdSpecFieldItemID, itemID), orm.WithLimit(1))
	return one(rows, err, "gtm ad")
}

func (p pgStore) ListAdSpecs(ctx context.Context, orgID string, campaignID, itemID *string, limit int) ([]*store.GtmAdSpec, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmAdSpecFieldOrgID, orgID)}
	opts = append(opts, linkFilter(store.GtmAdSpecFieldCampaignID, campaignID)...)
	if itemID != nil {
		opts = append(opts, orm.WhereEq(store.GtmAdSpecFieldItemID, *itemID))
	}
	opts = append(opts, orm.WithOrderBy("created_at DESC, id DESC", orm.Desc), orm.WithLimit(limit))
	return store.ListGtmAdSpec(ctx, p.db, opts...)
}

// ListAdSpecsToSync reads every eligible ad, MaxAdsPerSync rows a page in
// (created_at, id) order, so no ad is ever left out of a sync.
func (p pgStore) ListAdSpecsToSync(ctx context.Context, orgID string, endedSince time.Time) ([]*store.GtmAdSpec, error) {
	var out []*store.GtmAdSpec
	for {
		var page []*store.GtmAdSpec
		q := p.db.Bun().NewSelect().Model(&page).
			Where("org_id = ?", orgID).
			Where("platform_campaign_id <> ''").
			Where("(status IN (?, ?, ?, ?) OR (status = ? AND updated_at >= ?))",
				string(AdPaused), string(AdUpdating), string(AdActive), string(AdFailed), string(AdEnded), endedSince)
		if n := len(out); n > 0 {
			q = q.Where("(created_at, id) > (?, ?)", out[n-1].CreatedAt, out[n-1].ID)
		}
		if err := q.OrderExpr("created_at, id").Limit(MaxAdsPerSync).Scan(ctx); err != nil {
			return nil, err
		}
		out = append(out, page...)
		if len(page) < MaxAdsPerSync {
			return out, nil
		}
	}
}

func (p pgStore) CreateAdSpec(ctx context.Context, row *store.GtmAdSpec) error {
	err := store.CreateGtmAdSpec(ctx, p.db, row)
	switch orm.ConstraintName(err) {
	case store.GtmAdSpecConstraintItemIDKey:
		return ErrRevisionConflict
	case store.GtmAdSpecConstraintItemSameOrgFkey:
		return &LinkError{Field: "item_id"}
	case store.GtmAdSpecConstraintCampaignSameOrgFkey:
		return &LinkError{Field: "campaign_id"}
	}
	return classify(err, "create gtm ad")
}

func (p pgStore) UpdateAdSpec(ctx context.Context, row *store.GtmAdSpec, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmAdSpecWhere(ctx, p.db, &v, adSpecUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	if orm.ConstraintName(err) == store.GtmAdSpecConstraintCampaignSameOrgFkey {
		return &LinkError{Field: "campaign_id"}
	}
	if err := updated(n, err, "update gtm ad"); err != nil {
		return err
	}
	row.Revision = v.Revision
	return nil
}

func (p pgStore) InsertAdAction(ctx context.Context, row *store.GtmAdAction) error {
	return classify(store.CreateGtmAdAction(ctx, p.db, row), "record gtm ad action")
}

func (p pgStore) FinishAdAction(ctx context.Context, orgID, id, result, errText string, at time.Time) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_ad_actions SET result = $3, error = $4, finished_at = $5
		WHERE org_id = $1 AND id = $2`, orgID, id, clip(result, maxAdActionResult), clip(errText, maxAdError), at)
	return execUpdated(res, err, "finish gtm ad action")
}

func (p pgStore) FirstAdActivation(ctx context.Context, orgID, adID string) (*time.Time, error) {
	var at *time.Time
	err := p.db.Bun().NewSelect().TableExpr("gtm_ad_actions").ColumnExpr("min(decided_at)").
		Where("org_id = ? AND ad_id = ? AND kind = ?", orgID, adID, string(AdPressActivate)).
		Scan(ctx, &at)
	return at, err
}

func (p pgStore) UpsertAdResults(ctx context.Context, rows []*store.GtmAdResult) error {
	for _, r := range rows {
		if _, err := p.db.Exec(ctx, `INSERT INTO gtm_ad_results
			(org_id, ad_id, day, spend_minor, currency, impressions, clicks, platform_conversions, fetched_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (ad_id, day) DO UPDATE SET spend_minor = EXCLUDED.spend_minor, currency = EXCLUDED.currency,
				impressions = EXCLUDED.impressions, clicks = EXCLUDED.clicks,
				platform_conversions = EXCLUDED.platform_conversions, fetched_at = EXCLUDED.fetched_at
			WHERE gtm_ad_results.org_id = EXCLUDED.org_id`,
			r.OrgID, r.AdID, r.Day, r.SpendMinor, r.Currency, r.Impressions, r.Clicks, r.PlatformConversions, r.FetchedAt); err != nil {
			return classify(err, "store gtm ad results")
		}
	}
	return nil
}

func (p pgStore) AdSpendTotals(ctx context.Context, orgID string, adIDs []string, from, to time.Time) (map[string]AdSpend, error) {
	out := map[string]AdSpend{}
	if len(adIDs) == 0 {
		return out, nil
	}
	var fromArg, toArg any
	if !from.IsZero() {
		fromArg = from.UTC().Format(time.DateOnly)
	}
	if !to.IsZero() {
		toArg = to.UTC().Format(time.DateOnly)
	}
	rows, err := p.db.Query(ctx, `SELECT ad_id, COALESCE(SUM(spend_minor), 0), COALESCE(SUM(impressions), 0),
			COALESCE(SUM(clicks), 0), COALESCE(SUM(platform_conversions), 0), MIN(day), MAX(day), MAX(fetched_at)
		FROM gtm_ad_results
		WHERE org_id = $1 AND ad_id = ANY($2)
			AND ($3::date IS NULL OR day >= $3::date) AND ($4::date IS NULL OR day < $4::date)
		GROUP BY ad_id`, orgID, adIDs, fromArg, toArg)
	if err != nil {
		return nil, classify(err, "sum gtm ad results")
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id          string
			s           AdSpend
			first, last time.Time
			fetched     time.Time
		)
		if err := rows.Scan(&id, &s.SpendMinor, &s.Impressions, &s.Clicks, &s.PlatformConversions, &first, &last, &fetched); err != nil {
			return nil, err
		}
		s.FirstDay, s.LastDay = first.Format(time.DateOnly), last.Format(time.DateOnly)
		s.FetchedAt = &fetched
		out[id] = s
	}
	return out, rows.Err()
}

func (p pgStore) AdDailySpend(ctx context.Context, orgID, adID string, from, to time.Time) ([]*store.GtmAdResult, error) {
	var rows []*store.GtmAdResult
	err := p.db.Bun().NewSelect().Model(&rows).
		Where("org_id = ?", orgID).Where("ad_id = ?", adID).
		Where("day >= ?", from.UTC().Format(time.DateOnly)).Where("day < ?", to.UTC().Format(time.DateOnly)).
		OrderExpr("day").
		Scan(ctx)
	return rows, err
}

func (p pgStore) GetAdCaps(ctx context.Context, orgID string) (*store.GtmAdCap, error) {
	rows, err := store.ListGtmAdCap(ctx, p.db, orm.WhereEq(store.GtmAdCapFieldOrgID, orgID), orm.WithLimit(1))
	return one(rows, err, "gtm ad caps")
}

func (p pgStore) PutAdCaps(ctx context.Context, row *store.GtmAdCap) error {
	_, err := p.db.Exec(ctx, `INSERT INTO gtm_ad_caps (org_id, currency, max_daily_minor, max_lifetime_minor, updated_by, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (org_id) DO UPDATE SET currency = EXCLUDED.currency, max_daily_minor = EXCLUDED.max_daily_minor,
			max_lifetime_minor = EXCLUDED.max_lifetime_minor, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
		row.OrgID, row.Currency, row.MaxDailyMinor, row.MaxLifetimeMinor, row.UpdatedBy, row.UpdatedAt)
	return classify(err, "set gtm ad caps")
}
