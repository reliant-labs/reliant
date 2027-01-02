package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/gitremote"
)

// A kept app gets a home: when a project is deleted and one of its apps stays
// (the person may not delete it, or another project names it), the app moves
// at once to another project of that person's that holds its code, otherwise
// to a new private one; restoring the deleted project brings it back.
// RehomeKeptApps and ReturnKeptApps (project_hosted_app_link_repo_ext.go,
// with the other link writers) are the two moves. Each is one transaction and idempotent: a caller that fails
// or crashes between the delete (or restore) and its move is healed by the
// next ProjectsWithKeptAppsToMove (or ToReturn) pass.
//
// Neither move writes linked_by = 'person' of its own: that value means
// somebody chose the project. Neither deletes an app.
//
// Locks. The move: LockOrgApp for each app (by name), LockOrgRemote for each
// remote, LockUserProjectNames, then the project rows FOR SHARE in id order,
// the order every writer of a link keeps. It reads project_app_deletions
// without locking them: a delete takes those rows after the project row, and
// whatever changes what a row wants holds the project row, which this holds.
// The return: LockOrgApp, then the org lock of a home it may remove
// (lockProjectDecision), then the project rows in id order.

// systemActorPrefix marks a deletion (projects.deleted_by) made by the system,
// never by a person.
const systemActorPrefix = "system:"

// keptAppRestoreActor is who a restore records as the deleter of the empty
// home it removes.
const keptAppRestoreActor = systemActorPrefix + "project-restore"

// keptAppHomeOwner is who owns the home of an app that stays when the project
// deletedBy deleted goes: the person who deleted it (its owner, or an admin of
// its org once the owner left). "" is nobody: a system deletion
// (DeleteProjectCreatedForApp) deletes the app itself, so nothing moves.
func keptAppHomeOwner(deletedBy string) string {
	if strings.HasPrefix(deletedBy, systemActorPrefix) {
		return ""
	}
	return deletedBy
}

// keptAppStaysSQL is, over a link of a deleted project and that project's
// project_app_deletions row d for the app (LEFT JOINed), whether the app is
// known to stay: no deletion was asked for (a machine credential deleted the
// project, or another live project names the app), a restore's row is all
// there is, or control-plane refused and keeps the app. An app that is going
// or gone, and one whose answer is not known (pending, or failed), is not
// moved. The outcomes are projectappdelete.Status values.
const keptAppStaysSQL = `(d.project_id IS NULL
	OR (d.want = 'restored' AND d.outcome NOT IN ('not_hosted', 'purge_started', 'failed'))
	OR (d.state = 'refused' AND d.outcome IN ('needs_admin', 'needs_step_up', 'not_enabled')))`

// KeptAppHome is where an app that stayed when its project was deleted is now.
type KeptAppHome struct {
	AppName     string `bun:"app_name"`
	ProjectID   string `bun:"project_id"`
	ProjectName string `bun:"project_name"`
	// OwnerUserID owns that project: only they are told its name.
	OwnerUserID string `bun:"user_id"`
}

// KeptAppsReturned is what ReturnKeptApps did.
type KeptAppsReturned struct {
	// Apps moved back into the restored project.
	Apps []string
	// RemovedProjectIDs are the homes the move had made and that held nothing
	// else, now scheduled for deletion; PausedTriggerIDs the triggers that
	// paused.
	RemovedProjectIDs []string
	PausedTriggerIDs  []string
}

// errKeptAppsChanged: what the move read before its locks changed before it
// had them. The transaction runs again.
var errKeptAppsChanged = errors.New("the projects changed while their apps were moving")

func keptAppsChanged(err error) bool { return errors.Is(err, errKeptAppsChanged) }

// keptAppsTx is the policy of both moves: READ COMMITTED, the locks being the
// argument, run again when what was read before them changed, on a deadlock,
// and on a lost race for a project name.
func keptAppsTx() orm.TxOptions {
	return orm.ReadCommitted.WithMaxAttempts(ensureProjectAttempts).
		WithRetryOn(orm.RetryOnSQLState("23505")).WithRetryOn(projectLeftOrg).WithRetryOn(keptAppsChanged)
}

// keptAppSource is the deleted project as the move read it.
type keptAppSource struct {
	OrgID     string `bun:"org_id"`
	DeletedBy string `bun:"deleted_by"`
	Deleted   bool   `bun:"deleted"`
}

