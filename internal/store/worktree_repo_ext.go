// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for Worktree. The generated worktree_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: worktreeRepo (a *crud.Repo[Worktree]) and the
//     package-level GetWorktreeByID / ListWorktree / CreateWorktree / UpdateWorktree / DeleteWorktree
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     Worktree struct (or your own row type).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Example (uncomment and adapt):
//
//	func FindWorktreeBy(ctx context.Context, db orm.Context, /* args */) ([]*Worktree, error) {
//		var rows []*Worktree
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("name = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveWorktrees(ctx context.Context, db orm.Context) ([]*Worktree, error) {
//		return ListWorktree(ctx, db, orm.WhereEq("name", true))
//	}
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// WorktreeExtra carries fields on Worktree that are NOT columns — computed
// values, transient state, anything derived rather than stored. Worktree is
// embedded on WorktreeExtra (see worktree_orm.go), so a field added here is a field on
// every Worktree value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type WorktreeExtra struct {
}

// worktrees.deleted_at is the ARCHIVE stamp, not a soft-delete tombstone
// (COMMENT ON COLUMN … 'forge:no-soft-delete'): an archived workspace is
// still a row callers read, update, unarchive and sweep, so no query here
// filters it out implicitly. One that wants live rows only says
// deleted_at IS NULL itself.

// liveNameIndex is the partial unique index that holds a worktree name for
// the project's unarchived rows.
const liveNameIndex = WorktreeConstraintProjectIDNameLiveKey

// nameTakenOr turns a violation of the live-name index into
// core.ErrWorktreeNameTaken and leaves any other error alone.
func nameTakenOr(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == liveNameIndex {
		return core.ErrWorktreeNameTaken
	}
	// A workspace in a project scheduled for deletion (project_schedule.go).
	return projectDeletedError(err)
}

// InsertWorktree stores a new worktree with the timestamps the caller set.
// A builder insert rather than CreateWorktree, so the two columns only later
// writes set are left out and take their DEFAULTs. A second live worktree
// with the same name in the project is core.ErrWorktreeNameTaken.
func InsertWorktree(ctx context.Context, db orm.Context, w *core.Worktree) error {
	// cleanup_metadata and failure_reason are written only by the later
	// settle and sweep writes; a new row takes their column defaults.
	_, err := db.Bun().NewInsert().Model(worktreeFromCore(w)).
		ExcludeColumn(WorktreeFieldCleanupMetadata, WorktreeFieldFailureReason).
		Exec(ctx)
	return nameTakenOr(err)
}

// EnsureMainWorktree gives the project its main worktree when it has no live
// one: named after the project's default branch ("main" when it has none), on
// the project's path, active. One statement, so it is idempotent and safe to
// race: a project that already has a live main worktree, or a live worktree of
// that name, is left as it is, and so is one scheduled for deletion (which
// admits no new worktree). created says whether this call stored one.
//
// Stage one initializes new projects here. ListWorktrees retains compatibility
// repair for legacy writers and transient initialization failures; bounded
// catch-up reconciliation and removal of read-time repair are a later stage.
func EnsureMainWorktree(ctx context.Context, db orm.Context, projectID string, at time.Time) (created bool, err error) {
	res, err := db.Bun().NewRaw(`INSERT INTO worktrees (id, name, path, branch, base_branch, project_id, status, created_at, updated_at, last_active, is_main)
SELECT ?, b.name, p.path, b.name, b.name, p.id, ?, ?, ?, ?, true
FROM projects p CROSS JOIN LATERAL (SELECT COALESCE(NULLIF(p.default_branch, ''), 'main') AS name) b
WHERE p.id = ? AND p.delete_after IS NULL
  AND NOT EXISTS (SELECT 1 FROM worktrees w WHERE w.project_id = p.id AND w.is_main AND w.deleted_at IS NULL)
ON CONFLICT DO NOTHING`,
		uuid.New().String(), int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE), at, at, at, projectID).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("ensure main worktree: %w", projectDeletedError(err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("ensure main worktree: %w", err)
	}
	return n == 1, nil
}

// GetWorktree returns the worktree, archived or not; a missing one wraps
// core.ErrWorktreeNotFound.
func GetWorktree(ctx context.Context, db orm.Context, id string) (*core.Worktree, error) {
	w, err := firstWorktree(ctx, db, func(q *bun.SelectQuery) { q.Where("id = ?", id) })
	if err != nil {
		return nil, fmt.Errorf("failed to get worktree: %w", err)
	}
	if w == nil {
		return nil, fmt.Errorf("%w: %s", core.ErrWorktreeNotFound, id)
	}
	return w, nil
}

// GetWorktreeByPath returns a worktree, archived or not, at path.
func GetWorktreeByPath(ctx context.Context, db orm.Context, path string) (*core.Worktree, error) {
	w, err := firstWorktree(ctx, db, func(q *bun.SelectQuery) { q.Where("path = ?", path) })
	if err != nil {
		return nil, fmt.Errorf("failed to get worktree by path: %w", err)
	}
	if w == nil {
		return nil, fmt.Errorf("%w: %s", core.ErrWorktreeNotFound, path)
	}
	return w, nil
}

// GetWorktreeByIdempotencyKey returns the worktree a previous create already
// produced for this key, or nil when there is none. Scoped by project
// because the key is client-generated.
func GetWorktreeByIdempotencyKey(ctx context.Context, db orm.Context, projectID, key string) (*core.Worktree, error) {
	// An empty key means the caller opted out of idempotency, not that it is
	// asking about the rows that happen to have no key.
	if projectID == "" || key == "" {
		return nil, nil
	}
	return firstWorktree(ctx, db, func(q *bun.SelectQuery) {
		q.Where("project_id = ?", projectID).Where("idempotency_key = ?", key)
	})
}

// GetLiveWorktreeByName returns the one unarchived worktree holding a name,
// or nil; worktrees_project_id_name_live_key guarantees there is at most
// one.
func GetLiveWorktreeByName(ctx context.Context, db orm.Context, projectID, name string) (*core.Worktree, error) {
	return firstWorktree(ctx, db, func(q *bun.SelectQuery) {
		q.Where("project_id = ?", projectID).Where("name = ?", name).Where("deleted_at IS NULL")
	})
}

// ListFailedWorktreesForDaemon returns the FAILED workspaces, archived ones
// included, created on daemonID since `since` that hold no path and whose
// leftover checkouts are not yet known to be gone (cleanup_metadata
// directory_deleted), newest first, at most limit. A create whose answer was
// lost leaves its finished checkout behind under such a row (reliant #2413);
// the daemon is asked to remove it when it next connects.
func ListFailedWorktreesForDaemon(ctx context.Context, db orm.Context, daemonID string, since time.Time, limit int) ([]*core.Worktree, error) {
	var rows []*Worktree
	err := db.Bun().NewSelect().Model(&rows).
		Where("worktrees.daemon_id = ?", daemonID).
		Where("worktrees.status = ?", reliantv1.WorktreeStatus_WORKTREE_STATUS_FAILED).
		Where("worktrees.is_main = false").
		Where("worktrees.path = ''").
		Where("worktrees.created_at >= ?", since).
		Where(cleanupMetadataPending).
		OrderExpr("worktrees.created_at DESC").
		Limit(int64(limit)).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list failed worktrees for daemon: %w", err)
	}
	return worktreesToCore(rows), nil
}

