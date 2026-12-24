package memories

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// MarkReviewShown records that the caller's review for local_date reached
// them (memory.Service.MarkReviewShown): their own receipt, nobody else's.
func (s *Service) MarkReviewShown(
	ctx context.Context,
	req *connect.Request[pb.MarkReviewShownRequest],
) (*connect.Response[pb.MarkReviewShownResponse], error) {
	c, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	day, err := localDate(req.Msg.GetLocalDate())
	if err != nil {
		return nil, err
	}
	if err := s.deps.Memory.MarkReviewShown(ctx, c.userID, day); err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.MarkReviewShownResponse{}), nil
}
