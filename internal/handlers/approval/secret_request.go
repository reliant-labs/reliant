// Copyright (c) 2025 Reliant Labs
package approval

import (
	"context"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
)

// A secret-request card stands for a control-plane credential request
// (internal/secretrequests): a workflow asks to use a secret of the hosted
// secret store. control-plane owns it and a person decides it there, as
// themselves; Approve and Deny on the card record that decision, read back
// from control-plane, and never make it. Only an owner or admin of the
// request's organization may; the chat's owner as such may not.

// reconcileSecretRequestCard closes id when it is a secret-request card.
// handled is false for any other approval, which the caller resolves as
// before.
func (s *Service) reconcileSecretRequestCard(ctx context.Context, id string, approve bool) (handled bool, err error) {
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return false, nil
	}
	// The credential is judged before anything is read, as resolveApprovals
	// does: a refused caller reads nothing.
	if err := auth.RequireApprovalDecider(ctx, "decide an approval"); err != nil {
		return false, nil
	}
	if s.deps.SecretRequests == nil {
		a, err := s.deps.Approvals.GetApproval(ctx, id)
		if err != nil || a == nil || a.SecretRequestCard() == nil {
			return false, nil //nolint:nilerr // not a card this path decides; the caller's own read reports it
		}
		return true, svcerr.FailedPrecondition("secret requests cannot be decided on this server")
	}
	return s.deps.SecretRequests.Reconcile(ctx, userID, id, approve)
}

// withoutSecretRequestCards is ids without the secret-request cards among
// them, and one of those it held back (nil when none).
func withoutSecretRequestCards(ctx context.Context, s *Service, ids []string) ([]string, *db.Approval) {
	kept := make([]string, 0, len(ids))
	var held *db.Approval
	for _, id := range ids {
		a, err := s.deps.Approvals.GetApproval(ctx, id)
		if err == nil && a != nil && a.SecretRequestCard() != nil {
			held = a
			continue
		}
		kept = append(kept, id)
	}
	return kept, held
}
