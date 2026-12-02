package engine_run

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// GetRun implements the GetRun RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=engine_run.GetRun
func (s *Service) GetRun(
	ctx context.Context,
	req *connect.Request[pb.GetRunRequest],
) (*connect.Response[pb.GetRunResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("GetRun"))
}
