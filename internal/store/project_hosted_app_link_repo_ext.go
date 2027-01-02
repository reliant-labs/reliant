package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/gitremote"
)

// The owning link of a hosted app to a project (project_hosted_apps; owner,
// 2026-12-14: "There should be no app with no project"). One row per app,
// keyed by the app's identity in its org (org, name). A row is valid only
// while its project is in the app's org; every read here joins on that.
//
// Every writer of a link takes LockOrgApp first, then (when it has a remote)
// LockOrgRemote, then (when it creates a project) LockUserProjectNames, in
// that order: LinkAppToProject and EnsureProjectForApp both do. Last, it
// locks the project it links to (lockAppLinkTarget). SetAppProject also
// locks the project the app leaves.

// How a link was made (project_hosted_apps.linked_by).
const (
	AppLinkedByCheckout = "checkout"
	AppLinkedByRemote   = "remote"
	AppLinkedByName     = "name"
	AppLinkedByCreated  = "created"
	// AppLinkedByPerson: a person chose the project (SetAppProject).
	AppLinkedByPerson = "person"
)

// What LinkAppToProject answered.
const (
	// AppLinkLinked: a valid link to a live project already stood.
	AppLinkLinked = "linked"
	// AppLinkAttached: a live project whose own repository holds the app's
	// code now owns it.
	AppLinkAttached = "attached"
	// AppLinkCreated: a project was made for the app.
	AppLinkCreated = "created"
	// AppLinkHeldByDeletedProject: the project that owns (or would own) the
	// app is in its delete window; nothing was written.
	AppLinkHeldByDeletedProject = "held_by_deleted_project"
)

// AppLinkedByExisting is LinkAppToProjectResult.LinkedBy for AppLinkLinked.
const AppLinkedByExisting = "existing"

// ownRepoLateral is a LEFT JOIN LATERAL, aliased o, on a project p's OWN
// repository: its root repo (relative path "" or "."), else its only repo;
// none when it has neither. A nested repository's apps are that
// repository's, not the project's (the web's ownAppsOf and the project
// handler's ownRepoID draw the same line).
const ownRepoLateral = `LEFT JOIN LATERAL (
	SELECT r.id, r.remote_url, r.relative_path FROM repos r WHERE r.project_id = p.id
	AND (r.relative_path IN ('', '.') OR (SELECT count(*) FROM repos x WHERE x.project_id = p.id) = 1)
	ORDER BY CASE WHEN r.relative_path IN ('', '.') THEN 0 ELSE 1 END LIMIT 1) o ON true`

// legacyRootNameCounts is the predicate under which a project p's legacy
// forge_project_name names its root forge.yaml: no root repo has been
// scanned or records an app at its root (projectAppRefs' rule).
const legacyRootNameCounts = `NOT EXISTS (SELECT 1 FROM repos r WHERE r.project_id = p.id AND r.relative_path IN ('', '.')
	AND (r.forge_apps_scanned_at IS NOT NULL OR EXISTS (SELECT 1 FROM repo_forge_apps a WHERE a.repo_id = r.id AND a.subpath IN ('', '.'))))`

// LockOrgApp takes the transaction-scoped advisory lock that serializes every
// writer of one app's link (org, app name), so two concurrent links of one
// app find or create one project, never two. Taken FIRST, before
// LockOrgRemote and LockUserProjectNames. ctx must carry a transaction.
func LockOrgApp(ctx context.Context, db orm.Context, orgID, appName string) error {
	if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "org-app-project:"+orgID+":"+appName); err != nil {
		return fmt.Errorf("failed to lock the org's app: %w", err)
	}
	return nil
}

// AppsOnlyDeletedProjectsHold is which of names a project of orgID in its
// delete window held, and no live project of the org holds. A deleted project
// holds an app as its delete cascade reads it (recordProjectAppIntent): by a
// valid owning link, by a forge.yaml in its OWN repository, or by its legacy
// root name. A forge.yaml in a nested repository does not count: a parent
// folder can name many apps, and deleting one person's folder must not hide
// them from the org.
func AppsOnlyDeletedProjectsHold(ctx context.Context, db orm.Context, orgID string, names []string) ([]string, error) {
	if len(names) == 0 || orgID == "" {
		return nil, nil
	}
	var deleted []string
	if err := db.Bun().NewRaw(`
		SELECT DISTINCT n FROM (
			SELECT l.app_name AS n FROM project_hosted_apps l
			  JOIN projects p ON p.id = l.project_id AND p.org_id = l.org_id
			 WHERE l.org_id = ?0 AND p.delete_after IS NOT NULL AND l.app_name = ANY(?1)
			UNION
			SELECT a.forge_name FROM projects p `+ownRepoLateral+`
			  JOIN repo_forge_apps a ON a.repo_id = o.id
			 WHERE p.org_id = ?0 AND p.delete_after IS NOT NULL AND a.forge_name = ANY(?1)
			UNION
			SELECT btrim(p.forge_project_name) FROM projects p
			 WHERE p.org_id = ?0 AND p.delete_after IS NOT NULL AND btrim(p.forge_project_name) = ANY(?1)
			   AND `+legacyRootNameCounts+`
		) x ORDER BY n`, orgID, pgdialect.Array(names)).Scan(ctx, &deleted); err != nil {
		return nil, fmt.Errorf("read the apps deleted projects hold: %w", err)
	}
	live, err := AppsHeldByOtherLiveProjects(ctx, db, orgID, "", deleted)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(deleted, func(name string) bool { return slices.Contains(live, name) }), nil
}