func readKeptAppSource(ctx context.Context, db orm.Context, projectID string) (keptAppSource, error) {
	var rows []keptAppSource
	if err := db.Bun().NewRaw(`SELECT COALESCE(org_id, '') AS org_id, COALESCE(deleted_by, '') AS deleted_by,
	delete_after IS NOT NULL AS deleted FROM projects WHERE id = ?0`, projectID).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return keptAppSource{}, fmt.Errorf("read the deleted project: %w", err)
	}
	if len(rows) == 0 {
		return keptAppSource{}, nil
	}
	return rows[0], nil
}

// keptAppLink is a link the move or the return acts on.
type keptAppLink struct {
	OrgID          string  `bun:"org_id"`
	AppName        string  `bun:"app_name"`
	HostedAppID    *string `bun:"hosted_app_id"`
	ProjectID      string  `bun:"project_id"`
	LinkedBy       string  `bun:"linked_by"`
	CreatedProject bool    `bun:"created_project"`
	// What the link was before the move (the return's rows only).
	KeptLinkedBy       string `bun:"kept_linked_by"`
	KeptCreatedProject bool   `bun:"kept_created_project"`
	// Who owns the project it is in (the return's rows only).
	OwnerUserID string `bun:"user_id"`
}

// listStayingApps is the apps the deleted project still holds by a valid link
// and that are known to stay, by name; lock locks their link rows.
func listStayingApps(ctx context.Context, db orm.Context, projectID string, lock bool) ([]keptAppLink, error) {
	query := `SELECT l.org_id, l.app_name, l.hosted_app_id, l.project_id, l.linked_by, l.created_project
FROM project_hosted_apps l
JOIN projects p ON p.id = l.project_id AND p.org_id = l.org_id
LEFT JOIN project_app_deletions d ON d.project_id = l.project_id AND d.app = l.app_name
WHERE l.project_id = ?0 AND ` + keptAppStaysSQL + ` ORDER BY l.app_name`
	if lock {
		query += ` FOR UPDATE OF l`
	}
	var rows []keptAppLink
	if err := db.Bun().NewRaw(query, projectID).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read the apps the deleted project keeps: %w", err)
	}
	return rows, nil
}

// keptAppCode is where the deleted project's own repository says the app's
// code is: its canonical remote and the forge.yaml's directory, both "" when
// that repository does not name the app (or has no remote).
func keptAppCode(ctx context.Context, db orm.Context, orgID, projectID, appName string) (string, string, error) {
	candidates, err := listOwnRepoCandidates(ctx, db, orgID, appName)
	if err != nil {
		return "", "", err
	}
	i := slices.IndexFunc(candidates, func(c ownRepoCandidate) bool { return c.ProjectID == projectID })
	if i < 0 || !candidates[i].NamesApp {
		return "", "", nil
	}
	remote := gitremote.Canonical(candidates[i].Remote)
	if remote == "" {
		return "", "", nil
	}
	var subpaths []string
	if candidates[i].RepoID != "" {
		if err := db.Bun().NewRaw(`SELECT subpath FROM repo_forge_apps WHERE repo_id = ?0 AND forge_name = ?1 ORDER BY subpath LIMIT 1`,
			candidates[i].RepoID, appName).Scan(ctx, &subpaths); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", "", fmt.Errorf("read where the app's forge.yaml is: %w", err)
		}
	}
	if len(subpaths) == 0 {
		return remote, "", nil
	}
	return remote, gitremote.NormalizeSubpath(subpaths[0]), nil
}

// chooseKeptAppHome is the existing project of owner's that takes the app, ""
// for none: a live project of the org whose own repository is a checkout of
// remote, else one whose own repository names the app, oldest first. Never a
// colleague's; never a shared one, even the owner's, so a kept app is never
// put where more people see it; never the regular chats.
func chooseKeptAppHome(ctx context.Context, db orm.Context, orgID, appName, owner, remote string) (string, string, error) {
	candidates, err := listOwnRepoCandidates(ctx, db, orgID, appName)
	if err != nil {
		return "", "", err
	}
	candidates = slices.DeleteFunc(candidates, func(c ownRepoCandidate) bool { return c.Deleted || c.Shared || c.Special })
	c, by, _ := chooseAppProject(candidates, LinkAppToProjectInput{OwnerUserID: owner, Remote: remote})
	if c == nil {
		return "", "", nil
	}
	return c.ProjectID, by, nil
}

