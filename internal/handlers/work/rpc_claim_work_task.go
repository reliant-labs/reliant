package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// ClaimWorkTask claims a role on a task.
func (s *Service) ClaimWorkTask(
	ctx context.Context,
	req *connect.Request[pb.ClaimWorkTaskRequest],
) (*connect.Response[pb.ClaimWorkTaskResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	got, err := s.deps.Domain.Claim(ctx, actor, work.ClaimInput{TaskID: req.Msg.GetTaskId(), Role: req.Msg.GetRole()})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.ClaimWorkTaskResponse{Claim: claimProto(got.Claim), Task: taskProto(got.Task)}), nil
}
