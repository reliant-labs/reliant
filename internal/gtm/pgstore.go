// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/store"
)

// NewStore is Store over the ORM's gtm_* tables (the generated internal/store
// delegates). Called with the ctx Store.InTx hands its fn, every method joins
// that transaction.
func NewStore(db orm.Context) Store { return pgStore{db: db} }

type pgStore struct{ db orm.Context }

var _ Store = pgStore{}

// The columns an update writes: everything but the key, the org, the
// creation stamp (updated_at is stamped by the write) and, for a claim, its
// immutable text and category.
var (
	campaignUpdateCols = []string{
		store.GtmCampaignFieldName, store.GtmCampaignFieldGoal, store.GtmCampaignFieldPeriodStart,
		store.GtmCampaignFieldPeriodEnd, store.GtmCampaignFieldStatus, store.GtmCampaignFieldRevision,
		store.GtmCampaignFieldStrategyID, store.GtmCampaignFieldPlannedChannelIds, store.GtmCampaignFieldPlannedFormats,
		store.GtmCampaignFieldDirectionMd, store.GtmCampaignFieldDirectionUpdatedBy,
		store.GtmCampaignFieldDirectionUpdatedByKind, store.GtmCampaignFieldDirectionUpdatedAt,
		store.GtmCampaignFieldUtmCampaign,
	}
	itemUpdateCols = []string{
		store.GtmItemFieldCampaignID, store.GtmItemFieldFormat, store.GtmItemFieldChannelID,
		store.GtmItemFieldTitle, store.GtmItemFieldBodyMd, store.GtmItemFieldStatus, store.GtmItemFieldScheduledAt,
		store.GtmItemFieldEmailTo, store.GtmItemFieldEmailSubject, store.GtmItemFieldGmailMessageID,
		store.GtmItemFieldSentAt, store.GtmItemFieldSentBy, store.GtmItemFieldApprovalHash, store.GtmItemFieldRevision,
		store.GtmItemFieldPublishedURL, store.GtmItemFieldSentFrom, store.GtmItemFieldSentNote,
		store.GtmItemFieldGmailThreadID, store.GtmItemFieldGmailConnectionID,
		store.GtmItemFieldContactID, store.GtmItemFieldUtmTagging,
		store.GtmItemFieldAgentBodyMd, store.GtmItemFieldAgentSubject, store.GtmItemFieldAgentSavedAt, store.GtmItemFieldStyleVersion,
		store.GtmItemFieldFollowUpOfItemID, store.GtmItemFieldFollowUpAfterDays, store.GtmItemFieldInThread, store.GtmItemFieldPublishPrURL,
		store.GtmItemFieldEventID, store.GtmItemFieldSentVia, store.GtmItemFieldReviewerUserID, store.GtmItemFieldReviewerEnforced,
	}
	strategyUpdateCols = []string{
		store.GtmStrategyFieldName, store.GtmStrategyFieldGoalMd, store.GtmStrategyFieldTargetMetric,
		store.GtmStrategyFieldPeriodStart, store.GtmStrategyFieldPeriodEnd, store.GtmStrategyFieldStatus,
		store.GtmStrategyFieldCategory, store.GtmStrategyFieldUpdatedBy, store.GtmStrategyFieldRevision,
		store.GtmStrategyFieldLibraryKey, store.GtmStrategyFieldBodyMd, store.GtmStrategyFieldEvidence,
		store.GtmStrategyFieldTailorAnswers, store.GtmStrategyFieldSuggestedWorkflowMd,
	}
	channelUpdateCols = []string{
		store.GtmChannelFieldKey, store.GtmChannelFieldName, store.GtmChannelFieldMode, store.GtmChannelFieldIntegrationKind,
		store.GtmChannelFieldConnectionID, store.GtmChannelFieldManualInstructionsMd, store.GtmChannelFieldStatus,
		store.GtmChannelFieldChannelTypes, store.GtmChannelFieldFromAddress,
		store.GtmChannelFieldRevision,
		store.GtmChannelFieldUtmSource, store.GtmChannelFieldUtmMedium, store.GtmChannelFieldUtmSkip,
	}
	firstPartySourceUpdateCols = []string{
		store.GtmFirstPartySourceFieldDomains, store.GtmFirstPartySourceFieldRepos, store.GtmFirstPartySourceFieldProductNames,
		store.GtmFirstPartySourceFieldUpdatedBy, store.GtmFirstPartySourceFieldRevision,
		store.GtmFirstPartySourceFieldUpdatedAt, store.GtmFirstPartySourceFieldUpdatedByKind,
		store.GtmFirstPartySourceFieldUpdatedChatID, store.GtmFirstPartySourceFieldConfirmedByPerson,
		store.GtmFirstPartySourceFieldDomainsWrittenBy, store.GtmFirstPartySourceFieldReposWrittenBy,
		store.GtmFirstPartySourceFieldProductNamesWrittenBy, store.GtmFirstPartySourceFieldAuthorshipRevision,
	}
	positioningUpdateCols = []string{
		store.GtmPositioningFieldPositioningMd, store.GtmPositioningFieldAudiences,
		store.GtmPositioningFieldUpdatedBy, store.GtmPositioningFieldRevision,
		store.GtmPositioningFieldBusinessType, store.GtmPositioningFieldBusinessModels,
		store.GtmPositioningFieldUpdatedByKind,
	}
	claimUpdateCols = []string{
		store.GtmClaimFieldStatus, store.GtmClaimFieldSourceURL, store.GtmClaimFieldSourceKind,
		store.GtmClaimFieldVerifiedAt, store.GtmClaimFieldVerifiedBy, store.GtmClaimFieldExpiresOrRecheckAt,
		store.GtmClaimFieldNotes, store.GtmClaimFieldExcerpt, store.GtmClaimFieldRevision,
		store.GtmClaimFieldVerifiedByKind, store.GtmClaimFieldVerificationMethod, store.GtmClaimFieldVerificationRevision,
	}
)

