package engine_run

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// CancelRun implements the CancelRun RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=engine_run.CancelRun
func (s *Service) CancelRun(
	ctx context.Context,
	req *connect.Request[pb.CancelRunRequest],
) (*connect.Response[pb.CancelRunResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("CancelRun"))
}
