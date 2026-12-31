package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// CreateWorkGoal implements the CreateWorkGoal RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.CreateWorkGoal
func (s *Service) CreateWorkGoal(
	ctx context.Context,
	req *connect.Request[pb.CreateWorkGoalRequest],
) (*connect.Response[pb.CreateWorkGoalResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("CreateWorkGoal"))
}