// ListProjectHostedAppLinks is the valid links of projectIDs (the project is
// in the link's org), by project then app name.
func ListProjectHostedAppLinks(ctx context.Context, db orm.Context, projectIDs []string) ([]core.ProjectHostedAppLink, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	var rows []struct {
		ProjectID      string  `bun:"project_id"`
		OrgID          string  `bun:"org_id"`
		AppName        string  `bun:"app_name"`
		HostedAppID    *string `bun:"hosted_app_id"`
		LinkedBy       string  `bun:"linked_by"`
		CreatedProject bool    `bun:"created_project"`
	}
	if err := db.Bun().NewRaw(`SELECT l.project_id, l.org_id, l.app_name, l.hosted_app_id, l.linked_by, l.created_project
FROM project_hosted_apps l JOIN projects p ON p.id = l.project_id AND p.org_id = l.org_id
WHERE l.project_id = ANY(?0) ORDER BY l.project_id, l.app_name`, pgdialect.Array(projectIDs)).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("list project hosted app links: %w", err)
	}
	out := make([]core.ProjectHostedAppLink, 0, len(rows))
	for _, r := range rows {
		l := core.ProjectHostedAppLink{ProjectID: r.ProjectID, OrgID: r.OrgID, AppName: r.AppName,
			LinkedBy: r.LinkedBy, CreatedProject: r.CreatedProject}
		if r.HostedAppID != nil {
			l.HostedAppID = *r.HostedAppID
		}
		out = append(out, l)
	}
	return out, nil
}

// ListProjectsWithNoFolderToMake is which of projectIDs no folder heal may
// create a directory for: a project with a repository that has a remote
// (its directory is a clone's to make, also when projects.remote_url is NULL
// because another project of the owner holds that URL, as a kept app's home
// has while the deleted project is still there), and a project made for a
// hosted app with no repository (a deploy from a local folder), whose path
// is a placeholder no machine holds.
func ListProjectsWithNoFolderToMake(ctx context.Context, db orm.Context, projectIDs []string) ([]string, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	var ids []string
	if err := db.Bun().NewRaw(`SELECT p.id FROM projects p WHERE p.id = ANY(?0)
AND (EXISTS (SELECT 1 FROM repos r WHERE r.project_id = p.id AND COALESCE(r.remote_url, '') <> '')
	OR (NOT EXISTS (SELECT 1 FROM repos r WHERE r.project_id = p.id)
		AND EXISTS (SELECT 1 FROM project_hosted_apps l WHERE l.project_id = p.id AND l.org_id = p.org_id AND l.created_project)))
ORDER BY p.id`, pgdialect.Array(projectIDs)).Scan(ctx, &ids); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list projects with no folder to make: %w", err)
	}
	return ids, nil
}

// What DeleteProjectCreatedForApp answered.
const (
	// AppProjectDeleted: the project made for the app was scheduled for
	// deletion now.
	AppProjectDeleted = "deleted"
	// AppProjectAlreadyDeleted: the linked project is already in its delete
	// window (or its purge took it while this ran).
	AppProjectAlreadyDeleted = "already_deleted"
	// AppProjectNoLink: the app has no valid link in the org (or its link is
	// another app's, by hosted app id).
	AppProjectNoLink = "no_link"
	// AppProjectKept: the linked project stays; Reason says why.
	AppProjectKept = "kept"
)

// Why DeleteProjectCreatedForApp kept a project (AppProjectKept).
const (
	// AppProjectKeptNotCreatedForApp: a person's project the app was
	// attached to, not one a deploy made.
	AppProjectKeptNotCreatedForApp = "not_created_for_app"
	// AppProjectKeptHasRepository: the project holds a repository other than
	// the one root repository a deploy from a git checkout made for it (more
	// than one, or one that does not record the app).
	AppProjectKeptHasRepository = "has_repository"
	// AppProjectKeptCheckedOut: a machine holds (or held, and may still hold
	// on disk) a checkout of the project: a project_daemons row in any
	// install state, queued clones included, or a project_daemon_detachments
	// row.
	AppProjectKeptCheckedOut = "checked_out"
	// AppProjectKeptHoldsOtherApps: another app's link names the project.
	AppProjectKeptHoldsOtherApps = "holds_other_apps"
	// AppProjectKeptHasChats: a chat belongs to the project, as its own
	// project or as a further one (chat_projects), archived chats included.
	AppProjectKeptHasChats = "has_chats"
	// AppProjectKeptHasContent: the project holds something else a person or
	// their agent made (appProjectColumns); KeptBy names the table.
	AppProjectKeptHasContent = "has_content"
)

// DeleteProjectCreatedForAppInput is one hosted app whose project, if a
// deploy made it for the app, control-plane wants gone with the app
// (POST /internal/projects/delete-created-for-app).
type DeleteProjectCreatedForAppInput struct {
	// OrgID and AppName are the app: its org and its name.
	OrgID, AppName string
	// HostedAppID is control-plane's id of the app, "" for any: a link
	// recording another id is another app's (a reused name).
	HostedAppID string
	// By is recorded as who scheduled the deletion (projects.deleted_by).
	By string
	// DeleteAfter is when the purge may run.
	DeleteAfter time.Time
}

// DeleteProjectCreatedForAppResult is what DeleteProjectCreatedForApp did.
type DeleteProjectCreatedForAppResult struct {
	// Outcome is AppProject*.
	Outcome string
	// ProjectID is the linked project; "" for no_link.
	ProjectID string
	// Reason is AppProjectKept*, for kept; "" otherwise.
	Reason string
	// KeptBy is the table whose row kept it, for has_chats and has_content;
	// "" otherwise. For the log.
	KeptBy string
	// PausedTriggerIDs are the triggers the deletion paused.
	PausedTriggerIDs []string
}

