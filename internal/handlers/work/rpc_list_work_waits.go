package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListWorkWaits implements the ListWorkWaits RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.ListWorkWaits
func (s *Service) ListWorkWaits(
	ctx context.Context,
	req *connect.Request[pb.ListWorkWaitsRequest],
) (*connect.Response[pb.ListWorkWaitsResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("ListWorkWaits"))
}
