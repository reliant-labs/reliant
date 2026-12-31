package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// TakeOverWorkWait implements the TakeOverWorkWait RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.TakeOverWorkWait
func (s *Service) TakeOverWorkWait(
	ctx context.Context,
	req *connect.Request[pb.TakeOverWorkWaitRequest],
) (*connect.Response[pb.TakeOverWorkWaitResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("TakeOverWorkWait"))
}
