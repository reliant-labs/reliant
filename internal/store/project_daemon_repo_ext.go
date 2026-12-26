// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for ProjectDaemon. The generated project_daemon_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: projectDaemonRepo (a *crud.Repo[ProjectDaemon]) and the
//     package-level GetProjectDaemonByPK / ListProjectDaemon / CreateProjectDaemon / UpsertProjectDaemon, keyed by
//     the whole composite key (project_id, daemon_id), plus UpdateProjectDaemon / DeleteProjectDaemonByPK
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     ProjectDaemon struct (or your own row type).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Example (uncomment and adapt):
//
//	func FindProjectDaemonBy(ctx context.Context, db orm.Context, /* args */) ([]*ProjectDaemon, error) {
//		var rows []*ProjectDaemon
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("path = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveProjectDaemons(ctx context.Context, db orm.Context) ([]*ProjectDaemon, error) {
//		return ListProjectDaemon(ctx, db, orm.WhereEq("path", true))
//	}
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// ProjectDaemonExtra carries fields on ProjectDaemon that are NOT columns — computed
// values, transient state, anything derived rather than stored. ProjectDaemon is
// embedded on ProjectDaemonExtra (see project_daemon_orm.go), so a field added here is a field on
// every ProjectDaemon value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type ProjectDaemonExtra struct {
}

// RecordProjectDaemonInstalled records a COMPLETED clone, or a checkout the
// connect-time reconcile just found on the daemon's disk: either way it is
// there now, so verified_at is stamped (machine-pool placement reads it).
// install_state is forced to installed rather than left to the column
// default, so a row that was installing or failed is corrected when the clone
// finally lands. An
// existing row keeps its cloned_at, which is why this is not the generated
// UpsertProjectDaemon (that rewrites every non-key column).
func RecordProjectDaemonInstalled(ctx context.Context, db orm.Context, projectID, daemonID, path string, defaultBranch *string) error {
	row := &ProjectDaemon{
		ProjectID: projectID, DaemonID: daemonID, Path: path, DefaultBranch: defaultBranch,
		InstallState: core.ProjectInstallInstalled,
	}
	_, err := db.Bun().NewInsert().Model(row).
		Column(ProjectDaemonFieldProjectID, ProjectDaemonFieldDaemonID, ProjectDaemonFieldPath,
			ProjectDaemonFieldDefaultBranch, ProjectDaemonFieldInstallState, ProjectDaemonFieldVerifiedAt).
		Value(ProjectDaemonFieldVerifiedAt, "NOW()").
		On("CONFLICT (project_id, daemon_id) DO UPDATE").
		Set("path = EXCLUDED.path").
		Set("default_branch = EXCLUDED.default_branch").
		Set("install_state = EXCLUDED.install_state").
		Set("install_error = ''").
		Set("install_request_id = ''").
		Set("verified_at = EXCLUDED.verified_at").
		Exec(ctx)
	return err
}

// RecordProjectDaemonQueued records a clone that has been QUEUED for a
// daemon but has not run. The path is where the checkout WILL be, not where
// it is. requestID ties the row to the queued command so the outcome can find
// it.
func RecordProjectDaemonQueued(ctx context.Context, db orm.Context, projectID, daemonID, path string, defaultBranch *string, requestID string) error {
	row := &ProjectDaemon{
		ProjectID: projectID, DaemonID: daemonID, Path: path, DefaultBranch: defaultBranch,
		InstallState: core.ProjectInstallInstalling, InstallRequestID: requestID,
	}
	_, err := db.Bun().NewInsert().Model(row).
		Column(ProjectDaemonFieldProjectID, ProjectDaemonFieldDaemonID, ProjectDaemonFieldPath,
			ProjectDaemonFieldDefaultBranch, ProjectDaemonFieldInstallState,
			ProjectDaemonFieldInstallError, ProjectDaemonFieldInstallRequestID, ProjectDaemonFieldCloneStartedAt).
		// The clone can start now only if its machine is connected now (a
		// fresh lease); one queued to a sleeping machine starts when it next
		// connects, and that connect's reconcile stamps it
		// (StartQueuedProjectDaemonClones).
		Value(ProjectDaemonFieldCloneStartedAt, `CASE WHEN EXISTS (
			SELECT 1 FROM daemon_attachment a
			WHERE a.daemon_id = ? AND a.last_stream_activity > now() - interval '90 seconds'
		) THEN now() END`, daemonID).
		On("CONFLICT (project_id, daemon_id) DO UPDATE").
		Set("path = EXCLUDED.path").
		Set("default_branch = EXCLUDED.default_branch").
		Set("install_state = EXCLUDED.install_state").
		Set("install_error = ''").
		Set("install_request_id = EXCLUDED.install_request_id").
		// An installing row's cloned_at is when its clone was queued (an
		// insert's default, and re-stamped here for a re-clone); a re-clone
		// starts its own clock too.
		Set("cloned_at = NOW()").
		Set("clone_started_at = EXCLUDED.clone_started_at").
		Exec(ctx)
	return err
}

// StartQueuedProjectDaemonClones stamps clone_started_at on the daemon's
// installing rows that have none: clones queued while it was away, which can
// run now that it has connected. The connect reconcile calls it before it
// reads the rows, so a clone's stuck-clone timeout counts from the connect
// that let it start, not from when it was queued.
func StartQueuedProjectDaemonClones(ctx context.Context, db orm.Context, daemonID string) error {
	if daemonID == "" {
		return fmt.Errorf("daemon ID cannot be empty")
	}
	_, err := db.Bun().NewUpdate().Model((*ProjectDaemon)(nil)).
		Set("clone_started_at = NOW()").
		Where("daemon_id = ?", daemonID).
		Where("install_state = ?", core.ProjectInstallInstalling).
		Where("clone_started_at IS NULL").
		Exec(ctx)
	return err
}