// ListWorktreesByBranch returns every worktree, archived included, recorded
// against a branch: an archived row's checkout or branch may outlive the
// archive.
func ListWorktreesByBranch(ctx context.Context, db orm.Context, projectID, branch string) ([]*core.Worktree, error) {
	var rows []*Worktree
	err := db.Bun().NewSelect().Model(&rows).
		Where("project_id = ?", projectID).
		Where("branch = ?", branch).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	return worktreesToCore(rows), nil
}

// ListWorktrees lists live workspaces by default. IncludeArchived adds the
// archived ones after them; ArchivedOnly lists only the archived ones, most
// recently archived first; MainOnly narrows to the project's main
// workspace. A zero limit is 100.
func ListWorktrees(ctx context.Context, db orm.Context, f core.WorktreeFilters) ([]*core.Worktree, error) {
	limit := f.Limit
	if limit == 0 {
		limit = 100
	}
	var rows []*Worktree
	q := db.Bun().NewSelect().Model(&rows)
	if f.ProjectID != nil {
		q.Where("project_id = ?", *f.ProjectID)
	}
	if f.ChatID != nil {
		q.Where("chat_id = ?", *f.ChatID)
	}
	if f.Status != nil {
		q.Where("status = ?", *f.Status)
	}
	if f.DaemonID != nil {
		q.Where("daemon_id = ?", *f.DaemonID)
	}
	if f.MainOnly {
		q.Where("is_main")
	}
	switch {
	case f.ArchivedOnly:
		q.Where("deleted_at IS NOT NULL")
	case !f.IncludeArchived:
		q.Where("deleted_at IS NULL")
	}
	err := q.OrderExpr("(deleted_at IS NOT NULL), is_main DESC, COALESCE(deleted_at, last_active) DESC, id").
		Limit(int64(limit)).
		Offset(int64(f.Offset)).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list worktrees: %w", err)
	}
	return worktreesToCore(rows), nil
}

// ListWorktreesByIDs returns the named worktrees, archived ones included: a
// chat's workspace being archived must not hide the chat.
func ListWorktreesByIDs(ctx context.Context, db orm.Context, ids []string) ([]*core.Worktree, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var rows []*Worktree
	err := db.Bun().NewSelect().Model(&rows).
		Where("id IN (?)", bun.List(ids)).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list worktrees by id: %w", err)
	}
	return worktreesToCore(rows), nil
}

// ListMainWorktreesForUser returns the live main workspace of each project
// userID owns, or of the projects named when projects is non-empty.
// Ownership is part of the query: a project id that is not the caller's
// yields nothing.
func ListMainWorktreesForUser(ctx context.Context, db orm.Context, userID string, projects []string) ([]*core.Worktree, error) {
	var rows []*Worktree
	q := db.Bun().NewSelect().Model(&rows).
		Where("is_main").
		Where("deleted_at IS NULL").
		Where("project_id IN (SELECT id FROM projects WHERE user_id = ?)", userID)
	switch len(projects) {
	case 0:
	case 1:
		q = q.Where("project_id = ?", projects[0])
	default:
		q = q.Where("project_id IN (?)", bun.List(projects))
	}
	if err := q.OrderExpr("project_id, id").Scan(ctx); err != nil {
		return nil, fmt.Errorf("failed to list main worktrees: %w", err)
	}
	return worktreesToCore(rows), nil
}

// ReplaceWorktree rewrites a worktree's mutable columns, archived or not,
// and stamps updated_at. Path is among them because asynchronous creation
// only learns the on-disk location after the daemon reports it: the row is
// inserted as CREATING with an empty path and settled here — as is
// failure_reason, when it settles FAILED. A missing worktree is not an
// error.
func ReplaceWorktree(ctx context.Context, db orm.Context, w *core.Worktree) error {
	_, err := db.Bun().NewUpdate().Model(worktreeFromCore(w)).
		Column(WorktreeFieldName, WorktreeFieldBranch, WorktreeFieldStatus, WorktreeFieldBaseBranch,
			WorktreeFieldBaseBranches, WorktreeFieldLastActive, WorktreeFieldPath, WorktreeFieldFailureReason).
		Set("updated_at = NOW()").
		Where("id = ?", w.ID).
		Exec(ctx)
	return recoveryAdmissionError(err)
}

// SetWorktreeCleanupMetadata replaces a worktree's cleanup metadata (nil
// clears it) and stamps updated_at.
func SetWorktreeCleanupMetadata(ctx context.Context, db orm.Context, id string, metadata *core.CleanupMetadata) error {
	encoded, err := encodeCleanupMetadata(metadata)
	if err != nil {
		return err
	}
	_, err = db.Bun().NewUpdate().Model((*Worktree)(nil)).
		Set("cleanup_metadata = ?", encoded).
		Set("updated_at = NOW()").
		Where("id = ?", id).
		Exec(ctx)
	return err
}

// MergeWorktreeCleanupMetadata is a read-modify-write of one row's
// cleanup_metadata under SELECT ... FOR UPDATE, so settle, sweep and clean-up
// running on different replicas never lose each other's updates. fn gets the
// stored metadata and whether the row is archived; it returns false to write
// nothing.
//
// The row lock is the whole guarantee, so the transaction is READ COMMITTED,
// as the hand SQL's BeginTx(nil) was (internal/db/SCHEMA.md rule 7): a merge
// queued behind another writer's lock then reads that writer's committed
// value. Under the ORM's SERIALIZABLE default the same read fails with 40001,
// and under contention the retries run out and an update is lost
// (TestMergeWorktreeCleanupMetadataLoserReadsTheWinnersWrite). fn may still
// run more than once — a deadlock (40P01) is retried — each time on a fresh
// copy of the stored value.
func MergeWorktreeCleanupMetadata(ctx context.Context, db orm.Context, id string, fn func(m *core.CleanupMetadata, archived bool) bool) error {
	return db.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts), func(ctx context.Context) error {
		var row Worktree
		err := db.Bun().NewSelect().Model(&row).
			Column(WorktreeFieldCleanupMetadata, WorktreeFieldDeletedAt).
			Where("id = ?", id).
			For("UPDATE").
			Scan(ctx)
		if err != nil {
			return err
		}
		meta := core.CleanupMetadata{}
		if row.CleanupMetadata != nil && *row.CleanupMetadata != "" {
			_ = json.Unmarshal([]byte(*row.CleanupMetadata), &meta)
		}
		if !fn(&meta, row.DeletedAt != nil) {
			return nil
		}
		return SetWorktreeCleanupMetadata(ctx, db, id, &meta)
	})
}

