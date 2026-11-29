package gtm

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListAssets implements the ListAssets RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=gtm.ListAssets
func (s *Service) ListAssets(
	ctx context.Context,
	req *connect.Request[pb.ListAssetsRequest],
) (*connect.Response[pb.ListAssetsResponse], error) {
	return nil, svcerr.Unimplemented("ListAssets is not implemented yet")
}
