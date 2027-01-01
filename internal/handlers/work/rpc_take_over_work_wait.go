package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// TakeOverWorkWait takes a blocked task over.
func (s *Service) TakeOverWorkWait(
	ctx context.Context,
	req *connect.Request[pb.TakeOverWorkWaitRequest],
) (*connect.Response[pb.TakeOverWorkWaitResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	got, err := s.deps.Domain.TakeOverWait(ctx, actor, req.Msg.GetWaitId())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.TakeOverWorkWaitResponse{Claim: claimProto(got.Claim), Task: taskProto(got.Task)}), nil
}