// MergeUnownedWorktreeCleanupMetadata is MergeWorktreeCleanupMetadata for an
// archived row with no machine on record, and only while it has none: the
// row is selected FOR UPDATE with daemon_id IS NULL, the lock
// AdoptWorktreeDaemon's UPDATE takes too, so a machine that claims the row
// first leaves nothing to merge, and fn sees the stored value of a row nobody
// can claim until it commits. It reports whether fn's change was written.
func MergeUnownedWorktreeCleanupMetadata(ctx context.Context, db orm.Context, id string, fn func(m *core.CleanupMetadata) bool) (bool, error) {
	if id == "" {
		return false, fmt.Errorf("worktree ID cannot be empty")
	}
	wrote := false
	err := db.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts), func(ctx context.Context) error {
		wrote = false
		var rows []Worktree
		err := db.Bun().NewSelect().Model(&rows).
			Column(WorktreeFieldCleanupMetadata).
			Where("id = ?", id).
			Where("daemon_id IS NULL").
			Where("deleted_at IS NOT NULL").
			For("UPDATE").
			Scan(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		meta := core.CleanupMetadata{}
		if rows[0].CleanupMetadata != nil && *rows[0].CleanupMetadata != "" {
			_ = json.Unmarshal([]byte(*rows[0].CleanupMetadata), &meta)
		}
		if !fn(&meta) {
			return nil
		}
		if err := SetWorktreeCleanupMetadata(ctx, db, id, &meta); err != nil {
			return err
		}
		wrote = true
		return nil
	})
	return wrote, err
}

// cleanupMetadataPending is true while a row's directory may still be on
// disk: it has no cleanup metadata saying directory_deleted. The jsonb cast
// sits inside a CASE so a hand-edited value cannot fail the whole listing.
const cleanupMetadataPending = `(CASE WHEN worktrees.cleanup_metadata IS NULL OR worktrees.cleanup_metadata = '' THEN false
	ELSE COALESCE((worktrees.cleanup_metadata::jsonb ->> 'directory_deleted')::boolean, false) END) = false`

// ownerCheckoutPath is the project's INSTALLED checkout on the worktree's
// owner — its project_daemons row — which is the repo a reclaim runs git in on
// that machine. Nothing else answers: a row of a clone still landing or one
// that failed is not a repository, projects.path is where the project was
// created (another machine's path, possibly another clone), and a worktree
// with no recorded owner has no machine to ask. Those get "", and the sweep
// skips every step that needs a repository (reclaim, snapshot, git branch -D)
// rather than guess one.
const ownerCheckoutPath = "COALESCE(pd.path, '')"

// ownerCheckoutJoin joins a worktree to its owner's installed checkout.
const ownerCheckoutJoin = "LEFT JOIN project_daemons AS pd ON pd.project_id = worktrees.project_id AND pd.daemon_id = worktrees.daemon_id AND pd.install_state = 'installed'"

// ListWorktreesForReclaim returns every workspace whose directory a daemon
// may still hold: not main, has a path, and not already known to be
// removed. CREATING and FAILED rows have no directory yet. Archived rows are
// the ones to remove; the rest are locked as reliant-owned. owner_user_id
// lets the sweep find the daemon's connection. Unbounded.
func ListWorktreesForReclaim(ctx context.Context, db orm.Context) ([]*core.ReclaimCandidate, error) {
	var rows []worktreeWithProject
	err := db.Bun().NewSelect().Model(&rows).
		ColumnExpr("?TableColumns").
		ColumnExpr("p.user_id AS owner_user_id").
		ColumnExpr(ownerCheckoutPath+" AS project_path").
		Join("JOIN projects AS p ON p.id = worktrees.project_id").
		Join(ownerCheckoutJoin).
		Where("worktrees.is_main = false").
		Where("worktrees.path <> ''").
		Where("worktrees.status NOT IN (?, ?)",
			reliantv1.WorktreeStatus_WORKTREE_STATUS_CREATING, reliantv1.WorktreeStatus_WORKTREE_STATUS_FAILED).
		Where(cleanupMetadataPending).
		OrderExpr("worktrees.last_active DESC").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list worktrees for reclaim: %w", err)
	}
	out := make([]*core.ReclaimCandidate, len(rows))
	for i := range rows {
		out[i] = &core.ReclaimCandidate{
			Worktree:    worktreeToCore(&rows[i].Worktree),
			OwnerUserID: rows[i].OwnerUserID,
			ProjectPath: rows[i].ProjectPath,
		}
	}
	return out, nil
}

// ListHeldWorktreesForUser returns the user's archived workspaces the daemon
// declined to remove on its own (a held_reason, directory still there),
// oldest archive first, for the storage inbox item.
func ListHeldWorktreesForUser(ctx context.Context, db orm.Context, userID string) ([]*core.HeldWorktree, error) {
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	var rows []worktreeWithProject
	err := db.Bun().NewSelect().Model(&rows).
		ColumnExpr("?TableColumns").
		ColumnExpr("p.name AS project_name").
		ColumnExpr(ownerCheckoutPath+" AS project_path").
		Join("JOIN projects AS p ON p.id = worktrees.project_id").
		Join(ownerCheckoutJoin).
		Where("p.user_id = ?", userID).
		Where("worktrees.is_main = false").
		Where("worktrees.deleted_at IS NOT NULL").
		Where(`(CASE WHEN worktrees.cleanup_metadata IS NULL OR worktrees.cleanup_metadata = '' THEN ''
			ELSE COALESCE(worktrees.cleanup_metadata::jsonb ->> 'held_reason', '') END) <> ''`).
		Where(cleanupMetadataPending).
		OrderExpr("worktrees.deleted_at").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list held worktrees: %w", err)
	}
	out := make([]*core.HeldWorktree, len(rows))
	for i := range rows {
		out[i] = &core.HeldWorktree{
			Worktree:    worktreeToCore(&rows[i].Worktree),
			ProjectName: rows[i].ProjectName,
			ProjectPath: rows[i].ProjectPath,
		}
	}
	return out, nil
}

// worktreeWithProject is a worktree row plus the columns of its project the
// sweep's listings join in.
type worktreeWithProject struct {
	Worktree    `bun:",extend"`
	OwnerUserID string `bun:"owner_user_id,scanonly"`
	ProjectName string `bun:"project_name,scanonly"`
	ProjectPath string `bun:"project_path,scanonly"`
}

// AdoptWorktreeDaemon records the daemon that found a workspace's directory
// on its disk, which proves it owns it. Only a row created before daemon_id
// was recorded is filled in, once.

