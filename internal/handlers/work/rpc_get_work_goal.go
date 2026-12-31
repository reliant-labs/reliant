package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetWorkGoal implements the GetWorkGoal RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.GetWorkGoal
func (s *Service) GetWorkGoal(
	ctx context.Context,
	req *connect.Request[pb.GetWorkGoalRequest],
) (*connect.Response[pb.GetWorkGoalResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("GetWorkGoal"))
}