// FailProjectDaemonInstall settles a clone that is still installing as
// failed, with installErr as the reason: the connect reconcile's answer to a
// clone whose outcome was lost. A row that settled meanwhile is left alone,
// and install_request_id is kept so a late outcome still finds the row. It
// reports whether it marked the row failed.
func FailProjectDaemonInstall(ctx context.Context, db orm.Context, projectID, daemonID, installErr string) (bool, error) {
	res, err := db.Bun().NewUpdate().Model((*ProjectDaemon)(nil)).
		Set("install_state = ?", core.ProjectInstallFailed).
		Set("install_error = ?", installErr).
		Where("project_id = ?", projectID).
		Where("daemon_id = ?", daemonID).
		Where("install_state = ?", core.ProjectInstallInstalling).
		Exec(ctx)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ResolveQueuedProjectDaemon records the outcome the daemon reported for a
// queued clone. Matched on request id, because the notification carries no
// project id. A non-empty installErr marks the row failed; otherwise it is
// installed, as of now.
func ResolveQueuedProjectDaemon(ctx context.Context, db orm.Context, requestID, installErr string) error {
	q := db.Bun().NewUpdate().Model((*ProjectDaemon)(nil))
	if installErr != "" {
		q = q.Set("install_state = ?", core.ProjectInstallFailed).
			Set("install_error = ?", installErr)
	} else {
		q = q.Set("install_state = ?", core.ProjectInstallInstalled).
			Set("install_error = ''").
			Set("cloned_at = NOW()").
			Set("verified_at = NOW()")
	}
	_, err := q.Where("install_request_id = ?", requestID).
		Where("install_request_id <> ''").
		Exec(ctx)
	return err
}

// MarkProjectDaemonInstalled settles a queued clone from the daemon's
// filesystem announcement, which carries the path but no request id. A no-op
// for a row already installed.
func MarkProjectDaemonInstalled(ctx context.Context, db orm.Context, projectID, daemonID string) error {
	_, err := db.Bun().NewUpdate().Model((*ProjectDaemon)(nil)).
		Set("install_state = ?", core.ProjectInstallInstalled).
		Set("install_error = ''").
		Set("cloned_at = NOW()").
		Set("verified_at = NOW()").
		Where("project_id = ?", projectID).
		Where("daemon_id = ?", daemonID).
		Where("install_state <> ?", core.ProjectInstallInstalled).
		Exec(ctx)
	return err
}

// ProjectDaemonExists reports whether the machine has a checkout record of
// the project, in any install state.
func ProjectDaemonExists(ctx context.Context, db orm.Context, projectID, daemonID string) (bool, error) {
	return db.Bun().NewSelect().Model((*ProjectDaemon)(nil)).
		Where("project_id = ?", projectID).
		Where("daemon_id = ?", daemonID).
		Exists(ctx)
}

// ProjectDaemonInstalled reports whether the project's checkout on the
// daemon is recorded as installed.
func ProjectDaemonInstalled(ctx context.Context, db orm.Context, projectID, daemonID string) (bool, error) {
	return db.Bun().NewSelect().Model((*ProjectDaemon)(nil)).
		Where("project_id = ?", projectID).
		Where("daemon_id = ?", daemonID).
		Where("install_state = ?", core.ProjectInstallInstalled).
		Exists(ctx)
}

// ListProjectDaemonsForProject returns every daemon the project is (or is
// being) installed on, oldest clone first.
func ListProjectDaemonsForProject(ctx context.Context, db orm.Context, projectID string) ([]*core.ProjectDaemon, error) {
	rows, err := ListProjectDaemon(ctx, db,
		orm.WhereEq(ProjectDaemonFieldProjectID, projectID),
		orm.WithOrderBy(ProjectDaemonFieldClonedAt, orm.Asc))
	if err != nil {
		return nil, fmt.Errorf("failed to list project_daemons for project: %w", err)
	}
	return projectDaemonsToCore(rows), nil
}

// ListMachineLoads reads, for each machine of daemonIDs that is userID's, what
// placing a new chat of the project weighs: whether the machine can take one
// now, every live run on it (machineLiveRunsSQL, the load a pool balances) and
// its CPUs. LastChatAt looks at the owner's 200 newest chats only, which bounds
// the read: it breaks ties between equally busy machines, nothing more.
func ListMachineLoads(ctx context.Context, db orm.Context, userID, projectID string, daemonIDs []string) ([]core.MachineLoadRow, error) {
	if len(daemonIDs) == 0 {
		return nil, nil
	}
	var rows []struct {
		DaemonID      string     `bun:"daemon_id"`
		IsDefault     bool       `bun:"is_default"`
		Connected     bool       `bun:"connected"`
		Verified      bool       `bun:"verified"`
		UpgradeState  string     `bun:"upgrade_state"`
		HealthState   string     `bun:"health_state"`
		ResourceStats string     `bun:"resource_stats"`
		StorageState  string     `bun:"storage_state"`
		LiveRuns      int        `bun:"live_runs"`
		LastChatAt    *time.Time `bun:"last_chat_at"`
	}
	err := db.Bun().NewRaw(`
WITH recent AS (
    SELECT c.active_daemon_id AS daemon_id, max(c.created_at) AS last_chat_at FROM (
        SELECT active_daemon_id, created_at FROM chats WHERE user_id = ?0 ORDER BY created_at DESC LIMIT 200
    ) c WHERE c.active_daemon_id IS NOT NULL GROUP BY c.active_daemon_id
)
SELECT d.id AS daemon_id, d.is_default,
    COALESCE(att.last_stream_activity > now() - interval '90 seconds', false) AS connected,
    COALESCE(pd.verified_at >= att.attached_at, false) AS verified,
    COALESCE(att.upgrade_state, '') AS upgrade_state,
    COALESCE(att.health_state, '') AS health_state,
    COALESCE(att.resource_stats, '') AS resource_stats,
    COALESCE(d.storage_state, '') AS storage_state,
    `+machineLiveRunsSQL("d.id")+` AS live_runs,
    recent.last_chat_at
FROM daemons d
LEFT JOIN daemon_attachment att ON att.daemon_id = d.id AND att.user_id = d.user_id
LEFT JOIN project_daemons pd ON pd.daemon_id = d.id AND pd.project_id = ?1
LEFT JOIN recent ON recent.daemon_id = d.id
WHERE d.user_id = ?0 AND d.id IN (?2)
ORDER BY d.id`, userID, projectID, bun.List(daemonIDs)).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("read the load of %d machines: %w", len(daemonIDs), err)
	}
	out := make([]core.MachineLoadRow, len(rows))
	for i, r := range rows {
		out[i] = core.MachineLoadRow{
			DaemonID: r.DaemonID, IsDefault: r.IsDefault, Connected: r.Connected, Verified: r.Verified,
			Restarting:   core.DaemonUpgrade{State: r.UpgradeState}.Restarting(),
			Degraded:     core.MachineHealthState(r.HealthState) == core.MachineHealthDegraded,
			StorageState: r.StorageState, LiveRuns: r.LiveRuns, CPUs: reportedCPUs(r.ResourceStats),
		}
		if r.LastChatAt != nil {
			out[i].LastChatAt = *r.LastChatAt
		}
	}
	return out, nil
}

