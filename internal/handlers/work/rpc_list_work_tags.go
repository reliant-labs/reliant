package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListWorkTags implements the ListWorkTags RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.ListWorkTags
func (s *Service) ListWorkTags(
	ctx context.Context,
	req *connect.Request[pb.ListWorkTagsRequest],
) (*connect.Response[pb.ListWorkTagsResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("ListWorkTags"))
}
