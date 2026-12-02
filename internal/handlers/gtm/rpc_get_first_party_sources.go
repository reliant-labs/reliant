package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetFirstPartySources returns the org's own domains and repos; revision 0,
// with empty lists, when none are set.
func (s *Service) GetFirstPartySources(
	ctx context.Context,
	req *connect.Request[pb.GetFirstPartySourcesRequest],
) (*connect.Response[pb.GetFirstPartySourcesResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	f, err := s.deps.Service.GetFirstPartySources(ctx, a)
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.GetFirstPartySourcesResponse{Sources: firstPartySourcesOut(f)}), nil
}
