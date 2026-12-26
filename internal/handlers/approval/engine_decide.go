// Copyright (c) 2026 Reliant Labs
package approval

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
)

// Reliant Engine's end users decide approvals here, through the same
// resolution an in-app decision takes (resolve): the same transaction, chat
// update, denial message and workflow signal, so the run resumes exactly as
// it does for a person's decision. Only who may decide differs
// (dev-docs/design/reliant-engine.md §4.4, D4).

// The error reasons of an end user's decision.
const (
	// ReasonOrgMemberDeciderRequired: the run's workflow declares
	// `approval.decider: org_member`, so a member of its org decides it in
	// the Reliant app, never an end user.
	ReasonOrgMemberDeciderRequired = "org_member_decider_required"
	// ReasonApprovalDeciderUnknown: who may decide the approval cannot be
	// read (its run recorded no workflow source), so no end user may.
	ReasonApprovalDeciderUnknown = "approval_decider_unknown"
	// ReasonDecidedInApp: an approval only a person can complete in the
	// Reliant app (a connection proposal, a capability grant).
	ReasonDecidedInApp = "decided_in_app"
	// ReasonIdempotencyKeyReused: the decision's idempotency key already
	// names a different decision of the approval.
	ReasonIdempotencyKeyReused = "idempotency_key_reused"
)

// engineDecisionKey is the approval metadata key an end user's decision is
// recorded under.
const engineDecisionKey = "engine_decision"

// EngineDecision is an end user's decision about an approval, as it is
// recorded on the approval (metadata "engine_decision") and attributed on its
// update ("decided_by"): end user EndUserID, via app AppUserID (the app's
// service account, which owns the run).
type EngineDecision struct {
	EndUserID      string    `json:"end_user_id"`
	AppUserID      string    `json:"app_user_id"`
	Approved       bool      `json:"approved"`
	Comment        string    `json:"comment,omitempty"`
	IdempotencyKey string    `json:"idempotency_key,omitempty"`
	DecidedAt      time.Time `json:"decided_at"`
}

// sameDecision reports whether o decides what d does: the same way, with the
// same comment, by the same end user.
func (d EngineDecision) sameDecision(o EngineDecision) bool {
	return d.EndUserID == o.EndUserID && d.Approved == o.Approved && d.Comment == o.Comment
}

// decidedBy is the attribution the approval's update carries, and its
// approval.decided run event with it: "end user U via app A".
func (d EngineDecision) decidedBy() map[string]any {
	return map[string]any{"kind": "end_user", "end_user_id": d.EndUserID, "via_app_user_id": d.AppUserID}
}

// DecideAsEndUser records the decision of the end user ctx's session token is
// bound to (auth.RequireEndUserDecider: nothing else may) on approvalID,
// which must be an approval of that end user's run: any other is NotFound
// (authz, END USERS). It returns the decision as recorded.
//
// It is idempotent: an approval this end user already decided the same way
// (decision and comment) answers with that record and replayed set, whatever
// the idempotency key. A different decision, or an approval decided
// otherwise (expired, its run ended, a person decided it), is
// FailedPrecondition, ReasonApprovalNotPending. The same idempotency key with
// a different decision is AlreadyExists, ReasonIdempotencyKeyReused. It
// returns when the approval was decided, and whether this was a replay.
//
// A run whose root declares `approval.decider: org_member` is refused
// (ReasonOrgMemberDeciderRequired), and so, failing closed, is one whose
// decider cannot be read (ReasonApprovalDeciderUnknown).
func (s *Service) DecideAsEndUser(ctx context.Context, approvalID string, approve bool, comment, idempotencyKey string) (time.Time, bool, error) {
	got, replayed, err := s.decideAsEndUser(ctx, approvalID, approve, comment, idempotencyKey)
	return got.DecidedAt, replayed, err
}