// It returns the owner the row records afterwards, which is daemonID only
// when this call won: two resolvers (separate services or API replicas) can
// nominate different machines for one row, and only the persisted one may be
// routed to. The fallback read is its own statement, so under READ COMMITTED
// it sees a concurrent winner that committed while the UPDATE waited on the
// row. "" means the row is gone.
func AdoptWorktreeDaemon(ctx context.Context, db orm.Context, id, daemonID string) (string, error) {
	if id == "" || daemonID == "" {
		return "", fmt.Errorf("worktree and daemon IDs cannot be empty")
	}
	var adopted []string
	err := db.Bun().NewUpdate().Model((*Worktree)(nil)).
		Set("daemon_id = ?", daemonID).
		Where("id = ?", id).
		Where("daemon_id IS NULL").
		Returning("daemon_id").
		Scan(ctx, &adopted)
	if err != nil {
		return "", err
	}
	if len(adopted) == 1 {
		return adopted[0], nil
	}
	var owner []*string
	if err := db.Bun().NewSelect().Model((*Worktree)(nil)).
		Column("daemon_id").
		Where("id = ?", id).
		Scan(ctx, &owner); err != nil {
		return "", err
	}
	if len(owner) == 0 || owner[0] == nil {
		return "", nil
	}
	return *owner[0], nil
}

// ListLiveWorktreePathsForUser returns every path one user's unarchived
// worktree rows claim, with the project that says where each row's checkouts
// sit. Scoped by user because another tenant's rows say nothing about this
// user's directories.
func ListLiveWorktreePathsForUser(ctx context.Context, db orm.Context, userID string) ([]core.WorktreePath, error) {
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	var rows []*Worktree
	err := db.Bun().NewSelect().Model(&rows).
		Column(WorktreeFieldID, WorktreeFieldPath, WorktreeFieldProjectID).
		Join("JOIN projects AS p ON p.id = worktrees.project_id").
		Where("p.user_id = ?", userID).
		Where("worktrees.deleted_at IS NULL").
		Where("worktrees.path <> ''").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list live worktree paths: %w", err)
	}
	out := make([]core.WorktreePath, len(rows))
	for i, r := range rows {
		out[i] = core.WorktreePath{ID: r.ID, Path: r.Path, ProjectID: r.ProjectID}
	}
	return out, nil
}

// RemoveWorktree hard-deletes the worktree row, archived or not; a missing
// one is not an error.
func RemoveWorktree(ctx context.Context, db orm.Context, id string) error {
	if id == "" {
		return fmt.Errorf("worktree ID cannot be empty")
	}
	_, err := db.Bun().NewDelete().Model((*Worktree)(nil)).
		Where("id = ?", id).
		Exec(ctx)
	return recoveryAdmissionError(err)
}

// ArchiveWorktree stamps the worktree archived as of now.
func ArchiveWorktree(ctx context.Context, db orm.Context, id string) error {
	_, err := db.Bun().NewUpdate().Model((*Worktree)(nil)).
		Set("deleted_at = NOW()").
		Set("updated_at = NOW()").
		Where("id = ?", id).
		Exec(ctx)
	return recoveryAdmissionError(err)
}

// UnarchiveWorktree makes the worktree live again; a live worktree that
// already holds its name is core.ErrWorktreeNameTaken.
func UnarchiveWorktree(ctx context.Context, db orm.Context, id string) error {
	_, err := db.Bun().NewUpdate().Model((*Worktree)(nil)).
		Set("deleted_at = NULL").
		Set("updated_at = NOW()").
		Where("id = ?", id).
		Exec(ctx)
	return nameTakenOr(recoveryAdmissionError(err))
}

// firstWorktree returns the first worktree, archived or not, the filter
// matches, or nil when none does.
func firstWorktree(ctx context.Context, db orm.Context, filter func(*bun.SelectQuery)) (*core.Worktree, error) {
	var rows []*Worktree
	q := db.Bun().NewSelect().Model(&rows).Limit(1)
	filter(q)
	if err := q.Scan(ctx); err != nil || len(rows) == 0 {
		return nil, err
	}
	return worktreeToCore(rows[0]), nil
}

func worktreeFromCore(w *core.Worktree) *Worktree {
	status := reliantv1.WorktreeStatus(w.Status)
	return &Worktree{
		ID:             w.ID,
		Name:           w.Name,
		Path:           w.Path,
		Branch:         w.Branch,
		BaseBranch:     w.BaseBranch,
		BaseBranches:   encodeBaseBranches(w.BaseBranches),
		ProjectID:      w.ProjectID,
		ChatID:         w.ChatID,
		DaemonID:       w.DaemonID,
		Status:         &status,
		IdempotencyKey: w.IdempotencyKey,
		IsMain:         w.IsMain,
		CreatedAt:      w.CreatedAt,
		UpdatedAt:      w.UpdatedAt,
		LastActive:     w.LastActive,
		DeletedAt:      w.DeletedAt,
		FailureReason:  w.FailureReason,
	}
}

func worktreeToCore(row *Worktree) *core.Worktree {
	var cleanupMetadata *core.CleanupMetadata
	if row.CleanupMetadata != nil {
		var parsed core.CleanupMetadata
		if err := json.Unmarshal([]byte(*row.CleanupMetadata), &parsed); err == nil {
			cleanupMetadata = &parsed
		}
	}
	var status int32
	if row.Status != nil {
		status = int32(*row.Status)
	}
	return &core.Worktree{
		ID:                   row.ID,
		Name:                 row.Name,
		Path:                 row.Path,
		Branch:               row.Branch,
		BaseBranch:           row.BaseBranch,
		BaseBranches:         decodeBaseBranches(row.BaseBranches),
		ProjectID:            row.ProjectID,
		ChatID:               row.ChatID,
		DaemonID:             row.DaemonID,
		Status:               status,
		IdempotencyKey:       row.IdempotencyKey,
		IsMain:               row.IsMain,
		CreatedAt:            row.CreatedAt,
		UpdatedAt:            row.UpdatedAt,
		LastActive:           row.LastActive,
		DeletedAt:            row.DeletedAt,
		CleanupMetadata:      cleanupMetadata,
		FailureReason:        row.FailureReason,
		ActivityGeneration:   row.ActivityGeneration,
		RecoveryFinalizingID: row.RecoveryFinalizingID,
	}
}

func worktreesToCore(rows []*Worktree) []*core.Worktree {
	out := make([]*core.Worktree, len(rows))
	for i, row := range rows {
		out[i] = worktreeToCore(row)
	}
	return out
}

// encodeBaseBranches stores a per-repo base-branch map as JSON; an empty map
// is NULL. A map[string]string always marshals.
func encodeBaseBranches(m map[string]string) *string {
	if len(m) == 0 {
		return nil
	}
	encoded, _ := json.Marshal(m)
	s := string(encoded)
	return &s
}

func decodeBaseBranches(s *string) map[string]string {
	if s == nil || *s == "" {
		return nil
	}
	var parsed map[string]string
	if err := json.Unmarshal([]byte(*s), &parsed); err != nil {
		return nil
	}
	return parsed
}

