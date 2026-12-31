package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// AddWorkComment comments on a task or a goal.
func (s *Service) AddWorkComment(
	ctx context.Context,
	req *connect.Request[pb.AddWorkCommentRequest],
) (*connect.Response[pb.AddWorkCommentResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	comment, err := s.deps.Domain.AddComment(ctx, actor, work.AddCommentInput{TaskID: req.Msg.GetTaskId(), GoalID: req.Msg.GetGoalId(), Body: req.Msg.GetBody()})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.AddWorkCommentResponse{Comment: commentProto(comment)}), nil
}
