package light_tool

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListLightTools implements the ListLightTools RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=light_tool.ListLightTools
func (s *Service) ListLightTools(
	ctx context.Context,
	req *connect.Request[pb.ListLightToolsRequest],
) (*connect.Response[pb.ListLightToolsResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("ListLightTools"))
}
