// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"fmt"
	"slices"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// standingApproval is the owner's approvals setting when it already approves
// the call preview describes (automationpolicy.ApprovalSkipAll), or nil when
// the call's card must be shown:
//
//   - the setting that governs the chat's project, and any project the call
//     acts on, raised to the floor of the chat's org and of every org the call
//     acts on, must cover the tool;
//   - the run must be attended, and prompted by the owner (ownerPrompted): a
//     person the chat is shared with, or a machine's credential, never uses
//     the owner's secrets, or sends as them, without the owner's click;
//   - the preview must not be one that always asks (tools.ActivationPreview.
//     AlwaysAsk).
//
// Fail closed: whatever cannot be read shows the card.
func (a *AutomationApprovalActivity) standingApproval(ctx context.Context, in types.AutomationApprovalInput, preview tools.ActivationPreview) *core.StandingApproval {
	if in.Unattended || preview.AlwaysAsk || a.executor == nil || a.executor.repo == nil {
		return nil
	}
	if !automationpolicy.ApprovalSkipAll.StandingApprovalFor(in.ToolName) {
		return nil
	}
	repo := a.executor.repo
	chat, err := repo.GetChat(ctx, in.ChatID)
	if err != nil || chat == nil {
		logging.WarnContext(ctx, "Could not read the chat for its owner's approvals setting; showing the card", "chat_id", in.ChatID, "error", err)
		return nil
	}
	settings, err := repo.ListSettingsByKey(ctx, chat.UserID, automationpolicy.ApprovalSettingKey)
	if err != nil {
		logging.WarnContext(ctx, "Could not read the approvals setting; showing the card", "chat_id", in.ChatID, "error", err)
		return nil
	}
	mode := automationpolicy.ResolveApprovalMode(settings, append([]string{chat.ProjectID}, preview.Projects...)...)
	if !mode.StandingApprovalFor(in.ToolName) {
		return nil
	}
	var orgs []string
	for _, org := range append([]string{chatOrgID(chat)}, preview.Orgs...) {
		if org == "" {
			// An org nobody can name has a floor nobody can read.
			return nil
		}
		if !slices.Contains(orgs, org) {
			orgs = append(orgs, org)
		}
	}
	if mode = automationpolicy.WithOrgFloor(ctx, mode, orgs...); !mode.StandingApprovalFor(in.ToolName) {
		return nil
	}
	if !ownerPrompted(ctx, repo, chat) {
		return nil
	}
	return &core.StandingApproval{Setting: automationpolicy.ApprovalSettingKey, Value: string(mode), UserID: chat.UserID}
}

// OwnerTurnReader is what deciding whether a chat's owner prompted the
// current turn reads (ownerPrompted).
type OwnerTurnReader interface {
	AttendanceStore
	// OwnerPromptedLast reports whether the chat's owner, checked by the
	// send path, prompted it and nobody else has since
	// (store.OwnerPromptedLast).
	OwnerPromptedLast(ctx context.Context, chatID string) (bool, error)
	// LatestHumanTurnAuthor is who took the chat's latest human turn: a
	// chat member's id (their stamped message, or their answer to one of the
	// chat's questions), or "" for the owner's own message; stamped is false
	// when the chat has no human turn (store.LatestHumanTurnAuthor).
	LatestHumanTurnAuthor(ctx context.Context, chatID string) (author string, stamped bool, err error)
}

// ownerPrompted reports whether chat's owner prompted its current turn: the
// latest human turn is theirs, the send path checked it was (a row an older
// release wrote is not), and nothing else has prompted the chat since. False
// when the turn is a member's, when a machine's credential, a trigger or
// another run wrote after the owner, when no turn is recorded (a command-line
// or agent-started run nobody has written in), when it cannot be read, and in
// a Reliant Engine end user's chat or one whose run was started from an end
// user's run.
func ownerPrompted(ctx context.Context, store OwnerTurnReader, chat *db.Chat) bool {
	if limit, err := authz.LimitOf(ctx, chat); err != nil || limit.Limited {
		if err != nil {
			logging.WarnContext(ctx, "Could not read whether an end user is behind the chat; showing the card", "chat_id", chat.ID, "error", err)
		}
		return false
	}
	author, stamped, err := store.LatestHumanTurnAuthor(ctx, chat.ID)
	if err != nil {
		logging.WarnContext(ctx, "Could not read who took the chat's latest human turn; showing the card", "chat_id", chat.ID, "error", err)
		return false
	}
	// "" is the owner's own message (author_user_id NULL).
	if !stamped || (author != "" && !authz.IsChatOwner(author, chat)) {
		return false
	}
	last, err := store.OwnerPromptedLast(ctx, chat.ID)
	if err != nil {
		logging.WarnContext(ctx, "Could not read whether the owner prompted the chat's latest turn; showing the card", "chat_id", chat.ID, "error", err)
		return false
	}
	return last
}

// recordStanding records approval as approved now by the person whose
// setting standing is. Nobody is asked, so the chat is not marked unread and
// the run is not blocked.
func (a *ApprovalCreateActivity) recordStanding(ctx context.Context, approval *db.Approval, standing *core.StandingApproval) (ApprovalCreateOutput, error) {
	action := standing.Value
	resolved := approval.CreatedAt
	if resolved.IsZero() {
		resolved = time.Now().UTC()
	}
	approval.Status = int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED)
	approval.ResolvedAt = &resolved
	approval.DecidedBy = &standing.UserID
	approval.ActionTaken = &action
	if err := a.writes.CreateApproval(ctx, approval); err != nil {
		return ApprovalCreateOutput{}, fmt.Errorf("failed to record the standing approval: %w", err)
	}
	// The row an earlier attempt wrote wins (entity_id is unique), so answer
	// with the stored one.
	stored, err := a.approvals.GetApprovalByEntityID(ctx, approval.EntityID)
	if err != nil {
		return ApprovalCreateOutput{}, fmt.Errorf("failed to read the standing approval: %w", err)
	}
	if stored == nil {
		return ApprovalCreateOutput{}, fmt.Errorf("the standing approval was not recorded")
	}
	logging.InfoContext(ctx, "Approved by the owner's approvals setting, without a card",
		"approval_id", stored.ID, "chat_id", stored.ChatID, "setting", standing.Setting, "value", standing.Value, "user_id", standing.UserID)
	return ApprovalCreateOutput{ApprovalID: stored.ID, AlreadyResolved: true, Status: approvalStatusString(stored.Status), ActionTaken: action}, nil
}
