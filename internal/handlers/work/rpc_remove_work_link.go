package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// RemoveWorkLink removes a link.
func (s *Service) RemoveWorkLink(
	ctx context.Context,
	req *connect.Request[pb.RemoveWorkLinkRequest],
) (*connect.Response[pb.RemoveWorkLinkResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	if err := s.deps.Domain.RemoveLink(ctx, actor, req.Msg.GetLinkId()); err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.RemoveWorkLinkResponse{}), nil
}
