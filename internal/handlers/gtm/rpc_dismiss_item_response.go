package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// DismissItemResponse is a person's "no response needed" on a sent email
// (Service.DismissItemResponse). A person's act only.
func (s *Service) DismissItemResponse(
	ctx context.Context,
	req *connect.Request[pb.DismissItemResponseRequest],
) (*connect.Response[pb.DismissItemResponseResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	state, err := s.deps.Service.DismissItemResponse(ctx, a, gtmsvc.DismissItemResponseInput{ItemID: m.GetItemId()})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.DismissItemResponseResponse{State: threadStateOut(state)}), nil
}
