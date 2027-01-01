package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// UpdateWorkTask changes the fields that are set.
func (s *Service) UpdateWorkTask(
	ctx context.Context,
	req *connect.Request[pb.UpdateWorkTaskRequest],
) (*connect.Response[pb.UpdateWorkTaskResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	in := work.UpdateTaskInput{
		TaskID: req.Msg.GetTaskId(), ExpectedVersion: req.Msg.GetExpectedVersion(),
		Title: req.Msg.Title, Description: req.Msg.Description, DoneWhen: req.Msg.DoneWhen, GoalID: req.Msg.GoalId,
		Assignee: assigneeDomain(req.Msg.GetAssignee()),
		TagIDs:   idList(req.Msg.GetTagIds()), ProjectIDs: idList(req.Msg.GetProjectIds()),
	}
	if req.Msg.Priority != nil {
		// Set, so it names a priority: "none" has its own value.
		p := priorities.domain(req.Msg.GetPriority())
		if p == "" {
			p = unknown
		}
		in.Priority = &p
	}
	task, err := s.deps.Domain.UpdateTask(ctx, actor, in)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.UpdateWorkTaskResponse{Task: taskProto(task)}), nil
}
