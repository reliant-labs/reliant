package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ClearWorkWait clears a wait.
func (s *Service) ClearWorkWait(
	ctx context.Context,
	req *connect.Request[pb.ClearWorkWaitRequest],
) (*connect.Response[pb.ClearWorkWaitResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	wait, err := s.deps.Domain.ClearWait(ctx, actor, req.Msg.GetWaitId())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.ClearWorkWaitResponse{Wait: waitProto(wait)}), nil
}
