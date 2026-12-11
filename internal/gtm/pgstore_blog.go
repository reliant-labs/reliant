// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/store"
)

// --- hosted blog ---

func (p pgStore) WithBlogPublishLock(ctx context.Context, orgID string, fn func(context.Context) error) error {
	// READ COMMITTED sees the preceding publisher's commit after waiting.
	// One attempt only: hosting replacement must never be replayed by RunTx.
	return p.db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if _, err := p.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "gtm-blog:"+orgID); err != nil {
			return err
		}
		return fn(ctx)
	})
}

func (p pgStore) SnapshotBlogPost(ctx context.Context, pub *store.GtmPublication, title, body string) error {
	_, err := p.db.Exec(ctx, `INSERT INTO gtm_blog_post_snapshots (publication_id, org_id, title, body_md) VALUES ($1, $2, $3, $4)`, pub.ID, pub.OrgID, title, body)
	return err
}

var blogSettingsCols = []string{
	store.GtmBlogFieldTitle, store.GtmBlogFieldDescription, store.GtmBlogFieldAuthor, store.GtmBlogFieldChannelID,
	store.GtmBlogFieldContentVersion, store.GtmBlogFieldUpdatedBy, store.GtmBlogFieldRevision,
}

func (p pgStore) GetBlog(ctx context.Context, orgID string) (*store.GtmBlog, error) {
	rows, err := store.ListGtmBlog(ctx, p.db, orm.WhereEq(store.GtmBlogFieldOrgID, orgID), orm.WithLimit(1))
	return one(rows, err, "gtm blog")
}

func (p pgStore) CreateBlog(ctx context.Context, row *store.GtmBlog) error {
	err := store.CreateGtmBlog(ctx, p.db, row)
	if orm.ConstraintName(err) == store.GtmBlogConstraintOrgIDKey {
		return ErrRevisionConflict
	}
	if orm.ConstraintName(err) == store.GtmBlogConstraintChannelSameOrgFkey {
		return &LinkError{Field: "channel_id"}
	}
	return classify(err, "create gtm blog")
}

func (p pgStore) UpdateBlog(ctx context.Context, row *store.GtmBlog, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmBlogWhere(ctx, p.db, &v, blogSettingsCols, atRevision(row.OrgID, row.ID, expected)...)
	if orm.ConstraintName(err) == store.GtmBlogConstraintChannelSameOrgFkey {
		return &LinkError{Field: "channel_id"}
	}
	return updated(n, err, "update gtm blog")
}

func (p pgStore) BumpBlogContent(ctx context.Context, orgID string, at time.Time) (int64, error) {
	var v int64
	err := p.db.QueryRow(ctx, `UPDATE gtm_blogs SET content_version = content_version + 1, updated_at = $2
		WHERE org_id = $1 RETURNING content_version`, orgID, at).Scan(&v)
	if err != nil {
		return 0, classify(err, "bump gtm blog content")
	}
	return v, nil
}

func (p pgStore) RecordBlogPublish(ctx context.Context, orgID string, version int64, site BlogSite, at time.Time) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_blogs SET
		published_version = GREATEST(published_version, LEAST($2, content_version)),
		site_project = $3, site_environment = $4, site_environment_id = $5, release_digest = $6,
		hostname = CASE WHEN $7 <> '' THEN $7 ELSE hostname END,
		custom_domain = $8, last_published_at = $9, last_publish_error = ''
		WHERE org_id = $1`,
		orgID, version, site.Project, site.Environment, site.EnvironmentID, site.ReleaseDigest, site.Hostname, site.CustomDomain, at)
	return execUpdated(res, err, "record gtm blog publish")
}

func (p pgStore) RecordBlogPublishError(ctx context.Context, orgID, code string, at time.Time) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_blogs SET last_publish_error = $2, updated_at = $3 WHERE org_id = $1`, orgID, code, at)
	return execUpdated(res, err, "record gtm blog publish error")
}

