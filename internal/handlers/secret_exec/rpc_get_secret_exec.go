// Copyright (c) 2025 Reliant Labs
package secret_exec

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetSecretExec implements SecretExecService.
func (s *Service) GetSecretExec(ctx context.Context, req *connect.Request[reliantv1.GetSecretExecRequest]) (*connect.Response[reliantv1.GetSecretExecResponse], error) {
	userID, daemonID, err := callerMachine(ctx)
	if err != nil {
		return nil, err
	}
	a, _, cli, err := s.ownCard(ctx, userID, daemonID, req.Msg.GetApprovalId())
	if err != nil {
		return nil, err
	}
	if a.Status == int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING) && !time.Now().Before(cli.ExpiresAt) {
		if _, err := s.deps.Closer.ResolvePendingApproval(ctx, a.ID, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_EXPIRED),
			"No one answered before the request's time limit; nothing was approved.", "timeout"); err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to close the expired card"))
		}
		if a, err = s.deps.Approvals.GetApproval(ctx, a.ID); err != nil || a == nil {
			return nil, svcerr.Internal("failed to read the approval")
		}
	}
	status, err := s.status(ctx, a)
	if err != nil {
		return nil, err
	}
	out := &reliantv1.GetSecretExecResponse{Status: status}
	if a.DenialReason != nil {
		out.Reason = *a.DenialReason
	}
	return connect.NewResponse(out), nil
}