// encodeCleanupMetadata stores cleanup metadata as JSON; nil is NULL.
func encodeCleanupMetadata(m *core.CleanupMetadata) (*string, error) {
	if m == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal cleanup metadata: %w", err)
	}
	s := string(encoded)
	return &s, nil
}

// providerWaitSQL is the predicate on provider_backoff pb for a thread parked
// on a provider wait: waiting_since is set until the wait clears
// (clearProviderBackoff). A run held on a usage limit is waiting, not over,
// whatever its workflow row says (a sub-agent that stopped on the limit is
// resumed by the next message), so a worktree it works in is in use until the
// wait's resume time. A marker a dead run left behind stops counting at that
// time, and from then on only ages the worktree's last activity.
const providerWaitSQL = `pb.waiting_since IS NOT NULL`

// worktreeRunActivitySQL is what the runs working in each worktree say about
// it (core.WorktreeRunActivity). Two kinds of binding put a run in a worktree,
// and they are scoped differently:
//
//   - A CHAT bound to it (chats.worktree_id, or chat_projects.worktree_id: a
//     group chat's branch workspace of one of its other projects): every run
//     of that chat works there, so every run of the chat counts, with the
//     chat's last_active.
//   - A THREAD bound to it (threads.worktree_id: a sub-agent spawned into it):
//     only that thread's own work counts — the runs on it (workflows.thread),
//     the run that owns it (threads.workflow_id), their descendant runs
//     (workflows.parent_id) up to one on a thread bound to another worktree,
//     which that worktree judges instead (along with everything below it),
//     the descendant threads that have no binding of
//     their own (threads.parent_thread_id), and the provider waits of those
//     threads. Never its parent chat's other runs: an orchestrator chat runs
//     for days, and counting its runs held every worktree any of its
//     sub-agents ever used as running forever, so none was ever reclaimed
//     (bug 94324f76; designs/disk-audit-2026-11-12.md). This is a superset of
//     where a thread's tools run (effectiveWorktreeID: its own binding, else
//     the chat's), so it can only over-count.
//
// Narrowing what counts does not narrow admission: the admission triggers
// (recovery_workflow_admission, recovery_thread_binding_admission) still lock
// every worktree of the chat when a run starts or a binding changes, so a run
// that resumes the thread either commits before the archive's row lock and is
// seen here, or waits and finds the worktree archived, which its first tool
// batch undoes (ReviveArchivedWorktree). A path an agent uses from elsewhere
// raises worktrees.last_active (NoteWorktreeUse).
//
// A run counts while it is pending, active, or paused awaiting a resume — the
// same "live" the admission triggers use — or while a thread in scope is
// parked on a provider wait (a usage limit, a rate-limit backoff) whose resume
// time has not passed, whatever its run's state (providerWaitSQL). The last
// activity is the latest of the worktree's own stamps and of everything in
// scope: a bound chat's last_active, each run's start and stop times, each
// thread's creation, and the start and resume time of each wait. GREATEST
// skips NULLs.
const worktreeRunActivitySQL = `
WITH RECURSIVE lineage AS (
    SELECT t.id AS thread_id, t.chat_id, t.worktree_id, t.workflow_id, t.created_at
    FROM threads t WHERE t.worktree_id IN (?0)
    UNION
    SELECT c.id, c.chat_id, l.worktree_id, c.workflow_id, c.created_at
    FROM lineage l JOIN threads c ON c.chat_id = l.chat_id AND c.parent_thread_id = l.thread_id
    WHERE c.worktree_id IS NULL
), runs AS (
    SELECT l.worktree_id, f.id
    FROM lineage l JOIN workflows f ON f.chat_id = l.chat_id AND (f.thread = l.thread_id OR f.id = l.workflow_id)
    UNION
    SELECT r.worktree_id, f.id FROM runs r JOIN workflows f ON f.parent_id = r.id
    WHERE NOT EXISTS (SELECT 1 FROM threads t WHERE t.chat_id = f.chat_id
        AND (t.id = f.thread OR t.workflow_id = f.id)
        AND t.worktree_id IS NOT NULL AND t.worktree_id <> r.worktree_id)
), activity AS (
    SELECT c.worktree_id,
        (EXISTS (SELECT 1 FROM workflows f WHERE f.chat_id = c.id
            AND (f.state IN (1, 2) OR (f.state = 3 AND f.stop_reason = 3)))
         OR EXISTS (SELECT 1 FROM provider_backoff pb WHERE pb.chat_id = c.id
            AND ` + providerWaitSQL + ` AND pb.resume_at >= NOW())) AS running,
        GREATEST(c.last_active, (SELECT max(GREATEST(f.created_at, f.completed_at, f.worker_started_at, f.worker_stopped_at))
            FROM workflows f WHERE f.chat_id = c.id),
            (SELECT max(GREATEST(pb.waiting_since, pb.resume_at)) FROM provider_backoff pb
            WHERE pb.chat_id = c.id AND ` + providerWaitSQL + `)) AS last_active
    FROM chats c WHERE c.worktree_id IN (?0)
    UNION ALL
    SELECT cp.worktree_id,
        (EXISTS (SELECT 1 FROM workflows f WHERE f.chat_id = c.id
            AND (f.state IN (1, 2) OR (f.state = 3 AND f.stop_reason = 3)))
         OR EXISTS (SELECT 1 FROM provider_backoff pb WHERE pb.chat_id = c.id
            AND ` + providerWaitSQL + ` AND pb.resume_at >= NOW())),
        GREATEST(c.last_active, (SELECT max(GREATEST(f.created_at, f.completed_at, f.worker_started_at, f.worker_stopped_at))
            FROM workflows f WHERE f.chat_id = c.id),
            (SELECT max(GREATEST(pb.waiting_since, pb.resume_at)) FROM provider_backoff pb
            WHERE pb.chat_id = c.id AND ` + providerWaitSQL + `))
    FROM chat_projects cp JOIN chats c ON c.id = cp.chat_id WHERE cp.worktree_id IN (?0)
    UNION ALL
    SELECT r.worktree_id,
        f.state IN (1, 2) OR (f.state = 3 AND f.stop_reason = 3),
        GREATEST(f.created_at, f.completed_at, f.worker_started_at, f.worker_stopped_at)
    FROM runs r JOIN workflows f ON f.id = r.id
    UNION ALL
    SELECT l.worktree_id, pb.resume_at >= NOW(), GREATEST(pb.waiting_since, pb.resume_at)
    FROM lineage l JOIN provider_backoff pb ON pb.thread_id = l.thread_id AND pb.chat_id = l.chat_id
    WHERE ` + providerWaitSQL + `
    UNION ALL
    SELECT l.worktree_id, false, l.created_at FROM lineage l
)
SELECT w.id AS worktree_id,
    COALESCE(bool_or(a.running), false) AS running,
    GREATEST(w.last_active, w.created_at, max(a.last_active)) AS last_active
FROM worktrees w LEFT JOIN activity a ON a.worktree_id = w.id
WHERE w.id IN (?0)
GROUP BY w.id, w.last_active, w.created_at`

