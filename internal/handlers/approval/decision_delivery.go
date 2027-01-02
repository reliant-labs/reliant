// Copyright (c) 2027 Reliant Labs
package approval

import (
	"context"
	"fmt"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// A decision is saved together with the debt to send it, and the debt is
// cleared once the run has it. The request that saved the decision sends it at
// once (resolve). DeliverOwedDecisions sends what a request could not, or whose
// process died first.
//
// Sending one twice does nothing: the signal is named for the approval, and the
// run reads one.

const (
	// decisionLease is how long the request that saved a decision has to send
	// it before the reconciler may.
	decisionLease = time.Minute
	// decisionOwedFor is how long a decision stays owed to a run that has
	// ended: its owner may continue it, and it then waits for the decision
	// again. After that the run finds it saved at its time limit.
	decisionOwedFor = 24 * time.Hour
	// owedDecisionsPerPass bounds one DeliverOwedDecisions.
	owedDecisionsPerPass = 20
)

// awaitedByARun reports whether a run waits for a's decision. None waits on a
// capability-grant card raised outside a run, or on a card the CLI raised.
func awaitedByARun(a *db.Approval) bool { return a.TemporalWorkflowID != "" }

// DeliverOwedDecisions sends the saved decisions that are due, and reports how
// many. The reconciler calls it.
//
// It never resets a run that has ended, as the request does: nobody asks for
// it now, and the run may have had the decision long ago.
func (s *Service) DeliverOwedDecisions(ctx context.Context) (int, error) {
	sent := 0
	for range owedDecisionsPerPass {
		if ctx.Err() != nil {
			return sent, nil
		}
		// One at a time, so none is claimed and then left unattempted.
		due, err := s.deps.Deliveries.ClaimDueDecisionDeliveries(ctx, time.Now(), 1)
		if err != nil {
			return sent, fmt.Errorf("claim owed decisions: %w", err)
		}
		if len(due) == 0 {
			return sent, nil
		}
		if s.deliverOwedDecision(ctx, due[0]) {
			sent++
		}
	}
	return sent, nil
}

// deliverOwedDecision sends one claimed decision, and reports whether it did.
// One it could not send stays owed.
func (s *Service) deliverOwedDecision(ctx context.Context, a *db.Approval) bool {
	open := false
	if awaitedByARun(a) {
		var err error
		open, err = s.deps.Signals.SignalOpenRun(ctx, a.TemporalWorkflowID, approvalSignalName(a), savedDecisionSignal(a))
		if err != nil {
			logging.WarnContext(ctx, "[Approval] Could not send a saved decision; it stays owed",
				"approvalID", a.ID, "chatID", a.ChatID, "error", err)
			return false
		}
		if !open && a.ResolvedAt != nil && time.Since(*a.ResolvedAt) < decisionOwedFor {
			return false
		}
	}
	s.settleDecision(ctx, a)
	return open
}

// settleDecision records a's decision as sent. Left owed, it is sent again,
// which does nothing.
func (s *Service) settleDecision(ctx context.Context, a *db.Approval) {
	if err := s.deps.Deliveries.SettleDecisionDelivery(ctx, a.ID); err != nil {
		logging.WarnContext(ctx, "[Approval] Sent a decision but could not record it as sent; the reconciler sends it again",
			"approvalID", a.ID, "chatID", a.ChatID, "error", err)
	}
}

func approvalSignalName(a *db.Approval) string { return "signal.approval." + a.ID }

// savedDecisionSignal is the signal that carries a's saved decision, as the
// request that saved it sends it but for the owner's sign-in, which is not kept.
func savedDecisionSignal(a *db.Approval) map[string]interface{} {
	signal := map[string]interface{}{"status": "denied", "action_taken": ""}
	if a.Status == int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED) {
		signal["status"] = "approved"
	}
	if a.ActionTaken != nil {
		signal["action_taken"] = *a.ActionTaken
	}
	if a.DenialReason != nil {
		signal["denial_reason"] = *a.DenialReason
	}
	if id := a.ApprovedConnectionID(); id != "" {
		signal["connection_id"] = id
	}
	if grant := a.ChangeApprovalGrantID(); grant != "" {
		signal[core.ApprovalMetadataChangeApprovalGrant] = grant
	}
	return signal
}
