package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// AddWorkComment implements the AddWorkComment RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.AddWorkComment
func (s *Service) AddWorkComment(
	ctx context.Context,
	req *connect.Request[pb.AddWorkCommentRequest],
) (*connect.Response[pb.AddWorkCommentResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("AddWorkComment"))
}