// DeleteProjectCreatedForApp schedules the deletion of the project a deploy
// made for the app in.AppName of in.OrgID, and of no other: the project its
// valid link names, only while no person has made or used it: the link has
// created_project; the project's repositories are none, or exactly the one
// createProjectForApp made for a deploy from a git checkout (a single repo
// whose repo_forge_apps records the app); no machine has a checkout of it
// (project_daemons or project_daemon_detachments); no other app's valid link
// names it; no chat, archived or not, belongs to it; and it holds nothing else
// a person or their agent made (appProjectColumns). Anything else is kept or
// no_link, and nothing is written.
//
// It schedules through ScheduleProjectDeletion, the project delete's own
// path, in one transaction under LockOrgApp, so a link of the app racing it
// waits for it (and then finds the project in its delete window). The hosted
// app cascade of that path (recordProjectAppDeletion) needs a person's
// credential and the caller has none, so it records nothing: the caller is
// deleting the app itself. Idempotent: a repeat answers already_deleted until
// the purge removes the project and its link, then no_link.
func DeleteProjectCreatedForApp(ctx context.Context, db orm.Context, in DeleteProjectCreatedForAppInput) (DeleteProjectCreatedForAppResult, error) {
	if in.OrgID == "" || in.AppName == "" || in.By == "" {
		return DeleteProjectCreatedForAppResult{}, errors.New("delete project created for app: org, app name and actor are required")
	}
	if in.DeleteAfter.IsZero() {
		in.DeleteAfter = time.Now()
	}
	var out DeleteProjectCreatedForAppResult
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		var err error
		out, err = deleteProjectCreatedForApp(ctx, db, in)
		return err
	})
	if err != nil {
		return DeleteProjectCreatedForAppResult{}, fmt.Errorf("delete project created for app: %w", err)
	}
	return out, nil
}

func deleteProjectCreatedForApp(ctx context.Context, db orm.Context, in DeleteProjectCreatedForAppInput) (DeleteProjectCreatedForAppResult, error) {
	if err := LockOrgApp(ctx, db, in.OrgID, in.AppName); err != nil {
		return DeleteProjectCreatedForAppResult{}, err
	}
	// No row lock yet: ScheduleProjectDeletion's org lock must come before
	// any. LockOrgApp keeps every writer of this link out meanwhile.
	var links []struct {
		ProjectID   string  `bun:"project_id"`
		HostedAppID *string `bun:"hosted_app_id"`
		OwnerUserID string  `bun:"user_id"`
	}
	if err := db.Bun().NewRaw(`SELECT l.project_id, l.hosted_app_id, p.user_id
FROM project_hosted_apps l JOIN projects p ON p.id = l.project_id AND p.org_id = l.org_id
WHERE l.org_id = ?0 AND l.app_name = ?1`, in.OrgID, in.AppName).Scan(ctx, &links); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return DeleteProjectCreatedForAppResult{}, fmt.Errorf("read the app's link: %w", err)
	}
	if len(links) == 0 || (in.HostedAppID != "" && links[0].HostedAppID != nil && *links[0].HostedAppID != in.HostedAppID) {
		return DeleteProjectCreatedForAppResult{Outcome: AppProjectNoLink}, nil
	}
	projectID := links[0].ProjectID
	org := in.OrgID
	decided := core.ProjectDecision{OwnerUserID: links[0].OwnerUserID, OrgID: &org}
	// Decide under the owner's org lock and the project row's lock, the
	// first locks ScheduleProjectDeletion takes (it takes them again,
	// re-entrantly): a repository, a checkout, a chat or another app's link
	// added to the project holds a key share on its row, so one committed before
	// this lock is seen below and one after it waits for the deletion.
	if err := lockProjectDecision(ctx, db, projectID, decided); err != nil {
		if errors.Is(err, core.ErrProjectNotFound) {
			return DeleteProjectCreatedForAppResult{Outcome: AppProjectAlreadyDeleted, ProjectID: projectID}, nil
		}
		return DeleteProjectCreatedForAppResult{}, err
	}
	// Take the row lock in its own statement. Under READ COMMITTED an
	// eligibility query started before waiting for a writer's FK key-share
	// lock would not see that writer's insert, even after it commits.
	var locked []struct {
		ID string `bun:"id"`
	}
	if err := db.Bun().NewRaw(`SELECT id FROM projects WHERE id = ?0 AND org_id = ?1 FOR UPDATE`, projectID, in.OrgID).Scan(ctx, &locked); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return DeleteProjectCreatedForAppResult{}, fmt.Errorf("lock the app's project: %w", err)
	}
	if len(locked) == 0 {
		return DeleteProjectCreatedForAppResult{}, ErrOrgChanged
	}
	var rows []struct {
		Deleted        bool `bun:"deleted"`
		CreatedProject bool `bun:"created_project"`
		HasRepository  bool `bun:"has_repository"`
		CheckedOut     bool `bun:"checked_out"`
		HoldsOtherApps bool `bun:"holds_other_apps"`
	}
	// has_repository: more than one repo, or a lone repo that does not
	// record the app (createProjectForApp's root repo always does).
	if err := db.Bun().NewRaw(`SELECT p.delete_after IS NOT NULL AS deleted,
	(SELECT l.created_project FROM project_hosted_apps l WHERE l.org_id = ?1 AND l.app_name = ?2) AS created_project,
	((SELECT count(*) FROM repos r WHERE r.project_id = p.id) > 1
		OR EXISTS (SELECT 1 FROM repos r WHERE r.project_id = p.id
			AND NOT EXISTS (SELECT 1 FROM repo_forge_apps a WHERE a.repo_id = r.id AND a.forge_name = ?2))) AS has_repository,
	(EXISTS (SELECT 1 FROM project_daemons d WHERE d.project_id = p.id)
		OR EXISTS (SELECT 1 FROM project_daemon_detachments x WHERE x.project_id = p.id)) AS checked_out,
	EXISTS (SELECT 1 FROM project_hosted_apps o WHERE o.project_id = p.id AND o.org_id = p.org_id
		AND NOT (o.org_id = ?1 AND o.app_name = ?2)) AS holds_other_apps
FROM projects p WHERE p.id = ?0 AND p.org_id = ?1`, projectID, in.OrgID, in.AppName).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return DeleteProjectCreatedForAppResult{}, fmt.Errorf("read the app's project eligibility: %w", err)
	}
	if len(rows) == 0 {
		return DeleteProjectCreatedForAppResult{}, ErrOrgChanged // Moved out of the org since the read.
	}
	r := rows[0]
	switch {
	case r.Deleted:
		return DeleteProjectCreatedForAppResult{Outcome: AppProjectAlreadyDeleted, ProjectID: projectID}, nil
	case !r.CreatedProject:
		return DeleteProjectCreatedForAppResult{Outcome: AppProjectKept, ProjectID: projectID, Reason: AppProjectKeptNotCreatedForApp}, nil
	case r.HasRepository:
		return DeleteProjectCreatedForAppResult{Outcome: AppProjectKept, ProjectID: projectID, Reason: AppProjectKeptHasRepository}, nil
	case r.CheckedOut:
		return DeleteProjectCreatedForAppResult{Outcome: AppProjectKept, ProjectID: projectID, Reason: AppProjectKeptCheckedOut}, nil
	case r.HoldsOtherApps:
		return DeleteProjectCreatedForAppResult{Outcome: AppProjectKept, ProjectID: projectID, Reason: AppProjectKeptHoldsOtherApps}, nil
	}
	if reason, table, err := appProjectContent(ctx, db, projectID); err != nil {
		return DeleteProjectCreatedForAppResult{}, err
	} else if reason != "" {
		return DeleteProjectCreatedForAppResult{Outcome: AppProjectKept, ProjectID: projectID, Reason: reason, KeptBy: table}, nil
	}
	deletion, err := ScheduleProjectDeletion(ctx, db, projectID, in.By, in.DeleteAfter, decided)
	if err != nil {
		return DeleteProjectCreatedForAppResult{}, err
	}
	return DeleteProjectCreatedForAppResult{Outcome: AppProjectDeleted, ProjectID: projectID, PausedTriggerIDs: deletion.PausedTriggerIDs}, nil
}

