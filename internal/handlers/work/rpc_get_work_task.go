package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetWorkTask implements the GetWorkTask RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.GetWorkTask
func (s *Service) GetWorkTask(
	ctx context.Context,
	req *connect.Request[pb.GetWorkTaskRequest],
) (*connect.Response[pb.GetWorkTaskResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("GetWorkTask"))
}
