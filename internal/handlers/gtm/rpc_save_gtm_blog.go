package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// SaveGtmBlog sets the org's hosted blog up or edits it (Service.SaveBlog).
// A person's act.
func (s *Service) SaveGtmBlog(
	ctx context.Context,
	req *connect.Request[pb.SaveGtmBlogRequest],
) (*connect.Response[pb.SaveGtmBlogResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	b, err := s.deps.Service.SaveBlog(ctx, a, gtmsvc.SaveBlogInput{
		ExpectedRevision: m.GetExpectedRevision(),
		Title:            m.GetTitle(),
		Description:      m.GetDescription(),
		Author:           m.GetAuthor(),
		ChannelID:        m.GetChannelId(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.SaveGtmBlogResponse{Blog: blogOut(&b)}), nil
}
