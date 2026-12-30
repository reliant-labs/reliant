// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// Attendance answers whether a chat's next call has nobody behind it, by the
// rule every call made for the chat is scoped with (chatAttendance,
// org-provider-accounts §11.1), for a reader outside the activities that must
// judge a chat the way its calls are judged: GetPolicyImpact's preview of an
// org's automations policy.
type Attendance struct {
	Store    AttendanceStore
	Triggers AttendanceTriggers
}

// ChatUnattended reports that chat's next call is an unattended run's: a run
// a stored trigger launched (deleted since or not) that nobody has sent a
// message into, or an agent-started run whose lineage root is one. A chat a
// person adopted is attended. Attendance that cannot be decided is
// unattended, as the chat's calls are then scoped (fail closed).
func (a Attendance) ChatUnattended(ctx context.Context, chat *db.Chat) bool {
	return chatAttended(ctx, a.Store, a.Triggers, chat) != verdictAttended
}

// AutomationsChat reports that chat, which nobody attends (ChatUnattended), is
// an automation's: a stored trigger's, one an automation's run started, or one
// that cannot be read. A run started there for nobody has no one to ask. A run
// started through the API has (attendedFrom): whoever started it answers it.
func (a Attendance) AutomationsChat(ctx context.Context, chat *db.Chat) bool {
	verdict, root := attendedFrom(ctx, a.Store, a.Triggers, chat)
	return verdict == verdictUnattended || verdict == verdictUnknown && root == nil
}

// RunMayHandSession reports that another run's message to chat, or a resume it
// asks for, may hand chat's run the owner's session. That needs a chat its
// owner is behind: one a person started in the app; or one started from the
// command line, or by an agent, once the owner has written in it. Until then
// an agent's chat follows the one whose run started it. Never a chat a stored
// trigger launched, even after its owner wrote there: from then on the owner
// hands the session themselves. What cannot be read may not.
//
// It is narrower than ChatUnattended, which decides what the run may do with
// a session it has.
func (a Attendance) RunMayHandSession(ctx context.Context, chat *db.Chat) bool {
	for range maxAttendanceLineage {
		if chat == nil {
			return false
		}
		kind := core.TriggerEventKind(chat.LaunchKind)
		switch {
		case kind == "":
			// No launch event: a branch, or a chat that predates them. The
			// stored origin says whether it was a person's.
			return chat.Origin == core.ChatOriginUser
		case kind.StartedByPerson():
			return true
		case kind.Unattended(), a.Store == nil, a.Triggers == nil:
			return false
		}
		at, err := a.Store.ChatPersonTurnAt(ctx, chat.ID)
		if err != nil {
			logging.WarnContext(ctx, "Could not read whether a chat's owner has written in it; another run hands it no session", "chatID", chat.ID, "error", err)
			return false
		}
		if at != nil {
			return true
		}
		if kind != core.TriggerEventKindAgentStartRun {
			return false
		}
		chat, _ = startedBy(ctx, a.Store, a.Triggers, chat)
	}
	return false
}
