package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// ListWorkGoals lists goals oldest first.
func (s *Service) ListWorkGoals(
	ctx context.Context,
	req *connect.Request[pb.ListWorkGoalsRequest],
) (*connect.Response[pb.ListWorkGoalsResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	page, err := s.deps.Domain.ListGoals(ctx, actor, work.ListGoalsInput{
		IncludeClosed: req.Msg.GetIncludeClosed(), TagID: req.Msg.GetTagId(),
		Page: work.PageInput{PageSize: req.Msg.GetPageSize(), PageToken: req.Msg.GetPageToken()},
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.ListWorkGoalsResponse{
		Goals: convert(page.Goals, goalProto), NextPageToken: page.NextPageToken, TotalCount: page.TotalCount,
	}), nil
}
