package gtm

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// UpdatePositioning implements the UpdatePositioning RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=gtm.UpdatePositioning
func (s *Service) UpdatePositioning(
	ctx context.Context,
	req *connect.Request[pb.UpdatePositioningRequest],
) (*connect.Response[pb.UpdatePositioningResponse], error) {
	return nil, svcerr.Unimplemented("UpdatePositioning is not implemented yet")
}
