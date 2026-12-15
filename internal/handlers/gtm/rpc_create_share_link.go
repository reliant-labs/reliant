package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// CreateShareLink makes a share link to an item or an asset
// (Service.CreateShareLink) and returns its url, once.
func (s *Service) CreateShareLink(
	ctx context.Context,
	req *connect.Request[pb.CreateShareLinkRequest],
) (*connect.Response[pb.CreateShareLinkResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	expires, err := timeIn("expires_at", m.GetExpiresAt())
	if err != nil {
		return nil, wireErr(err)
	}
	link, err := s.deps.Service.CreateShareLink(ctx, a, gtmsvc.CreateShareLinkInput{
		ItemID:             m.GetItemId(),
		AssetID:            m.GetAssetId(),
		RecipientContactID: m.GetRecipientContactId(),
		Label:              m.GetLabel(),
		ExpiresAt:          expires,
		AllowDownload:      m.AllowDownload,
		NotifyOnView:       m.NotifyOnView,
		Activate:           m.GetActivate(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.CreateShareLinkResponse{Link: shareLinkOut(link)}), nil
}
