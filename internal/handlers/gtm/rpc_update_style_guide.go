package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpdateStyleGuide creates or replaces the org's guide for one scope; a
// person's act.
func (s *Service) UpdateStyleGuide(
	ctx context.Context,
	req *connect.Request[pb.UpdateStyleGuideRequest],
) (*connect.Response[pb.UpdateStyleGuideResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.UpdateStyleGuide(ctx, a, gtmsvc.UpdateStyleGuideInput{
		Scope:            enumIn[gtmsvc.StyleScope](m.GetScope()),
		ScopeRef:         m.GetScopeRef(),
		ExpectedRevision: m.GetExpectedRevision(),
		GuideMD:          m.GetGuideMd(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpdateStyleGuideResponse{Guide: styleGuideOut(res.Guide), Created: res.Created}), nil
}