// LinkAppToProjectInput is one hosted app control-plane wants an owning
// project for (POST /internal/projects/link-app).
type LinkAppToProjectInput struct {
	// OrgID, AppID and AppName are the app: its org, control-plane's id and
	// its name (forge.yaml `name`).
	OrgID, AppID, AppName string
	// OwnerUserID owns a project this creates; the caller checked they are
	// a member of OrgID.
	OwnerUserID string
	// Remote is the canonical "host/owner/repo" the app was deployed from,
	// "" for none (a local folder, an old forge); Subpath its forge.yaml's
	// directory in that repository.
	Remote, Subpath string
	// ProjectHint is the RELIANT_PROJECT_ID a deploy reported. UNTRUSTED: it
	// attaches only when the hinted project's own repository corroborates it.
	ProjectHint string
	// DryRun decides and writes nothing.
	DryRun bool
}

// LinkAppToProjectResult is what LinkAppToProject decided.
type LinkAppToProjectResult struct {
	// Outcome is AppLink*.
	Outcome string
	// ProjectID owns the app; "" when held, or when a dry run would create.
	ProjectID string
	// LinkedBy is AppLinkedByExisting for linked, AppLinkedBy* for attached
	// and created, "" when held.
	LinkedBy string
	DryRun   bool
}

// errLinkDryRun rolls a dry run's transaction back once it has decided.
var errLinkDryRun = errors.New("link app to project: dry run")

// LinkAppToProject gives the app in.AppName of in.OrgID its owning project,
// in one transaction (control-plane#5047 §3.2):
//
//  1. A valid link (its project in the org; its hosted_app_id the app's, or
//     NULL, which adopts it) answers linked, or held_by_deleted_project
//     when the project is in its delete window. Any other link is stale
//     (a reused name, a project moved out of the org) and is deleted.
//  2. Otherwise a project of in.OwnerUserID's in the org whose OWN
//     repository holds the app's code: the hinted one when its own repo is a
//     checkout of in.Remote or its forge.yaml names the app (checkout); one
//     whose own repo is a checkout of in.Remote (remote); one whose own
//     repo's forge.yaml names the app (name). Among several, the oldest. A
//     live one is attached; with none live, one in its delete window answers
//     held_by_deleted_project and nothing is written. Another person's
//     project is never a candidate.
//  3. Otherwise a project owned by in.OwnerUserID is created for the app,
//     with no checkout, and a root repo of in.Remote when there is one.
//
// Idempotent per app, and serialized per app by LockOrgApp. It never reads
// or writes outside in.OrgID; membership is the caller's check. Never call
// it inside a transaction: a dry run rolls its own back.
func LinkAppToProject(ctx context.Context, db orm.Context, in LinkAppToProjectInput) (LinkAppToProjectResult, error) {
	remote := ""
	if in.Remote != "" {
		if remote = gitremote.Canonical(in.Remote); remote == "" {
			return LinkAppToProjectResult{}, errors.New("link app to project: the remote is not a repository")
		}
	}
	if in.OrgID == "" || in.AppID == "" || in.AppName == "" || in.OwnerUserID == "" {
		return LinkAppToProjectResult{}, errors.New("link app to project: org, app id, app name and owner are required")
	}
	in.Remote = remote
	in.Subpath = gitremote.NormalizeSubpath(in.Subpath)
	var out LinkAppToProjectResult
	err := db.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(ensureProjectAttempts).
		WithRetryOn(orm.RetryOnSQLState("23505")).WithRetryOn(projectLeftOrg), func(ctx context.Context) error {
		var err error
		if out, err = linkAppToProject(ctx, db, in); err != nil {
			return err
		}
		if in.DryRun {
			return errLinkDryRun
		}
		return nil
	})
	if errors.Is(err, errLinkDryRun) {
		err = nil
	}
	if err != nil {
		return LinkAppToProjectResult{}, fmt.Errorf("link app to project: %w", err)
	}
	out.DryRun = in.DryRun
	if in.DryRun && out.Outcome == AppLinkCreated {
		out.ProjectID = "" // The project it made was rolled back.
	}
	return out, nil
}

