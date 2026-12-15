package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/orm"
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
// that order: LinkAppToProject and EnsureProjectForApp both do.

// How a link was made (project_hosted_apps.linked_by).
const (
	AppLinkedByCheckout = "checkout"
	AppLinkedByRemote   = "remote"
	AppLinkedByName     = "name"
	AppLinkedByCreated  = "created"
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

// ListProjectsCreatedForApps is which of projectIDs were made for a hosted
// app (a valid link with created_project) and have no repository: a project
// a deploy from a local folder made, whose placeholder path no machine holds
// and no folder heal may create.
func ListProjectsCreatedForApps(ctx context.Context, db orm.Context, projectIDs []string) ([]string, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	var ids []string
	if err := db.Bun().NewRaw(`SELECT DISTINCT l.project_id FROM project_hosted_apps l
JOIN projects p ON p.id = l.project_id AND p.org_id = l.org_id
WHERE l.project_id = ANY(?0) AND l.created_project
AND NOT EXISTS (SELECT 1 FROM repos r WHERE r.project_id = l.project_id)
ORDER BY l.project_id`, pgdialect.Array(projectIDs)).Scan(ctx, &ids); err != nil {
		return nil, fmt.Errorf("list projects created for apps: %w", err)
	}
	return ids, nil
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
//  2. Otherwise a project of the org whose OWN repository holds the app's
//     code: the hinted one when its own repo is a checkout of in.Remote or
//     its forge.yaml names the app (checkout); one whose own repo is a
//     checkout of in.Remote (remote); one whose own repo's forge.yaml names
//     the app (name). Among several, the owner's own project, then the
//     oldest. A live one is attached; with none live, one in its delete
//     window answers held_by_deleted_project and nothing is written.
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
		WithRetryOn(orm.RetryOnSQLState("23505")), func(ctx context.Context) error {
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
			if l.HostedAppID == nil {
				if _, err := db.Bun().NewRaw(`UPDATE project_hosted_apps SET hosted_app_id = ?2, updated_at = NOW()
WHERE org_id = ?0 AND app_name = ?1`, in.OrgID, in.AppName, in.AppID).Exec(ctx); err != nil {
					return LinkAppToProjectResult{}, fmt.Errorf("adopt the app's id: %w", err)
				}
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

// ownRepoCandidate is one project of an org, with what its own repository
// says about one app.
type ownRepoCandidate struct {
	ProjectID string `bun:"project_id"`
	UserID    string `bun:"user_id"`
	Deleted   bool   `bun:"deleted"`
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

// chooseAppProject is the live project to attach the app to, and how; or,
// with none, whether a project in its delete window would have been one
// (held). Candidates are oldest first.
func chooseAppProject(candidates []ownRepoCandidate, in LinkAppToProjectInput) (chosen *ownRepoCandidate, by string, held bool) {
	remoteMatches := func(c *ownRepoCandidate) bool {
		return in.Remote != "" && c.Remote != "" && strings.EqualFold(gitremote.Canonical(c.Remote), in.Remote)
	}
	// The owner's own projects first, then the rest; each oldest first.
	ordered := make([]*ownRepoCandidate, 0, len(candidates))
	for i := range candidates {
		if candidates[i].UserID == in.OwnerUserID {
			ordered = append(ordered, &candidates[i])
		}
	}
	for i := range candidates {
		if candidates[i].UserID != in.OwnerUserID {
			ordered = append(ordered, &candidates[i])
		}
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
		for _, c := range ordered {
			if !rule.match(c) {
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
// that skipped the lock is replaced.
func insertAppLink(ctx context.Context, db orm.Context, orgID, appName string, appID *string, projectID, by string, created bool) error {
	if _, err := db.Bun().NewRaw(`INSERT INTO project_hosted_apps (org_id, app_name, hosted_app_id, project_id, linked_by, created_project)
VALUES (?0, ?1, ?2, ?3, ?4, ?5)
ON CONFLICT (org_id, app_name) DO UPDATE SET hosted_app_id = EXCLUDED.hosted_app_id, project_id = EXCLUDED.project_id,
	linked_by = EXCLUDED.linked_by, created_project = EXCLUDED.created_project, updated_at = NOW()`,
		orgID, appName, appID, projectID, by, created).Exec(ctx); err != nil {
		return fmt.Errorf("link the app to its project: %w", err)
	}
	return nil
}

// insertAppLinkIfAbsent writes the app's link (with no app id: the v1 route
// has none) unless one stands.
func insertAppLinkIfAbsent(ctx context.Context, db orm.Context, orgID, appName, projectID, by string, created bool) error {
	if _, err := db.Bun().NewRaw(`INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by, created_project)
VALUES (?0, ?1, ?2, ?3, ?4) ON CONFLICT (org_id, app_name) DO NOTHING`,
		orgID, appName, projectID, by, created).Exec(ctx); err != nil {
		return fmt.Errorf("link the app to its project: %w", err)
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