func (p pgStore) SetBlogAddress(ctx context.Context, orgID string, site BlogSite, at time.Time) (bool, error) {
	res, err := p.db.Exec(ctx, `UPDATE gtm_blogs SET hostname = $2, custom_domain = $3,
		site_project = CASE WHEN $4 <> '' THEN $4 ELSE site_project END,
		content_version = content_version + 1, updated_at = $5
		WHERE org_id = $1 AND (hostname <> $2 OR custom_domain <> $3)`,
		orgID, site.Hostname, site.CustomDomain, site.Project, at)
	if err != nil {
		return false, classify(err, "set gtm blog address")
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ListBlogPosts reads the PUBLISHED hosted blog publications and the held
// ones named in also, with their items' text, newest first.
func (p pgStore) ListBlogPosts(ctx context.Context, orgID string, also []string) ([]BlogPost, error) {
	if also == nil {
		also = []string{}
	}
	rows, err := p.db.Query(ctx, `SELECT p.id, p.item_id, p.external_post_id, snapshot.title, snapshot.body_md,
			COALESCE(p.published_at, p.publish_at, p.held_at)
		FROM gtm_publications p JOIN gtm_blog_post_snapshots snapshot
		  ON snapshot.org_id = p.org_id AND snapshot.publication_id = p.id
		WHERE p.org_id = $1 AND p.integration_kind = $2
		  AND (p.status = $3 OR (p.status = $4 AND p.id = ANY($5)))
		ORDER BY 6 DESC, p.id`,
		orgID, HostedBlogIntegration, string(PublicationPublished), string(PublicationHeld), also)
	if err != nil {
		return nil, fmt.Errorf("list gtm blog posts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []BlogPost
	for rows.Next() {
		var b BlogPost
		if err := rows.Scan(&b.PublicationID, &b.ItemID, &b.Slug, &b.Title, &b.BodyMD, &b.PublishedAt); err != nil {
			return nil, fmt.Errorf("list gtm blog posts: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (p pgStore) BlogSlugTaken(ctx context.Context, orgID, slug string) (bool, error) {
	var n int
	err := p.db.QueryRow(ctx, `SELECT count(*) FROM gtm_publications WHERE org_id = $1 AND integration_kind = $2
		AND external_post_id = $3 AND status IN ($4, $5)`,
		orgID, HostedBlogIntegration, slug, string(PublicationHeld), string(PublicationPublished)).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("check gtm blog slug: %w", err)
	}
	return n > 0, nil
}

func (p pgStore) ListDueBlogHolds(ctx context.Context, orgID string, now time.Time) ([]*store.GtmPublication, error) {
	rows, err := store.ListGtmPublication(ctx, p.db,
		orm.WhereEq(store.GtmPublicationFieldOrgID, orgID),
		orm.WhereEq(store.GtmPublicationFieldIntegrationKind, HostedBlogIntegration),
		orm.WhereEq(store.GtmPublicationFieldStatus, string(PublicationHeld)),
		orm.WhereLte(store.GtmPublicationFieldPublishAt, now),
		orm.WithLimit(50))
	if err != nil {
		return nil, fmt.Errorf("list due gtm blog holds: %w", err)
	}
	return rows, nil
}

func (p pgStore) WithdrawPublication(ctx context.Context, orgID, id string, at time.Time) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_publications SET status = $1, updated_at = $2
		WHERE org_id = $3 AND id = $4 AND status IN ($5, $6)`,
		string(PublicationWithdrawn), at, orgID, id, string(PublicationHeld), string(PublicationPublished))
	return execUpdated(res, err, "withdraw gtm publication")
}

func (p pgStore) ListBlogReady(ctx context.Context, orgID, channelID string, limit int) ([]BlogReadyPost, error) {
	rows, err := p.db.Query(ctx, `SELECT i.id, i.title, i.revision, i.scheduled_at FROM gtm_items i
		WHERE i.org_id = $1 AND i.channel_id = $2 AND i.format = $3 AND i.status IN ($4, $5)
		  AND NOT EXISTS (SELECT 1 FROM gtm_publications p WHERE p.org_id = i.org_id AND p.item_id = i.id
		      AND p.channel_id = i.channel_id AND p.status IN ($6, $7))
		ORDER BY i.scheduled_at ASC NULLS LAST, i.created_at ASC LIMIT $8`,
		orgID, channelID, string(FormatLongPost), string(ItemApproved), string(ItemScheduled),
		string(PublicationHeld), string(PublicationPublished), limit)
	if err != nil {
		return nil, fmt.Errorf("list gtm blog ready posts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []BlogReadyPost
	for rows.Next() {
		var r BlogReadyPost
		if err := rows.Scan(&r.ItemID, &r.Title, &r.Revision, &r.ScheduledAt); err != nil {
			return nil, fmt.Errorf("list gtm blog ready posts: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