func linkAppToProject(ctx context.Context, db orm.Context, in LinkAppToProjectInput) (LinkAppToProjectResult, error) {
	if err := LockOrgApp(ctx, db, in.OrgID, in.AppName); err != nil {
		return LinkAppToProjectResult{}, err
	}
	var links []struct {
		ProjectID   string  `bun:"project_id"`
		HostedAppID *string `bun:"hosted_app_id"`
		InOrg       bool    `bun:"in_org"`
		Deleted     bool    `bun:"deleted"`
	}
	if err := db.Bun().NewRaw(`SELECT l.project_id, l.hosted_app_id,
	COALESCE(p.org_id, '') = l.org_id AS in_org, p.delete_after IS NOT NULL AS deleted
FROM project_hosted_apps l JOIN projects p ON p.id = l.project_id
WHERE l.org_id = ?0 AND l.app_name = ?1 FOR UPDATE OF l`, in.OrgID, in.AppName).Scan(ctx, &links); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return LinkAppToProjectResult{}, fmt.Errorf("read the app's link: %w", err)
	}
	if len(links) == 1 {
		l := links[0]
		if l.InOrg && (l.HostedAppID == nil || *l.HostedAppID == in.AppID) {
			if _, err := db.Bun().NewRaw(`UPDATE project_hosted_apps SET hosted_app_id = ?2,
updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
WHERE org_id = ?0 AND app_name = ?1`, in.OrgID, in.AppName, in.AppID).Exec(ctx); err != nil {
				return LinkAppToProjectResult{}, fmt.Errorf("reaffirm the app's link and adopt its id: %w", err)
			}
			if l.Deleted {
				return LinkAppToProjectResult{Outcome: AppLinkHeldByDeletedProject}, nil
			}
			return LinkAppToProjectResult{Outcome: AppLinkLinked, ProjectID: l.ProjectID, LinkedBy: AppLinkedByExisting}, nil
		}
		if _, err := db.Bun().NewRaw(`DELETE FROM project_hosted_apps WHERE org_id = ?0 AND app_name = ?1`,
			in.OrgID, in.AppName).Exec(ctx); err != nil {
			return LinkAppToProjectResult{}, fmt.Errorf("drop the app's stale link: %w", err)
		}
	}

	if in.Remote != "" {
		if err := LockOrgRemote(ctx, db, in.OrgID, in.Remote); err != nil {
			return LinkAppToProjectResult{}, err
		}
	}
	candidates, err := listOwnRepoCandidates(ctx, db, in.OrgID, in.AppName)
	if err != nil {
		return LinkAppToProjectResult{}, err
	}
	if c, by, held := chooseAppProject(candidates, in); c != nil {
		if !c.NamesApp && c.RepoID != "" {
			if err := InsertRepoForgeAppIfAbsent(ctx, db, c.RepoID, in.Subpath, in.AppName); err != nil {
				return LinkAppToProjectResult{}, err
			}
		}
		if err := insertAppLink(ctx, db, in.OrgID, in.AppName, &in.AppID, c.ProjectID, by, false); err != nil {
			return LinkAppToProjectResult{}, err
		}
		if err := carryHiddenAppToProject(ctx, db, in.OrgID, in.AppName, c.ProjectID, false); err != nil {
			return LinkAppToProjectResult{}, err
		}
		return LinkAppToProjectResult{Outcome: AppLinkAttached, ProjectID: c.ProjectID, LinkedBy: by}, nil
	} else if held {
		return LinkAppToProjectResult{Outcome: AppLinkHeldByDeletedProject}, nil
	}

	projectID, err := createProjectForApp(ctx, db, in.OrgID, in.OwnerUserID, in.AppName, in.Remote, in.Subpath)
	if err != nil {
		return LinkAppToProjectResult{}, err
	}
	if err := insertAppLink(ctx, db, in.OrgID, in.AppName, &in.AppID, projectID, AppLinkedByCreated, true); err != nil {
		return LinkAppToProjectResult{}, err
	}
	if err := carryHiddenAppToProject(ctx, db, in.OrgID, in.AppName, projectID, true); err != nil {
		return LinkAppToProjectResult{}, err
	}
	return LinkAppToProjectResult{Outcome: AppLinkCreated, ProjectID: projectID, LinkedBy: AppLinkedByCreated}, nil
}

// OrgAppProject is the project that holds the app now: the one its valid
// link names, a project scheduled for deletion included; "" for none.
func OrgAppProject(ctx context.Context, db orm.Context, orgID, appName string) (string, error) {
	var ids []string
	if err := db.Bun().NewRaw(`SELECT l.project_id
FROM project_hosted_apps l JOIN projects p ON p.id = l.project_id AND p.org_id = l.org_id
WHERE l.org_id = ?0 AND l.app_name = ?1`, orgID, appName).Scan(ctx, &ids); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read the project that holds the app: %w", err)
	}
	if len(ids) == 0 {
		return "", nil
	}
	return ids[0], nil
}

// RehomeKeptApps moves each app the deleted project keeps to a project of the
// person who deleted it (keptAppHomeOwner): their oldest live, unshared
// project in the org that holds the app's code, else a new private one made
// for it, which has no checkout. Only apps known to stay move
// (keptAppStaysSQL). It writes the link alone, plus the new project: no app
// is deleted and nobody's access changes. Nothing to do (the project is live
// or gone, a system deleted it, it keeps no app) is no error, and it is
// idempotent. Never call it inside a transaction.
func RehomeKeptApps(ctx context.Context, db orm.Context, projectID string) error {
	err := db.RunTx(ctx, keptAppsTx(), func(ctx context.Context) error {
		return rehomeKeptApps(ctx, db, projectID)
	})
	if err != nil {
		return fmt.Errorf("move the deleted project's kept apps: %w", err)
	}
	return nil
}

// ReturnKeptApps moves back into the restored project every app moved out of
// it that nobody has moved since, linked as it was, and schedules the deletion
// of a home the move made that now holds nothing (by
// DeleteProjectCreatedForApp's rules), without that deletion taking any app.
// A project still deleted has nothing returned. Idempotent. Never call it
// inside a transaction.
func ReturnKeptApps(ctx context.Context, db orm.Context, projectID string) (KeptAppsReturned, error) {
	var out KeptAppsReturned
	err := db.RunTx(ctx, keptAppsTx(), func(ctx context.Context) error {
		var err error
		out, err = returnKeptApps(ctx, db, projectID)
		return err
	})
	if err != nil {
		return KeptAppsReturned{}, fmt.Errorf("bring the restored project's apps back: %w", err)
	}
	return out, nil
}

