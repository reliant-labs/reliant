package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// MoveWorkTask moves a task to a lane and a place in it.
func (s *Service) MoveWorkTask(
	ctx context.Context,
	req *connect.Request[pb.MoveWorkTaskRequest],
) (*connect.Response[pb.MoveWorkTaskResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	task, err := s.deps.Domain.MoveTask(ctx, actor, work.MoveTaskInput{
		TaskID: req.Msg.GetTaskId(), ExpectedVersion: req.Msg.GetExpectedVersion(), LaneID: req.Msg.GetLaneId(),
		BeforeTaskID: req.Msg.GetBeforeTaskId(), AfterTaskID: req.Msg.GetAfterTaskId(),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.MoveWorkTaskResponse{Task: taskProto(task)}), nil
}
