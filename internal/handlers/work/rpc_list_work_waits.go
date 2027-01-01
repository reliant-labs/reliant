package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// ListWorkWaits lists open waits.
func (s *Service) ListWorkWaits(
	ctx context.Context,
	req *connect.Request[pb.ListWorkWaitsRequest],
) (*connect.Response[pb.ListWorkWaitsResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	page, err := s.deps.Domain.ListWaits(ctx, actor, work.ListWaitsInput{
		Scope: waitScope(req.Msg.GetScope()),
		Page:  work.PageInput{PageSize: req.Msg.GetPageSize(), PageToken: req.Msg.GetPageToken()},
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.ListWorkWaitsResponse{
		Waits: convert(page.Waits, waitProto), NextPageToken: page.NextPageToken,
		TotalCount: page.TotalCount, TaskCount: page.TaskCount,
	}), nil
}
