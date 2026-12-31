package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// ListWorkTasks lists tasks in claim order.
func (s *Service) ListWorkTasks(
	ctx context.Context,
	req *connect.Request[pb.ListWorkTasksRequest],
) (*connect.Response[pb.ListWorkTasksResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	page, err := s.deps.Domain.ListTasks(ctx, actor, work.ListTasksInput{
		Filter: taskFilter(req.Msg),
		Page:   work.PageInput{PageSize: req.Msg.GetPageSize(), PageToken: req.Msg.GetPageToken()},
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.ListWorkTasksResponse{
		Tasks: convert(page.Tasks, taskProto), NextPageToken: page.NextPageToken, TotalCount: page.TotalCount,
	}), nil
}