// prospectBatchKey opts only identity-matching batch upserts into insertion
// race retries. RunTx bounds attempts and retains its serialization retries.
type prospectBatchKey struct{}

func (p pgStore) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if locked, _ := ctx.Value(blogPublishLockKey{}).(string); locked != "" {
		// RunTx joins the lock transaction; handled errors still need rollback.
		if _, err := p.db.Exec(ctx, "SAVEPOINT blog_operation"); err != nil {
			return err
		}
		err := fn(ctx)
		if err != nil {
			if _, rollbackErr := p.db.Exec(ctx, "ROLLBACK TO SAVEPOINT blog_operation"); rollbackErr != nil {
				return rollbackErr
			}
		}
		if _, releaseErr := p.db.Exec(ctx, "RELEASE SAVEPOINT blog_operation"); releaseErr != nil {
			return releaseErr
		}
		return err
	}
	if batch, _ := ctx.Value(prospectBatchKey{}).(bool); batch {
		return p.db.RunTx(ctx, orm.Serializable.WithRetryOn(func(err error) bool {
			switch orm.ConstraintName(err) {
			case store.GtmAccountConstraintOrgIDDomainKey, store.GtmContactConstraintOrgIDEmailKey,
				store.GtmContactConstraintOrgIDSourceRefKey, gtmCampaignContactsPkey:
				return orm.IsUniqueViolation(err)
			}
			return false
		}), fn)
	}
	// A save with an idempotency key the org holds returns that item, and
	// finds it by the key before it inserts: a unique violation there is
	// only a race with a save of the same key, and the re-run finds it.
	return p.db.RunTx(ctx, orm.Serializable.WithRetryOn(func(err error) bool {
		return orm.ConstraintName(err) == store.GtmItemConstraintOrgIDIdempotencyKeyKey && orm.IsUniqueViolation(err)
	}), fn)
}

// --- campaigns ---

func (p pgStore) ListCampaigns(ctx context.Context, f CampaignFilter) ([]*store.GtmCampaign, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmCampaignFieldOrgID, f.OrgID)}
	if f.Status != "" {
		opts = append(opts, orm.WhereEq(store.GtmCampaignFieldStatus, string(f.Status)))
	}
	if f.StrategyID != "" {
		opts = append(opts, orm.WhereEq(store.GtmCampaignFieldStrategyID, f.StrategyID))
	}
	opts = append(opts, newestFirst, pageOpts(f.Limit, f.Offset))
	rows, err := store.ListGtmCampaign(ctx, p.db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list gtm campaigns: %w", err)
	}
	return rows, nil
}

