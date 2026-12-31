package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// UpdateWorkGoal implements the UpdateWorkGoal RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.UpdateWorkGoal
func (s *Service) UpdateWorkGoal(
	ctx context.Context,
	req *connect.Request[pb.UpdateWorkGoalRequest],
) (*connect.Response[pb.UpdateWorkGoalResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("UpdateWorkGoal"))
}
