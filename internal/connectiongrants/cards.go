// Copyright (c) 2025 Reliant Labs

package connectiongrants

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalkind"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// The access request's card is an informational approval in the chat of the
// run that was refused. It waits on no run: the run already failed, and the
// next fire succeeds once the request is approved. It is decided by an owner
// or admin of the connection's organization (the connection's owner, for a
// personal one) through Decide, not by the chat's owner as such, and the
// approval service never decides it in a batch.

const cardValueLimit = 240

// raiseCard puts the request's card in chat's feed, once per request: asking
// again returns the card that is there. A pending request filed by an earlier
// run whose card is gone (its chat was deleted) gets one in this run's chat.
// The request is locked and found pending in the transaction that creates the
// card, so a request decided meanwhile never gets a card that nothing closes.
func (s *Service) raiseCard(ctx context.Context, conn *core.Connection, req *core.ConnectionGrantRequest, chat *core.Chat, runID string) error {
	if s.deps.Cards == nil || s.deps.ApprovalWrites == nil || s.deps.Approvals == nil || chat == nil {
		return nil
	}
	entity := core.ConnectionGrantCardEntityPrefix + req.ID
	meta := core.ConnectionGrantCard{
		Kind: core.ApprovalKindConnectionGrantRequest, RequestID: req.ID, ConnectionID: conn.ID,
		ConnectionName: conn.Name, OrgID: deref(conn.OrgID), Workflow: req.Workflow,
		WorkflowName: s.DisplayName(ctx, req.Workflow), RequestedBy: req.RequestedBy, RunID: req.RunID, RequestedAt: req.CreatedAt,
	}
	if conn.OwnerKind != core.ConnectionOwnerOrg {
		meta.OwnerUserID = conn.UserID
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	fields := map[string]any{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	// The run that asked, so a client replaying the feed attributes the card
	// to it (db.AttributeApprovalUpdate).
	fields["workflow_id"] = runID
	raw, err = json.Marshal(fields)
	if err != nil {
		return err
	}
	metadata := string(raw)
	// Owner-only for a chat's other members: the grant is decided by the
	// connection's administrators, never through a chat role.
	minRole := string(approvalkind.Owner)
	card := &core.Approval{
		ID: uuid.NewString(), ChatID: chat.ID, ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL),
		EntityID: entity, Status: int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING),
		Title: cardTitle(meta, conn), Metadata: &metadata, CreatedAt: s.now(), MinRole: &minRole,
	}
	return s.deps.Tx.RunTx(ctx, txOptions, func(ctx context.Context) error {
		pending, err := s.deps.Requests.LockPendingGrantRequest(ctx, conn.ID, req.ID)
		if err != nil || !pending {
			return err
		}
		if existing, err := s.deps.Approvals.GetApprovalByEntityID(ctx, entity); err != nil || existing != nil {
			return err
		}
		if err := s.deps.ApprovalWrites.CreateApproval(ctx, card); err != nil {
			return fmt.Errorf("create the access request card: %w", err)
		}
		if err := s.deps.Cards.UpdateChatUnread(ctx, chat.ID, true, "approval_required"); err != nil {
			return fmt.Errorf("mark the chat unread: %w", err)
		}
		return s.announce(ctx, card, "pending", "", "")
	})
}

// announce tells the chat's feed the card's state.
func (s *Service) announce(ctx context.Context, card *core.Approval, status, reason, action string) error {
	if s.deps.Cards == nil {
		return nil
	}
	update := map[string]any{
		"update_type": "approval", "id": card.ID, "approval_type": "tool_call", "entity_id": card.EntityID,
		"status": status, "title": card.Title, "created_at": card.CreatedAt.Format(time.RFC3339),
	}
	if status != "pending" {
		update["resolved_at"] = s.now().Format(time.RFC3339)
	}
	if reason != "" {
		update["denial_reason"] = reason
	}
	if action != "" {
		update["action_taken"] = action
	}
	db.AttributeApprovalUpdate(update, card)
	// The card's own fields, as ListApprovalsByChat reports them, so a client
	// renders it from the live update and not only after a reload.
	if feed := db.ConnectionGrantCardFeed(card); feed != nil {
		update["connection_grant"] = feed
	}
	data, err := json.Marshal(update)
	if err != nil {
		return err
	}
	return s.deps.Cards.CreateChatUpdate(ctx, card.ChatID, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_APPROVAL, card.ID, string(data))
}

// closeCard moves the request's card, when it has one, to the state the
// request is in, in the caller's transaction. outcome is "approved",
// "denied" or "stale"; a stale request closes its card as denied, saying why.
func (s *Service) closeCard(ctx context.Context, req *core.ConnectionGrantRequest, outcome, by string) error {
	if s.deps.Cards == nil || s.deps.ApprovalWrites == nil || s.deps.Approvals == nil || req == nil {
		return nil
	}
	card, err := s.deps.Approvals.GetApprovalByEntityID(ctx, core.ConnectionGrantCardEntityPrefix+req.ID)
	if err != nil || card == nil || card.Status != int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING) {
		return err
	}
	status, feed := reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED, "approved"
	var reason *string
	switch outcome {
	case "denied":
		status, feed = reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED, "denied"
		r := "An administrator denied this request."
		reason = &r
	case "stale":
		status, feed = reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED, "denied"
		r := "The workflow changed since this request; the next run will file a new one."
		reason = &r
	}
	meta := map[string]any{}
	if card.Metadata != nil {
		_ = json.Unmarshal([]byte(*card.Metadata), &meta)
	}
	meta["outcome"], meta["decided_by"] = outcome, by
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	metadata := string(raw)
	if err := s.deps.ApprovalWrites.UpdateApprovalStatus(ctx, card.ID, int32(status), reason, nil, &metadata); err != nil {
		return fmt.Errorf("close the access request card: %w", err)
	}
	card.Metadata, card.Status = &metadata, int32(status)
	reasonText := ""
	if reason != nil {
		reasonText = *reason
	}
	return s.announce(ctx, card, feed, reasonText, "")
}

// cardTitle is the card as every approval card is laid out: one plain
// sentence, then labelled rows, then technical details.
func cardTitle(c core.ConnectionGrantCard, conn *core.Connection) string {
	what := "a workflow"
	switch {
	case c.WorkflowName != "":
		what = "the workflow " + quote(c.WorkflowName)
	case c.Workflow.Path != "":
		what = "the workflow " + quote(c.Workflow.Path)
	}
	who := "an owner or admin of the organization"
	if conn.OwnerKind != core.ConnectionOwnerOrg {
		who = "the connection's owner"
	}
	lines := []string{
		flatten("Waiting for " + who + " to let " + what + " use the connection " + quote(c.ConnectionName) + "."),
		"Connection: " + flatten(c.ConnectionName),
		"Workflow: " + flatten(firstNonEmpty(c.WorkflowName, c.Workflow.Path, c.Workflow.WorkflowID)),
		"Version: " + flatten(shortDigest(c.Workflow.Digest)),
		"Decide: " + flatten("Settings → Integrations → "+c.ConnectionName+" → Requests"),
	}
	details := []string{
		"Operation: connection_grant_request",
		"Request id: " + flatten(c.RequestID),
		"Connection id: " + flatten(c.ConnectionID),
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

// flatten makes s one bounded line, so no value can forge a row.
func flatten(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > cardValueLimit {
		r := []rune(s)
		s = string(r[:cardValueLimit-1]) + "\u2026"
	}
	return s
}
