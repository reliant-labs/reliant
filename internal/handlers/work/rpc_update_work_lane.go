package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// UpdateWorkLane implements the UpdateWorkLane RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.UpdateWorkLane
func (s *Service) UpdateWorkLane(
	ctx context.Context,
	req *connect.Request[pb.UpdateWorkLaneRequest],
) (*connect.Response[pb.UpdateWorkLaneResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("UpdateWorkLane"))
}