func (p pgStore) GetCampaign(ctx context.Context, orgID, id string) (*store.GtmCampaign, error) {
	rows, err := store.ListGtmCampaign(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm campaign")
}

func (p pgStore) CreateCampaign(ctx context.Context, row *store.GtmCampaign) error {
	return classify(store.CreateGtmCampaign(ctx, p.db, row), "create gtm campaign")
}

func (p pgStore) UpdateCampaign(ctx context.Context, row *store.GtmCampaign, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmCampaignWhere(ctx, p.db, &v, campaignUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	return updated(n, err, "update gtm campaign")
}

func (p pgStore) GetCampaignUTMKey(ctx context.Context, orgID, key string) (*store.GtmCampaignUtmKey, error) {
	rows, err := store.ListGtmCampaignUtmKey(ctx, p.db,
		orm.WhereEq(store.GtmCampaignUtmKeyFieldOrgID, orgID), orm.WhereEq(store.GtmCampaignUtmKeyFieldUtmCampaign, key), orm.WithLimit(1))
	return one(rows, err, "gtm campaign utm key")
}

// SetCampaignUTMKey is a raw statement: it leaves revision and updated_at
// alone (the generated UpdateWhere stamps the wall clock).
func (p pgStore) SetCampaignUTMKey(ctx context.Context, orgID, campaignID, key string, at time.Time) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_campaigns SET utm_campaign = $1 WHERE org_id = $2 AND id = $3 AND utm_campaign = ''`,
		key, orgID, campaignID)
	if err := execUpdated(res, err, "set gtm campaign utm key"); err != nil {
		return err
	}
	return p.RecordCampaignUTMKey(ctx, &store.GtmCampaignUtmKey{OrgID: orgID, UtmCampaign: key, CampaignID: campaignID, CreatedAt: at})
}

func (p pgStore) RecordCampaignUTMKey(ctx context.Context, row *store.GtmCampaignUtmKey) error {
	_, err := p.db.Exec(ctx, `INSERT INTO gtm_campaign_utm_keys (org_id, utm_campaign, campaign_id, created_at)
		VALUES ($1, $2, $3, $4) ON CONFLICT (org_id, utm_campaign) DO NOTHING`,
		row.OrgID, row.UtmCampaign, row.CampaignID, row.CreatedAt)
	return classify(err, "record gtm campaign utm key")
}

func (p pgStore) ListCampaignUTMKeys(ctx context.Context, orgID, campaignID string) ([]string, error) {
	rows, err := store.ListGtmCampaignUtmKey(ctx, p.db,
		orm.WhereEq(store.GtmCampaignUtmKeyFieldOrgID, orgID), orm.WhereEq(store.GtmCampaignUtmKeyFieldCampaignID, campaignID),
		orm.WithOrderBy("created_at ASC, utm_campaign ASC", orm.Asc))
	if err != nil {
		return nil, classify(err, "list gtm campaign utm keys")
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.UtmCampaign)
	}
	return out, nil
}

// --- items ---

func (p pgStore) ListItems(ctx context.Context, f ItemFilter) ([]*store.GtmItem, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmItemFieldOrgID, f.OrgID)}
	opts = append(opts, linkFilter(store.GtmItemFieldCampaignID, f.CampaignID)...)
	if f.Format != "" {
		opts = append(opts, orm.WhereEq(store.GtmItemFieldFormat, string(f.Format)))
	}
	opts = append(opts, linkFilter(store.GtmItemFieldChannelID, f.ChannelID)...)
	if f.Status != "" {
		opts = append(opts, orm.WhereEq(store.GtmItemFieldStatus, string(f.Status)))
	}
	if f.ScheduledFrom != nil {
		opts = append(opts, orm.WhereGte(store.GtmItemFieldScheduledAt, *f.ScheduledFrom))
	}
	if f.ScheduledTo != nil {
		opts = append(opts, orm.WhereLt(store.GtmItemFieldScheduledAt, *f.ScheduledTo))
	}
	if f.ContactID != nil {
		opts = append(opts, orm.WhereEq(store.GtmItemFieldContactID, *f.ContactID))
	}
	if f.FollowUpOf != nil {
		opts = append(opts, orm.WhereEq(store.GtmItemFieldFollowUpOfItemID, *f.FollowUpOf))
	}
	if f.DueBefore != nil {
		opts = append(opts, orm.WhereIsNotNull(store.GtmItemFieldFollowUpOfItemID),
			orm.WhereLt(store.GtmItemFieldScheduledAt, *f.DueBefore),
			orm.WhereIn(store.GtmItemFieldStatus, []string{string(ItemDraft), string(ItemReview), string(ItemApproved)}),
			orm.WhereEq(store.GtmItemFieldApprovalHash, ""))
	}
	if f.NeedsResponse != nil {
		opts = append(opts, orm.WhereEq(store.GtmItemFieldNeedsResponse, *f.NeedsResponse))
	}
	if f.GmailThreadID != "" {
		opts = append(opts, orm.WhereEq(store.GtmItemFieldGmailThreadID, f.GmailThreadID))
	}
	opts = append(opts, linkFilter(store.GtmItemFieldEventID, f.EventID)...)
	if f.HeldBefore != nil {
		opts = append(opts, orm.WhereEq(store.GtmItemFieldStatus, string(ItemApproved)),
			orm.WhereNotEq(store.GtmItemFieldApprovalHash, ""), orm.WhereLte(store.GtmItemFieldUpdatedAt, *f.HeldBefore))
	}
	if len(f.NotReviewers) > 0 {
		opts = append(opts, func(q *bun.SelectQuery) {
			q.Where("(reviewer_user_id IS NULL OR reviewer_user_id NOT IN (?))", bun.List(f.NotReviewers))
		})
	}
	opts = append(opts, calendarOrder, pageOpts(f.Limit, f.Offset))
	rows, err := store.ListGtmItem(ctx, p.db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list gtm items: %w", err)
	}
	return rows, nil
}

func (p pgStore) GetItem(ctx context.Context, orgID, id string) (*store.GtmItem, error) {
	rows, err := store.ListGtmItem(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm item")
}

// The hold writes are raw statements: they set updated_at to the hold's own
// time (the generated UpdateWhere stamps the wall clock over it) and, for an
// invalidating release, advance the revision in the same statement.

func (p pgStore) HoldItemSend(ctx context.Context, orgID, id string, revision int32, hash string, at time.Time) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_items SET approval_hash = $1, updated_at = $2
		WHERE org_id = $3 AND id = $4 AND revision = $5 AND status = $6 AND approval_hash = ''`,
		hash, at, orgID, id, revision, string(ItemApproved))
	return execUpdated(res, err, "hold gtm item send")
}