// ListProjectDaemonsForProjects returns where every project in projectIDs is
// (or is being) installed, in one read, by project and then oldest clone
// first.
func ListProjectDaemonsForProjects(ctx context.Context, db orm.Context, projectIDs []string) ([]*core.ProjectDaemon, error) {
	if len(projectIDs) == 0 {
		return []*core.ProjectDaemon{}, nil
	}
	rows, err := ListProjectDaemon(ctx, db,
		orm.WhereIn(ProjectDaemonFieldProjectID, projectIDs),
		orm.WithOrderBy(ProjectDaemonFieldProjectID, orm.Asc),
		orm.WithOrderBy(ProjectDaemonFieldClonedAt, orm.Asc))
	if err != nil {
		return nil, fmt.Errorf("failed to list project_daemons for projects: %w", err)
	}
	return projectDaemonsToCore(rows), nil
}

// ListProjectDaemonsForDaemon returns every project installed (or being
// installed) on the daemon, oldest clone first.
func ListProjectDaemonsForDaemon(ctx context.Context, db orm.Context, daemonID string) ([]*core.ProjectDaemon, error) {
	if daemonID == "" {
		return nil, fmt.Errorf("daemon ID cannot be empty")
	}
	rows, err := ListProjectDaemon(ctx, db,
		orm.WhereEq(ProjectDaemonFieldDaemonID, daemonID),
		orm.WithOrderBy(ProjectDaemonFieldClonedAt, orm.Asc))
	if err != nil {
		return nil, fmt.Errorf("failed to list project_daemons for daemon: %w", err)
	}
	return projectDaemonsToCore(rows), nil
}

// RemoveProjectDaemon deletes the installation row; a missing one is not an
// error.
func RemoveProjectDaemon(ctx context.Context, db orm.Context, projectID, daemonID string) error {
	if err := DeleteProjectDaemonByPK(ctx, db, projectID, daemonID); err != nil && !errors.Is(err, orm.ErrNoRows) {
		return err
	}
	return nil
}

func projectDaemonsToCore(rows []*ProjectDaemon) []*core.ProjectDaemon {
	out := make([]*core.ProjectDaemon, len(rows))
	for i, row := range rows {
		out[i] = &core.ProjectDaemon{
			ProjectID:        row.ProjectID,
			DaemonID:         row.DaemonID,
			Path:             row.Path,
			DefaultBranch:    row.DefaultBranch,
			ClonedAt:         row.ClonedAt,
			InstallState:     row.InstallState,
			InstallError:     row.InstallError,
			InstallRequestID: row.InstallRequestID,
			CloneStartedAt:   row.CloneStartedAt,
			VerifiedAt:       row.VerifiedAt,
		}
	}
	return out
}

// RecordProjectDaemonOrgCleanup records, in project_daemon_org_cleanups,
// the project's checkout on the machine that the machine-org cleanup is about
// to detach — the project_daemons row whole, and the machine's synced config
// of the project (its project_machine_catalogs row, whole; NULL when it has
// none) — so dev-docs/machine-org-rollout.md can put both back exactly. It
// reports whether there was a checkout to record. ctx must carry the
// cleanup's transaction (DetachProjectDaemonOfOtherOrg), which then
// removes what was recorded.
//
// The catalog row is recorded with to_jsonb of the whole row: it has no
// entity, and the restore is jsonb_populate_record of the table's own type,
// so every column — those this release does not name included — comes back.
func RecordProjectDaemonOrgCleanup(ctx context.Context, db orm.Context, projectID, daemonID, userID, machineOrg string, projectOrg *string) (bool, error) {
	var ids []int64
	err := db.Bun().NewRaw(`
INSERT INTO project_daemon_org_cleanups (project_id, daemon_id, user_id, path, machine_org_id, project_org_id, detached_row, detached_catalog)
SELECT pd.project_id, pd.daemon_id, ?2, pd.path, ?3, ?4,
       (SELECT to_jsonb(r) FROM (SELECT `+columnsOf[ProjectDaemon]("pd")+`) r),
       (SELECT to_jsonb(c) FROM project_machine_catalogs c WHERE c.project_id = pd.project_id AND c.daemon_id = pd.daemon_id)
FROM project_daemons pd
WHERE pd.project_id = ?0 AND pd.daemon_id = ?1
RETURNING id`, projectID, daemonID, userID, machineOrg, projectOrg).Scan(ctx, &ids)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	return len(ids) > 0, nil
}