// ListKeptAppHomes is where the apps moved out of the deleted project are
// now, by app.
func ListKeptAppHomes(ctx context.Context, db orm.Context, projectID string) ([]KeptAppHome, error) {
	return listKeptAppHomes(ctx, db, projectID)
}

// SetAppProjectInput is a person's choice of the project that holds an app.
// The caller decided who may on the two projects it names.
type SetAppProjectInput struct {
	OrgID, AppName string
	// ProjectID is the project to hold it; ExpectedProjectID the one that
	// holds it now, "" for none.
	ProjectID, ExpectedProjectID string
}

// SetAppProject makes in.ProjectID the project that holds the app
// in.AppName of in.OrgID, in one transaction, and only while
// in.ExpectedProjectID still does (core.ErrAppProjectChanged otherwise).
// Both projects must be in the org and not scheduled for deletion. It writes
// the link alone: no repository, no forge.yaml record, no project.
func SetAppProject(ctx context.Context, db orm.Context, in SetAppProjectInput) error {
	if in.OrgID == "" || in.AppName == "" || in.ProjectID == "" {
		return errors.New("set app project: org, app name and project are required")
	}
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		return setAppProject(ctx, db, in)
	})
	switch {
	case errors.Is(err, errAppLinkProjectLeftOrg):
		return ErrOrgChanged
	// A refusal is a sentence for the person: it is returned as it is.
	case err == nil, svcerr.IsClassified(err):
		return err
	}
	return fmt.Errorf("set app project: %w", err)
}

func setAppProject(ctx context.Context, db orm.Context, in SetAppProjectInput) error {
	if err := LockOrgApp(ctx, db, in.OrgID, in.AppName); err != nil {
		return err
	}
	// Both projects, in id order and before the link's row, as a merge locks
	// two projects before it rewrites their links. The one the app leaves is
	// locked too: a deletion of it reads its apps, and must not read this one
	// while it is leaving.
	ids := []string{in.ProjectID}
	if in.ExpectedProjectID != "" && in.ExpectedProjectID != in.ProjectID {
		ids = append(ids, in.ExpectedProjectID)
		slices.Sort(ids)
	}
	for _, id := range ids {
		org, scheduled, found, err := LockProjectOrgForShare(ctx, db, id)
		if err != nil {
			return err
		}
		inOrg := found && org != nil && *org == in.OrgID
		switch {
		case !inOrg && id == in.ProjectID:
			return errAppLinkProjectLeftOrg
		case !inOrg:
			return core.ErrAppProjectChanged
		case scheduled && id == in.ProjectID:
			return core.ErrProjectScheduledForDeletion
		case scheduled:
			return core.ErrAppProjectDeleted
		}
	}
	// A link to a project outside the org is stale: no project holds the app.
	var holders []string
	if err := db.Bun().NewRaw(`SELECT l.project_id FROM project_hosted_apps l
JOIN projects p ON p.id = l.project_id AND p.org_id = l.org_id
WHERE l.org_id = ?0 AND l.app_name = ?1 FOR UPDATE OF l`, in.OrgID, in.AppName).Scan(ctx, &holders); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read the app's link: %w", err)
	}
	holder := ""
	if len(holders) == 1 {
		holder = holders[0]
	}
	if holder != in.ExpectedProjectID {
		return core.ErrAppProjectChanged
	}
	if holder == in.ProjectID {
		return nil
	}
	// No app id, as the v1 route writes: the person chose by name, and the
	// org's app list carries none. An id kept from the old link could be a
	// deleted app's whose name was reused, and the next LinkAppToProject
	// would then drop the person's choice; a link with none adopts it.
	return insertAppLink(ctx, db, in.OrgID, in.AppName, nil, in.ProjectID, AppLinkedByPerson, false)
}

// ownRepoCandidate is one project of an org, with what its own repository
// says about one app.
type ownRepoCandidate struct {
	ProjectID string `bun:"project_id"`
	UserID    string `bun:"user_id"`
	Deleted   bool   `bun:"deleted"`
	// Shared: others can see the project (the org, or people its owner named).
	// Special: it is not a place for
	// work (the regular chats, an engine app's own project).
	Shared  bool `bun:"shared"`
	Special bool `bun:"special"`
	// RepoID is its own repository; "" when it has none.
	RepoID string `bun:"repo_id"`
	// Remote is its own repository's remote (the project's, for a root repo
	// with none or a project with no repo), as stored.
	Remote string `bun:"remote"`
	// NamesApp: its own repository's forge.yaml (or the legacy root name)
	// names the app.
	NamesApp bool `bun:"names_app"`
}

// listOwnRepoCandidates is every project of orgID (live or in its delete
// window; any owner, any visibility), oldest first, with its own repository
// and whether that names appName.
func listOwnRepoCandidates(ctx context.Context, db orm.Context, orgID, appName string) ([]ownRepoCandidate, error) {
	var rows []ownRepoCandidate
	if err := db.Bun().NewRaw(`SELECT p.id AS project_id, p.user_id, p.delete_after IS NOT NULL AS deleted,
	(COALESCE(p.visibility, '') <> '' OR EXISTS (SELECT 1 FROM project_members m WHERE m.project_id = p.id)) AS shared,
	COALESCE(p.system_general_chat, FALSE) OR p.kind IS NOT NULL AS special,
	COALESCE(o.id, '') AS repo_id,
	COALESCE(o.remote_url, CASE WHEN o.id IS NULL OR o.relative_path IN ('', '.') THEN p.remote_url END, '') AS remote,
	(EXISTS (SELECT 1 FROM repo_forge_apps a WHERE a.repo_id = o.id AND a.forge_name = ?1)
	 OR (btrim(COALESCE(p.forge_project_name, '')) = ?1 AND `+legacyRootNameCounts+`)) AS names_app
FROM projects p `+ownRepoLateral+`
WHERE p.org_id = ?0
ORDER BY p.created_at, p.id`, orgID, appName).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("list the org's projects for an app: %w", err)
	}
	return rows, nil
}

