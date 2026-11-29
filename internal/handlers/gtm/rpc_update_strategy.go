package gtm

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// UpdateStrategy implements the UpdateStrategy RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=gtm.UpdateStrategy
func (s *Service) UpdateStrategy(
	ctx context.Context,
	req *connect.Request[pb.UpdateStrategyRequest],
) (*connect.Response[pb.UpdateStrategyResponse], error) {
	return nil, svcerr.Unimplemented("UpdateStrategy is not implemented yet")
}