// LockProjectOrgForShare reads the project's org, and whether it is
// scheduled for deletion (projects.delete_after), with its row locked FOR
// SHARE: a concurrent org move (FOR NO KEY UPDATE) or deletion schedule (FOR
// UPDATE) is either committed and seen, or waits for the caller's
// transaction. found is false for a project that is gone. ctx must carry a
// transaction.
func LockProjectOrgForShare(ctx context.Context, db orm.Context, projectID string) (org *string, scheduled, found bool, err error) {
	var rows []struct {
		OrgID     *string `bun:"org_id"`
		Scheduled bool    `bun:"scheduled"`
	}
	if err := db.Bun().NewRaw(`SELECT org_id, delete_after IS NOT NULL AS scheduled FROM projects WHERE id = ? FOR SHARE`, projectID).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, false, false, fmt.Errorf("lock the project's org: %w", err)
	}
	if len(rows) == 0 {
		return nil, false, false, nil
	}
	return rows[0].OrgID, rows[0].Scheduled, true, nil
}

// ── Nested repositories of a checkout (project_daemon_repos) ───────────
//
// project_daemon_repos is forge:no-entity: its columns are named here, and
// every read joins repos for the repository's name, relative path and
// remote, which are the Repo row's and never copied.

const projectDaemonRepoSelect = `SELECT pdr.project_id, pdr.daemon_id, pdr.repo_id,
	r.name, r.relative_path, COALESCE(r.remote_url, '') AS remote_url,
	pdr.state, pdr.error, pdr.state_changed_at, pdr.lease_until
FROM project_daemon_repos pdr JOIN repos r ON r.id = pdr.repo_id`

type projectDaemonRepoRow struct {
	ProjectID      string     `bun:"project_id"`
	DaemonID       string     `bun:"daemon_id"`
	RepoID         string     `bun:"repo_id"`
	Name           string     `bun:"name"`
	RelativePath   string     `bun:"relative_path"`
	RemoteURL      string     `bun:"remote_url"`
	State          string     `bun:"state"`
	Error          string     `bun:"error"`
	StateChangedAt time.Time  `bun:"state_changed_at"`
	LeaseUntil     *time.Time `bun:"lease_until"`
}

func projectDaemonReposToCore(rows []projectDaemonRepoRow) []*core.ProjectDaemonRepo {
	out := make([]*core.ProjectDaemonRepo, len(rows))
	for i, r := range rows {
		out[i] = &core.ProjectDaemonRepo{
			ProjectID: r.ProjectID, DaemonID: r.DaemonID, RepoID: r.RepoID,
			Name: r.Name, RelativePath: r.RelativePath, RemoteURL: r.RemoteURL,
			State: core.NestedRepoState(r.State), Error: r.Error, StateChangedAt: r.StateChangedAt,
			LeaseUntil: r.LeaseUntil,
		}
	}
	return out
}

// PlanProjectDaemonRepos records the nested repositories to clone into the
// project's checkout on the machine, once its root clone lands: each of
// repoIDs pending (again, for one that cloned or failed before: a set-up
// that is run again clones every one again, and an existing clone is kept
// by the daemon), and every other row of the pair removed.
//
// A row whose claim's lease still holds keeps its claim and lease: the
// machine may still be running that clone, and resetting it would let a
// second pass send a clone of the same target while the first runs (the
// daemon's clone sweeps the target's staging directories). It is marked
// replan_pending instead, and goes back to pending when that claim settles
// (SettleProjectDaemonRepo), or is cleared by the claim that takes it over
// once the lease runs out. Every other row's claim is dropped.
//
// A row left out of repoIDs is removed, except one whose claim's lease still
// holds, which the same reasoning keeps: it is tombstoned
// (dropped_from_plan) with its claim and lease, so a later plan that adds
// the repository back before that clone ends still cannot start a second
// one. The tombstone goes when its claim settles, or once the lease ran out
// (ClaimNextProjectDaemonRepo purges it). The pair's
// project_daemons row must exist. Run it in the transaction that queues the
// root clone.
func PlanProjectDaemonRepos(ctx context.Context, db orm.Context, projectID, daemonID string, repoIDs []string) error {
	if projectID == "" || daemonID == "" {
		return fmt.Errorf("project ID and daemon ID cannot be empty")
	}
	omitted := func(q string) string {
		if len(repoIDs) > 0 {
			return q + ` AND repo_id NOT IN (?2)`
		}
		return q
	}
	ids := bun.List(repoIDs)
	if _, err := db.Bun().NewRaw(omitted(`UPDATE project_daemon_repos SET dropped_from_plan = true, replan_pending = false
WHERE project_id = ?0 AND daemon_id = ?1 AND `+liveRow), projectID, daemonID, ids).Exec(ctx); err != nil {
		return fmt.Errorf("keep the machine's running nested clones: %w", err)
	}
	if _, err := db.Bun().NewRaw(omitted(`DELETE FROM project_daemon_repos
WHERE project_id = ?0 AND daemon_id = ?1 AND NOT `+liveRow), projectID, daemonID, ids).Exec(ctx); err != nil {
		return fmt.Errorf("clear the machine's nested repositories: %w", err)
	}
	for _, repoID := range repoIDs {
		if _, err := db.Bun().NewRaw(`INSERT INTO project_daemon_repos (project_id, daemon_id, repo_id, state, error, state_changed_at)
VALUES (?0, ?1, ?2, 'pending', '', now())
ON CONFLICT (project_id, daemon_id, repo_id) DO UPDATE SET
	state = CASE WHEN `+liveClaim+` THEN 'cloning' ELSE 'pending' END,
	error = '',
	state_changed_at = CASE WHEN `+liveClaim+` THEN project_daemon_repos.state_changed_at ELSE now() END,
	claim_id = CASE WHEN `+liveClaim+` THEN project_daemon_repos.claim_id ELSE '' END,
	lease_until = CASE WHEN `+liveClaim+` THEN project_daemon_repos.lease_until ELSE NULL END,
	replan_pending = `+liveClaim+`,
	dropped_from_plan = false`,
			projectID, daemonID, repoID).Exec(ctx); err != nil {
			return fmt.Errorf("plan nested repository %s: %w", repoID, err)
		}
	}
	return nil
}

