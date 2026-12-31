package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// UpdateWorkTag implements the UpdateWorkTag RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.UpdateWorkTag
func (s *Service) UpdateWorkTag(
	ctx context.Context,
	req *connect.Request[pb.UpdateWorkTagRequest],
) (*connect.Response[pb.UpdateWorkTagResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("UpdateWorkTag"))
}
