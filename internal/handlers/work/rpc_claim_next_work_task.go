package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// ClaimNextWorkTask claims the next claimable task; both fields are unset when there is none.
func (s *Service) ClaimNextWorkTask(
	ctx context.Context,
	req *connect.Request[pb.ClaimNextWorkTaskRequest],
) (*connect.Response[pb.ClaimNextWorkTaskResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	got, err := s.deps.Domain.ClaimNext(ctx, actor, work.ClaimNextInput{Role: req.Msg.GetRole(), Filter: work.TaskFilter{
		Categories: convert(req.Msg.GetCategories(), categories.domain), LaneIDs: req.Msg.GetLaneIds(),
		GoalID: req.Msg.GetGoalId(), TagID: req.Msg.GetTagId(), ProjectIDs: req.Msg.GetProjectIds(),
	}})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	out := &pb.ClaimNextWorkTaskResponse{}
	if got != nil {
		out.Claim, out.Task = claimProto(got.Claim), taskProto(got.Task)
	}
	return connect.NewResponse(out), nil
}
