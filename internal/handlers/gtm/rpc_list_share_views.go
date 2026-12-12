package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListShareViews lists a link's recorded opens, newest first.
func (s *Service) ListShareViews(
	ctx context.Context,
	req *connect.Request[pb.ListShareViewsRequest],
) (*connect.Response[pb.ListShareViewsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.ListShareViews(ctx, a, gtmsvc.ListShareViewsInput{
		LinkID:    m.GetLinkId(),
		PageSize:  int(m.GetPageSize()),
		PageToken: m.GetPageToken(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.ListShareViewsResponse{Views: shareViewsOut(res.Views), NextPageToken: res.NextPageToken}), nil
}