// chooseAppProject is the live project of in.OwnerUserID's to attach the app
// to, and how; or, with none, whether one of theirs in its delete window
// would have been (held). Never another person's project: deleting it would
// take the app along. Candidates are oldest first.
func chooseAppProject(candidates []ownRepoCandidate, in LinkAppToProjectInput) (chosen *ownRepoCandidate, by string, held bool) {
	remoteMatches := func(c *ownRepoCandidate) bool {
		return in.Remote != "" && c.Remote != "" && strings.EqualFold(gitremote.Canonical(c.Remote), in.Remote)
	}
	rules := []struct {
		by    string
		match func(c *ownRepoCandidate) bool
	}{
		{AppLinkedByCheckout, func(c *ownRepoCandidate) bool {
			return in.ProjectHint != "" && c.ProjectID == in.ProjectHint && (remoteMatches(c) || c.NamesApp)
		}},
		{AppLinkedByRemote, remoteMatches},
		{AppLinkedByName, func(c *ownRepoCandidate) bool { return c.NamesApp }},
	}
	for _, rule := range rules {
		for i := range candidates {
			c := &candidates[i]
			if c.UserID != in.OwnerUserID || !rule.match(c) {
				continue
			}
			if !c.Deleted {
				return c, rule.by, false
			}
			held = true
		}
	}
	return nil, "", held
}

// insertAppLink writes the app's link to projectID. LinkAppToProject has
// deleted any other under LockOrgApp; a link written meanwhile by a writer
// that skipped the lock is replaced. A link it writes came from nowhere: a
// restore no longer moves the app (rehomeKeptApps records the origin after).
func insertAppLink(ctx context.Context, db orm.Context, orgID, appName string, appID *string, projectID, by string, created bool) error {
	if err := lockAppLinkTarget(ctx, db, orgID, projectID); err != nil {
		return err
	}
	if _, err := db.Bun().NewRaw(`INSERT INTO project_hosted_apps (org_id, app_name, hosted_app_id, project_id, linked_by, created_project)
VALUES (?0, ?1, ?2, ?3, ?4, ?5)
ON CONFLICT (org_id, app_name) DO UPDATE SET hosted_app_id = EXCLUDED.hosted_app_id, project_id = EXCLUDED.project_id,
	linked_by = EXCLUDED.linked_by, created_project = EXCLUDED.created_project,
	kept_from_project_id = NULL, kept_from_linked_by = NULL, kept_from_created_project = NULL,
	updated_at = GREATEST(clock_timestamp(), project_hosted_apps.updated_at + interval '1 microsecond')`,
		orgID, appName, appID, projectID, by, created).Exec(ctx); err != nil {
		return fmt.Errorf("link the app to its project: %w", err)
	}
	return nil
}

// reaffirmAppLink invalidates cleanup snapshots without changing ownership or
// hiding the project again. The caller holds LockOrgApp. Advance even when the
// transaction started before the snapshot, or the stored timestamp is ahead.
func reaffirmAppLink(ctx context.Context, db orm.Context, orgID, appName string) error {
	if _, err := db.Bun().NewRaw(`UPDATE project_hosted_apps
SET updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
WHERE org_id = ?0 AND app_name = ?1`, orgID, appName).Exec(ctx); err != nil {
		return fmt.Errorf("reaffirm the app's link: %w", err)
	}
	return nil
}

// insertAppLinkIfAbsent writes the app's link (with no app id: the v1 route
// has none) unless one stands, and reports whether it wrote it.
func insertAppLinkIfAbsent(ctx context.Context, db orm.Context, orgID, appName, projectID, by string, created bool) (bool, error) {
	if err := lockAppLinkTarget(ctx, db, orgID, projectID); err != nil {
		return false, err
	}
	res, err := db.Bun().NewRaw(`INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by, created_project)
VALUES (?0, ?1, ?2, ?3, ?4) ON CONFLICT (org_id, app_name) DO NOTHING`,
		orgID, appName, projectID, by, created).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("link the app to its project: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("link the app to its project: %w", err)
	}
	return n > 0, nil
}

// errAppLinkProjectLeftOrg: the project chosen for an app left the app's org
// before its link was written. The link's transaction runs again, and picks
// among the projects then in the org.
var errAppLinkProjectLeftOrg = errors.New("the project is no longer in the app's organization")

func projectLeftOrg(err error) bool { return errors.Is(err, errAppLinkProjectLeftOrg) }

// lockAppLinkTarget is what every writer of a link to projectID does first:
// it locks the project FOR SHARE and checks it is still in orgID. An org move
// holds that row FOR NO KEY UPDATE while it checks the project owns no app,
// so either the move sees this link or this sees the moved project. ctx must
// carry the link's transaction.
func lockAppLinkTarget(ctx context.Context, db orm.Context, orgID, projectID string) error {
	org, _, found, err := LockProjectOrgForShare(ctx, db, projectID)
	if err != nil {
		return err
	}
	if !found || org == nil || *org != orgID {
		return errAppLinkProjectLeftOrg
	}
	return nil
}

// projectOwnRepoID is the project's own repository (ownRepoLateral); "" when
// it has none.
func projectOwnRepoID(ctx context.Context, db orm.Context, projectID string) (string, error) {
	var ids []string
	if err := db.Bun().NewRaw(`SELECT COALESCE(o.id, '') FROM projects p `+ownRepoLateral+` WHERE p.id = ?0`,
		projectID).Scan(ctx, &ids); err != nil {
		return "", fmt.Errorf("read the project's own repository: %w", err)
	}
	if len(ids) == 0 {
		return "", nil
	}
	return ids[0], nil
}

