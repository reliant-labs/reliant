package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// DeleteWorkLane implements the DeleteWorkLane RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.DeleteWorkLane
func (s *Service) DeleteWorkLane(
	ctx context.Context,
	req *connect.Request[pb.DeleteWorkLaneRequest],
) (*connect.Response[pb.DeleteWorkLaneResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("DeleteWorkLane"))
}