// WorktreeRunActivities reports, for each of ids that exists, whether a run is
// going in it and when anything last happened in it (worktreeRunActivitySQL).
func WorktreeRunActivities(ctx context.Context, db orm.Context, ids []string) (map[string]core.WorktreeRunActivity, error) {
	out := make(map[string]core.WorktreeRunActivity, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []struct {
		WorktreeID string    `bun:"worktree_id"`
		Running    bool      `bun:"running"`
		LastActive time.Time `bun:"last_active"`
	}
	if err := db.Bun().NewRaw(worktreeRunActivitySQL, bun.List(ids)).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("worktree run activity: %w", err)
	}
	for _, r := range rows {
		out[r.WorktreeID] = core.WorktreeRunActivity{Running: r.Running, LastActive: r.LastActive}
	}
	return out, nil
}

// NoteWorktreeUse raises a live worktree's last_active to at, the last time
// its daemon saw it used (worktreereclaim.Result.LastUse): a tool call that
// named a path inside it, a command run in it, a file written in it. That use
// has no chat bound to the worktree to show it, and last_active is part of
// every quiet check (worktreeRunActivitySQL). A time ahead of the database's
// clock is taken as now, so a daemon whose clock runs fast cannot push the
// worktree's quiet period into the future. It never lowers last_active, and
// leaves archived rows alone, and a row a recovery is finalizing (its
// admission trigger refuses a last_active change; the recovery's own
// activity fence is what settles that row). Raising last_active also bumps
// the row's activity_generation (recovery_worktree_admission).
func NoteWorktreeUse(ctx context.Context, db orm.Context, id string, at time.Time) error {
	_, err := db.Bun().NewRaw(`UPDATE worktrees SET last_active = LEAST(?1::timestamptz, NOW())
WHERE id = ?0 AND deleted_at IS NULL AND recovery_finalizing_id IS NULL
  AND last_active < LEAST(?1::timestamptz, NOW())`, id, at.UTC()).Exec(ctx)
	if err != nil {
		return fmt.Errorf("note worktree use: %w", err)
	}
	return nil
}

// ArchiveLandedWorktree archives a live worktree whose work has landed, but
// only if, under its row lock, nothing has happened in it since quietSince
// and no chat run is going in it. Chat and run admission lock the same row
// (store.withChatWorktreeAdmission and the recovery admission triggers), so a
// run that starts concurrently either commits first and is seen, or waits
// for this archive and then finds the worktree archived, which its first
// tool batch undoes (ReviveArchivedWorktree). The chats are left as they
// are. false, with no error, means it was not archived: main, already
// archived, being finalized by a recovery, or not quiet.
func ArchiveLandedWorktree(ctx context.Context, db orm.Context, id string, quietSince time.Time) (bool, error) {
	return archiveRecoverableWorktree(ctx, db, id, quietSince, core.ArchivedBecauseLanded, nil)
}

func ArchiveRecoverableIdleWorktree(ctx context.Context, db orm.Context, id string, quietSince time.Time) (bool, error) {
	return archiveRecoverableWorktree(ctx, db, id, quietSince, core.ArchivedBecauseRecoverableIdle, nil)
}

// ArchiveMarkedWorktree reclaims a live worktree under its reclaim mark: under
// the row lock it must still carry markID, no chat run may be going in it,
// and nothing may have happened in it since the mark was placed. The mark id
// is kept on the archived row; its removal is sent with it, so the daemon
// removes nothing once the tombstone is gone. false, with no error, means it
// was not archived.
func ArchiveMarkedWorktree(ctx context.Context, db orm.Context, id, markID string) (bool, error) {
	if markID == "" {
		return false, nil
	}
	return archiveRecoverableWorktree(ctx, db, id, time.Time{}, "", func(m *core.CleanupMetadata) (time.Time, string, bool) {
		if m.ReclaimMarkID != markID || m.ReclaimMarkedAt == nil {
			return time.Time{}, "", false
		}
		reason := m.ReclaimMarkReason
		if reason == "" {
			reason = core.ArchivedBecauseLanded
		}
		return *m.ReclaimMarkedAt, reason, true
	})
}

// MarkWorktreeForReclaim records a reclaim mark on a live worktree whose
// daemon has placed its tombstone (markID), only if, under its row lock, it
// is unmarked, no chat run is going in it and nothing has happened in it
// since quietSince. The mark's time is the database's now. use is the
// daemon's last-use stamp after placing it; reason the ArchivedBecause a
// reclaim will record. false, with no error, means it was not marked (and
// the caller removes the tombstone it placed).
func MarkWorktreeForReclaim(ctx context.Context, db orm.Context, id, markID string, quietSince time.Time, use *time.Time, reason string) (bool, error) {
	marked := false
	err := recoveryTx(ctx, db, func(ctx context.Context) error {
		marked = false
		meta, ok, err := lockLiveWorktreeMeta(ctx, db, id)
		if err != nil || !ok || meta.Marked() {
			return err
		}
		acts, err := WorktreeRunActivities(ctx, db, []string{id})
		if err != nil {
			return err
		}
		if a := acts[id]; a.Running || a.LastActive.After(quietSince) {
			return nil
		}
		var now time.Time
		if err := db.Bun().NewRaw(`SELECT NOW()`).Scan(ctx, &now); err != nil {
			return err
		}
		now = now.UTC()
		meta.ReclaimMarkID, meta.ReclaimMarkedAt, meta.ReclaimMarkUse, meta.ReclaimMarkReason = markID, &now, use, reason
		if err := writeWorktreeMeta(ctx, db, id, meta); err != nil {
			return err
		}
		marked = true
		return nil
	})
	return marked && err == nil, err
}

// ClearWorktreeMark cancels a worktree's reclaim mark markID ("" any),
// archived or not. It reports whether there was such a mark.
func ClearWorktreeMark(ctx context.Context, db orm.Context, id, markID string) (bool, error) {
	return clearWorktreeMark(ctx, db, "", id, markID)
}

// ClearWorktreeMarkForUser is ClearWorktreeMark for the Inbox's "Keep": it
// applies only while userID owns the worktree's project, decided in the same
// transaction as the clear (ownedWorktreeTx), so an ownership change between
// the person's list and their decision never clears another owner's mark.
func ClearWorktreeMarkForUser(ctx context.Context, db orm.Context, userID, id, markID string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	return clearWorktreeMark(ctx, db, userID, id, markID)
}