// createProjectForApp creates a project owned by userID in orgID for the app,
// with no checkout (no project_daemons row) at the placeholder path a cloud
// clone would use, and its main worktree. With a remote (canonical) it is a
// git project with a root repo of that remote recording the app at subpath;
// without one it has no repo. ctx must carry the caller's transaction, which
// already holds LockOrgApp (and LockOrgRemote, with a remote).
func createProjectForApp(ctx context.Context, db orm.Context, orgID, userID, appName, remote, subpath string) (string, error) {
	// Ensures of different apps or remotes hold different locks; this one
	// serializes their name choice, so they never pick the same free name
	// or path. A create outside any ensure (CreateProject) can still take a
	// name first: its unique violation (23505) is retried, and the re-run
	// picks the next free name.
	if err := LockUserProjectNames(ctx, db, userID); err != nil {
		return "", err
	}
	name, path, err := freeProjectName(ctx, db, userID, orgID, appName)
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	project := &core.Project{
		ID: uuid.New().String(), Name: name, Path: path, UserID: userID, OrgID: &orgID,
		IsGitRepo: remote != "", CreatedAt: now, UpdatedAt: now, LastActive: now,
	}
	cloneURL := ""
	if remote != "" {
		cloneURL = "https://" + remote
		// projects_user_remote_url_uniq is (user_id, remote_url) across
		// orgs: a user whose project in another org has this URL gets this
		// one with the remote on its root repo alone, which the app link
		// reads.
		taken, err := UserHasProjectRemoteURL(ctx, db, userID, cloneURL)
		if err != nil {
			return "", err
		}
		if !taken {
			project.RemoteURL = &cloneURL
		}
	}
	if err := InsertProject(ctx, db, project); err != nil {
		return "", err
	}
	if _, err := EnsureMainWorktree(ctx, db, project.ID, now); err != nil {
		return "", err
	}
	if remote == "" {
		return project.ID, nil
	}
	repoID, err := insertRootRepo(ctx, db, project.ID, name, cloneURL)
	if err != nil {
		return "", err
	}
	return project.ID, InsertRepoForgeAppIfAbsent(ctx, db, repoID, subpath, appName)
}

// sidebarProjectsKey is the user setting that holds a person's sidebar
// choices about projects per org (the web's lib/sidebarProjectPrefs): a JSON
// object keyed by org id, each entry's "hidden" list naming project ids, and
// an app with no project as "app:<name>".
const sidebarProjectsKey = "sidebar.projects"

// carryHiddenAppToProject keeps an app hidden once it becomes a project
// (owner, 2026-12-15). A person who hid the app-only row "app:<name>" in
// orgID's sidebar entry would otherwise see the project made for it appear
// as a new, unhidden row. Every person whose entry hides the app gets
// projectID added to the same hidden list; "app:<name>" is kept, so a stale
// tab's write of the old list still hides the app's row, and so does an
// older build.
//
// Only a project made for an app inherits it (created, or one an earlier
// app's link made: project_hosted_apps.created_project): an app attached to
// a person's own project never hides that project, which they see and use.
//
// Additive and idempotent: an entry already hiding projectID, and a value
// that is not a JSON object, are left byte for byte; every other key of the
// setting and of the entry is kept. ctx must carry the caller's transaction,
// which holds LockOrgApp.
func carryHiddenAppToProject(ctx context.Context, db orm.Context, orgID, appName, projectID string, created bool) error {
	if !created {
		var made []bool
		if err := db.Bun().NewRaw(`SELECT TRUE FROM project_hosted_apps WHERE project_id = ?0 AND created_project LIMIT 1`,
			projectID).Scan(ctx, &made); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read whether the project was made for an app: %w", err)
		}
		if len(made) == 0 {
			return nil
		}
	}
	appKey := "app:" + appName
	var rows []struct {
		ID    string `bun:"id"`
		Value string `bun:"value"`
	}
	// strpos only narrows the rows; the parse below decides.
	if err := db.Bun().NewRaw(`SELECT id, value FROM settings
WHERE key = ?0 AND project_id IS NULL AND strpos(value, ?1) > 0 ORDER BY id FOR UPDATE`,
		sidebarProjectsKey, appKey).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read who hid the app: %w", err)
	}
	for _, r := range rows {
		next, changed := hideProjectWithApp(r.Value, orgID, appKey, projectID)
		if !changed {
			continue
		}
		if _, err := db.Bun().NewRaw(`UPDATE settings SET value = ?1, updated_at = ?2 WHERE id = ?0`,
			r.ID, next, time.Now().UTC()).Exec(ctx); err != nil {
			return fmt.Errorf("keep the app's project hidden: %w", err)
		}
	}
	return nil
}

// hideProjectWithApp is value with projectID appended to orgID's hidden list
// when that list holds appKey and not projectID; changed is false (and value
// returned as is) otherwise, or when value is not the setting's shape.
func hideProjectWithApp(value, orgID, appKey, projectID string) (string, bool) {
	var orgs map[string]json.RawMessage
	if err := json.Unmarshal([]byte(value), &orgs); err != nil || orgs == nil {
		return value, false
	}
	var entry map[string]json.RawMessage
	if err := json.Unmarshal(orgs[orgID], &entry); err != nil || entry == nil {
		return value, false
	}
	var hidden []any
	if err := json.Unmarshal(entry["hidden"], &hidden); err != nil {
		return value, false
	}
	hidesApp := false
	for _, h := range hidden {
		switch h {
		case projectID:
			return value, false
		case appKey:
			hidesApp = true
		}
	}
	if !hidesApp {
		return value, false
	}
	list, err := json.Marshal(append(hidden, projectID))
	if err != nil {
		return value, false
	}
	entry["hidden"] = list
	if orgs[orgID], err = json.Marshal(entry); err != nil {
		return value, false
	}
	out, err := json.Marshal(orgs)
	if err != nil {
		return value, false
	}
	return string(out), true
}
