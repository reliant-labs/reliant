package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// CreateWorkTag adds a tag.
func (s *Service) CreateWorkTag(
	ctx context.Context,
	req *connect.Request[pb.CreateWorkTagRequest],
) (*connect.Response[pb.CreateWorkTagResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	tag, err := s.deps.Domain.CreateTag(ctx, actor, work.CreateTagInput{
		Name: req.Msg.GetName(), ParentTagID: req.Msg.GetParentTagId(), Color: req.Msg.GetColor(),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.CreateWorkTagResponse{Tag: tagProto(tag)}), nil
}