func (s *Service) decideAsEndUser(ctx context.Context, approvalID string, approve bool, comment, idempotencyKey string) (EngineDecision, bool, error) {
	if err := auth.RequireEndUserDecider(ctx, "decide an approval"); err != nil {
		logging.WarnContext(ctx, "[Approval] Refused an Engine decision made with a credential that is no end-user session",
			"credential", auth.CredentialFromContext(ctx).String(), "approvalID", approvalID)
		return EngineDecision{}, false, err
	}
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return EngineDecision{}, false, svcerr.Unauthenticated("user ID not found in context")
	}
	endUserID, _ := auth.EndUserID(ctx)
	if approvalID == "" {
		return EngineDecision{}, false, svcerr.InvalidArgument("approval_id is required")
	}
	want := EngineDecision{
		EndUserID: endUserID, AppUserID: userID, Approved: approve,
		Comment: comment, IdempotencyKey: idempotencyKey, DecidedAt: time.Now().UTC(),
	}

	approval, err := s.deps.Approvals.GetApproval(ctx, approvalID)
	if err != nil {
		return EngineDecision{}, false, svcerr.WrapOr(err, svcerr.Internal("failed to get approval"))
	}
	if approval == nil {
		return EngineDecision{}, false, svcerr.NotFound("approval")
	}
	if err := s.mayDecide(ctx, userID, approval, true); err != nil {
		return EngineDecision{}, false, err
	}
	if approval.Status != int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING) {
		return replayDecision(approval, want)
	}
	if approval.OwnerOnly() || approval.ConnectionProposal() != nil || approval.CapabilityGrantRequest() != nil || approval.SecretUse() != nil || approval.ConnectionGrantCard() != nil || approval.SecretRequestCard() != nil {
		return EngineDecision{}, false, svcerr.WithReason(svcerr.FailedPrecondition(
			"This approval is completed by a person in the Reliant app, not through Reliant Engine."), ReasonDecidedInApp)
	}
	if err := s.endUserMayDecide(ctx, approval); err != nil {
		return EngineDecision{}, false, err
	}

	d := decision{approved: approve, engine: &want}
	if !approve {
		d.denialReason = comment
		if d.denialReason == "" {
			d.denialReason = "The end user denied this approval"
		}
	}
	if _, _, _, err := s.resolve(ctx, userID, []string{approvalID}, d); err != nil {
		// Decided while this call ran (a retry of this same decision that
		// got there first, or the run timing it out): replay it if it is
		// this one.
		if reason, _ := svcerr.ReasonOf(err); reason == ReasonApprovalNotPending {
			if again, gerr := s.deps.Approvals.GetApproval(ctx, approvalID); gerr == nil && again != nil {
				return replayDecision(again, want)
			}
		}
		return EngineDecision{}, false, err
	}
	logging.InfoContext(ctx, "[Approval] An Engine end user decided an approval",
		"approvalID", approvalID, "endUserID", endUserID, "viaAppUserID", userID, "approved", approve)
	return want, false, nil
}

// replayDecision answers a decision about a, which is no longer pending: the
// recorded decision when it is want's, else the reason it is not.
func replayDecision(a *db.Approval, want EngineDecision) (EngineDecision, bool, error) {
	got, ok := recordedEngineDecision(a)
	if ok && want.IdempotencyKey != "" && got.IdempotencyKey == want.IdempotencyKey && !got.sameDecision(want) {
		return EngineDecision{}, false, svcerr.WithReason(svcerr.AlreadyExists(
			"this idempotency_key already decided this approval differently"), ReasonIdempotencyKeyReused)
	}
	if ok && got.sameDecision(want) {
		return got, true, nil
	}
	return EngineDecision{}, false, notActionable(a)
}

// recordedEngineDecision is the end user's decision recorded on a, if one
// decided it.
func recordedEngineDecision(a *db.Approval) (EngineDecision, bool) {
	if a.Metadata == nil || *a.Metadata == "" {
		return EngineDecision{}, false
	}
	var meta map[string]json.RawMessage
	if json.Unmarshal([]byte(*a.Metadata), &meta) != nil {
		return EngineDecision{}, false
	}
	raw, ok := meta[engineDecisionKey]
	if !ok {
		return EngineDecision{}, false
	}
	var d EngineDecision
	if json.Unmarshal(raw, &d) != nil || d.EndUserID == "" {
		return EngineDecision{}, false
	}
	return d, true
}

