package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetWorkAccess implements the GetWorkAccess RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.GetWorkAccess
func (s *Service) GetWorkAccess(
	ctx context.Context,
	req *connect.Request[pb.GetWorkAccessRequest],
) (*connect.Response[pb.GetWorkAccessResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("GetWorkAccess"))
}
