package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// ListWorkComments lists a task's or goal's comments, oldest first.
func (s *Service) ListWorkComments(
	ctx context.Context,
	req *connect.Request[pb.ListWorkCommentsRequest],
) (*connect.Response[pb.ListWorkCommentsResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	page, err := s.deps.Domain.ListComments(ctx, actor, work.ListCommentsInput{
		TaskID: req.Msg.GetTaskId(), GoalID: req.Msg.GetGoalId(),
		Page: work.PageInput{PageSize: req.Msg.GetPageSize(), PageToken: req.Msg.GetPageToken()},
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.ListWorkCommentsResponse{
		Comments: convert(page.Comments, commentProto), NextPageToken: page.NextPageToken, TotalCount: page.TotalCount,
	}), nil
}
