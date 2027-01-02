// Giving an app to another project moves its owning link
// (project_hosted_apps) and nothing else: nobody's access to the app changes,
// nothing is redeployed and nothing is deleted.
package project

import (
	"context"
	"errors"
	"slices"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

// SetAppProject makes req.ProjectId the project that holds the app
// req.AppName of that project's org. Only a person signed in to the app may
// ask (never an agent or a CLI login), who owns the target project, and
// either owns the project that holds the app now, or is an owner or admin of
// the org when none does: an app is never taken from someone else's project.
// An app scheduled for deletion may be moved: its deletion is unchanged, and
// it is what lets the project it leaves move before the purge.
func (s *Service) SetAppProject(
	ctx context.Context,
	req *connect.Request[pb.SetAppProjectRequest],
) (*connect.Response[pb.SetAppProjectResponse], error) {
	if err := auth.RequirePerson(ctx, "move an app to another project"); err != nil {
		return nil, err
	}
	userID := auth.MustGetUserID(ctx)
	name, expected := req.Msg.GetAppName(), req.Msg.GetExpectedProjectId()

	target, err := s.projectRow(ctx, req.Msg.GetProjectId())
	if err != nil {
		return nil, err
	}
	if err := authz.ManageProjectDenial(ctx, userID, target); err != nil {
		if errors.Is(err, authz.ErrMembershipUnavailable) {
			return nil, membershipUnavailable(err)
		}
		return nil, svcerr.NotFound("project")
	}
	if target.SystemGeneralChat {
		return nil, svcerr.FailedPrecondition("regular chats are not a project")
	}
	if target.OrgID == nil || *target.OrgID == "" {
		return nil, svcerr.FailedPrecondition("an app belongs to an organization, and this project is in none")
	}
	orgID := *target.OrgID
	if s.deps.AppLinks == nil || s.deps.Apps == nil {
		return nil, svcerr.Unimplemented("moving apps between projects is not available here")
	}
	if err := s.refuseAnotherOrgsProject(ctx, userID, orgID, expected); err != nil {
		return nil, err
	}

	// Before anything is said about who holds it, so a caller who may not
	// read the org's apps learns nothing by naming one.
	if err := s.requireOrgApp(ctx, auth.BearerToken(req.Header().Get("Authorization")), orgID, name); err != nil {
		return nil, err
	}

	holder, err := s.deps.AppLinks.OrgAppProject(ctx, orgID, name)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the project that holds the app"))
	}
	// Who may is decided on the project that holds the app, before whether
	// the caller saw it where it is.
	if err := s.requireMayTakeApp(ctx, userID, orgID, holder); err != nil {
		return nil, err
	}
	if holder != expected {
		return nil, svcerr.Wrap(core.ErrAppProjectChanged)
	}
	if err := s.deps.AppLinks.SetAppProject(ctx, store.SetAppProjectInput{
		OrgID: orgID, AppName: name, ProjectID: target.ID, ExpectedProjectID: expected,
	}); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to move the app"))
	}
	logging.InfoContext(ctx, "[project] moved an app to another project",
		"app", name, "org_id", orgID, "project_id", target.ID, "from_project_id", expected, "user_id", userID)
	return connect.NewResponse(&pb.SetAppProjectResponse{Project: s.projectToProto(target)}), nil
}

// projectRow is the project, nil when there is none: authz reads nil as
// denied.
func (s *Service) projectRow(ctx context.Context, id string) (*db.Project, error) {
	project, err := s.deps.ProjectRows.GetProject(ctx, id)
	if err != nil && !errors.Is(err, svcerr.ErrNotFound) {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to load the project"))
	}
	return project, nil
}

// requireMayTakeApp is whether userID may move an app of orgID out of the
// project holder ("" for none). Their own project: yes. Someone else's:
// PermissionDenied when they may read it, NotFound otherwise. No project: an
// owner or admin of the org.
func (s *Service) requireMayTakeApp(ctx context.Context, userID, orgID, holder string) error {
	if holder == "" {
		switch err := authz.RequireOrgAdmin(ctx, userID, orgID); {
		case err == nil:
			return nil
		case errors.Is(err, authz.ErrMembershipUnavailable):
			return membershipUnavailable(err)
		default:
			return svcerr.PermissionDenied(
				"no project holds this app, so only an owner or admin of the organization can give it to one")
		}
	}
	project, err := s.projectRow(ctx, holder)
	if err != nil {
		return err
	}
	if authz.CanManageProject(ctx, userID, project) {
		return nil
	}
	// A deleted project is absent to authz; only its owner is told about it.
	if project != nil && project.DeleteAfter != nil {
		switch by, err := authz.ProjectDelete(ctx, userID, project); {
		case errors.Is(err, authz.ErrMembershipUnavailable):
			return membershipUnavailable(err)
		case err == nil && by == authz.ProjectDeleteOwner:
			return svcerr.Wrap(core.ErrAppProjectDeleted)
		}
		return svcerr.NotFound("project")
	}
	switch _, err := authz.ReadProjectAccess(authz.WithViewerReads(ctx), userID, project); {
	case err == nil:
		return svcerr.PermissionDenied("this app is in someone else's project; only they can move it")
	case errors.Is(err, authz.ErrMembershipUnavailable):
		return membershipUnavailable(err)
	default:
		return svcerr.NotFound("project")
	}
}

// refuseAnotherOrgsProject says why when the project the caller is moving the
// app from is their own in another org than the target's: an app stays in its
// org. nil otherwise.
func (s *Service) refuseAnotherOrgsProject(ctx context.Context, userID, orgID, projectID string) error {
	if projectID == "" {
		return nil
	}
	project, err := s.projectRow(ctx, projectID)
	if err != nil {
		return err
	}
	if !authz.CanManageProject(ctx, userID, project) || (project.OrgID != nil && *project.OrgID == orgID) {
		return nil
	}
	return svcerr.FailedPrecondition("an app stays in its organization; pick a project of the organization that has it")
}

// requireOrgApp refuses a name the org has no app of, read as the caller: a
// link is never written for an app that is not there.
func (s *Service) requireOrgApp(ctx context.Context, bearer, orgID, name string) error {
	readCtx, cancel := context.WithTimeout(ctx, moveFactsTimeout)
	defer cancel()
	apps, err := s.deps.Apps.ListHostedApps(readCtx, bearer, orgID)
	switch {
	case errors.Is(err, controlplane.ErrHostedAppsDenied):
		return svcerr.PermissionDenied("you may not read the organization's apps; ask an owner of the organization for access to its deployments")
	case err != nil:
		logging.WarnContext(ctx, "could not read the org's apps to move one", "error", err, "org_id", orgID, "app", name)
		return svcerr.WithCause(svcerr.Unavailable("could not read the organization's apps; try again"), err)
	}
	if !slices.ContainsFunc(apps, func(a controlplane.HostedApp) bool { return a.Name == name }) {
		return svcerr.NotFound("app")
	}
	return nil
}

func membershipUnavailable(err error) error {
	return svcerr.WithCause(svcerr.Unavailable("could not verify organization membership; try again"), err)
}
