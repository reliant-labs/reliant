package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// GetWorkTask returns one task by id or number.
func (s *Service) GetWorkTask(
	ctx context.Context,
	req *connect.Request[pb.GetWorkTaskRequest],
) (*connect.Response[pb.GetWorkTaskResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	got, err := s.deps.Domain.GetTask(ctx, actor, work.GetTaskInput{TaskID: req.Msg.GetTaskId(), Number: req.Msg.GetNumber()})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.GetWorkTaskResponse{
		Task: taskProto(got.Task), Links: convert(got.Links, linkProto), Comments: convert(got.Comments, commentProto),
		CommentCount: got.CommentCount, Claims: convert(got.Claims, claimProto),
	}), nil
}
