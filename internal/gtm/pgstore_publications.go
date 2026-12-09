// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/store"
)

// --- social publications ---

func (p pgStore) HoldPublication(ctx context.Context, row *store.GtmPublication) error {
	row.Status = string(PublicationHeld)
	err := store.CreateGtmPublication(ctx, p.db, row)
	if orm.ConstraintName(err) == store.GtmPublicationConstraintOneLiveIdx {
		// A live publication of the item to the channel appeared since the
		// read: another press got there first.
		return ErrRevisionConflict
	}
	return classify(err, "hold gtm publication")
}

// The record and release are raw statements, like the item send hold's:
// they stamp updated_at with the step's own time and move only a row still
// HELD under the hash the caller holds.

func (p pgStore) RecordPublished(ctx context.Context, orgID, id, hash string, rec PublicationRecord) error {
	source := ""
	if rec.ResolvedBy != "" {
		source = string(PublicationSourceResolved)
	}
	res, err := p.db.Exec(ctx, `UPDATE gtm_publications SET status = $1, external_post_id = $2, post_url = $3,
		published_at = $4, updated_at = $4, resolved_by = $5, source = COALESCE(NULLIF($6, ''), source)
		WHERE org_id = $7 AND id = $8 AND approval_hash = $9 AND status = $10`,
		string(PublicationPublished), rec.ExternalPostID, rec.PostURL, rec.At, rec.ResolvedBy, source,
		orgID, id, hash, string(PublicationHeld))
	return execUpdated(res, err, "record gtm publication")
}

func (p pgStore) ReleasePublication(ctx context.Context, orgID, id, hash string, rel PublicationRelease) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_publications SET status = $1, failure_code = $2, resolved_by = $3, updated_at = $4
		WHERE org_id = $5 AND id = $6 AND approval_hash = $7 AND status = $8`,
		string(PublicationNotPublished), rel.FailureCode, rel.ResolvedBy, rel.At,
		orgID, id, hash, string(PublicationHeld))
	return execUpdated(res, err, "release gtm publication")
}

func (p pgStore) LivePublication(ctx context.Context, orgID, itemID, channelID string) (*store.GtmPublication, error) {
	rows, err := store.ListGtmPublication(ctx, p.db,
		orm.WhereEq(store.GtmPublicationFieldOrgID, orgID),
		orm.WhereEq(store.GtmPublicationFieldItemID, itemID),
		orm.WhereEq(store.GtmPublicationFieldChannelID, channelID),
		orm.WhereIn(store.GtmPublicationFieldStatus, []string{string(PublicationHeld), string(PublicationPublished)}),
		orm.WithLimit(1))
	return one(rows, err, "live gtm publication")
}

func (p pgStore) ListPublications(ctx context.Context, orgID, itemID string, limit int) ([]*store.GtmPublication, error) {
	rows, err := store.ListGtmPublication(ctx, p.db,
		orm.WhereEq(store.GtmPublicationFieldOrgID, orgID),
		orm.WhereEq(store.GtmPublicationFieldItemID, itemID),
		newestFirst, pageOpts(limit, 0))
	if err != nil {
		return nil, fmt.Errorf("list gtm publications: %w", err)
	}
	return rows, nil
}
