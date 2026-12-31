package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// CreateWorkTask implements the CreateWorkTask RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.CreateWorkTask
func (s *Service) CreateWorkTask(
	ctx context.Context,
	req *connect.Request[pb.CreateWorkTaskRequest],
) (*connect.Response[pb.CreateWorkTaskResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("CreateWorkTask"))
}
