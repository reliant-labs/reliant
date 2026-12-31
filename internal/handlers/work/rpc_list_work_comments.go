package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListWorkComments implements the ListWorkComments RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.ListWorkComments
func (s *Service) ListWorkComments(
	ctx context.Context,
	req *connect.Request[pb.ListWorkCommentsRequest],
) (*connect.Response[pb.ListWorkCommentsResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("ListWorkComments"))
}
