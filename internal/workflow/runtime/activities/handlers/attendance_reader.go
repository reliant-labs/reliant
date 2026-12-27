// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db"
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
