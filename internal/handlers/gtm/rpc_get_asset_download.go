package gtm

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetAssetDownload implements the GetAssetDownload RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=gtm.GetAssetDownload
func (s *Service) GetAssetDownload(
	ctx context.Context,
	req *connect.Request[pb.GetAssetDownloadRequest],
) (*connect.Response[pb.GetAssetDownloadResponse], error) {
	return nil, svcerr.Unimplemented("GetAssetDownload is not implemented yet")
}
