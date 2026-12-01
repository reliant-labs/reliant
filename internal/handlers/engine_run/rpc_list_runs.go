package engine_run

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// ListRuns implements the ListRuns RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=engine_run.ListRuns
func (s *Service) ListRuns(
	ctx context.Context,
	req *connect.Request[pb.ListRunsRequest],
) (*connect.Response[pb.ListRunsResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("ListRuns"))
}
