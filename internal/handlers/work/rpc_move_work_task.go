package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// MoveWorkTask implements the MoveWorkTask RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.MoveWorkTask
func (s *Service) MoveWorkTask(
	ctx context.Context,
	req *connect.Request[pb.MoveWorkTaskRequest],
) (*connect.Response[pb.MoveWorkTaskResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("MoveWorkTask"))
}
