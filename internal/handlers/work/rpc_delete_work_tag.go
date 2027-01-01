package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// DeleteWorkTag removes a tag with no child tags.
func (s *Service) DeleteWorkTag(
	ctx context.Context,
	req *connect.Request[pb.DeleteWorkTagRequest],
) (*connect.Response[pb.DeleteWorkTagResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	if err := s.deps.Domain.DeleteTag(ctx, actor, req.Msg.GetTagId()); err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.DeleteWorkTagResponse{}), nil
}