// ownedWorktreeTx reports, inside a transaction, whether userID owns worktree
// id's project, and holds that project row FOR SHARE until the transaction
// ends, so its owner cannot change before the decision it guards commits.
func ownedWorktreeTx(ctx context.Context, db orm.Context, userID, id string) (bool, error) {
	var one int
	err := db.Bun().NewRaw(`SELECT 1 FROM projects p JOIN worktrees w ON w.project_id = p.id
		WHERE w.id = ? AND p.user_id = ? FOR SHARE OF p`, id, userID).Scan(ctx, &one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func clearWorktreeMark(ctx context.Context, db orm.Context, owner, id, markID string) (bool, error) {
	cleared := false
	err := recoveryTx(ctx, db, func(ctx context.Context) error {
		cleared = false
		if owner != "" {
			if owned, err := ownedWorktreeTx(ctx, db, owner, id); err != nil || !owned {
				return err
			}
		}
		var raw *string
		err := db.Bun().NewRaw(`SELECT cleanup_metadata FROM worktrees WHERE id = ? FOR NO KEY UPDATE`, id).Scan(ctx, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		meta := decodeCleanupMetadata(raw)
		if !meta.Marked() || (markID != "" && meta.ReclaimMarkID != markID) {
			return nil
		}
		meta.ReclaimMarkID, meta.ReclaimMarkedAt, meta.ReclaimMarkUse, meta.ReclaimMarkReason = "", nil, nil, ""
		meta.ReclaimApprovedAt = nil
		if err := writeWorktreeMeta(ctx, db, id, meta); err != nil {
			return err
		}
		cleared = true
		return nil
	})
	return cleared && err == nil, err
}

// ApproveWorktreeMarkForUser records the person's "Reclaim now" for mark
// markID of a live worktree userID owns, under its row lock: false, with no
// error, when the row no longer carries that mark (cancelled, or replaced by a
// newer one), or its project is no longer userID's, so an approval of what
// the person saw never applies to anything else. Ownership is decided in the
// same transaction (ownedWorktreeTx).
func ApproveWorktreeMarkForUser(ctx context.Context, db orm.Context, userID, id, markID string) (bool, error) {
	approved := false
	if userID == "" {
		return false, nil
	}
	err := recoveryTx(ctx, db, func(ctx context.Context) error {
		approved = false
		if owned, err := ownedWorktreeTx(ctx, db, userID, id); err != nil || !owned {
			return err
		}
		meta, ok, err := lockLiveWorktreeMeta(ctx, db, id)
		if err != nil || !ok || markID == "" || meta.ReclaimMarkID != markID {
			return err
		}
		var now time.Time
		if err := db.Bun().NewRaw(`SELECT NOW()`).Scan(ctx, &now); err != nil {
			return err
		}
		now = now.UTC()
		meta.ReclaimApprovedAt = &now
		if err := writeWorktreeMeta(ctx, db, id, meta); err != nil {
			return err
		}
		approved = true
		return nil
	})
	return approved && err == nil, err
}

// ListMarkedWorktreesForUser returns the user's live worktrees that carry a
// reclaim mark, the mark nearest its reclaim first, for the Inbox.
func ListMarkedWorktreesForUser(ctx context.Context, db orm.Context, userID string) ([]*core.HeldWorktree, error) {
	var rows []worktreeWithProject
	err := db.Bun().NewSelect().Model(&rows).
		ColumnExpr("?TableColumns").
		ColumnExpr("p.name AS project_name").
		ColumnExpr(ownerCheckoutPath+" AS project_path").
		Join("JOIN projects AS p ON p.id = worktrees.project_id").
		Join(ownerCheckoutJoin).
		Where("p.user_id = ?", userID).
		Where("worktrees.is_main = false").
		Where("worktrees.deleted_at IS NULL").
		Where(`(CASE WHEN worktrees.cleanup_metadata IS NULL OR worktrees.cleanup_metadata = '' THEN ''
			ELSE COALESCE(worktrees.cleanup_metadata::jsonb ->> 'reclaim_mark_id', '') END) <> ''`).
		OrderExpr("worktrees.cleanup_metadata::jsonb ->> 'reclaim_marked_at', worktrees.id").
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list marked worktrees: %w", err)
	}
	out := make([]*core.HeldWorktree, len(rows))
	for i := range rows {
		out[i] = &core.HeldWorktree{
			Worktree:    worktreeToCore(&rows[i].Worktree),
			ProjectName: rows[i].ProjectName,
			ProjectPath: rows[i].ProjectPath,
		}
	}
	return out, nil
}

// lockLiveWorktreeMeta locks a live, non-main row no recovery is finalizing
// and returns its metadata; ok is false for any other row.
func lockLiveWorktreeMeta(ctx context.Context, db orm.Context, id string) (*core.CleanupMetadata, bool, error) {
	var row struct {
		IsMain          bool       `bun:"is_main"`
		DeletedAt       *time.Time `bun:"deleted_at"`
		Finalizing      *string    `bun:"recovery_finalizing_id"`
		CleanupMetadata *string    `bun:"cleanup_metadata"`
	}
	err := db.Bun().NewRaw(`SELECT is_main, deleted_at, recovery_finalizing_id, cleanup_metadata FROM worktrees WHERE id = ? FOR UPDATE`, id).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if row.IsMain || row.DeletedAt != nil || row.Finalizing != nil {
		return nil, false, nil
	}
	return decodeCleanupMetadata(row.CleanupMetadata), true, nil
}

// decodeCleanupMetadata reads stored metadata; NULL, empty or unreadable is
// the zero value.
func decodeCleanupMetadata(raw *string) *core.CleanupMetadata {
	meta := &core.CleanupMetadata{}
	if raw != nil && *raw != "" {
		_ = json.Unmarshal([]byte(*raw), meta)
	}
	return meta
}

func writeWorktreeMeta(ctx context.Context, db orm.Context, id string, meta *core.CleanupMetadata) error {
	encoded, err := encodeCleanupMetadata(meta)
	if err != nil {
		return err
	}
	_, err = db.Bun().NewRaw(`UPDATE worktrees SET cleanup_metadata = ? WHERE id = ?`, encoded, id).Exec(ctx)
	return err
}

// archiveRecoverableWorktree archives a live row quiet since quietSince for
// reason. guard, when set, decides from the locked row's metadata instead:
// whether to archive, and the quiet bound and reason to archive with.
func archiveRecoverableWorktree(ctx context.Context, db orm.Context, id string, quietSince time.Time, reason string, guard func(*core.CleanupMetadata) (time.Time, string, bool)) (bool, error) {
	archived := false
	err := recoveryTx(ctx, db, func(ctx context.Context) error {
		archived = false
		var row struct {
			IsMain          bool       `bun:"is_main"`
			DeletedAt       *time.Time `bun:"deleted_at"`
			Finalizing      *string    `bun:"recovery_finalizing_id"`
			CleanupMetadata *string    `bun:"cleanup_metadata"`
		}
		err := db.Bun().NewRaw(`SELECT is_main, deleted_at, recovery_finalizing_id, cleanup_metadata FROM worktrees WHERE id = ? FOR UPDATE`, id).Scan(ctx, &row)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if row.IsMain || row.DeletedAt != nil || row.Finalizing != nil {
			return nil
		}
		meta := core.CleanupMetadata{}
		if row.CleanupMetadata != nil && *row.CleanupMetadata != "" {
			if err := json.Unmarshal([]byte(*row.CleanupMetadata), &meta); err != nil {
				return err
			}
		}
		if guard != nil {
			var ok bool
			if quietSince, reason, ok = guard(&meta); !ok {
				return nil
			}
		}
		acts, err := WorktreeRunActivities(ctx, db, []string{id})
		if err != nil {
			return err
		}
		if a := acts[id]; a.Running || a.LastActive.After(quietSince) {
			return nil
		}
		// Never stamp branch-only revival provenance over preserved recovery
		// state, even when a stale daemon answer reports a clean checkout.
		if len(meta.SnapshotRefs) != 0 || meta.RetireFence != "" {
			return nil
		}
		var recoveries int
		if err := db.Bun().NewRaw(`SELECT COUNT(*) FROM worktree_recoveries WHERE source_worktree_id = ?`, id).Scan(ctx, &recoveries); err != nil {
			return err
		}
		if recoveries != 0 {
			return nil
		}
		meta.ArchivedBecause = reason
		encoded, err := encodeCleanupMetadata(&meta)
		if err != nil {
			return err
		}
		if _, err := db.Bun().NewRaw(`UPDATE worktrees SET deleted_at = NOW(), updated_at = NOW(), cleanup_metadata = ? WHERE id = ?`, encoded, id).Exec(ctx); err != nil {
			return err
		}
		archived = true
		return nil
	})
	return archived && err == nil, err
}

// ReviveArchivedWorktree makes an archived worktree live again for a live
// chat that is about to work in it, and returns the archive's fence (its
// archive time in nanoseconds; "" when the row was not archived). The fence
// is left in the metadata as RetireFence, so until the daemon has re-locked
// the checkouts as restored the sweep treats the row as live and delivers
// the retirement itself; the caller sends it along with its repair. What the
// metadata said about the archived directory (removed, held, being cleaned)
// no longer applies and is cleared; what was shed and saved is kept. A live
// worktree that has since taken its name is core.ErrWorktreeNameTaken, and a
// recovery finalizing it core.ErrWorktreeFinalizing.
func ReviveArchivedWorktree(ctx context.Context, db orm.Context, id string) (string, error) {
	return reviveArchivedWorktree(ctx, db, id, false)
}

// ReviveArchivedWorktreeForBoundThread is ReviveArchivedWorktree for a
// sub-agent thread bound to the worktree that is working in it again. It
// also revives a worktree archived by hand — the worktree tool's delete or
// the UI — while the sub-agent sat idle, typically by the parent that then
// resumed it (obs 0cea454a: every machine tool and the worktree tool refused,
// and the sub-agent could not continue). Resuming a sub-agent bound to the
// worktree is as explicit as the archive was, and the archive moved nothing:
// such a row qualifies only while the machine has not reported its directory
// removed or forgotten, no clean-up is running, and no work was saved: the
// daemon re-locks the checkouts it finds as restored, and nothing is rebuilt
// from the branch in place of files the archive kept. A row whose directory
// is gone stays with explicit recovery, as before.
func ReviveArchivedWorktreeForBoundThread(ctx context.Context, db orm.Context, id string) (string, error) {
	return reviveArchivedWorktree(ctx, db, id, true)
}

func reviveArchivedWorktree(ctx context.Context, db orm.Context, id string, boundThread bool) (string, error) {
	fence := ""
	err := recoveryTx(ctx, db, func(ctx context.Context) error {
		fence = ""
		var row struct {
			DeletedAt       *time.Time `bun:"deleted_at"`
			CleanupMetadata *string    `bun:"cleanup_metadata"`
			IsMain          bool       `bun:"is_main"`
			Finalizing      *string    `bun:"recovery_finalizing_id"`
		}
		if err := db.Bun().NewRaw(`SELECT deleted_at, cleanup_metadata, is_main, recovery_finalizing_id FROM worktrees WHERE id = ? FOR UPDATE`, id).Scan(ctx, &row); err != nil {
			return err
		}
		meta := core.CleanupMetadata{}
		if row.CleanupMetadata != nil && *row.CleanupMetadata != "" {
			if err := json.Unmarshal([]byte(*row.CleanupMetadata), &meta); err != nil {
				return err
			}
		}
		if row.DeletedAt == nil {
			fence = meta.RetireFence
			return nil
		}
		// Branch-only recreation is valid ONLY for the proven clean landed
		// lifecycle. Catalog recovery captures dirty/untracked state separately
		// from legacy SnapshotRefs. Creation of a recovery also locks this row.
		automatic := meta.ArchivedBecause == core.ArchivedBecauseLanded || meta.ArchivedBecause == core.ArchivedBecauseRecoverableIdle
		// An archive made by hand, revived for the sub-agent bound to it:
		// only while its directory is, as far as the machine has said, still
		// where the archive left it (ReviveArchivedWorktreeForBoundThread).
		byHand := boundThread && meta.ArchivedBecause == "" && !meta.DirectoryDeleted && !meta.Forgotten && !meta.CleaningNow(time.Now())
		if row.IsMain || row.Finalizing != nil || (!automatic && !byHand) || len(meta.SnapshotRefs) != 0 {
			return fmt.Errorf("workspace requires explicit recovery; cannot revive from its branch alone")
		}
		var recoveries int
		if err := db.Bun().NewRaw(`SELECT COUNT(*) FROM worktree_recoveries WHERE source_worktree_id = ?`, id).Scan(ctx, &recoveries); err != nil {
			return err
		}
		if recoveries != 0 {
			return fmt.Errorf("workspace has preserved recovery state; restore it through recovery")
		}
		f := strconv.FormatInt(row.DeletedAt.UnixNano(), 10)
		meta.RetireFence = f
		meta.DirectoryDeleted, meta.DeleteBranch = false, false
		meta.HeldReason, meta.HeldDetail, meta.Transient, meta.Rechecks = "", "", "", 0
		meta.Cleaning, meta.CleaningBy, meta.CleaningUntil = false, "", nil
		meta.LockedAt, meta.CheckedAt, meta.ArchivedBecause = nil, nil, ""
		encoded, err := encodeCleanupMetadata(&meta)
		if err != nil {
			return err
		}
		if _, err := db.Bun().NewRaw(`UPDATE worktrees SET deleted_at = NULL, updated_at = NOW(), cleanup_metadata = ? WHERE id = ?`, encoded, id).Exec(ctx); err != nil {
			return nameTakenOr(err)
		}
		fence = f
		return nil
	})
	return fence, err
}
