package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// UpdateWorkTag changes the fields that are set.
func (s *Service) UpdateWorkTag(
	ctx context.Context,
	req *connect.Request[pb.UpdateWorkTagRequest],
) (*connect.Response[pb.UpdateWorkTagResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	tag, err := s.deps.Domain.UpdateTag(ctx, actor, work.UpdateTagInput{
		TagID: req.Msg.GetTagId(), Name: req.Msg.Name, ParentTagID: req.Msg.ParentTagId, Color: req.Msg.Color,
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.UpdateWorkTagResponse{Tag: tagProto(tag)}), nil
}
