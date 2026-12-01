package engine_run

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// StreamRunEvents implements the StreamRunEvents server streaming RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=engine_run.StreamRunEvents
func (s *Service) StreamRunEvents(
	ctx context.Context,
	req *connect.Request[pb.StreamRunEventsRequest],
	stream *connect.ServerStream[pb.StreamRunEventsResponse],
) error {
	return svcerr.Wrap(svcerr.ScaffoldStub("StreamRunEvents"))
}
