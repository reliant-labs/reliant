package project

import (
	"context"
	"strings"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/logging"
)

// A deleted project's app that stays moves to a home at once, and comes back
// with a restore (store/project_kept_apps.go says which apps and where).
// Neither move is a reason to fail the delete or the restore: one that fails
// is logged, and the app-deletion worker (projectappdelete.Converge) makes it.

// rehomeKeptApps moves the apps the deleted project keeps, and says in apps,
// the report userID is answered with, where each is now.
func (s *Service) rehomeKeptApps(ctx context.Context, projectID, userID string, apps []*pb.ProjectAppDeletion) {
	if s.deps.AppLinks == nil {
		return
	}
	if err := s.deps.AppLinks.RehomeKeptApps(ctx, projectID); err != nil {
		logging.WarnContext(ctx, "[project] could not move a deleted project's kept apps; the worker will", "error", err, "project_id", projectID)
		return
	}
	homes, err := s.deps.AppLinks.ListKeptAppHomes(ctx, projectID)
	if err != nil {
		logging.WarnContext(ctx, "[project] could not read where a deleted project's kept apps went", "error", err, "project_id", projectID)
		return
	}
	for _, home := range homes {
		if !authz.CanAccessPersonal(ctx, userID, home.OwnerUserID) {
			continue // Someone else's delete moved it: their project is theirs.
		}
		for _, app := range apps {
			if app.GetApp() != home.AppName {
				continue
			}
			app.HomeProjectId, app.HomeProjectName = home.ProjectID, home.ProjectName
			app.Message = movedMessage(app.GetMessage(), home.ProjectName)
		}
	}
}

// movedMessage is why the app was kept, and where it is: the sentence a client
// that predates home_project_name shows.
func movedMessage(why, projectName string) string {
	why = strings.TrimSuffix(strings.TrimSpace(why), ".")
	switch {
	case why == "":
		why = "Kept"
	case !strings.HasPrefix(why, "Kept") && !strings.HasPrefix(why, "App kept"):
		why = "Kept: " + why
	}
	return why + ". It is now in the project " + projectName + "."
}

// returnKeptApps brings back the apps the restored project's delete moved out
// of it, and removes a home that move made and that holds nothing else.
func (s *Service) returnKeptApps(ctx context.Context, projectID string) {
	if s.deps.AppLinks == nil {
		return
	}
	returned, err := s.deps.AppLinks.ReturnKeptApps(ctx, projectID)
	if err != nil {
		logging.WarnContext(ctx, "[project] could not bring a restored project's apps back; the worker will", "error", err, "project_id", projectID)
		return
	}
	s.convergeTriggerSchedules(ctx, returned.PausedTriggerIDs)
	if len(returned.Apps) > 0 {
		logging.InfoContext(ctx, "[project] brought a restored project's kept apps back", "project_id", projectID,
			"apps", len(returned.Apps), "homes_removed", len(returned.RemovedProjectIDs))
	}
}
