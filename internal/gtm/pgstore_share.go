// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/store"
)

// --- share links ---

// shareLinkUpdateCols are what a link change writes: never its target, org,
// token or counters.
var shareLinkUpdateCols = []string{
	store.GtmShareLinkFieldStatus, store.GtmShareLinkFieldLabel, store.GtmShareLinkFieldExpiresAt,
	store.GtmShareLinkFieldSnapshotTitle, store.GtmShareLinkFieldSnapshotMd, store.GtmShareLinkFieldSnapshotSha256,
	store.GtmShareLinkFieldSnapshotRevision, store.GtmShareLinkFieldActivatedBy, store.GtmShareLinkFieldActivatedAt,
	store.GtmShareLinkFieldRevokedBy, store.GtmShareLinkFieldRevokedAt, store.GtmShareLinkFieldRevision,
}

func classifyShare(err error, op string) error {
	if err == nil {
		return nil
	}
	switch orm.ConstraintName(err) {
	case store.GtmShareLinkConstraintItemSameOrgFkey:
		return &LinkError{Field: "item_id"}
	case store.GtmShareLinkConstraintAssetFkey:
		return &LinkError{Field: "asset_id"}
	case store.GtmShareLinkConstraintContactSameOrgFkey:
		return &LinkError{Field: "recipient_contact_id"}
	}
	return classify(err, op)
}

func (p pgStore) CreateShareLink(ctx context.Context, row *store.GtmShareLink) error {
	return classifyShare(store.CreateGtmShareLink(ctx, p.db, row), "create gtm share link")
}

func (p pgStore) GetShareLink(ctx context.Context, orgID, id string) (*store.GtmShareLink, error) {
	rows, err := store.ListGtmShareLink(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm share link")
}

func (p pgStore) ShareLinkByTokenHash(ctx context.Context, hash string) (*store.GtmShareLink, error) {
	rows, err := store.ListGtmShareLink(ctx, p.db, orm.WhereEq(store.GtmShareLinkFieldTokenHash, hash), orm.WithLimit(1))
	return one(rows, err, "gtm share link")
}

func (p pgStore) UpdateShareLink(ctx context.Context, row *store.GtmShareLink, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmShareLinkWhere(ctx, p.db, &v, shareLinkUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	if err != nil {
		return classifyShare(err, "update gtm share link")
	}
	return updated(n, nil, "update gtm share link")
}

func (p pgStore) ListShareLinks(ctx context.Context, f ShareLinkFilter) ([]*store.GtmShareLink, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmShareLinkFieldOrgID, f.OrgID), newestFirst, pageOpts(f.Limit, f.Offset)}
	if f.ItemID != "" {
		opts = append(opts, orm.WhereEq(store.GtmShareLinkFieldItemID, f.ItemID))
	}
	if f.AssetID != "" {
		opts = append(opts, orm.WhereEq(store.GtmShareLinkFieldAssetID, f.AssetID))
	}
	rows, err := store.ListGtmShareLink(ctx, p.db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list gtm share links: %w", err)
	}
	return rows, nil
}

// RecordShareView moves the link's counters and claims a view-row slot in
// one statement on the ACTIVE link, then stores the row if it got one: two
// opens at once can neither both be first nor both take the last slot.
func (p pgStore) RecordShareView(ctx context.Context, view *store.GtmShareView, counted bool, maxStored int) (bool, error) {
	var first bool
	err := p.InTx(ctx, func(ctx context.Context) error {
		var viewCount int32
		var stored bool
		err := p.db.QueryRow(ctx, `WITH old AS (
			SELECT id, views_recorded FROM gtm_share_links
			WHERE org_id = $1 AND id = $2 AND status = $3 FOR UPDATE)
		UPDATE gtm_share_links l SET
			view_count = l.view_count + CASE WHEN $4 THEN 1 ELSE 0 END,
			first_viewed_at = CASE WHEN $4 THEN COALESCE(l.first_viewed_at, $5) ELSE l.first_viewed_at END,
			last_viewed_at = CASE WHEN $4 THEN $5 ELSE l.last_viewed_at END,
			views_recorded = l.views_recorded + CASE WHEN old.views_recorded < $6 THEN 1 ELSE 0 END
		FROM old WHERE l.id = old.id
		RETURNING l.view_count, old.views_recorded < $6`,
			view.OrgID, view.LinkID, string(ShareLinkActive), counted, view.ViewedAt, maxStored).Scan(&viewCount, &stored)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("count gtm share view: %w", err)
		}
		first = counted && viewCount == 1
		if !stored {
			return nil
		}
		return classifyShare(store.CreateGtmShareView(ctx, p.db, view), "create gtm share view")
	})
	return first, err
}

func (p pgStore) ListShareViews(ctx context.Context, orgID, linkID string, limit, offset int) ([]*store.GtmShareView, error) {
	rows, err := store.ListGtmShareView(ctx, p.db,
		orm.WhereEq(store.GtmShareViewFieldOrgID, orgID),
		orm.WhereEq(store.GtmShareViewFieldLinkID, linkID),
		orm.WithOrderBy("viewed_at DESC, id DESC", orm.Desc), pageOpts(limit, offset))
	if err != nil {
		return nil, fmt.Errorf("list gtm share views: %w", err)
	}
	return rows, nil
}
