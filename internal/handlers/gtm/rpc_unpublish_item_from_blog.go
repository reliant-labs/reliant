package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// UnpublishItemFromBlog takes a post off the org's hosted blog
// (Service.UnpublishItemFromBlog). A person's act.
func (s *Service) UnpublishItemFromBlog(
	ctx context.Context,
	req *connect.Request[pb.UnpublishItemFromBlogRequest],
) (*connect.Response[pb.UnpublishItemFromBlogResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	item, pub, blog, err := s.deps.Service.UnpublishItemFromBlog(ctx, a, m.GetId())
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UnpublishItemFromBlogResponse{Item: itemOut(item), Publication: publicationOut(&pub), Blog: blogOut(&blog)}), nil
}
