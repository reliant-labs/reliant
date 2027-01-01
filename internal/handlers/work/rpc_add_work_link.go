package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// AddWorkLink links a task or a goal to something.
func (s *Service) AddWorkLink(
	ctx context.Context,
	req *connect.Request[pb.AddWorkLinkRequest],
) (*connect.Response[pb.AddWorkLinkResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	link, err := s.deps.Domain.AddLink(ctx, actor, work.AddLinkInput{
		TaskID: req.Msg.GetTaskId(), GoalID: req.Msg.GetGoalId(), Kind: linkKinds.domain(req.Msg.GetKind()),
		Ref: req.Msg.GetRef(), URL: req.Msg.GetUrl(), Title: req.Msg.GetTitle(),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.AddWorkLinkResponse{Link: linkProto(link)}), nil
}
