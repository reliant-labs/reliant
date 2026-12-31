package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// AnswerWorkWait implements the AnswerWorkWait RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.AnswerWorkWait
func (s *Service) AnswerWorkWait(
	ctx context.Context,
	req *connect.Request[pb.AnswerWorkWaitRequest],
) (*connect.Response[pb.AnswerWorkWaitResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("AnswerWorkWait"))
}
