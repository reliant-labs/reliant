// The outbox of a project's delete for the hosted apps it holds
// (db/migrations/20261212063608_project_app_deletions.up.sql): what the
// project's delete, restore or immediate purge wants control-plane to do with
// each app, until control-plane answers. internal/projectappdelete drives it.
package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/reliant-labs/reliant/internal/auth"
)

// ProjectAppDeletionExtra carries fields on ProjectAppDeletion that are NOT
// columns. Every field MUST carry the `bun:"-"` tag.
type ProjectAppDeletionExtra struct {
}

// What a project's delete, restore or immediate purge wants for an app.
const (
	AppDeletionWantDeleted  = "deleted"
	AppDeletionWantRestored = "restored"
	AppDeletionWantPurgeNow = "purge_now"
)

// Whether control-plane has answered: pending until it does; done when it
// did what was wanted (or there was nothing to do); refused when it would
// not, for a reason retrying cannot change (Outcome says which).
const (
	AppDeletionStatePending = "pending"
	AppDeletionStateDone    = "done"
	AppDeletionStateRefused = "refused"
)

// AppDeletionRow is one (project, app) row as the driver reads it.
type AppDeletionRow struct {
	ProjectID   string     `bun:"project_id"`
	App         string     `bun:"app"`
	OrgID       string     `bun:"org_id"`
	RequestKey  string     `bun:"request_key"`
	ActorUserID string     `bun:"actor_user_id"`
	ProjectName string     `bun:"project_name"`
	Want        string     `bun:"want"`
	State       string     `bun:"state"`
	Outcome     string     `bun:"outcome"`
	Message     string     `bun:"message"`
	PurgeAfter  *time.Time `bun:"purge_after"`
	Version     int        `bun:"version"`
	Attempts    int        `bun:"attempts"`
}

const appDeletionColumns = `project_id, app, org_id, request_key, actor_user_id, project_name, want, state,
	outcome, message, purge_after, version, attempts`

// AppDeletionRequest is a project's delete (or immediate purge) of its apps.
type AppDeletionRequest struct {
	ProjectID, OrgID, ProjectName string
	RequestKey, ActorUserID       string
	Apps                          []string
}

// WantAppsDeleted records that r's project's delete wants each of r.Apps
// deleted: a new row, one a restore left, or a new generation after a terminal
// answer with no owned deletion, now pending under r's key and actor. Pending
// deletes and scheduled deletions retain their ownership keys; a pending restore
// compensation also keeps its key if followed by a new delete and inline retry.
// Repeating a generation never retries a refusal. Purge intent is left intact.
func WantAppsDeleted(ctx context.Context, db orm.Context, r AppDeletionRequest) error {
	return db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		var dates []*time.Time
		if err := db.Bun().NewRaw(`SELECT delete_after FROM projects WHERE id = ?0 FOR NO KEY UPDATE`, r.ProjectID).Scan(ctx, &dates); err != nil {
			return err
		}
		if len(dates) != 0 && (dates[0] == nil || ProjectAppDeleteKey(r.ProjectID, *dates[0]) != r.RequestKey) {
			return nil // An inline request from an older lifecycle generation.
		}
		return wantAppsDeleted(ctx, db, r)
	})
}

func wantAppsDeleted(ctx context.Context, db orm.Context, r AppDeletionRequest) error {
	if len(r.Apps) == 0 {
		return nil
	}
	_, err := db.Bun().NewRaw(`
		INSERT INTO project_app_deletions (project_id, app, org_id, request_key, actor_user_id, project_name, want)
		SELECT ?0, unnest(?1::text[]), ?2, ?3, ?4, ?5, 'deleted'
		ON CONFLICT (project_id, app) DO UPDATE SET
			org_id = EXCLUDED.org_id,
			request_key = CASE WHEN project_app_deletions.want = 'restored' AND project_app_deletions.state = 'pending'
				THEN project_app_deletions.request_key ELSE EXCLUDED.request_key END,
			actor_user_id = EXCLUDED.actor_user_id,
			project_name = EXCLUDED.project_name, want = 'deleted', state = 'pending', outcome = '', message = '',
			purge_after = NULL, version = project_app_deletions.version + 1, attempts = 0,
			next_attempt_at = now(), updated_at = now()
		WHERE project_app_deletions.want = 'restored'
		   OR (project_app_deletions.want = 'deleted'
		       AND project_app_deletions.request_key <> EXCLUDED.request_key
		       AND ((project_app_deletions.state = 'refused'
		             AND project_app_deletions.outcome IN ('needs_admin', 'needs_step_up', 'not_enabled'))
		         OR (project_app_deletions.state = 'done'
		             AND project_app_deletions.outcome IN ('not_hosted', 'already_scheduled'))))`,
		r.ProjectID, pgdialect.Array(r.Apps), r.OrgID, r.RequestKey, r.ActorUserID, r.ProjectName).Exec(ctx)
	if err != nil {
		return fmt.Errorf("record the project's app deletions: %w", err)
	}
	return nil
}