// liveClaim is true of a project_daemon_repos row (in an ON CONFLICT update)
// whose claim's lease still holds: the machine may still be running its clone.
const liveClaim = `(project_daemon_repos.state = 'cloning' AND project_daemon_repos.lease_until IS NOT NULL AND project_daemon_repos.lease_until >= now())`

// liveRow is liveClaim for an unqualified UPDATE or DELETE of
// project_daemon_repos.
const liveRow = `(state = 'cloning' AND lease_until IS NOT NULL AND lease_until >= now())`

type nestedRepoClaimRow struct {
	projectDaemonRepoRow
	InsideFailed bool `bun:"inside_failed"`
}

// ClaimNextProjectDaemonRepo claims, for the pass named by claimID, one
// nested repository of the project's checkout on the machine that is ready
// to clone, shallowest first: a pending one, or one whose claim's lease ran
// out (its pass went away, and the machine can no longer be running the
// clone it was sent). One sitting inside a repository of the checkout that
// is still pending or cloning is not ready: a clone needs its parent landed,
// and two clones of one tree never run at once. Its lease runs lease from
// the database's clock, which must cover the clone's own timeout on the
// machine. nil when none is ready. Concurrent passes never claim one row:
// the candidate is locked SKIP LOCKED and the update re-checks it.
func ClaimNextProjectDaemonRepo(ctx context.Context, db orm.Context, projectID, daemonID, claimID string, lease time.Duration) (*core.NestedRepoClaim, error) {
	if projectID == "" || daemonID == "" || claimID == "" {
		return nil, fmt.Errorf("project ID, daemon ID and claim ID cannot be empty")
	}
	var rows []nestedRepoClaimRow
	// A tombstone whose lease ran out (dropped from the plan, its clone over)
	// is purged first, and never blocks or is claimed.
	if _, err := db.Bun().NewRaw(`DELETE FROM project_daemon_repos
WHERE project_id = ?0 AND daemon_id = ?1 AND dropped_from_plan AND NOT `+liveRow, projectID, daemonID).Exec(ctx); err != nil {
		return nil, fmt.Errorf("purge dropped nested repositories: %w", err)
	}
	err := db.Bun().NewRaw(`WITH pair AS (
	SELECT p.repo_id, p.state, trim(both '/' from r.relative_path) AS rel
	FROM project_daemon_repos p JOIN repos r ON r.id = p.repo_id
	WHERE p.project_id = ?0 AND p.daemon_id = ?1
	  AND NOT (p.dropped_from_plan AND (p.lease_until IS NULL OR p.lease_until < now()))
), candidate AS (
	SELECT c.repo_id
	FROM project_daemon_repos c JOIN repos cr ON cr.id = c.repo_id
	WHERE c.project_id = ?0 AND c.daemon_id = ?1 AND NOT c.dropped_from_plan
	  AND (c.state = 'pending' OR (c.state = 'cloning' AND (c.lease_until IS NULL OR c.lease_until < now())))
	  AND NOT EXISTS (
		SELECT 1 FROM pair a
		WHERE a.repo_id <> c.repo_id AND a.rel <> '' AND a.state IN ('pending', 'cloning')
		  AND starts_with(trim(both '/' from cr.relative_path), a.rel || '/'))
	ORDER BY length(trim(both '/' from cr.relative_path)) - length(replace(trim(both '/' from cr.relative_path), '/', '')),
		cr.relative_path
	LIMIT 1
	FOR UPDATE OF c SKIP LOCKED
), claimed AS (
	UPDATE project_daemon_repos u SET state = 'cloning', error = '', claim_id = ?2, replan_pending = false,
		lease_until = now() + make_interval(secs => ?3), state_changed_at = now()
	FROM candidate
	WHERE u.project_id = ?0 AND u.daemon_id = ?1 AND u.repo_id = candidate.repo_id AND NOT u.dropped_from_plan
	  AND (u.state = 'pending' OR (u.state = 'cloning' AND (u.lease_until IS NULL OR u.lease_until < now())))
	RETURNING u.project_id, u.daemon_id, u.repo_id, u.state, u.error, u.state_changed_at, u.lease_until
)
SELECT c.project_id, c.daemon_id, c.repo_id, r.name, r.relative_path, COALESCE(r.remote_url, '') AS remote_url,
	c.state, c.error, c.state_changed_at, c.lease_until,
	EXISTS (SELECT 1 FROM pair a
		WHERE a.repo_id <> c.repo_id AND a.rel <> '' AND a.state = 'failed'
		  AND starts_with(trim(both '/' from r.relative_path), a.rel || '/')) AS inside_failed
FROM claimed c JOIN repos r ON r.id = c.repo_id`, projectID, daemonID, claimID, lease.Seconds()).Scan(ctx, &rows)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("claim a nested repository: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &core.NestedRepoClaim{
		Repo:         projectDaemonReposToCore([]projectDaemonRepoRow{rows[0].projectDaemonRepoRow})[0],
		InsideFailed: rows[0].InsideFailed,
	}, nil
}

