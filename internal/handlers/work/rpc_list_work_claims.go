package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// ListWorkClaims lists active claims.
func (s *Service) ListWorkClaims(
	ctx context.Context,
	req *connect.Request[pb.ListWorkClaimsRequest],
) (*connect.Response[pb.ListWorkClaimsResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	page, err := s.deps.Domain.ListClaims(ctx, actor, work.ListClaimsInput{
		TaskID: req.Msg.GetTaskId(),
		Page:   work.PageInput{PageSize: req.Msg.GetPageSize(), PageToken: req.Msg.GetPageToken()},
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.ListWorkClaimsResponse{
		Claims: convert(page.Claims, claimProto), NextPageToken: page.NextPageToken, TotalCount: page.TotalCount,
	}), nil
}
