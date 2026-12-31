package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ClaimNextWorkTask implements the ClaimNextWorkTask RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.ClaimNextWorkTask
func (s *Service) ClaimNextWorkTask(
	ctx context.Context,
	req *connect.Request[pb.ClaimNextWorkTaskRequest],
) (*connect.Response[pb.ClaimNextWorkTaskResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("ClaimNextWorkTask"))
}