// SettleProjectDaemonRepo records how the clone of a nested repository the
// pass claimID claimed went: installed when installErr is empty, else failed
// with it. It is fenced on the claim: a row no longer held by that claim
// (taken over after its lease ran out) is left alone, and settled reports
// false. A row planned again while this claim ran (replan_pending) goes back
// to pending instead, its outcome belonging to the previous plan: the new
// plan clones it again now that this clone has ended (a clone that landed is
// kept by the daemon). settled reports true then too: the claim is released.
// A row dropped from the plan while this claim ran is removed.
func SettleProjectDaemonRepo(ctx context.Context, db orm.Context, projectID, daemonID, repoID, claimID, installErr string) (bool, error) {
	if claimID == "" {
		return false, fmt.Errorf("claim ID cannot be empty")
	}
	state := core.NestedRepoInstalled
	if installErr != "" {
		state = core.NestedRepoFailed
	}
	dropped, err := db.Bun().NewRaw(`DELETE FROM project_daemon_repos
WHERE project_id = ?0 AND daemon_id = ?1 AND repo_id = ?2 AND state = 'cloning' AND claim_id = ?3 AND dropped_from_plan`,
		projectID, daemonID, repoID, claimID).Exec(ctx)
	if err != nil {
		return false, err
	}
	if n, err := dropped.RowsAffected(); err != nil || n > 0 {
		return n > 0, err
	}
	res, err := db.Bun().NewRaw(`UPDATE project_daemon_repos SET
	state = CASE WHEN replan_pending THEN 'pending' ELSE ?3 END,
	error = CASE WHEN replan_pending THEN '' ELSE ?4 END,
	state_changed_at = now(), claim_id = '', lease_until = NULL, replan_pending = false
WHERE project_id = ?0 AND daemon_id = ?1 AND repo_id = ?2 AND state = 'cloning' AND claim_id = ?5`,
		projectID, daemonID, repoID, string(state), installErr, claimID).Exec(ctx)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// MarkProjectDaemonInstalledFromNestedRepos settles the checkout installed
// once its root has landed and every one of its nested repositories cloned:
// it changes nothing while one is still to clone or one failed, so it never
// reports a checkout missing a nested repository as installed. A checkout
// with no nested rows is settled like MarkProjectDaemonInstalled.
func MarkProjectDaemonInstalledFromNestedRepos(ctx context.Context, db orm.Context, projectID, daemonID string) error {
	_, err := db.Bun().NewRaw(`UPDATE project_daemons SET install_state = ?2, install_error = '', cloned_at = NOW(), verified_at = NOW()
WHERE project_id = ?0 AND daemon_id = ?1 AND install_state <> ?2
  AND NOT EXISTS (SELECT 1 FROM project_daemon_repos n
	WHERE n.project_id = ?0 AND n.daemon_id = ?1 AND n.state IN ('pending', 'cloning', 'failed'))`,
		projectID, daemonID, string(core.ProjectInstallInstalled)).Exec(ctx)
	return err
}

// FailProjectDaemonFromNestedRepos settles the checkout failed with
// installErr because a nested repository of its current plan did not
// clone: from installing, or from installed (an older gateway settled the
// root alone before this release cloned the nested ones). It is fenced on
// the plan: it changes nothing unless a nested row failed and none is still
// to clone, so a set-up planned again meanwhile is not failed by the old
// plan's outcome. It reports whether it marked the row failed.
func FailProjectDaemonFromNestedRepos(ctx context.Context, db orm.Context, projectID, daemonID, installErr string) (bool, error) {
	res, err := db.Bun().NewRaw(`UPDATE project_daemons SET install_state = ?2, install_error = ?3
WHERE project_id = ?0 AND daemon_id = ?1 AND install_state IN (?4, ?5)
  AND EXISTS (SELECT 1 FROM project_daemon_repos n
	WHERE n.project_id = ?0 AND n.daemon_id = ?1 AND n.state = 'failed')
  AND NOT EXISTS (SELECT 1 FROM project_daemon_repos n
	WHERE n.project_id = ?0 AND n.daemon_id = ?1 AND n.state IN ('pending', 'cloning'))`,
		projectID, daemonID, string(core.ProjectInstallFailed), installErr,
		string(core.ProjectInstallInstalling), string(core.ProjectInstallInstalled)).Exec(ctx)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ListProjectDaemonReposForPair returns the nested repositories of the
// project's checkout on the machine, by relative path.
// It includes a repository dropped from the plan whose clone may still run
// (dropped_from_plan): it reads cloning, so nothing settles the checkout
// before that clone ends.
func ListProjectDaemonReposForPair(ctx context.Context, db orm.Context, projectID, daemonID string) ([]*core.ProjectDaemonRepo, error) {
	var rows []projectDaemonRepoRow
	err := db.Bun().NewRaw(projectDaemonRepoSelect+`
WHERE pdr.project_id = ?0 AND pdr.daemon_id = ?1
ORDER BY r.relative_path`, projectID, daemonID).Scan(ctx, &rows)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list nested repositories: %w", err)
	}
	return projectDaemonReposToCore(rows), nil
}

// ListProjectDaemonReposForProjects returns the nested repositories of
// every checkout of the projects, by project, machine and relative path.
func ListProjectDaemonReposForProjects(ctx context.Context, db orm.Context, projectIDs []string) ([]*core.ProjectDaemonRepo, error) {
	if len(projectIDs) == 0 {
		return []*core.ProjectDaemonRepo{}, nil
	}
	var rows []projectDaemonRepoRow
	err := db.Bun().NewRaw(projectDaemonRepoSelect+`
WHERE pdr.project_id IN (?) AND NOT pdr.dropped_from_plan
ORDER BY pdr.project_id, pdr.daemon_id, r.relative_path`, bun.List(projectIDs)).Scan(ctx, &rows)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list nested repositories: %w", err)
	}
	return projectDaemonReposToCore(rows), nil
}

