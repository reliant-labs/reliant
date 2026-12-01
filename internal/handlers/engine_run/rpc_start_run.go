package engine_run

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// StartRun implements the StartRun RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=engine_run.StartRun
func (s *Service) StartRun(
	ctx context.Context,
	req *connect.Request[pb.StartRunRequest],
) (*connect.Response[pb.StartRunResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("StartRun"))
}
