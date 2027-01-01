package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// FinishWorkClaim closes a claim.
func (s *Service) FinishWorkClaim(
	ctx context.Context,
	req *connect.Request[pb.FinishWorkClaimRequest],
) (*connect.Response[pb.FinishWorkClaimResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	claim, err := s.deps.Domain.FinishClaim(ctx, actor, work.FinishClaimInput{
		ClaimRef: work.ClaimRef{ClaimID: req.Msg.GetClaimId()},
		Outcome:  outcomes.domain(req.Msg.GetOutcome()), Reason: req.Msg.GetReason(),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.FinishWorkClaimResponse{Claim: claimProto(claim)}), nil
}
