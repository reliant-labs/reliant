package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ActivateShareLink makes a DRAFT link serve (Service.ActivateShareLink):
// a person's act.
func (s *Service) ActivateShareLink(
	ctx context.Context,
	req *connect.Request[pb.ActivateShareLinkRequest],
) (*connect.Response[pb.ActivateShareLinkResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	link, err := s.deps.Service.ActivateShareLink(ctx, a, gtmsvc.ShareLinkRef{ID: m.GetId(), ExpectedRevision: m.GetExpectedRevision()})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.ActivateShareLinkResponse{Link: shareLinkOut(link)}), nil
}
