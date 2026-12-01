package engine_approval

import (
	"context"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// Decide approves or denies one approval as the end user the caller's
// session token is bound to, through reliant.v1's own resolution
// (Approvals.DecideAsEndUser), which admits nothing but that session token
// (D4) and only an approval of that end user's run.
func (s *Service) Decide(
	ctx context.Context,
	req *connect.Request[pb.DecideRequest],
) (*connect.Response[pb.DecideResponse], error) {
	if _, _, err := s.admit(ctx); err != nil {
		return nil, err
	}
	if err := validate(req.Msg); err != nil {
		return nil, err
	}
	approve := req.Msg.GetDecision() == pb.Decision_DECISION_APPROVE
	at, replayed, err := s.deps.Approvals.DecideAsEndUser(ctx, req.Msg.GetApprovalId(), approve,
		req.Msg.GetComment(), req.Msg.GetIdempotencyKey())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.DecideResponse{
		Decision: &pb.ApprovalDecision{
			ApprovalId: req.Msg.GetApprovalId(),
			Decision:   req.Msg.GetDecision(),
			Comment:    req.Msg.GetComment(),
			DecideTime: timestamppb.New(at),
		},
		Replayed: replayed,
	}), nil
}
