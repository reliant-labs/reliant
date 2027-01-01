package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// ListWorkEvents is history, newest first.
func (s *Service) ListWorkEvents(
	ctx context.Context,
	req *connect.Request[pb.ListWorkEventsRequest],
) (*connect.Response[pb.ListWorkEventsResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	page, err := s.deps.Domain.ListEvents(ctx, actor, work.ListEventsInput{
		TaskID: req.Msg.GetTaskId(), GoalID: req.Msg.GetGoalId(),
		Page: work.PageInput{PageSize: req.Msg.GetPageSize(), PageToken: req.Msg.GetPageToken()},
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	events, err := eventsProto(page.Events)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.ListWorkEventsResponse{
		Events: events, NextPageToken: page.NextPageToken, TotalCount: page.TotalCount,
	}), nil
}