// withEngineDecision is a's metadata with d recorded on it.
func withEngineDecision(a *db.Approval, d EngineDecision) (*string, error) {
	meta := map[string]any{}
	if a.Metadata != nil && *a.Metadata != "" {
		if err := json.Unmarshal([]byte(*a.Metadata), &meta); err != nil {
			return nil, err
		}
	}
	meta[engineDecisionKey] = d
	b, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	out := string(b)
	return &out, nil
}

// deciders is the `approval.decider` of every run a belongs to (its
// workflow's root; else every root run of its chat), and how many of those
// roots recorded no source to read it from.
func (s *Service) deciders(ctx context.Context, a *db.Approval) ([]string, int, error) {
	if s.deps.Deciders == nil {
		return nil, 1, nil
	}
	var ids []string
	if a.Metadata != nil {
		var meta struct {
			WorkflowID string `json:"workflow_id"`
			RunID      string `json:"run_id"`
		}
		if json.Unmarshal([]byte(*a.Metadata), &meta) == nil {
			for _, id := range []string{meta.WorkflowID, meta.RunID} {
				if id != "" {
					ids = append(ids, id)
				}
			}
		}
	}
	if a.TemporalWorkflowID != "" {
		ids = append(ids, a.TemporalWorkflowID)
	}
	deciders, unknown, err := s.deps.Deciders.RunApprovalDeciders(ctx, ids, a.ChatID)
	if err != nil {
		return nil, 0, svcerr.WrapOr(err, svcerr.Internal("failed to read who may decide this approval"))
	}
	return deciders, unknown, nil
}

// endUserMayDecide refuses an end user an approval of a run whose root
// declares `approval.decider: org_member`, or whose decider cannot be read.
func (s *Service) endUserMayDecide(ctx context.Context, a *db.Approval) error {
	deciders, unknown, err := s.deciders(ctx, a)
	if err != nil {
		return err
	}
	if unknown > 0 || len(deciders) == 0 {
		return svcerr.WithReason(svcerr.FailedPrecondition(
			"Who may decide this approval cannot be read, so no end user may decide it."), ReasonApprovalDeciderUnknown)
	}
	for _, d := range deciders {
		if d == db.ApprovalDeciderOrgMember {
			return svcerr.WithReason(svcerr.FailedPrecondition(
				"This run's workflow requires a member of the organization to decide its approvals, in the Reliant app."),
				ReasonOrgMemberDeciderRequired)
		}
	}
	return nil
}

// mayDecide is whether userID may decide a, NotFound when not (so the check
// is no existence oracle):
//
//   - its chat's owner may, as always (authz.CanOwnChat; an end-user session
//     reaches only its own end user's chats there);
//   - and, through the Reliant app only (never an Engine end user), so may a
//     live member of the chat's org when a run of the approval declares
//     `approval.decider: org_member`, but for an owner-only card
//     (Approval.OwnerOnly). RequireApprovalDecider has already
//     made them a person; a member of another org, a removed member, and
//     every approval of a run that did not opt in stay refused.
func (s *Service) mayDecide(ctx context.Context, userID string, a *db.Approval, engine bool) error {
	chat, err := s.deps.Chats.GetChatRow(ctx, a.ChatID)
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to get chat"))
	}
	if authz.CanOwnChat(ctx, userID, chat) {
		return nil
	}
	if engine || a.OwnerOnly() || chat == nil || chat.OrgID == nil || *chat.OrgID == "" {
		return svcerr.NotFound("approval")
	}
	if err := authz.OrgMemberDenial(ctx, userID, *chat.OrgID); err != nil {
		if errors.Is(err, authz.ErrMembershipUnavailable) {
			return svcerr.WithCause(svcerr.Unavailable("could not check organization membership; try again"), err)
		}
		return svcerr.NotFound("approval")
	}
	deciders, _, err := s.deciders(ctx, a)
	if err != nil {
		return err
	}
	for _, d := range deciders {
		if d == db.ApprovalDeciderOrgMember {
			logging.InfoContext(ctx, "[Approval] An org member decides an approval of a run that requires one",
				"approvalID", a.ID, "userID", userID, "orgID", *chat.OrgID)
			return nil
		}
	}
	return svcerr.NotFound("approval")
}
