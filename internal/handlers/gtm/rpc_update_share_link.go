package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpdateShareLink changes a link's label or expiry, or re-snapshots an
// active item link (Service.UpdateShareLink): a person's act.
func (s *Service) UpdateShareLink(
	ctx context.Context,
	req *connect.Request[pb.UpdateShareLinkRequest],
) (*connect.Response[pb.UpdateShareLinkResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	expires, err := timeIn("expires_at", m.GetExpiresAt())
	if err != nil {
		return nil, wireErr(err)
	}
	link, err := s.deps.Service.UpdateShareLink(ctx, a, gtmsvc.UpdateShareLinkInput{
		ID:               m.GetId(),
		ExpectedRevision: m.GetExpectedRevision(),
		Label:            m.Label,
		ExpiresAt:        expires,
		ClearExpiresAt:   m.GetClearExpiresAt(),
		Resnapshot:       m.GetResnapshot(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpdateShareLinkResponse{Link: shareLinkOut(link)}), nil
}
