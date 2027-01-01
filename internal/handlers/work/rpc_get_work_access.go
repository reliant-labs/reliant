package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetWorkAccess reports whether work is enabled for the org.
func (s *Service) GetWorkAccess(
	ctx context.Context,
	req *connect.Request[pb.GetWorkAccessRequest],
) (*connect.Response[pb.GetWorkAccessResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	enabled, err := s.deps.Domain.GetAccess(ctx, actor)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.GetWorkAccessResponse{Enabled: enabled}), nil
}
