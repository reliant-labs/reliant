package project

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectappdelete"
)

// Deleting a project deletes the org apps it holds (owner, 2026-12-10;
// internal/projectappdelete). Which apps: THE LINK RULE (project_app_link.go)
// — an app of the project's org whose name a forge.yaml of the project names
// — restricted to the project's OWN repository: its root repo (or its only
// one), and its root forge.yaml's name (forge_project_name). A nested
// repository's app is that repository's, not the project's (the web's
// ownAppsOf draws the same line): a parent folder holding reliant/ and
// control-plane/ as repos is not the control-plane app, and deleting it must
// not delete them. The apps the project OWNS by its stored link
// (project_hosted_apps: every hosted app belongs to one project) are deleted
// with it too, named or not. An app another live project of the org holds is
// kept (projectappdelete): one it owns by its link, or one its forge.yaml
// names, even when this project owns it. Whether the person may delete the org's apps is the
// control plane's decision; one who may not still deletes the project, and
// the app is reported as needing an admin.

// ownAppNames is the names of the apps the project's own repository holds,
// and of the apps it owns by its stored link (project_hosted_apps): an app
// a deploy made the project for, which no forge.yaml of it may name.
func (s *Service) ownAppNames(ctx context.Context, project *db.Project) ([]string, error) {
	repos, err := s.deps.Repo.ListReposByProjects(ctx, []string{project.ID})
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list the project's repos"))
	}
	forgeApps, err := s.deps.Repo.ListRepoForgeAppsByProjects(ctx, []string{project.ID})
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list the project's forge apps"))
	}
	appsByRepo := make(map[string][]core.RepoForgeApp, len(repos))
	for _, a := range forgeApps {
		appsByRepo[a.RepoID] = append(appsByRepo[a.RepoID], a)
	}
	own := ownRepoID(repos)
	seen := map[string]bool{}
	var names []string
	for _, ref := range projectAppRefs(project, repos, appsByRepo) {
		if ref.RepoID != "" && ref.RepoID != own {
			continue
		}
		if !seen[ref.Name] {
			seen[ref.Name] = true
			names = append(names, ref.Name)
		}
	}
	owned, err := s.ownedApps(ctx, []string{project.ID})
	if err != nil {
		return nil, err
	}
	linked := make([]string, 0, len(owned[project.ID]))
	for name := range owned[project.ID] {
		if !seen[name] {
			linked = append(linked, name)
		}
	}
	sort.Strings(linked)
	return append(names, linked...), nil
}

// ownRepoID is the project's own repository: the one at its root, else its
// only one; "" when it has neither. store's ownRepoLateral is the same rule
// in SQL (what LinkAppToProject attaches by and a delete's recorded intent
// reads).
func ownRepoID(repos []*core.Repo) string {
	for _, r := range repos {
		if normalizeSubpath(r.RelativePath) == "" {
			return r.ID
		}
	}
	if len(repos) == 1 {
		return repos[0].ID
	}
	return ""
}

// projectDeleteKey is the control plane's idempotency key for one delete of
// the project: the same for a repeat of it (which keeps its date), new for a
// delete after a restore.
func projectDeleteKey(projectID string, deleteAfter time.Time) string {
	return fmt.Sprintf("project-delete:%s:%d", projectID, deleteAfter.Unix())
}

// appDeletionRequest is the request for project's apps, or false when the
// project has none to delete (no org, no apps, no control plane).
func (s *Service) appDeletionRequest(ctx context.Context, project *db.Project, actor, key string) (projectappdelete.Request, bool, error) {
	if s.deps.AppDeletions == nil || project.OrgID == nil || *project.OrgID == "" {
		return projectappdelete.Request{}, false, nil
	}
	names, err := s.ownAppNames(ctx, project)
	if err != nil || len(names) == 0 {
		return projectappdelete.Request{}, false, err
	}
	return projectappdelete.Request{
		ProjectID: project.ID, OrgID: *project.OrgID, ProjectName: project.Name,
		ActorUserID: actor, RequestKey: key, Apps: names,
	}, true, nil
}

// appsKeptForCredential reports apps without exercising a person's authority
// on behalf of a machine or access token.
func appsKeptForCredential(ctx context.Context, names []string) []*pb.ProjectAppDeletion {
	if auth.RequirePerson(ctx, "delete hosted apps") == nil {
		return nil
	}
	out := make([]*pb.ProjectAppDeletion, 0, len(names))
	for _, name := range names {
		out = append(out, &pb.ProjectAppDeletion{App: name,
			Status:  pb.ProjectAppDeletionStatus_PROJECT_APP_DELETION_STATUS_NEEDS_STEP_UP,
			Message: "App kept: sign in as a person to delete hosted apps"})
	}
	return out
}

// appDeletionsToProto is the results as the wire carries them.
func appDeletionsToProto(results []projectappdelete.AppResult) []*pb.ProjectAppDeletion {
	out := make([]*pb.ProjectAppDeletion, 0, len(results))
	for _, r := range results {
		d := &pb.ProjectAppDeletion{App: r.App, Status: appDeletionStatusToProto(r.Status), Message: r.Message}
		if r.PurgeAfter != nil {
			at := r.PurgeAfter.UTC().Format(time.RFC3339)
			d.PurgeAfter = &at
		}
		out = append(out, d)
	}
	return out
}

func appDeletionStatusToProto(st projectappdelete.Status) pb.ProjectAppDeletionStatus {
	switch st {
	case projectappdelete.StatusScheduled:
		return pb.ProjectAppDeletionStatus_PROJECT_APP_DELETION_STATUS_SCHEDULED
	case projectappdelete.StatusPending:
		return pb.ProjectAppDeletionStatus_PROJECT_APP_DELETION_STATUS_PENDING
	case projectappdelete.StatusNeedsAdmin:
		return pb.ProjectAppDeletionStatus_PROJECT_APP_DELETION_STATUS_NEEDS_ADMIN
	case projectappdelete.StatusNeedsStepUp:
		return pb.ProjectAppDeletionStatus_PROJECT_APP_DELETION_STATUS_NEEDS_STEP_UP
	case projectappdelete.StatusHeldElsewhere:
		return pb.ProjectAppDeletionStatus_PROJECT_APP_DELETION_STATUS_HELD_BY_ANOTHER_PROJECT
	case projectappdelete.StatusAlreadyScheduled:
		return pb.ProjectAppDeletionStatus_PROJECT_APP_DELETION_STATUS_ALREADY_SCHEDULED
	case projectappdelete.StatusNotEnabled:
		return pb.ProjectAppDeletionStatus_PROJECT_APP_DELETION_STATUS_NOT_ENABLED
	case projectappdelete.StatusCancelled, projectappdelete.StatusNotScheduled:
		return pb.ProjectAppDeletionStatus_PROJECT_APP_DELETION_STATUS_CANCELLED
	case projectappdelete.StatusPurgeStarted:
		return pb.ProjectAppDeletionStatus_PROJECT_APP_DELETION_STATUS_PURGE_STARTED
	case projectappdelete.StatusPurging:
		return pb.ProjectAppDeletionStatus_PROJECT_APP_DELETION_STATUS_PURGING
	}
	return pb.ProjectAppDeletionStatus_PROJECT_APP_DELETION_STATUS_FAILED
}