// WantAppsRestored records that the project's restore wants the deletions its
// delete asked for cancelled, by actor: every row wanted deleted whose
// deletion the control plane may hold (scheduled, or not answered yet), now
// pending. A row the control plane refused, or answered with someone else's
// deletion, has nothing of the delete's to cancel and is left as it is.
func WantAppsRestored(ctx context.Context, db orm.Context, projectID, actorUserID string) error {
	return db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		var deleted []bool
		if err := db.Bun().NewRaw(`SELECT delete_after IS NOT NULL FROM projects WHERE id = ?0 FOR NO KEY UPDATE`, projectID).Scan(ctx, &deleted); err != nil {
			return err
		}
		if len(deleted) != 0 && deleted[0] {
			return nil // A later delete superseded this inline restore.
		}
		return wantAppsRestored(ctx, db, projectID, actorUserID)
	})
}

func wantAppsRestored(ctx context.Context, db orm.Context, projectID, actorUserID string) error {
	_, err := db.Bun().NewRaw(`
		UPDATE project_app_deletions SET want = 'restored', actor_user_id = ?1, state = 'pending', outcome = '',
			message = '', version = version + 1, attempts = 0, next_attempt_at = now(), updated_at = now()
		WHERE project_id = ?0 AND want = 'deleted' AND (state = 'pending' OR outcome = 'scheduled')`, projectID, actorUserID).Exec(ctx)
	if err != nil {
		return fmt.Errorf("record the project's app restores: %w", err)
	}
	return nil
}

// WantAppsPurgedNow records that the project's immediate purge wants each of
// r.Apps purged now: a row its delete made keeps that delete's key (the
// deletion to advance), a new one takes r's.
func WantAppsPurgedNow(ctx context.Context, db orm.Context, r AppDeletionRequest) error {
	if len(r.Apps) == 0 {
		return nil
	}
	_, err := db.Bun().NewRaw(`
		INSERT INTO project_app_deletions (project_id, app, org_id, request_key, actor_user_id, project_name, want)
		SELECT ?0, unnest(?1::text[]), ?2, ?3, ?4, ?5, 'purge_now'
		ON CONFLICT (project_id, app) DO UPDATE SET
			actor_user_id = EXCLUDED.actor_user_id, want = 'purge_now', state = 'pending', outcome = '', message = '',
			request_key = CASE WHEN project_app_deletions.want = 'deleted' THEN project_app_deletions.request_key ELSE EXCLUDED.request_key END,
			version = project_app_deletions.version + 1, attempts = 0, next_attempt_at = now(), updated_at = now()
		WHERE project_app_deletions.want <> 'purge_now'`,
		r.ProjectID, pgdialect.Array(r.Apps), r.OrgID, r.RequestKey, r.ActorUserID, r.ProjectName).Exec(ctx)
	if err != nil {
		return fmt.Errorf("record the project's app purges: %w", err)
	}
	return nil
}

