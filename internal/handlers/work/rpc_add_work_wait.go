package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// AddWorkWait sets a task waiting.
func (s *Service) AddWorkWait(
	ctx context.Context,
	req *connect.Request[pb.AddWorkWaitRequest],
) (*connect.Response[pb.AddWorkWaitResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	wait, err := s.deps.Domain.AddWait(ctx, actor, work.AddWaitInput{
		TaskID: req.Msg.GetTaskId(), Kind: waitKinds.domain(req.Msg.GetKind()), OnTaskID: req.Msg.GetOnTaskId(),
		OnUserID: req.Msg.GetOnUserId(), Note: req.Msg.GetNote(),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.AddWorkWaitResponse{Wait: waitProto(wait)}), nil
}
