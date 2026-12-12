// Copyright (c) 2025 Reliant Labs

package secretrequests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
<<<<<<< HEAD
	"github.com/reliant-labs/reliant/internal/secretasks"
=======
>>>>>>> refs/remotes/origin/main
)

// txOptions is the isolation a card's write and close run at.
var txOptions = orm.ReadCommitted

// pendingCardLimit bounds how many pending cards one Inbox read lists.
const pendingCardLimit = 100

// Reconcile is Approve or Deny on a secret-request card: it closes the card
// to the state control-plane holds the request in, read back as the person
// who filed it. The decision itself was made at control-plane, by the caller
// as themselves (DecideCredentialRequest, from their own session); nothing
// here decides anything, and what the caller asks for (approve) only words
// the refusal when control-plane still holds the request as pending.
//
// handled is false when id is not a secret-request card, which the caller
// resolves as before. The caller must be a person (auth.RequireApprovalDecider)
// and an owner or admin of the card's organization, read live; anyone else is
// told the card is not found, whatever its state.
func (s *Service) Reconcile(ctx context.Context, caller, id string, approve bool) (handled bool, err error) {
	if caller == "" || auth.RequireApprovalDecider(ctx, "decide an approval") != nil {
		return false, nil
	}
	card, err := s.deps.Approvals.GetApproval(ctx, id)
	if err != nil || card == nil {
		return false, nil //nolint:nilerr // not a card this path decides; the caller's own read reports it
	}
	meta := card.SecretRequestCard()
	if meta == nil {
		return false, nil
	}
	if err := s.deps.OrgAdmin(ctx, caller, meta.OrgID); err != nil {
		if errors.Is(err, authz.ErrMembershipUnavailable) {
			return true, svcerr.WithCause(svcerr.Unavailable("could not check your role in the organization; try again"), err)
		}
		return true, svcerr.NotFound("approval")
	}
	if card.Status != int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING) {
		return true, nil
	}
	token, err := s.token(ctx, meta.RequestedBy, meta.OrgID)
	if err != nil {
		return true, svcerr.WithCause(svcerr.Unavailable("could not read the request from the control plane; try again"), err)
	}
	req, err := s.deps.ControlPlane.GetCredentialRequest(ctx, token, meta.EnvironmentID, meta.RequestID)
	if err != nil {
		if errors.Is(err, controlplane.ErrCredentialRequestNotFound) {
			return true, svcerr.FailedPrecondition("the control plane no longer shows this request")
		}
		return true, svcerr.WithCause(svcerr.Unavailable("could not read the request from the control plane; try again"), err)
	}
	outcome := outcomeOf(req.Status)
	if outcome == "" {
		verb := "deny"
		if approve {
			verb = "approve"
		}
		return true, svcerr.WithReason(svcerr.FailedPrecondition(
			"this request is still pending at the control plane: "+verb+" it there first (the Reliant app's card does, as you)"), ReasonStillPending)
	}
	return true, s.deps.Tx.RunTx(ctx, txOptions, func(ctx context.Context) error {
		return s.closeCard(ctx, card, meta, outcome, req.DecidedBy)
	})
}

// outcomeOf is the card outcome of a final control-plane status; "" for
// pending, and for a status this reliant does not know.
func outcomeOf(status string) string {
	switch status {
	case core.SecretRequestApproved, core.SecretRequestDenied, core.SecretRequestExpired, core.SecretRequestCancelled:
		return status
	}
	return ""
}

// closeCard moves a pending card to outcome, saying who decided it.
func (s *Service) closeCard(ctx context.Context, card *core.Approval, meta *core.SecretRequestCard, outcome, by string) error {
	status, feed := reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED, "approved"
	reason := ""
	switch outcome {
	case core.SecretRequestDenied:
		status, feed, reason = reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED, "denied", "An administrator denied this request."
	case core.SecretRequestExpired:
		status, feed, reason = reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED, "denied", "Nobody decided this request within 7 days; the next refused run files a new one."
	case core.SecretRequestCancelled:
		status, feed, reason = reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED, "denied", "This request was withdrawn."
	}
	meta.Outcome, meta.DecidedBy = outcome, by
	fields := map[string]any{}
	if card.Metadata != nil {
		_ = json.Unmarshal([]byte(*card.Metadata), &fields)
	}
	fields["outcome"], fields["decided_by"] = outcome, by
	raw, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	metadata := string(raw)
	var denial *string
	if reason != "" {
		denial = &reason
	}
	if err := s.deps.Cards.UpdateApprovalStatus(ctx, card.ID, int32(status), denial, nil, &metadata); err != nil {
		return fmt.Errorf("close the secret request card: %w", err)
	}
	card.Metadata, card.Status = &metadata, int32(status)
	return s.announce(ctx, card, feed, reason)
}

