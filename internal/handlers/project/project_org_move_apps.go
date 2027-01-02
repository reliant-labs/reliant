// A project that owns a hosted app does not move to another org (owner,
// 2026-12-31): the app stays in its org, and would be left with no project.
package project

import (
	"context"
	"errors"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// moveApps is the hosted apps a project's links say it owns, checked against
// the apps its org has.
type moveApps struct {
	// owned are the links whose app the org has.
	owned []core.OwnedHostedApp
	// purgeAfter is, by name, when each owned app scheduled for deletion
	// may be purged.
	purgeAfter map[string]time.Time
	// gone are the links of apps the org no longer has (deleted on their
	// own).
	gone []core.OwnedHostedApp
}

// readMoveApps reads the project's links and, when it has any, orgID's apps
// as the caller. It writes nothing. A link is matched by app name, which is
// an app's immutable identity in its org (control-plane's UNIQUE(org_id,
// name)): the app list carries no id, and a link written by the v1 route has
// none. A new app under a deleted app's name therefore still counts. With
// the apps unreadable it is Unavailable: whether the project owns one is
// never guessed.
func (s *Service) readMoveApps(ctx context.Context, bearer, orgID, projectID string) (moveApps, error) {
	links, err := s.deps.Ledger.ProjectOwnedHostedApps(ctx, projectID)
	if err != nil {
		return moveApps{}, svcerr.WrapOr(err, svcerr.Internal("failed to read the apps the project owns"))
	}
	if len(links) == 0 {
		return moveApps{}, nil
	}
	for _, l := range links {
		// The project changed org since the caller's check: another
		// org's app list says nothing about these links.
		if l.OrgID != orgID {
			return moveApps{}, svcerr.WithReason(svcerr.FailedPrecondition(
				"the project is no longer in the organization you moved it from; reload and try again"), ReasonOrgChanged)
		}
	}
	if s.deps.Apps == nil {
		return moveApps{}, appsUnreadable(ctx, errors.New("no control plane to list apps"))
	}
	// The links are read BEFORE the apps, never after: an app is created
	// before it is linked, so every app a link above names is already in
	// this list unless it is gone. Read the other way round, an app made
	// and linked between the two reads would look gone, and its live link
	// would be deleted. The list is every app of the org, those scheduled
	// for deletion included, or an error: never a part.
	readCtx, cancel := context.WithTimeout(ctx, moveFactsTimeout)
	defer cancel()
	apps, err := s.deps.Apps.ListHostedApps(readCtx, bearer, orgID)
	if err != nil {
		logging.WarnContext(ctx, "could not read the org's apps for a project move",
			"error", err, "org_id", orgID, "project_id", projectID)
		return moveApps{}, appsUnreadable(ctx, err)
	}
	has := make(map[string]bool, len(apps))
	out := moveApps{purgeAfter: map[string]time.Time{}}
	for _, a := range apps {
		has[a.Name] = true
		if a.PurgeAfter != nil {
			out.purgeAfter[a.Name] = *a.PurgeAfter
		}
	}
	for _, l := range links {
		if has[l.AppName] {
			out.owned = append(out.owned, l)
		} else {
			out.gone = append(out.gone, l)
		}
	}
	return out, nil
}

// appsUnreadable refuses a move, or its preview, of a project with a linked
// app when the org's apps could not be read.
func appsUnreadable(ctx context.Context, cause error) error {
	why := "could not read the organization's apps, so this project may still own one; try again"
	if errors.Is(cause, controlplane.ErrHostedAppsDenied) {
		why = "you may not read the organization's apps, so this project may still own one; " +
			"ask an owner of the organization for access to its deployments, then try again"
	}
	return svcerr.WithCause(svcerr.Unavailable(why), cause)
}

// refuseOwnedApps refuses a move of a project that owns an app of orgID,
// after deleting the links of apps the org no longer has.
func (s *Service) refuseOwnedApps(ctx context.Context, bearer, orgID, projectID string) error {
	apps, err := s.readMoveApps(ctx, bearer, orgID, projectID)
	if err != nil {
		return err
	}
	if len(apps.owned) == 0 && len(apps.gone) == 0 {
		return nil
	}
	for _, l := range apps.gone {
		if _, err := s.deps.Ledger.DropGoneProjectAppLink(ctx, l); err != nil {
			return svcerr.WrapOr(err, svcerr.Internal("failed to drop the link of a deleted app"))
		}
	}
	// Read again: a link written while the apps were read stands.
	owned, err := s.deps.Ledger.ProjectOwnedHostedApps(ctx, projectID)
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to read the apps the project owns"))
	}
	if len(owned) == 0 {
		return nil
	}
	blocking := make([]core.BlockingApp, 0, len(owned))
	for _, l := range owned {
		app := core.BlockingApp{Name: l.AppName}
		if at, ok := apps.purgeAfter[l.AppName]; ok {
			app.PurgeAfter = &at
		}
		blocking = append(blocking, app)
	}
	return svcerr.Wrap(core.ProjectOwnsHostedAppsError(blocking))
}

// scheduledAppsProto is the owned apps already scheduled for deletion, in
// the order owned names them.
func scheduledAppsProto(apps moveApps) []*pb.ProjectOrgMoveScheduledApp {
	var out []*pb.ProjectOrgMoveScheduledApp
	for _, l := range apps.owned {
		if at, ok := apps.purgeAfter[l.AppName]; ok {
			out = append(out, &pb.ProjectOrgMoveScheduledApp{Name: l.AppName, PurgeAfter: at.UTC().Format(time.RFC3339)})
		}
	}
	return out
}

func appNames(links []core.OwnedHostedApp) []string {
	if len(links) == 0 {
		return nil
	}
	names := make([]string, 0, len(links))
	for _, l := range links {
		names = append(names, l.AppName)
	}
	return names
}
