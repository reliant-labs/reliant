package approval

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// Approve approves a pending approval request
func (s *Service) Approve(
	ctx context.Context,
	req *connect.Request[reliantv1.ApproveRequest],
) (*connect.Response[reliantv1.ApproveResponse], error) {
	if req.Msg.RequestId == "" {
		return nil, svcerr.InvalidArgument("request_id is required")
	}
	if handled, err := s.reconcileSecretRequestCard(ctx, req.Msg.RequestId, true); handled || err != nil {
		if err != nil {
			return nil, err
		}
		return connect.NewResponse(&reliantv1.ApproveResponse{Success: true, Message: "Recorded the decision"}), nil
	}
	if handled, err := s.decideConnectionGrantCard(ctx, req.Msg.RequestId, true); handled || err != nil {
		if err != nil {
			return nil, err
		}
		return connect.NewResponse(&reliantv1.ApproveResponse{Success: true, Message: "Request approved"}), nil
	}
	if _, _, _, err := s.resolveApprovals(ctx, []string{req.Msg.RequestId}, decision{approved: true, actionTaken: req.Msg.ActionTaken, connectionID: req.Msg.GetConnectionId(), changeGrants: singleChangeGrant(req.Msg.RequestId, req.Msg.GetChangeApprovalGrantId()), noticeGrant: req.Msg.GetStatusNoticeGrantId()}); err != nil {
		return nil, err
	}
	return connect.NewResponse(&reliantv1.ApproveResponse{
		Success: true,
		Message: "Request approved",
	}), nil
}