func (p pgStore) ReleaseItemSend(ctx context.Context, orgID, id string, revision int32, hash string, at time.Time, invalidate bool, status ItemStatus) error {
	bump := 0
	if invalidate {
		bump = 1
	}
	res, err := p.db.Exec(ctx, `UPDATE gtm_items SET approval_hash = '', revision = revision + $1, updated_at = $2, status = $8
		WHERE org_id = $3 AND id = $4 AND revision = $5 AND status = $6 AND approval_hash = $7`,
		bump, at, orgID, id, revision, string(ItemApproved), hash, string(status))
	return execUpdated(res, err, "release gtm item send")
}

func execUpdated(res sql.Result, err error, op string) error {
	if err != nil {
		return classify(err, op)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	return updated(n, nil, op)
}

func (p pgStore) CreateItem(ctx context.Context, row *store.GtmItem) error {
	return classify(store.CreateGtmItem(ctx, p.db, row), "create gtm item")
}

func (p pgStore) FindItemByIdempotencyKey(ctx context.Context, orgID, key string) (*store.GtmItem, error) {
	rows, err := store.ListGtmItem(ctx, p.db,
		orm.WhereEq(store.GtmItemFieldOrgID, orgID), orm.WhereEq(store.GtmItemFieldIdempotencyKey, key), orm.WithLimit(1))
	return one(rows, err, "gtm item")
}

func (p pgStore) UpdateItem(ctx context.Context, row *store.GtmItem, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmItemWhere(ctx, p.db, &v, itemUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	return updated(n, err, "update gtm item")
}

// --- positioning ---

func (p pgStore) GetPositioning(ctx context.Context, orgID string) (*store.GtmPositioning, error) {
	rows, err := store.ListGtmPositioning(ctx, p.db, orm.WhereEq(store.GtmPositioningFieldOrgID, orgID), orm.WithLimit(1))
	return one(rows, err, "gtm positioning")
}

func (p pgStore) CreatePositioning(ctx context.Context, row *store.GtmPositioning) error {
	err := store.CreateGtmPositioning(ctx, p.db, row)
	if orm.IsUniqueViolation(err) {
		// The org's row appeared since the read: someone else wrote first.
		return ErrRevisionConflict
	}
	return classify(err, "create gtm positioning")
}

func (p pgStore) UpdatePositioning(ctx context.Context, row *store.GtmPositioning, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmPositioningWhere(ctx, p.db, &v, positioningUpdateCols,
		orm.WhereEq(store.GtmPositioningFieldOrgID, row.OrgID),
		orm.WhereEq(store.GtmPositioningFieldRevision, expected))
	return updated(n, err, "update gtm positioning")
}

func (p pgStore) CreatePositioningRevision(ctx context.Context, row *store.GtmPositioningRevision) error {
	err := store.CreateGtmPositioningRevision(ctx, p.db, row)
	if orm.IsUniqueViolation(err) {
		// Another write recorded this revision first.
		return ErrRevisionConflict
	}
	return classify(err, "create gtm positioning revision")
}

func (p pgStore) ListPositioningRevisions(ctx context.Context, orgID string, limit, offset int) ([]*store.GtmPositioningRevision, error) {
	rows, err := store.ListGtmPositioningRevision(ctx, p.db,
		orm.WhereEq(store.GtmPositioningRevisionFieldOrgID, orgID),
		orm.WithOrderBy("revision DESC", orm.Desc), pageOpts(limit, offset))
	return rows, classify(err, "list gtm positioning revisions")
}

func (p pgStore) GetPositioningRevision(ctx context.Context, orgID string, revision int32) (*store.GtmPositioningRevision, error) {
	rows, err := store.ListGtmPositioningRevision(ctx, p.db,
		orm.WhereEq(store.GtmPositioningRevisionFieldOrgID, orgID),
		orm.WhereEq(store.GtmPositioningRevisionFieldRevision, revision), orm.WithLimit(1))
	return one(rows, err, "gtm positioning revision")
}

func (p pgStore) PrunePositioningRevisions(ctx context.Context, orgID string, keep int) error {
	_, err := p.db.Exec(ctx, `DELETE FROM gtm_positioning_revisions r
		WHERE r.org_id = $1
		  AND r.revision <= (SELECT max(revision) FROM gtm_positioning_revisions WHERE org_id = $1) - $2
		  AND NOT EXISTS (SELECT 1 FROM gtm_positioning_revisions t WHERE t.org_id = $1 AND t.restored_from_revision = r.revision)`,
		orgID, keep)
	return classify(err, "prune gtm positioning revisions")
}

// --- first-party sources ---

func (p pgStore) GetFirstPartySources(ctx context.Context, orgID string) (*store.GtmFirstPartySource, error) {
	rows, err := store.ListGtmFirstPartySource(ctx, p.db, orm.WhereEq(store.GtmFirstPartySourceFieldOrgID, orgID), orm.WithLimit(1))
	return one(rows, err, "gtm first-party sources")
}

func (p pgStore) CreateFirstPartySources(ctx context.Context, row *store.GtmFirstPartySource) error {
	err := store.CreateGtmFirstPartySource(ctx, p.db, row)
	if orm.IsUniqueViolation(err) {
		// The org's row appeared since the read: someone else wrote first.
		return ErrRevisionConflict
	}
	return classify(err, "create gtm first-party sources")
}

func (p pgStore) UpdateFirstPartySources(ctx context.Context, row *store.GtmFirstPartySource, expected int32) error {
	v := *row
	v.Revision = expected + 1
	v.AuthorshipRevision = v.Revision
	n, err := store.UpdateGtmFirstPartySourceWhere(ctx, p.db, &v, firstPartySourceUpdateCols,
		orm.WhereEq(store.GtmFirstPartySourceFieldOrgID, row.OrgID),
		orm.WhereEq(store.GtmFirstPartySourceFieldRevision, expected))
	return updated(n, err, "update gtm first-party sources")
}

// --- claims ---

func (p pgStore) ListClaims(ctx context.Context, f ClaimFilter) ([]*store.GtmClaim, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmClaimFieldOrgID, f.OrgID)}
	if f.Status != "" {
		opts = append(opts, orm.WhereEq(store.GtmClaimFieldStatus, string(f.Status)))
	}
	if f.Category != "" {
		opts = append(opts, orm.WhereEq(store.GtmClaimFieldCategory, string(f.Category)))
	}
	if f.Search != "" {
		opts = append(opts, orm.WhereILike(store.GtmClaimFieldText, "%"+orm.EscapeLike(f.Search)+"%"))
	}
	opts = append(opts, newestFirst, pageOpts(f.Limit, f.Offset))
	rows, err := store.ListGtmClaim(ctx, p.db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list gtm claims: %w", err)
	}
	return rows, nil
}

