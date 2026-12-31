package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ClaimWorkTask implements the ClaimWorkTask RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.ClaimWorkTask
func (s *Service) ClaimWorkTask(
	ctx context.Context,
	req *connect.Request[pb.ClaimWorkTaskRequest],
) (*connect.Response[pb.ClaimWorkTaskResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("ClaimWorkTask"))
}