// rehomeKeptApps moves the apps the deleted project keeps to their homes. ctx
// must carry the transaction.
func rehomeKeptApps(ctx context.Context, db orm.Context, projectID string) error {
	src, err := readKeptAppSource(ctx, db, projectID)
	if err != nil {
		return err
	}
	owner := keptAppHomeOwner(src.DeletedBy)
	if !src.Deleted || src.OrgID == "" || owner == "" {
		return nil
	}
	apps, err := listStayingApps(ctx, db, projectID, false)
	if err != nil || len(apps) == 0 {
		return err
	}

	for _, a := range apps {
		if err := LockOrgApp(ctx, db, src.OrgID, a.AppName); err != nil {
			return err
		}
	}
	type code struct{ remote, subpath string }
	codes := make(map[string]code, len(apps))
	var remotes []string
	for _, a := range apps {
		remote, subpath, err := keptAppCode(ctx, db, src.OrgID, projectID, a.AppName)
		if err != nil {
			return err
		}
		codes[a.AppName] = code{remote, subpath}
		if remote != "" {
			remotes = append(remotes, strings.ToLower(remote))
		}
	}
	slices.Sort(remotes)
	for _, remote := range slices.Compact(remotes) {
		if err := LockOrgRemote(ctx, db, src.OrgID, remote); err != nil {
			return err
		}
	}
	if err := LockUserProjectNames(ctx, db, owner); err != nil {
		return err
	}

	// The deleted project and every existing home, in id order. A restore
	// under way is waited for (and then seen) or waits for this.
	ids := []string{projectID}
	for _, a := range apps {
		id, _, err := chooseKeptAppHome(ctx, db, src.OrgID, a.AppName, owner, codes[a.AppName].remote)
		if err != nil {
			return err
		}
		if id != "" {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	locked := map[string]bool{}
	for _, id := range slices.Compact(ids) {
		locked[id] = true
		org, scheduled, found, err := LockProjectOrgForShare(ctx, db, id)
		if err != nil {
			return err
		}
		if id != projectID && (!found || scheduled || org == nil || *org != src.OrgID) {
			return errKeptAppsChanged
		}
	}
	now, err := readKeptAppSource(ctx, db, projectID)
	if err != nil {
		return err
	}
	if !now.Deleted {
		return nil // Restored meanwhile: its apps stay.
	}
	if now.OrgID != src.OrgID || now.DeletedBy != src.DeletedBy {
		return errKeptAppsChanged
	}
	apps, err = listStayingApps(ctx, db, projectID, true)
	if err != nil {
		return err
	}
	for _, a := range apps {
		at, known := codes[a.AppName]
		if !known {
			return errKeptAppsChanged // Linked since the locks were chosen.
		}
		// Chosen again: a project made for an earlier app of this pass may
		// hold this one's code too.
		home, by, err := chooseKeptAppHome(ctx, db, src.OrgID, a.AppName, owner, at.remote)
		if err != nil {
			return err
		}
		created := home == ""
		if created {
			if home, err = createProjectForApp(ctx, db, src.OrgID, owner, a.AppName, at.remote, at.subpath); err != nil {
				return err
			}
			by, locked[home] = AppLinkedByCreated, true
		}
		// Only a project locked above (seen live under its lock) or made here.
		if !locked[home] {
			return errKeptAppsChanged
		}
		if err := insertAppLink(ctx, db, src.OrgID, a.AppName, a.HostedAppID, home, by, created); err != nil {
			return err
		}
		if _, err := db.Bun().NewRaw(`UPDATE project_hosted_apps
SET kept_from_project_id = ?2, kept_from_linked_by = ?3, kept_from_created_project = ?4
WHERE org_id = ?0 AND app_name = ?1`, src.OrgID, a.AppName, projectID, a.LinkedBy, a.CreatedProject).Exec(ctx); err != nil {
			return fmt.Errorf("record where the kept app came from: %w", err)
		}
		if err := carryHiddenAppToProject(ctx, db, src.OrgID, a.AppName, home, created); err != nil {
			return err
		}
	}
	return nil
}

// listKeptAppHomes is where the apps moved out of projectID are now, by app.
func listKeptAppHomes(ctx context.Context, db orm.Context, projectID string) ([]KeptAppHome, error) {
	var homes []KeptAppHome
	if err := db.Bun().NewRaw(`SELECT l.app_name, p.id AS project_id, p.name AS project_name, p.user_id
FROM project_hosted_apps l JOIN projects p ON p.id = l.project_id AND p.org_id = l.org_id
WHERE l.kept_from_project_id = ?0 AND p.delete_after IS NULL ORDER BY l.app_name`, projectID).Scan(ctx, &homes); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read where the kept apps went: %w", err)
	}
	return homes, nil
}

// appsToReturnFrom joins a link l moved out of a project to that project o
// and to the home h it is in, keeping those a restore brings back: o is live
// and in the link's org, h is live (a person who deleted the home decided
// about the app since), and nobody chose where the app is (every other write
// of a link forgets where it came from).
const appsToReturnFrom = `FROM project_hosted_apps l
JOIN projects o ON o.id = l.kept_from_project_id AND o.org_id = l.org_id AND o.delete_after IS NULL
JOIN projects h ON h.id = l.project_id AND h.org_id = l.org_id AND h.delete_after IS NULL
WHERE l.kept_from_project_id IS NOT NULL AND l.linked_by <> 'person'`

// listAppsToReturn is the links moved out of projectID that a restore brings
// back (appsToReturnFrom), by app.
func listAppsToReturn(ctx context.Context, db orm.Context, projectID string, lock bool) ([]keptAppLink, error) {
	query := `SELECT l.org_id, l.app_name, l.hosted_app_id, l.project_id, l.linked_by, l.created_project,
	COALESCE(l.kept_from_linked_by, 'name') AS kept_linked_by,
	COALESCE(l.kept_from_created_project, FALSE) AS kept_created_project, h.user_id
` + appsToReturnFrom + ` AND l.kept_from_project_id = ?0 ORDER BY l.app_name`
	if lock {
		query += ` FOR UPDATE OF l`
	}
	var rows []keptAppLink
	if err := db.Bun().NewRaw(query, projectID).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read the apps to bring back: %w", err)
	}
	return rows, nil
}

