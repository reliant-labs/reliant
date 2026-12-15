package project

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// SetProjectTags replaces a project's tags. Its owner may set them, and so
// may an owner or admin of its org while the project is shared with the org
// (authz.ProjectTagsDenial); anyone else, a viewer of a shared project
// included, gets NOT_FOUND.
func (s *Service) SetProjectTags(
	ctx context.Context,
	req *connect.Request[pb.SetProjectTagsRequest],
) (*connect.Response[pb.SetProjectTagsResponse], error) {
	userID := auth.MustGetUserID(ctx)
	project, err := s.deps.ProjectRows.GetProject(ctx, req.Msg.GetProjectId())
	if err != nil && !errors.Is(err, svcerr.ErrNotFound) {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to load the project"))
	}
	if err := authz.ProjectTagsDenial(ctx, userID, project); err != nil {
		if errors.Is(err, authz.ErrMembershipUnavailable) {
			return nil, svcerr.WithCause(svcerr.Unavailable("could not verify organization membership; try again"), err)
		}
		return nil, svcerr.NotFound("project")
	}
	if project.SystemGeneralChat {
		return nil, svcerr.FailedPrecondition("regular chats are not a project")
	}
	tags, err := core.NormalizeProjectTags(req.Msg.GetTags())
	if err != nil {
		return nil, svcerr.InvalidArgument(err.Error())
	}
	if s.deps.Tags == nil {
		return nil, svcerr.Unimplemented("project tags are not available here")
	}
	if err := s.deps.Tags.SetProjectTagsIfAuthorized(ctx, project, tags); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to set the project's tags"))
	}
	return connect.NewResponse(&pb.SetProjectTagsResponse{Tags: tags}), nil
}