// ListProjectsWithUnsettledDaemonRepos returns the projects whose checkout
// on the machine has nested repositories still to clone (pending or
// cloning): what a connect resumes.
func ListProjectsWithUnsettledDaemonRepos(ctx context.Context, db orm.Context, daemonID string) ([]string, error) {
	var ids []string
	err := db.Bun().NewRaw(`SELECT DISTINCT project_id FROM project_daemon_repos
WHERE daemon_id = ? AND state IN ('pending', 'cloning') ORDER BY project_id`, daemonID).Scan(ctx, &ids)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list projects with nested repositories to clone: %w", err)
	}
	return ids, nil
}

// ── Checkout writes, each in its own transaction ───────────────────────
//
// Each runs in a READ COMMITTED transaction of its own, or joins the one ctx
// carries, so a caller already in a transaction keeps the write in it.

// AttachProjectDaemon records a checkout the USER chose (attach, create,
// clone) as installed, and ends a detachment of the pair in the same
// transaction: a pair never has both (project_daemon_detachment_repo_ext.go).
// A checkout the platform merely found goes through
// RecordObservedProjectDaemonInScope. The catalog lock orders it against a
// concurrent detach.
func AttachProjectDaemon(ctx context.Context, db orm.Context, projectID, daemonID, path string, defaultBranch *string) error {
	return db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if err := LockProjectCatalog(ctx, db, projectID); err != nil {
			return err
		}
		if err := RecordProjectDaemonInstalled(ctx, db, projectID, daemonID, path, defaultBranch); err != nil {
			return err
		}
		return ClearProjectDaemonDetachment(ctx, db, projectID, daemonID)
	})
}

// RecordObservedProjectDaemonInScope records a checkout the platform found
// on the machine (the connect reconcile, the plain-folder heal, a discovered
// folder, a pool member's restore), never one the user chose, for a machine
// that holds only scope's projects (its org's, or its owner's default org's
// when its org is not known: authz.MachineScopeFor; nil, every org's, only in
// a deployment with no orgs).
//
// Two things win over the write, each re-read in its transaction:
//   - a detachment of the pair: it records nothing and reports false, and it
//     never clears the detachment. The check runs under the catalog lock
//     DetachProjectFromDaemon holds, so a detach that commits while the caller
//     was probing the machine is seen here rather than undone;
//   - the project's org: the project row is locked FOR SHARE — a project's
//     org move takes it FOR NO KEY UPDATE, so the two serialize — and nothing
//     is recorded unless the project's org NOW is in scope. A project moved
//     out of the machine's org while the caller probed or cloned is never
//     recorded on it.
//
// A project gone since is false, not an error. There is deliberately no
// unscoped form: every caller records for one machine, whose scope it has.
func RecordObservedProjectDaemonInScope(ctx context.Context, db orm.Context, projectID, daemonID, path string, defaultBranch *string, scope *core.OrgScope) (bool, error) {
	recorded := false
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		recorded = false
		inScope, err := lockProjectInScope(ctx, db, projectID, scope)
		if err != nil || !inScope {
			return err
		}
		detached, err := ProjectDaemonDetached(ctx, db, projectID, daemonID)
		if err != nil || detached {
			return err
		}
		if err := RecordProjectDaemonInstalled(ctx, db, projectID, daemonID, path, defaultBranch); err != nil {
			return err
		}
		recorded = true
		return nil
	})
	return recorded, err
}

// UpsertQueuedProjectDaemon records a clone that is queued but has not run,
// and the nested repositories (nestedRepoIDs, the project's repos below its
// root) to clone into it once it lands, in one transaction. Like
// AttachProjectDaemon it is the user's choice, so it ends a detachment.
func UpsertQueuedProjectDaemon(ctx context.Context, db orm.Context, projectID, daemonID, path string, defaultBranch *string, requestID string, nestedRepoIDs []string) error {
	return db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if err := LockProjectCatalog(ctx, db, projectID); err != nil {
			return err
		}
		if err := RecordProjectDaemonQueued(ctx, db, projectID, daemonID, path, defaultBranch, requestID); err != nil {
			return err
		}
		if err := PlanProjectDaemonRepos(ctx, db, projectID, daemonID, nestedRepoIDs); err != nil {
			return err
		}
		return ClearProjectDaemonDetachment(ctx, db, projectID, daemonID)
	})
}

// MarkProjectDaemonInstalledInScope settles the machine's clone of the
// project as installed, from evidence the machine gave (its filesystem
// announcement, or a directory at the row's own path for a clone whose outcome
// was lost), for a machine that holds only scope's projects (nil: every
// org's). It reports whether the checkout is installed now: false when there
// is no row, or when the project is gone or no longer in scope.
//
// Like RecordObservedProjectDaemonInScope, it re-reads the project's org
// under the catalog lock and the project row FOR SHARE, so a move out of the
// machine's org that committed while the caller probed the machine is seen
// and nothing is settled on it. A detached pair has no row, so it settles
// nothing. There is deliberately no unscoped form.
func MarkProjectDaemonInstalledInScope(ctx context.Context, db orm.Context, projectID, daemonID string, scope *core.OrgScope) (bool, error) {
	installed := false
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		installed = false
		inScope, err := lockProjectInScope(ctx, db, projectID, scope)
		if err != nil || !inScope {
			return err
		}
		if err := MarkProjectDaemonInstalled(ctx, db, projectID, daemonID); err != nil {
			return err
		}
		installed, err = ProjectDaemonInstalled(ctx, db, projectID, daemonID)
		return err
	})
	return installed, err
}

