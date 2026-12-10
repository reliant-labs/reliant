// Copyright (c) 2025 Reliant Labs
package approval

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// A connection-grant card is an access request for a host-pinned connection,
// raised in the chat of the run that was refused (internal/connectiongrants).
// Approve and Deny on it decide that request, as the person who administers
// the request's connection: the same checks, digest re-computation and
// transaction as ConnectionService.DecideConnectionGrantRequest. The chat's
// owner may see it, and decides it only when they administer the connection.

// decideConnectionGrantCard decides id when it is a connection-grant card.
// handled is false for any other approval, which the caller resolves as
// before. A credential that may not decide approvals is refused first, and a
// card whose request the caller does not administer is NotFound, never
// PermissionDenied: the check is no existence oracle.
func (s *Service) decideConnectionGrantCard(ctx context.Context, id string, approve bool) (handled bool, err error) {
	// The credential and the caller are judged before anything is read, as
	// resolveApprovals does: a refused caller reads nothing.
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return false, nil
	}
	if err := auth.RequireApprovalDecider(ctx, "decide an approval"); err != nil {
		return false, nil
	}
	approval, err := s.deps.Approvals.GetApproval(ctx, id)
	if err != nil {
		return false, svcerr.WrapOr(err, svcerr.Internal("failed to get approval"))
	}
	card := approval.ConnectionGrantCard()
	if card == nil {
		return false, nil
	}
	if s.deps.ConnectionGrants == nil {
		return true, svcerr.FailedPrecondition("access requests cannot be decided from a chat on this server; decide it under Settings → Integrations → the connection → Requests")
	}
	// Whether the caller administers the request's connection is judged
	// first, inside DecideFromCard: what became of a request is no one else's
	// to learn, so a caller who may not decide it gets NotFound whatever its
	// state, and only an administrator is told it is already decided.
	if err := s.deps.ConnectionGrants.DecideFromCard(ctx, userID, card.RequestID, approve); err != nil {
		if errors.Is(err, core.ErrGrantRequestNotPending) {
			if now, gerr := s.deps.Approvals.GetApproval(ctx, id); gerr == nil && now != nil && now.Status != int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING) {
				return true, notActionable(now)
			}
		}
		return true, svcerr.WrapOr(err, svcerr.Internal("failed to decide the access request"))
	}
	return true, nil
}

// withoutConnectionGrantCards is ids without the connection-grant cards among
// them, and one of those it held back (nil when none).
func withoutConnectionGrantCards(ctx context.Context, s *Service, ids []string) ([]string, *db.Approval) {
	kept := make([]string, 0, len(ids))
	var held *db.Approval
	for _, id := range ids {
		a, err := s.deps.Approvals.GetApproval(ctx, id)
		if err == nil && a != nil && a.ConnectionGrantCard() != nil {
			held = a
			continue
		}
		kept = append(kept, id)
	}
	return kept, held
}

// connectionGrantCardToProto is the card an approval carries, or nil. The
// status is the request's as the card last said it: pending until it is
// decided, then what decided it.
func connectionGrantCardToProto(a *db.Approval) *reliantv1.ConnectionGrantCard {
	c := a.ConnectionGrantCard()
	if c == nil {
		return nil
	}
	out := &reliantv1.ConnectionGrantCard{
		RequestId: c.RequestID, ConnectionId: c.ConnectionID, ConnectionName: c.ConnectionName, OrgId: c.OrgID,
		OwnerUserId: c.OwnerUserID, RequestedBy: c.RequestedBy, RunId: c.RunID,
		RequestedAt: c.RequestedAt.UTC().Format(time.RFC3339), Status: cardStatus(a),
		Workflow: &reliantv1.ConnectionGrantWorkflow{
			Source: c.Workflow.Source, WorkflowId: c.Workflow.WorkflowID, ProjectId: c.Workflow.ProjectID, Path: c.Workflow.Path,
			DefinitionDigest: c.Workflow.Digest, DisplayName: c.WorkflowName,
		},
	}
	return out
}

// cardStatus is the request's state a card shows, from the approval row and
// the outcome closeCard recorded on it.
func cardStatus(a *db.Approval) reliantv1.ConnectionGrantCardStatus {
	switch reliantv1.ApprovalStatus(a.Status) {
	case reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING:
		return reliantv1.ConnectionGrantCardStatus_CONNECTION_GRANT_CARD_STATUS_PENDING
	case reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED:
		return reliantv1.ConnectionGrantCardStatus_CONNECTION_GRANT_CARD_STATUS_APPROVED
	}
	if a.Metadata != nil {
		var m struct {
			Outcome string `json:"outcome"`
		}
		if json.Unmarshal([]byte(*a.Metadata), &m) == nil && m.Outcome == core.GrantRequestStale {
			return reliantv1.ConnectionGrantCardStatus_CONNECTION_GRANT_CARD_STATUS_STALE
		}
	}
	return reliantv1.ConnectionGrantCardStatus_CONNECTION_GRANT_CARD_STATUS_DENIED
}
