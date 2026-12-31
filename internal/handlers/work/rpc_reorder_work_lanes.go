package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ReorderWorkLanes implements the ReorderWorkLanes RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.ReorderWorkLanes
func (s *Service) ReorderWorkLanes(
	ctx context.Context,
	req *connect.Request[pb.ReorderWorkLanesRequest],
) (*connect.Response[pb.ReorderWorkLanesResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("ReorderWorkLanes"))
}
