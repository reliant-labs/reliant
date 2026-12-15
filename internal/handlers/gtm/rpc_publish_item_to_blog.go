package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// PublishItemToBlog is a person's press publishing an approved long post to
// the org's hosted blog (Service.PublishItemToBlog).
func (s *Service) PublishItemToBlog(
	ctx context.Context,
	req *connect.Request[pb.PublishItemToBlogRequest],
) (*connect.Response[pb.PublishItemToBlogResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	item, pub, blog, err := s.deps.Service.PublishItemToBlog(ctx, a, gtmsvc.PublishItemToBlogInput{
		ItemID: m.GetId(), ExpectedRevision: m.ExpectedRevision,
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.PublishItemToBlogResponse{Item: itemOut(item), Publication: publicationOut(&pub), Blog: blogOut(&blog)}), nil
}
