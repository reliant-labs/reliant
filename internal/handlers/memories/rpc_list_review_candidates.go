package memories

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/memory"
)

// ListReviewCandidates is the caller's weekly memory review
// (memory.Service.ListReviewCandidates): their own facts and the proposals
// they may approve, never anyone else's.
func (s *Service) ListReviewCandidates(
	ctx context.Context,
	req *connect.Request[pb.ListReviewCandidatesRequest],
) (*connect.Response[pb.ListReviewCandidatesResponse], error) {
	c, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	day, err := localDate(req.Msg.GetLocalDate())
	if err != nil {
		return nil, err
	}
	if req.Msg.GetMaxItems() < 0 {
		return nil, svcerr.InvalidArgument("max_items is not negative")
	}
	set, err := s.deps.Memory.ListReviewCandidates(ctx, memory.ReviewRequest{
		ActorUserID: c.userID, LocalDate: day, Force: req.Msg.GetForce(), MaxItems: int(req.Msg.GetMaxItems()),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(toReviewSet(set)), nil
}
