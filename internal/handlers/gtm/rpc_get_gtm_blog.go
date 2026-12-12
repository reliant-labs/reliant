package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetGtmBlog returns the org's hosted blog and whether this deployment can
// host one (Service.GetBlog).
func (s *Service) GetGtmBlog(
	ctx context.Context,
	req *connect.Request[pb.GetGtmBlogRequest],
) (*connect.Response[pb.GetGtmBlogResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	st, err := s.deps.Service.GetBlog(ctx, a)
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.GetGtmBlogResponse{Blog: blogOut(st.Blog), Available: st.Available}), nil
}
