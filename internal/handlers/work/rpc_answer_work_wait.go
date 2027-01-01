package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// AnswerWorkWait comments and clears a wait in one transaction.
func (s *Service) AnswerWorkWait(
	ctx context.Context,
	req *connect.Request[pb.AnswerWorkWaitRequest],
) (*connect.Response[pb.AnswerWorkWaitResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	wait, comment, err := s.deps.Domain.AnswerWait(ctx, actor, work.AnswerWaitInput{WaitID: req.Msg.GetWaitId(), Body: req.Msg.GetBody()})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.AnswerWorkWaitResponse{Wait: waitProto(wait), Comment: commentProto(comment)}), nil
}