// lockProjectInScope takes, inside the caller's transaction, the locks every
// machine-observed checkout or config write holds — the project's catalog
// lock, then its row FOR SHARE — and reports whether the write may land: the
// project still exists, is not scheduled for deletion, and its org, read
// under that lock, is in scope.
//
// The row lock conflicts with a project's org move (FOR NO KEY UPDATE) and a
// deletion schedule (FOR UPDATE), so either is committed and seen here, or
// waits for this write. Neither takes the catalog lock — their order is the
// owner's org lock, then the project row (project_schedule.go) — and
// nothing that holds a project row takes it after, so the order cannot
// deadlock. A project scheduled for deletion gets nothing new from its
// machines: no checkout recorded or settled, no config synced
// (project_delete_admission covers chats, workspaces, runs and triggers in
// the database; these writes are refused here). A restore clears
// delete_after, and the next connect records and syncs again.
func lockProjectInScope(ctx context.Context, db orm.Context, projectID string, scope *core.OrgScope) (bool, error) {
	if err := LockProjectCatalog(ctx, db, projectID); err != nil {
		return false, err
	}
	org, scheduled, found, err := LockProjectOrgForShare(ctx, db, projectID)
	if err != nil || !found || scheduled {
		return false, err
	}
	return scope.Includes(org), nil
}

// FailProjectDaemonInstallInScope settles the machine's clone of the project
// that is still installing as failed — one whose outcome was lost and whose
// path is empty on the machine — for a machine that holds only scope's
// projects (nil: every org's). It reports whether it marked the row failed.
// The org is re-read under the same locks as MarkProjectDaemonInstalledInScope:
// a project moved out of the machine's org meanwhile is not the machine's to
// settle (the machine-org cleanup detaches its row instead).
func FailProjectDaemonInstallInScope(ctx context.Context, db orm.Context, projectID, daemonID, installErr string, scope *core.OrgScope) (bool, error) {
	failed := false
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		failed = false
		inScope, err := lockProjectInScope(ctx, db, projectID, scope)
		if err != nil || !inScope {
			return err
		}
		failed, err = FailProjectDaemonInstall(ctx, db, projectID, daemonID, installErr)
		return err
	})
	return failed, err
}

// SettleProjectDaemonFromNestedReposInScope settles the machine's checkout
// of the project from its nested repositories' outcomes, once none is left
// to clone: failed with installErr when installErr is set (one did not
// clone; from installing or installed, see FailProjectDaemonFromNestedRepos),
// else installed (every one cloned). Both are fenced on the nested plan in
// the same statement, so a set-up planned again meanwhile is never settled by
// the old plan's outcome, and a checkout with a failed nested repository
// never reads installed. The org is re-read under the same locks as
// MarkProjectDaemonInstalledInScope. It reports whether the row is in the
// settled state now: installed for a success, marked failed by this call for
// a failure.
func SettleProjectDaemonFromNestedReposInScope(ctx context.Context, db orm.Context, projectID, daemonID, installErr string, scope *core.OrgScope) (bool, error) {
	settled := false
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		settled = false
		inScope, err := lockProjectInScope(ctx, db, projectID, scope)
		if err != nil || !inScope {
			return err
		}
		if installErr != "" {
			settled, err = FailProjectDaemonFromNestedRepos(ctx, db, projectID, daemonID, installErr)
			return err
		}
		if err := MarkProjectDaemonInstalledFromNestedRepos(ctx, db, projectID, daemonID); err != nil {
			return err
		}
		settled, err = ProjectDaemonInstalled(ctx, db, projectID, daemonID)
		return err
	})
	return settled, err
}

// RecordFailedProjectDaemonRestoreInScope records that putting a pool
// member's checkout of the project back failed, with installErr as the
// reason, so its install state and placement say so instead of waiting on it
// forever. The restore clones for minutes before it gets here, so, like
// RecordObservedProjectDaemonInScope, it writes nothing when the project
// moved out of scope (nil: every org's) or the user detached it from the
// machine meanwhile — and it never clears a detachment: a restore is the
// platform's doing, not the user's. It reports whether it recorded the
// failure.
func RecordFailedProjectDaemonRestoreInScope(ctx context.Context, db orm.Context, projectID, daemonID, path string, defaultBranch *string, installErr string, scope *core.OrgScope) (bool, error) {
	recorded := false
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		recorded = false
		inScope, err := lockProjectInScope(ctx, db, projectID, scope)
		if err != nil || !inScope {
			return err
		}
		detached, err := ProjectDaemonDetached(ctx, db, projectID, daemonID)
		if err != nil || detached {
			return err
		}
		// Queued and resolved at once, under a request id of its own: a
		// late outcome of an earlier clone cannot overwrite the failure.
		requestID := uuid.NewString()
		if err := RecordProjectDaemonQueued(ctx, db, projectID, daemonID, path, defaultBranch, requestID); err != nil {
			return err
		}
		if err := ResolveQueuedProjectDaemon(ctx, db, requestID, installErr); err != nil {
			return err
		}
		recorded = true
		return nil
	})
	return recorded, err
}
