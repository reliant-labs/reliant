// Copyright (c) 2025 Reliant Labs

// Package chatproto is a chat's wire form: as its owner reads it (Chat), and
// reshaped for a viewer of a chat its owner shared with their org (ForViewer;
// control-plane docs/design/org-sharing.md §4).
//
//forge:exclude-contract: stateless db-to-wire conversion of a chat row; no state, nothing to mock
package chatproto

import (
	"strings"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/runstateproto"
)

// Chat converts a chat row to its wire form, as its owner reads it. Model,
// temperature and max tokens are not stored on the chat (they are the
// workflow's input params); the root workflow's status comes from the
// chats_with_activity view.
func Chat(c *core.Chat) *reliantv1.Chat {
	proto := &reliantv1.Chat{
		Id:              c.ID,
		UserId:          c.UserID,
		Title:           c.Title,
		ProjectId:       c.ProjectID,
		OrgId:           c.OrgID,
		State:           c.State,
		CreatedAt:       c.CreatedAt.Format(time.RFC3339),
		UpdatedAt:       c.UpdatedAt.Format(time.RFC3339),
		LastActive:      c.LastActive.Format(time.RFC3339),
		SelectedPresets: c.SelectedPresets,
	}
	if c.WorktreeID != nil {
		proto.WorktreeId = c.WorktreeID
	}
	if c.WorkflowName != nil {
		proto.WorkflowName = c.WorkflowName
	}
	if c.WorkflowID != nil {
		proto.WorkflowId = c.WorkflowID
	}
	if c.RunID != nil {
		proto.RunId = c.RunID
	}
	if c.LastMessageAt != nil {
		formatted := c.LastMessageAt.Format(time.RFC3339)
		proto.LastMessageAt = &formatted
	}
	// Activity is the computed activity from chats_with_activity view
	if c.Activity != nil {
		proto.Activity = reliantv1.ChatActivity(*c.Activity)
	}
	proto.Unread = c.Unread
	if c.ActiveDaemonID != nil {
		proto.ActiveDaemonId = c.ActiveDaemonID
	}
	proto.NoMachine = c.NoMachine
	proto.WorkingThreads = int32(c.WorkingThreads)
	if c.UsageLimitResumesAt != nil {
		resumes := c.UsageLimitResumesAt.UTC().Format(time.RFC3339)
		proto.UsageLimitResumesAt = &resumes
		proto.UsageLimitProbing = c.UsageLimitProbing
		if c.UsageLimitProvider != "" {
			provider := c.UsageLimitProvider
			proto.UsageLimitProvider = &provider
		}
		proto.UsageLimitWaitReason = UsageLimitWaitReason(c.UsageLimitProvider)
	}
	// The root run's lifecycle: the web decides paused/pending from these, and
	// a pending state is what tells it to StartChat rather than SendMessage.
	proto.WorkflowState = runstateproto.State(c.RootStatus.State)
	proto.WorkflowStopReason = runstateproto.StopReason(c.RootStatus.StopReason)
	if c.LaunchKind != "" {
		proto.LaunchKind = &c.LaunchKind
	}
	proto.Origin = c.Origin
	if c.TriggerID != nil {
		proto.TriggerId = c.TriggerID
	}
	if c.AdoptedAt != nil {
		adopted := c.AdoptedAt.Format(time.RFC3339)
		proto.AdoptedAt = &adopted
	}
	proto.Visibility = Visibility(authz.ChatVisibility(c))
	proto.FollowsProject = authz.ChatFollowsProject(c)
	if c.SharedAt != nil {
		shared := c.SharedAt.UTC().Format(time.RFC3339)
		proto.SharedAt = &shared
	}
	// The app tag is what the conversation is about, so a viewer reads it too.
	proto.AppName = c.AppName
	// Which group the chat was started on is part of what it is about, as
	// the app tag is; the group's own contents are resolved per caller.
	proto.ProjectGroupId = c.ProjectGroupID
	proto.SourceGeneralChatId = c.SourceGeneralChatID
	proto.GeneralChat = c.GeneralChat
	proto.PhoneChat = c.PhoneChat
	proto.HistoryUnattended = c.HistoryUnattended
	return proto
}

// Visibility is v on the wire. A row's visibility is read through
// authz.ChatVisibility / ProjectVisibility, never off the row.
func Visibility(v core.Visibility) reliantv1.ResourceVisibility {
	if v == core.VisibilityOrg {
		return reliantv1.ResourceVisibility_RESOURCE_VISIBILITY_ORG
	}
	return reliantv1.ResourceVisibility_RESOURCE_VISIBILITY_PRIVATE
}

