package project

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/projectproto"
)

// GetProject retrieves a project by ID
func (s *Service) GetProject(
	ctx context.Context,
	req *connect.Request[reliantv1.GetProjectRequest],
) (*connect.Response[reliantv1.GetProjectResponse], error) {
	userID := auth.MustGetUserID(ctx)

	if err := s.projectBelongsToUser(ctx, req.Msg.ProjectId, userID); err != nil {
		// A viewer of a shared project reads its card, in the viewer's shape
		// (no path).
		viewing := authz.WithViewerReads(ctx)
		if shared, getErr := s.deps.ProjectRows.GetProject(viewing, req.Msg.ProjectId); getErr == nil {
			// Not the owner here, so a readable answer is a viewer's: it is
			// shaped for one whatever the decision says.
			if _, denied := authz.ReadProjectAccess(viewing, userID, shared); denied == nil {
				return connect.NewResponse(&reliantv1.GetProjectResponse{Project: projectproto.ForViewer(s.projectToProto(shared))}), nil
			}
		}
		return nil, err
	}

	project, err := s.deps.ProjectRows.GetProject(ctx, req.Msg.ProjectId)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get project"))
	}

	// A read only: it serves the stored row and changes nothing
	// (NO_SIDE_EFFECTS). is_git_repo is kept true by the machines that hold a
	// checkout, which report it in their config sync
	// (ProjectConfigSnapshot.is_git_repo; ToolsDaemonService
	// reconcileSnapshotGitRepo), and "project opened" is the web app's event
	// (projectStore.selectProject), not a read's.
	return connect.NewResponse(&reliantv1.GetProjectResponse{
		Project: s.projectToProto(project),
	}), nil
}
