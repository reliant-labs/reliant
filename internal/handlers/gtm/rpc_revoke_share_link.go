package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// RevokeShareLink stops a link for good (Service.RevokeShareLink): a
// person's act.
func (s *Service) RevokeShareLink(
	ctx context.Context,
	req *connect.Request[pb.RevokeShareLinkRequest],
) (*connect.Response[pb.RevokeShareLinkResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	link, err := s.deps.Service.RevokeShareLink(ctx, a, gtmsvc.ShareLinkRef{ID: m.GetId(), ExpectedRevision: m.GetExpectedRevision()})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.RevokeShareLinkResponse{Link: shareLinkOut(link)}), nil
}
