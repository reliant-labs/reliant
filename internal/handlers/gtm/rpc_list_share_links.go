package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListShareLinks lists the links to an item or an asset, newest first,
// without their urls.
func (s *Service) ListShareLinks(
	ctx context.Context,
	req *connect.Request[pb.ListShareLinksRequest],
) (*connect.Response[pb.ListShareLinksResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.ListShareLinks(ctx, a, gtmsvc.ListShareLinksInput{
		ItemID:    m.GetItemId(),
		AssetID:   m.GetAssetId(),
		PageSize:  int(m.GetPageSize()),
		PageToken: m.GetPageToken(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.ListShareLinksResponse{Links: shareLinksOut(res.Links), NextPageToken: res.NextPageToken}), nil
}
