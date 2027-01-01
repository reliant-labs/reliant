package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// CreateWorkTask creates a task.
func (s *Service) CreateWorkTask(
	ctx context.Context,
	req *connect.Request[pb.CreateWorkTaskRequest],
) (*connect.Response[pb.CreateWorkTaskResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	task, err := s.deps.Domain.CreateTask(ctx, actor, work.CreateTaskInput{
		Title: req.Msg.GetTitle(), Description: req.Msg.GetDescription(), DoneWhen: req.Msg.GetDoneWhen(),
		LaneID: req.Msg.GetLaneId(), Priority: priorities.domain(req.Msg.GetPriority()), GoalID: req.Msg.GetGoalId(),
		Assignee: assigneeDomain(req.Msg.GetAssignee()), TagIDs: req.Msg.GetTagIds(), ProjectIDs: req.Msg.GetProjectIds(),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.CreateWorkTaskResponse{Task: taskProto(task)}), nil
}