func (p pgStore) GetClaim(ctx context.Context, orgID, id string) (*store.GtmClaim, error) {
	rows, err := store.ListGtmClaim(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm claim")
}

func (p pgStore) CreateClaim(ctx context.Context, row *store.GtmClaim) error {
	return classify(store.CreateGtmClaim(ctx, p.db, row), "create gtm claim")
}

func (p pgStore) UpdateClaim(ctx context.Context, row *store.GtmClaim, expected int32) error {
	v := *row
	v.Revision = expected + 1
	v.VerificationRevision = v.Revision
	n, err := store.UpdateGtmClaimWhere(ctx, p.db, &v, claimUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	return updated(n, err, "update gtm claim")
}

// --- query pieces ---

// Every gtm_* table but the positioning has id, org_id and created_at.
var (
	newestFirst   = orm.WithOrderBy("created_at DESC, id DESC", orm.Desc)
	calendarOrder = orm.QueryOption(func(q *bun.SelectQuery) {
		q.OrderExpr("? ASC NULLS LAST, ? DESC, ? DESC",
			bun.Ident(store.GtmItemFieldScheduledAt), bun.Ident(store.GtmItemFieldCreatedAt), bun.Ident(store.GtmItemFieldID))
	})
)

func byOrgID(orgID, id string) []orm.QueryOption {
	return []orm.QueryOption{orm.WhereEq("org_id", orgID), orm.WhereEq("id", id), orm.WithLimit(1)}
}

func atRevision(orgID, id string, expected int32) []orm.QueryOption {
	return []orm.QueryOption{orm.WhereEq("org_id", orgID), orm.WhereEq("id", id), orm.WhereEq("revision", expected)}
}

// linkFilter is a nil link (any), a pointer to "" (unlinked) or an id.
func linkFilter(col string, id *string) []orm.QueryOption {
	switch {
	case id == nil:
		return nil
	case *id == "":
		return []orm.QueryOption{orm.WhereIsNull(col)}
	}
	return []orm.QueryOption{orm.WhereEq(col, *id)}
}

func pageOpts(limit, offset int) orm.QueryOption {
	return func(q *bun.SelectQuery) {
		if limit > 0 {
			q.Limit(int64(limit))
		}
		if offset > 0 {
			q.Offset(int64(offset))
		}
	}
}

func one[T any](rows []*T, err error, what string) (*T, error) {
	if err != nil {
		return nil, fmt.Errorf("get %s: %w", what, err)
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	return rows[0], nil
}

func updated(n int64, err error, op string) error {
	if err != nil {
		return classify(err, op)
	}
	if n == 0 {
		return ErrRevisionConflict
	}
	return nil
}

// classify converts a write's driver error to the package's errors at the
// storage edge: a same-org link refused by its composite foreign key is a
// *LinkError, a claim text the org holds is ErrClaimExists, and any other
// CHECK is a *ValidationError naming the constraint.
func classify(err error, op string) error {
	if err == nil {
		return nil
	}
	switch name := orm.ConstraintName(err); name {
	case store.GtmItemConstraintCampaignSameOrgFkey, store.GtmAssetConstraintCampaignSameOrgFkey:
		return &LinkError{Field: "campaign_id"}
	case store.GtmItemConstraintChannelSameOrgFkey:
		return &LinkError{Field: "channel_id"}
	case store.GtmItemConstraintAngleSameOrgFkey:
		return &LinkError{Field: "angle_id"}
	case store.GtmItemConstraintFollowUpSameOrgFkey:
		return &LinkError{Field: "follow_up_of_item_id"}
	case store.GtmCampaignConstraintStrategySameOrgFkey:
		return &LinkError{Field: "strategy_id"}
	case store.GtmAssetConstraintItemSameOrgFkey, store.GtmPublicationConstraintItemSameOrgFkey:
		return &LinkError{Field: "item_id"}
	case store.GtmPublicationConstraintChannelSameOrgFkey:
		return &LinkError{Field: "channel_id"}
	case store.GtmItemConstraintContactSameOrgFkey:
		return &LinkError{Field: "contact_id"}
	case store.GtmItemConstraintEventSameOrgFkey:
		return &LinkError{Field: "event_id"}
	case store.GtmChannelConstraintOrgIDKeyKey:
		return ErrChannelExists
	case store.GtmClaimConstraintOrgIDTextNormKey:
		return ErrClaimExists
	case store.GtmMetricSnapshotConstraintOneLiveIdx:
		return ErrMetricSnapshotExists
	default:
		if orm.IsCheckViolation(err) {
			return &ValidationError{Field: name, Reason: "violates a constraint"}
		}
	}
	return fmt.Errorf("%s: %w", op, err)
}
