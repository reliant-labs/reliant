package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetWorkGoal returns one goal with its links and newest comments.
func (s *Service) GetWorkGoal(
	ctx context.Context,
	req *connect.Request[pb.GetWorkGoalRequest],
) (*connect.Response[pb.GetWorkGoalResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	got, err := s.deps.Domain.GetGoal(ctx, actor, req.Msg.GetGoalId())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.GetWorkGoalResponse{
		Goal: goalProto(got.Goal), Links: convert(got.Links, linkProto),
		Comments: convert(got.Comments, commentProto), CommentCount: got.CommentCount,
	}), nil
}
