package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// DeleteWorkTag implements the DeleteWorkTag RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.DeleteWorkTag
func (s *Service) DeleteWorkTag(
	ctx context.Context,
	req *connect.Request[pb.DeleteWorkTagRequest],
) (*connect.Response[pb.DeleteWorkTagResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("DeleteWorkTag"))
}
