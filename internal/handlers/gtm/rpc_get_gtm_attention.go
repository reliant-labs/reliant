package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetGtmAttention counts the org's GTM work that waits on a person. A caller
// GTM refuses gets the NotFound every other rpc answers, never a zero.
func (s *Service) GetGtmAttention(
	ctx context.Context,
	req *connect.Request[pb.GetGtmAttentionRequest],
) (*connect.Response[pb.GetGtmAttentionResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	n, err := s.deps.Service.GetAttention(ctx, a)
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.GetGtmAttentionResponse{
		InReview: int32(n.InReview), NeedsResponse: int32(n.NeedsResponse), SendsInDoubt: int32(n.SendsInDoubt),
		ProposedStrategies: int32(n.ProposedStrategies), NewSignals: int32(n.NewSignals),
	}), nil
}
