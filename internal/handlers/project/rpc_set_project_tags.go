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

// SetProjectTags replaces a project's tags. Whoever may change the project may
// set them (authz.CanWriteProject, UpdateProject's rule); anyone else, a
// viewer of a shared project included, gets NOT_FOUND.
func (s *Service) SetProjectTags(
	ctx context.Context,
	req *connect.Request[pb.SetProjectTagsRequest],
) (*connect.Response[pb.SetProjectTagsResponse], error) {
	userID := auth.MustGetUserID(ctx)
	project, err := s.deps.ProjectRows.GetProject(ctx, req.Msg.GetProjectId())
	if err != nil && !errors.Is(err, svcerr.ErrNotFound) {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to load the project"))
	}
	if !authz.CanWriteProject(ctx, userID, project) {
		return nil, svcerr.NotFound("project")
	}
	tags, err := core.NormalizeProjectTags(req.Msg.GetTags())
	if err != nil {
		return nil, svcerr.InvalidArgument(err.Error())
	}
	if s.deps.Tags == nil {
		return nil, svcerr.Unimplemented("project tags are not available here")
	}
	if err := s.deps.Tags.SetProjectTags(ctx, project.ID, tags); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to set the project's tags"))
	}
	return connect.NewResponse(&pb.SetProjectTagsResponse{Tags: tags}), nil
}
