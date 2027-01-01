package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// UpdateWorkGoal changes the fields that are set.
func (s *Service) UpdateWorkGoal(
	ctx context.Context,
	req *connect.Request[pb.UpdateWorkGoalRequest],
) (*connect.Response[pb.UpdateWorkGoalResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	goal, err := s.deps.Domain.UpdateGoal(ctx, actor, work.UpdateGoalInput{
		GoalID: req.Msg.GetGoalId(), ExpectedVersion: req.Msg.GetExpectedVersion(),
		Title: req.Msg.Title, Description: req.Msg.Description, DoneWhen: req.Msg.DoneWhen,
		OwnerUserID: req.Msg.OwnerUserId, DueOn: req.Msg.DueOn, ParentGoalID: req.Msg.ParentGoalId,
		Closed: req.Msg.Closed, TagIDs: idList(req.Msg.GetTagIds()),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.UpdateWorkGoalResponse{Goal: goalProto(goal)}), nil
}
