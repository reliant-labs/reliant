package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// CreateWorkGoal creates a goal.
func (s *Service) CreateWorkGoal(
	ctx context.Context,
	req *connect.Request[pb.CreateWorkGoalRequest],
) (*connect.Response[pb.CreateWorkGoalResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	goal, err := s.deps.Domain.CreateGoal(ctx, actor, work.CreateGoalInput{
		Title: req.Msg.GetTitle(), Description: req.Msg.GetDescription(), DoneWhen: req.Msg.GetDoneWhen(),
		OwnerUserID: req.Msg.GetOwnerUserId(), DueOn: req.Msg.GetDueOn(), ParentGoalID: req.Msg.GetParentGoalId(),
		TagIDs: req.Msg.GetTagIds(),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.CreateWorkGoalResponse{Goal: goalProto(goal)}), nil
}
