package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// GetStyleGuides lists the org's style guides, broadest scope first.
func (s *Service) GetStyleGuides(
	ctx context.Context,
	req *connect.Request[pb.GetStyleGuidesRequest],
) (*connect.Response[pb.GetStyleGuidesResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	var scope gtmsvc.StyleScope
	if m.Scope != nil {
		scope = enumIn[gtmsvc.StyleScope](m.GetScope())
	}
	guides, err := s.deps.Service.GetStyleGuides(ctx, a, gtmsvc.GetStyleGuidesInput{Scope: scope})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.GetStyleGuidesResponse{Guides: styleGuidesOut(guides)}), nil
}