// ClaimAppDeletions claims up to limit pending rows whose attempt is due at
// now, for lease: each is due again then, so a claim a crashed attempt left
// is taken again. With projectID set it claims that project's pending rows
// whatever their due time: the request that just recorded them tries them
// at once (the calls are idempotent, so one the worker is making meanwhile
// is harmless). Each claimed row counts an attempt.
func ClaimAppDeletions(ctx context.Context, db orm.Context, projectID string, now time.Time, lease time.Duration, limit int) ([]AppDeletionRow, error) {
	var rows []AppDeletionRow
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		return db.Bun().NewRaw(`
			UPDATE project_app_deletions d SET attempts = d.attempts + 1, next_attempt_at = ?1, updated_at = now()
			FROM (SELECT project_id, app FROM project_app_deletions
			       WHERE state = 'pending' AND (CASE WHEN ?2 = '' THEN next_attempt_at <= ?0 ELSE project_id = ?2 END)
			       ORDER BY next_attempt_at LIMIT ?3 FOR UPDATE SKIP LOCKED) due
			WHERE d.project_id = due.project_id AND d.app = due.app
			RETURNING `+qualified("d", appDeletionColumns), now, now.Add(lease), projectID, orm.Arg(limit)).Scan(ctx, &rows)
	})
	if err != nil {
		return nil, fmt.Errorf("claim the due app deletions: %w", err)
	}
	return rows, nil
}

// AppDeletionAnswer is what an attempt learned: the row's next state.
type AppDeletionAnswer struct {
	State, Outcome, Message string
	PurgeAfter              *time.Time
	// NextAttemptAt is when a row left pending is tried again.
	NextAttemptAt time.Time
}

// AnswerAppDeletion writes an attempt's answer to the row it was made for: a
// row whose want changed since (version) is left for its own attempt.
func AnswerAppDeletion(ctx context.Context, db orm.Context, projectID, app string, version int, a AppDeletionAnswer) error {
	_, err := db.Bun().NewRaw(`
		UPDATE project_app_deletions SET state = ?3, outcome = ?4, message = ?5,
			purge_after = COALESCE(?6, purge_after), next_attempt_at = ?7, updated_at = now()
		WHERE project_id = ?0 AND app = ?1 AND version = ?2`,
		projectID, app, version, a.State, a.Outcome, a.Message, a.PurgeAfter, a.NextAttemptAt).Exec(ctx)
	if err != nil {
		return fmt.Errorf("record the app deletion's answer: %w", err)
	}
	return nil
}

// ListAppDeletions is the project's rows, by app.
func ListAppDeletions(ctx context.Context, db orm.Context, projectID string) ([]AppDeletionRow, error) {
	var rows []AppDeletionRow
	if err := db.Bun().NewRaw(`SELECT `+appDeletionColumns+` FROM project_app_deletions WHERE project_id = ?0 ORDER BY app`,
		projectID).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("list the project's app deletions: %w", err)
	}
	return rows, nil
}

// PruneSettledAppDeletions deletes up to limit rows control-plane answered
// (done or refused) before cutoff, answering how many. The rows of a project
// still scheduled for deletion are kept however old: they say which of its
// apps are going, which RehomeKeptApps reads.
func PruneSettledAppDeletions(ctx context.Context, db orm.Context, cutoff time.Time, limit int) (int64, error) {
	res, err := db.Bun().NewRaw(`
		DELETE FROM project_app_deletions WHERE (project_id, app) IN (
			SELECT d.project_id, d.app FROM project_app_deletions d
			 WHERE d.state <> 'pending' AND d.updated_at < ?0
			   AND NOT EXISTS (SELECT 1 FROM projects p WHERE p.id = d.project_id AND p.delete_after IS NOT NULL)
			 LIMIT ?1)`, cutoff, orm.Arg(limit)).Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("prune settled app deletions: %w", err)
	}
	return res.RowsAffected()
}

// AppsHeldByOtherLiveProjects is which of names another project of orgID,
// not scheduled for deletion and not exceptProjectID, still holds: one whose
// valid owning link (project_hosted_apps) names it, or one whose repos name
// it — a forge.yaml of that name in any of its repos, or its root
// forge.yaml's name (forge_project_name). A project that names the app
// holds it even when exceptProjectID owns it by a valid link: ownership
// decides which project lists an app no code names, never that deleting the
// owner may delete an app another live project still names. Any owner's
// project counts: an app is the org's.
func AppsHeldByOtherLiveProjects(ctx context.Context, db orm.Context, orgID, exceptProjectID string, names []string) ([]string, error) {
	if len(names) == 0 || orgID == "" {
		return nil, nil
	}
	var held []string
	err := db.Bun().NewRaw(`
		SELECT DISTINCT n FROM (
			SELECT l.app_name AS n FROM project_hosted_apps l
			  JOIN projects p ON p.id = l.project_id AND p.org_id = l.org_id
			 WHERE l.org_id = ?0 AND l.project_id <> ?1 AND p.delete_after IS NULL AND l.app_name = ANY(?2)
			UNION
			SELECT a.forge_name FROM repo_forge_apps a
			  JOIN repos r ON r.id = a.repo_id
			  JOIN projects p ON p.id = r.project_id
			 WHERE p.org_id = ?0 AND p.id <> ?1 AND p.delete_after IS NULL AND a.forge_name = ANY(?2)
			UNION
			SELECT btrim(p.forge_project_name) FROM projects p
			 WHERE p.org_id = ?0 AND p.id <> ?1 AND p.delete_after IS NULL AND btrim(p.forge_project_name) = ANY(?2)
		) x ORDER BY n`, orgID, exceptProjectID, pgdialect.Array(names)).Scan(ctx, &held)
	if err != nil {
		return nil, fmt.Errorf("read the apps other projects hold: %w", err)
	}
	return held, nil
}