// returnKeptApps moves the apps back into the restored project, and removes a
// home the move made that now holds nothing. ctx must carry the transaction.
func returnKeptApps(ctx context.Context, db orm.Context, projectID string) (KeptAppsReturned, error) {
	var out KeptAppsReturned
	links, err := listAppsToReturn(ctx, db, projectID, false)
	if err != nil || len(links) == 0 {
		return out, err
	}
	for _, l := range links {
		if err := LockOrgApp(ctx, db, l.OrgID, l.AppName); err != nil {
			return out, err
		}
	}

	// A home the move made is one a link says it created. Removing one takes
	// its owner's org lock, before any project row.
	made := map[string]core.ProjectDecision{}
	homes := []string{}
	for _, l := range links {
		homes = append(homes, l.ProjectID)
		if l.CreatedProject {
			org := l.OrgID
			made[l.ProjectID] = core.ProjectDecision{OwnerUserID: l.OwnerUserID, OrgID: &org}
		}
	}
	slices.Sort(homes)
	homes = slices.Compact(homes)
	for _, id := range homes {
		if decided, ok := made[id]; ok {
			if err := lockProjectDecision(ctx, db, id, decided); err != nil {
				return out, err
			}
		}
	}
	ids := append([]string{projectID}, homes...)
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		lock := "FOR SHARE"
		if _, ok := made[id]; ok && id != projectID {
			lock = "FOR UPDATE"
		}
		if _, err := db.Bun().NewRaw(`SELECT id FROM projects WHERE id = ?0 `+lock, id).Exec(ctx); err != nil {
			return out, fmt.Errorf("lock the projects of the returning apps: %w", err)
		}
	}
	// Under the locks: still live (it may have been deleted again), and the
	// links still as they were read.
	links, err = listAppsToReturn(ctx, db, projectID, true)
	if err != nil {
		return out, err
	}
	returned := map[string][]string{}
	for _, l := range links {
		if !slices.Contains(homes, l.ProjectID) {
			return out, errKeptAppsChanged
		}
		if err := insertAppLink(ctx, db, l.OrgID, l.AppName, l.HostedAppID, projectID, l.KeptLinkedBy, l.KeptCreatedProject); err != nil {
			return out, err
		}
		returned[l.ProjectID] = append(returned[l.ProjectID], l.AppName)
		out.Apps = append(out.Apps, l.AppName)
	}
	for _, id := range homes {
		decided, ok := made[id]
		if !ok || len(returned[id]) == 0 {
			continue
		}
		empty, err := keptAppHomeIsEmpty(ctx, db, id, returned[id])
		if err != nil {
			return out, err
		}
		if !empty {
			continue
		}
		// Without the app cascade: the apps just left, and the project's own
		// repository may still name them.
		deletion, err := scheduleProjectDeletion(ctx, db, id, keptAppRestoreActor, time.Now(), decided, recordNoAppDeletion)
		if err != nil {
			return out, err
		}
		out.RemovedProjectIDs = append(out.RemovedProjectIDs, id)
		out.PausedTriggerIDs = append(out.PausedTriggerIDs, deletion.PausedTriggerIDs...)
	}
	return out, nil
}

