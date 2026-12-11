// Copyright (c) 2025 Reliant Labs
package secret_exec

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// CancelSecretExec implements SecretExecService.
func (s *Service) CancelSecretExec(ctx context.Context, req *connect.Request[reliantv1.CancelSecretExecRequest]) (*connect.Response[reliantv1.CancelSecretExecResponse], error) {
	userID, daemonID, err := callerMachine(ctx)
	if err != nil {
		return nil, err
	}
	a, _, _, err := s.ownCard(ctx, userID, daemonID, req.Msg.GetApprovalId())
	if err != nil {
		return nil, err
	}
	closed, err := s.deps.Closer.ResolvePendingApproval(ctx, a.ID, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_CANCELLED),
		"The command that asked stopped waiting; nothing was approved.", "cli_cancelled")
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to close the card"))
	}
	return connect.NewResponse(&reliantv1.CancelSecretExecResponse{Cancelled: closed}), nil
}
