// Copyright (c) 2025 Reliant Labs
package secret_exec

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalkind"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/secretexec"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// `reliant secret exec` asks for the same secret_use card run_with_secrets
// raises, for a command the CLI described on its own machine; a person
// decides it in the app, and only then does ResolveSecretExec mint the
// approval's one ticket and return the values sealed to the CLI's key.
//
// The card is an APPROVAL_TYPE_TOOL_CALL approval (the ticket store mints
// only for one) with no Temporal workflow: nothing is signalled when it is
// decided (signalApproval skips an empty temporal_workflow_id), the CLI polls
// GetSecretExec instead. Its metadata carries the card exactly as the tool's
// does (secret_use, options, body_markdown) and, under cliMetadataKey, what
// only this service reads: the machine, the deadline and the thread.

// cliMetadataKey holds a card's CLI facts in the approval's metadata; only a
// card this service raised has it. The stale-approval sweep reads its
// expires_at (store.ListStaleApprovals): no run waits on such a card.
const cliMetadataKey = core.ApprovalMetadataSecretExecCLI

// Card waits: the CLI's --timeout, bounded.
const (
	defaultTimeout = 10 * time.Minute
	minTimeout     = 30 * time.Second
	maxTimeout     = time.Hour
)

// cliCard is a card's cliMetadataKey entry.
type cliCard struct {
	DaemonID  string    `json:"daemon_id"`
	ThreadID  string    `json:"thread_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

// errNotConfigured refuses on a server that cannot resolve stored secrets.
func errNotConfigured() error {
	return svcerr.FailedPrecondition("reliant secret exec is not available on this server: it needs the hosted control plane and its private controller (RELIANT_API_HOSTED_ACTIONS_URL); nothing ran")
}

// callerMachine is the caller's user id and the daemon its credential is
// bound to. Only a token bound to one machine names the machine the card
// shows and the ticket is bound to; anything else is refused.
func callerMachine(ctx context.Context) (string, string, error) {
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return "", "", svcerr.Unauthenticated("user ID not found in context")
	}
	p, ok := auth.MachineTokenFromContext(ctx)
	if !ok || p.Resource == nil || p.Resource.Kind != fat.ResourceDaemon || p.Resource.ID == "" {
		return "", "", svcerr.PermissionDenied("reliant secret exec runs with this machine's daemon credential (a token bound to one machine), which names the machine on the card; this request's credential is bound to no machine. Run it on a machine whose Reliant daemon is signed in")
	}
	return userID, p.Resource.ID, nil
}

// ownedChat is chatID when the caller owns it and it can take a card. A
// chat the caller may not own is NotFound, never PermissionDenied.
func (s *Service) ownedChat(ctx context.Context, userID, chatID string) (*core.ChatRow, error) {
	if strings.TrimSpace(chatID) == "" {
		return nil, svcerr.InvalidArgument("chat_id is required: run inside a Reliant chat or pass --chat")
	}
	chat, err := s.deps.Chats.GetChatRow(ctx, chatID)
	if svcerr.IsNotFound(err) || (err == nil && chat == nil) {
		return nil, svcerr.NotFound("chat")
	}
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the chat"))
	}
	// The approver must be the chat's owner (the ticket store requires it):
	// an org member who may read the chat cannot raise a card in it.
	if !authz.CanOwnChat(ctx, userID, chat) {
		return nil, svcerr.NotFound("chat")
	}
	endUser, err := s.deps.Chats.ChatHasEndUser(ctx, chatID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the chat"))
	}
	if chat.State == core.ChatStateArchived || endUser {
		return nil, svcerr.FailedPrecondition("this chat cannot take a secret_use card (it is archived, belongs to a Reliant Engine end user, or runs for one)")
	}
	return chat, nil
}

// machine is the caller's machine for the card: the owner's own daemon.
func (s *Service) machine(ctx context.Context, userID, daemonID string) (tools.SecretExecMachine, error) {
	d, err := s.deps.Daemons.GetDaemon(ctx, daemonID)
	if svcerr.IsNotFound(err) || (err == nil && !authz.CanWriteMachine(ctx, userID, d)) {
		return tools.SecretExecMachine{}, svcerr.FailedPrecondition("this machine's daemon is not registered to you; reconnect it and try again")
	}
	if err != nil {
		return tools.SecretExecMachine{}, svcerr.WrapOr(err, svcerr.Internal("failed to read the machine"))
	}
	name := d.Name
	if name == "" && d.Hostname != nil {
		name = *d.Hostname
	}
	return tools.SecretExecMachine{DaemonID: d.ID, Name: name, SecretExec: true}, nil
}

// raise writes the card, its chat feed update and the chat's unread mark in
// one transaction, as the ApprovalCreate activity does for the tool's card.
func (s *Service) raise(ctx context.Context, chatID, threadID string, card tools.SecretUseCard, cli cliCard) (*db.Approval, error) {
	options := []map[string]any{
		{"value": types.SecretUseOptionRunOnce, "label": "Run once", "description": "Run this exact command once, on this machine, with these secrets.", "denies": false},
		{"value": types.SecretUseOptionDeny, "label": "Deny", "description": "Do not run it; the agent is told you declined.", "denies": true},
	}
	metadata, err := json.Marshal(map[string]any{
		core.ApprovalMetadataSecretUse: card.Card,
		"options":                      options,
		"body_markdown":                card.Body,
		cliMetadataKey:                 cli,
	})
	if err != nil {
		return nil, svcerr.Internal("failed to encode the card")
	}
	meta := string(metadata)
	minRole := approvalkind.For(approvalkind.Source{ToolCall: true, ToolName: tools.ToolRunWithSecrets, SecretUse: true}).String()
	approval := &db.Approval{
		ID:           uuid.New().String(),
		ChatID:       chatID,
		ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL),
		Status:       int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING),
		Title:        card.Title,
		Metadata:     &meta,
		CreatedAt:    time.Now().UTC(),
		MinRole:      &minRole,
	}
	approval.EntityID = cliMetadataKey + ":" + approval.ID
	if threadID != "" {
		approval.ThreadID = &threadID
	}
	err = s.deps.Repo.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts).WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		if err := s.deps.ApprovalWrites.CreateApproval(txCtx, approval); err != nil {
			return fmt.Errorf("create approval: %w", err)
		}
		if err := s.deps.Repo.UpdateChatUnread(txCtx, chatID, true, "approval_required"); err != nil {
			return fmt.Errorf("mark chat unread: %w", err)
		}
		update := map[string]any{
			"update_type":   "approval",
			"id":            approval.ID,
			"approval_type": "tool_call",
			"batch_id":      "",
			"status":        "pending",
			"title":         approval.Title,
			"created_at":    approval.CreatedAt.Format(time.RFC3339),
			"options":       options,
			"body_markdown": card.Body,
		}
		db.AttributeApprovalUpdate(update, approval)
		data, err := json.Marshal(update)
		if err != nil {
			return fmt.Errorf("marshal chat update: %w", err)
		}
		return s.deps.Repo.CreateChatUpdate(txCtx, chatID, db.UpdateTypeApproval, approval.ID, string(data))
	})
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to raise the card"))
	}
	return approval, nil
}

// ownCard is a card this service raised, in a chat the caller owns, for the
// caller's own machine; anything else is NotFound.
func (s *Service) ownCard(ctx context.Context, userID, daemonID, approvalID string) (*db.Approval, *core.ChatRow, cliCard, error) {
	var cli cliCard
	if strings.TrimSpace(approvalID) == "" {
		return nil, nil, cli, svcerr.InvalidArgument("approval_id is required")
	}
	a, err := s.deps.Approvals.GetApproval(ctx, approvalID)
	if svcerr.IsNotFound(err) || (err == nil && a == nil) {
		return nil, nil, cli, svcerr.NotFound("approval")
	}
	if err != nil {
		return nil, nil, cli, svcerr.WrapOr(err, svcerr.Internal("failed to read the approval"))
	}
	var meta map[string]json.RawMessage
	if a.Metadata == nil || json.Unmarshal([]byte(*a.Metadata), &meta) != nil || meta[cliMetadataKey] == nil ||
		json.Unmarshal(meta[cliMetadataKey], &cli) != nil || a.SecretUse() == nil {
		return nil, nil, cli, svcerr.NotFound("approval")
	}
	chat, err := s.deps.Chats.GetChatRow(ctx, a.ChatID)
	if err != nil || chat == nil || !authz.CanOwnChat(ctx, userID, chat) || cli.DaemonID != daemonID {
		return nil, nil, cli, svcerr.NotFound("approval")
	}
	return a, chat, cli, nil
}

// status is a's SecretExecStatus; an approved card whose ticket was minted
// is USED.
func (s *Service) status(ctx context.Context, a *db.Approval) (reliantv1.SecretExecStatus, error) {
	switch reliantv1.ApprovalStatus(a.Status) {
	case reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING:
		return reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_PENDING, nil
	case reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED:
		used, err := s.deps.Tickets.SecretExecTicketIssued(ctx, a.ID)
		if err != nil {
			return 0, svcerr.WrapOr(err, svcerr.Internal("failed to read the card's ticket"))
		}
		if used {
			return reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_USED, nil
		}
		return reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_APPROVED, nil
	case reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED:
		if a.ActionTaken != nil && *a.ActionTaken == "timeout" {
			return reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_EXPIRED, nil
		}
		return reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_DENIED, nil
	case reliantv1.ApprovalStatus_APPROVAL_STATUS_EXPIRED:
		return reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_EXPIRED, nil
	default:
		return reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_CANCELLED, nil
	}
}

// sealedValues matches the resolution to the card: every secret resolved,
// at the version the card showed, one value per environment variable in the
// card's order.
func sealedValues(card *core.SecretUse, res secretexec.Resolution) ([]*reliantv1.SecretExecValue, error) {
	byRef := map[secretexec.SecretRef]secretexec.ResolvedVar{}
	for _, v := range res.Values {
		byRef[v.Ref] = v
	}
	out := make([]*reliantv1.SecretExecValue, 0, len(card.Secrets))
	for _, sec := range card.Secrets {
		v, ok := byRef[secretexec.SecretRef{Environment: sec.EnvironmentID, Name: sec.Name}]
		if !ok || v.Sealed == "" {
			return nil, fmt.Errorf("%s was not resolved", sec.Label())
		}
		if v.Version != int64(sec.Version) {
			return nil, fmt.Errorf("%s changed since the card (v%d approved, v%d now)", sec.Label(), sec.Version, v.Version)
		}
		out = append(out, &reliantv1.SecretExecValue{
			EnvVar: sec.EnvVar, Environment: v.Ref.Environment, Name: v.Ref.Name, Label: sec.Label(),
			Version: v.Version, Protected: v.Protected, Sealed: v.Sealed,
		})
	}
	return out, nil
}