// Pending is the pending secret-request cards of orgIDs (the organizations
// the caller administers, as the caller's Inbox read decided), newest first,
// without those past their expiry: control-plane holds such a request as
// expired, and nothing can approve it.
func (s *Service) Pending(ctx context.Context, orgIDs []string) ([]*core.Approval, error) {
	rows, err := s.deps.Approvals.ListPendingSecretRequestCards(ctx, orgIDs, pendingCardLimit)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := rows[:0]
	for _, a := range rows {
		c := a.SecretRequestCard()
		if c == nil || (!c.ExpiresAt.IsZero() && !now.Before(c.ExpiresAt)) {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

// cardTitle is the card as every approval card is laid out: one plain
// sentence, then labelled rows (the hosts first: they are where the secret
// goes), then technical details.
func cardTitle(c core.SecretRequestCard) string {
	what := "a workflow"
	if c.WorkflowName != "" {
		what = "the workflow " + quote(c.WorkflowName)
	}
<<<<<<< HEAD
	lead := "Waiting for an owner or admin of the organization to let " + what + " use the secret " + c.SecretName + "."
	switch c.RequestKind {
	case secretasks.KindMint:
		lead = "Waiting for an owner or admin of the organization to mint a control-plane token into the secret " + c.SecretName + " for " + what + "."
	case secretasks.KindProvide:
		lead = "Waiting for an owner or admin of the organization to supply the secret " + c.SecretName + " for " + what + "."
	}
	lines := []string{
		flatten(lead),
		"Sent only to: " + flatten(strings.Join(c.Hosts, ", ")),
	}
	switch c.RequestKind {
	case secretasks.KindMint:
		mints := "a token with " + strings.Join(c.Scopes, ", ")
		if c.TTL != "" {
			mints += ", replaced every " + c.TTL
		}
		lines = append(lines, "Mints: "+flatten(mints))
	case secretasks.KindProvide:
		lines = append(lines, "Value: typed by the approver, or the secret's current one")
	}
	lines = append(lines,
		"Secret: "+flatten(c.SecretName),
		"Environment: "+flatten(c.Environment),
		"Workflow: "+flatten(firstNonEmpty(c.WorkflowName, c.Workflow.Path, c.Workflow.WorkflowID)),
		"Version: "+flatten(shortDigest(c.Workflow.Digest)),
	)
=======
	lines := []string{
		flatten("Waiting for an owner or admin of the organization to let " + what + " use the secret " + c.SecretName + "."),
		"Sent only to: " + flatten(strings.Join(c.Hosts, ", ")),
		"Secret: " + flatten(c.SecretName),
		"Environment: " + flatten(c.Environment),
		"Workflow: " + flatten(firstNonEmpty(c.WorkflowName, c.Workflow.Path, c.Workflow.WorkflowID)),
		"Version: " + flatten(shortDigest(c.Workflow.Digest)),
	}
>>>>>>> refs/remotes/origin/main
	if c.Reason != "" {
		lines = append(lines, "Reason: "+flatten(c.Reason))
	}
	details := []string{
		"Operation: secret_request",
		"Request id: " + flatten(c.RequestID),
		"Environment id: " + flatten(c.EnvironmentID),
		"Definition digest: " + flatten(c.Workflow.Digest),
	}
	if c.RunID != "" {
		details = append(details, "Requested by run: "+flatten(c.RunID))
	}
	return strings.Join(lines, "\n") + "\n\nTechnical details\n" + strings.Join(details, "\n")
}

func shortDigest(d string) string {
	if len(d) > 18 {
		return d[:18] + "…"
	}
	return d
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

func quote(s string) string { return "\u201c" + flatten(s) + "\u201d" }

// cardValueLimit bounds one value on the card.
const cardValueLimit = 240

// flatten makes s one bounded line, so no value can forge a row.
func flatten(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > cardValueLimit {
		s = string([]rune(s)[:cardValueLimit]) + "…"
	}
	return s
}