// ProjectAppDeleteKey identifies one committed project deletion.
func ProjectAppDeleteKey(projectID string, deleteAfter time.Time) string {
	return fmt.Sprintf("project-delete:%s:%d", projectID, deleteAfter.Unix())
}

// recordProjectAppDeletion runs under the lifecycle's project lock, in its
// transaction. No remote calls are made until this durable intent commits.
func recordProjectAppDeletion(ctx context.Context, db orm.Context, id, actor string, at time.Time) error {
	return recordProjectAppIntent(ctx, db, id, actor, at, false)
}

func recordProjectAppIntent(ctx context.Context, db orm.Context, id, actor string, at time.Time, purgeNow bool) error {
	if auth.RequirePerson(ctx, "delete hosted apps") != nil {
		return nil // Machine credentials may delete the project, not its hosted apps.
	}
	var projects []struct {
		OrgID string
		Name  string
	}
	if err := db.Bun().NewRaw(`SELECT COALESCE(org_id, '') AS org_id, name FROM projects WHERE id = ?0`, id).Scan(ctx, &projects); err != nil {
		return err
	}
	if len(projects) == 0 || projects[0].OrgID == "" {
		return nil
	}
	var names []string
	if err := db.Bun().NewRaw(`
		WITH own AS (
			SELECT id FROM repos WHERE project_id = ?0
			AND (relative_path IN ('', '.') OR (SELECT count(*) FROM repos WHERE project_id = ?0) = 1)
			ORDER BY CASE WHEN relative_path IN ('', '.') THEN 0 ELSE 1 END LIMIT 1
		)
		SELECT forge_name FROM repo_forge_apps WHERE repo_id IN (SELECT id FROM own)
		UNION
		SELECT btrim(forge_project_name) FROM projects p WHERE p.id = ?0 AND btrim(forge_project_name) <> ''
		AND NOT EXISTS (SELECT 1 FROM repos r WHERE r.project_id = p.id AND r.relative_path IN ('', '.')
		AND (r.forge_apps_scanned_at IS NOT NULL OR EXISTS (SELECT 1 FROM repo_forge_apps a WHERE a.repo_id = r.id AND a.subpath IN ('', '.'))))
		UNION
		SELECT l.app_name FROM project_hosted_apps l JOIN projects p ON p.id = l.project_id AND p.org_id = l.org_id
		WHERE l.project_id = ?0`, id).Scan(ctx, &names); err != nil {
		return err
	}
	held, err := AppsHeldByOtherLiveProjects(ctx, db, projects[0].OrgID, id, names)
	if err != nil {
		return err
	}
	var apps []string
	for _, n := range names {
		keep := false
		for _, h := range held {
			keep = keep || h == n
		}
		if !keep {
			apps = append(apps, n)
		}
	}
	r := AppDeletionRequest{ProjectID: id, OrgID: projects[0].OrgID,
		ProjectName: projects[0].Name, ActorUserID: actor, RequestKey: ProjectAppDeleteKey(id, at), Apps: apps}
	if purgeNow {
		return WantAppsPurgedNow(ctx, db, r)
	}
	return wantAppsDeleted(ctx, db, r)
}

// qualified prefixes each of a comma-separated column list with alias.
func qualified(alias, columns string) string {
	cols := strings.Split(columns, ",")
	for i, c := range cols {
		cols[i] = alias + "." + strings.TrimSpace(c)
	}
	return strings.Join(cols, ", ")
}