// ForViewer reshapes out, a chat as its owner reads it, for a viewer: someone
// else in its org, reading what its owner shared (control-plane
// docs/design/org-sharing.md §4). It keeps what the conversation is (title,
// state, activity, its run's status, whose it is) and leaves out what is the
// owner's alone: their composer choice (selected presets, selection), their
// workspace and its path, the machine running it, and their unread flag, and
// needs_recovery, which offers a resume only the owner can do. viewer_access
// is set, which is what tells a client to show the chat read-only.
func ForViewer(out *reliantv1.Chat) *reliantv1.Chat {
	if out == nil {
		return nil
	}
	out.ViewerAccess = true
	// A shared continuation does not disclose its owner's private source.
	out.SourceGeneralChatId = nil
	out.SelectedPresets = nil
	out.Selection = nil
	out.WorktreeId = nil
	out.Worktree = nil
	out.ActiveDaemonId = nil
	out.Unread = false
	out.NeedsRecovery = false
	// A viewer reads the chat as it always has; the wait's reason is a
	// replying member's (ForReplyingMember) and the owner's.
	out.UsageLimitWaitReason = nil
	return out
}

// ForReplyingMember reshapes out, a chat as ForMember shaped it for a member
// at reply or manage, while chat collaboration is on: the run's wait is named
// by its reason code alone (Chat.usage_limit_wait_reason). Who imposed the
// limit and when it resets are the owner's provider and its limits, so they
// are left out; so is the probe flag, which only qualifies that time.
func ForReplyingMember(out *reliantv1.Chat) *reliantv1.Chat {
	if out == nil {
		return nil
	}
	out.UsageLimitWaitReason = UsageLimitWaitReason(out.GetUsageLimitProvider())
	out.UsageLimitProvider = nil
	out.UsageLimitResumesAt = nil
	out.UsageLimitProbing = false
	return out
}

// CollaboratorHoldWhy is the reason an older worker gave a chat member's turn
// that waited for the org's AI accounts, written into the wait's provider. No
// server writes it now (a member's message runs on the account the chat
// already uses, chat-collaboration.md §5.3); it is still read so that a wait
// stored during a rollout is named.
const CollaboratorHoldWhy = "waiting for the organization's accounts; collaborators' messages never use a personal account"

// UsageLimitWaitReason is the closed code for a wait whose provider the
// server wrote (core.Chat.UsageLimitProvider), or nil when no code names it.
func UsageLimitWaitReason(provider string) *reliantv1.UsageLimitWaitReason {
	if !strings.Contains(provider, CollaboratorHoldWhy) {
		return nil
	}
	reason := reliantv1.UsageLimitWaitReason_USAGE_LIMIT_WAIT_REASON_COLLABORATOR_ORG_ACCOUNTS
	return &reason
}

// ForMember is ForViewer with the caller's level recorded
// (Chat.access_level; control-plane docs/design/chat-collaboration.md §12):
// role is the grant the caller read the chat through (authz.Access.Role),
// "" for an org-wide viewer, which is VIEW. viewer_access stays true at every
// level, so a client that predates collaboration shows the chat read-only.
//
// readsProject is whether the caller reads the chat's project too
// (authz.ChatProjectShared). One who does not is told nothing of it: not its
// id, nor the app or project group the chat was started on.
func ForMember(out *reliantv1.Chat, role core.ChatMemberRole, readsProject bool) *reliantv1.Chat {
	out = ForViewer(out)
	if out == nil {
		return nil
	}
	if !readsProject {
		out.ProjectId = ""
		out.AppName = nil
		out.ProjectGroupId = nil
	}
	level := reliantv1.ChatAccessLevel_CHAT_ACCESS_LEVEL_VIEW
	switch role {
	case core.ChatMemberReply:
		level = reliantv1.ChatAccessLevel_CHAT_ACCESS_LEVEL_REPLY
	case core.ChatMemberManage:
		level = reliantv1.ChatAccessLevel_CHAT_ACCESS_LEVEL_MANAGE
	}
	out.AccessLevel = &level
	return out
}

// ElideStepsForViewer leaves every resolved value out of steps, in place: what
// each step produced (its output and its error, which embed the output of
// commands that ran on the owner's machine) and what it was given
// (input_json). A step's input is not the model's words, as a tool call's
// input is: the engine resolved it, and a resolved argument can carry an
// earlier step's or tool's result, which a viewer never reads (D2). What
// stays is which step ran and how it ended (step id, activity, exit code,
// success, duration, attempt, node path).
func ElideStepsForViewer(steps []*reliantv1.StepExecution) {
	for _, s := range steps {
		if s == nil {
			continue
		}
		s.InputJson = ""
		s.OutputJson = ""
		s.ErrorMessage = ""
	}
}

// ElideWorkflowsForViewer is ElideStepsForViewer over every step of every
// workflow in a run tree.
func ElideWorkflowsForViewer(roots []*reliantv1.WorkflowExecution) {
	for _, w := range roots {
		if w == nil {
			continue
		}
		ElideStepsForViewer(w.GetSteps())
		ElideWorkflowsForViewer(w.GetChildren())
	}
}