// keptAppHomeIsEmpty is whether a home the move made for apps holds nothing a
// person or their agent added, by DeleteProjectCreatedForApp's rules: live,
// not shared, at most the one repository made for the apps, no checkout, no
// app's link, and nothing of appProjectColumns. The caller holds the row FOR
// UPDATE.
func keptAppHomeIsEmpty(ctx context.Context, db orm.Context, projectID string, apps []string) (bool, error) {
	var rows []struct {
		InUse bool `bun:"in_use"`
	}
	if err := db.Bun().NewRaw(`SELECT (p.delete_after IS NOT NULL
	OR COALESCE(p.visibility, '') <> ''
	OR (SELECT count(*) FROM repos r WHERE r.project_id = p.id) > 1
	OR EXISTS (SELECT 1 FROM repos r WHERE r.project_id = p.id
		AND NOT EXISTS (SELECT 1 FROM repo_forge_apps a WHERE a.repo_id = r.id AND a.forge_name = ANY(?1::text[])))
	OR EXISTS (SELECT 1 FROM project_daemons d WHERE d.project_id = p.id)
	OR EXISTS (SELECT 1 FROM project_daemon_detachments x WHERE x.project_id = p.id)
	OR EXISTS (SELECT 1 FROM project_hosted_apps o WHERE o.project_id = p.id AND o.org_id = p.org_id)) AS in_use
FROM projects p WHERE p.id = ?0`, projectID, pgdialect.Array(apps)).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("read whether the app's home holds anything: %w", err)
	}
	if len(rows) == 0 || rows[0].InUse {
		return false, nil
	}
	reason, _, err := appProjectContent(ctx, db, projectID)
	return reason == "", err
}

// ProjectsWithKeptAppsToMove is up to limit deleted projects that still hold
// an app known to stay, soonest purge first: a delete that did not get to its
// move, and one already under way when the move was added.
func ProjectsWithKeptAppsToMove(ctx context.Context, db orm.Context, limit int) ([]string, error) {
	var ids []string
	if err := db.Bun().NewRaw(`SELECT p.id FROM project_hosted_apps l
JOIN projects p ON p.id = l.project_id AND p.org_id = l.org_id
LEFT JOIN project_app_deletions d ON d.project_id = l.project_id AND d.app = l.app_name
WHERE p.delete_after IS NOT NULL AND COALESCE(p.deleted_by, '') <> '' AND NOT starts_with(p.deleted_by, ?1)
	AND `+keptAppStaysSQL+`
GROUP BY p.id ORDER BY p.delete_after, p.id LIMIT ?0`, orm.Arg(limit), systemActorPrefix).Scan(ctx, &ids); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list the deleted projects with apps to move: %w", err)
	}
	return ids, nil
}

// ProjectsWithKeptAppsToReturn is up to limit live projects that an app was
// moved out of and not brought back: a restore that stopped half-way.
func ProjectsWithKeptAppsToReturn(ctx context.Context, db orm.Context, limit int) ([]string, error) {
	var ids []string
	if err := db.Bun().NewRaw(`SELECT DISTINCT o.id `+appsToReturnFrom+` ORDER BY o.id LIMIT ?0`, orm.Arg(limit)).Scan(ctx, &ids); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list the restored projects with apps to bring back: %w", err)
	}
	return ids, nil
}
