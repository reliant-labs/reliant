package gtm

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListStrategies implements the ListStrategies RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=gtm.ListStrategies
func (s *Service) ListStrategies(
	ctx context.Context,
	req *connect.Request[pb.ListStrategiesRequest],
) (*connect.Response[pb.ListStrategiesResponse], error) {
	return nil, svcerr.Unimplemented("ListStrategies is not implemented yet")
}
