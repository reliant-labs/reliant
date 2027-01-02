// Copyright (c) 2027 Reliant Labs
package core

import "time"

// The reasons a chat is held for (chat_holds.reason). A reason this release
// does not know holds the chat all the same.
const (
	ChatHoldProjectDeleted = "project_deleted"
	ChatHoldOrgSuspended   = "org_suspended"
)

// ChatHold is one reason a chat is held for (chat_holds). A held chat starts
// and continues no run.
type ChatHold struct {
	Reason string
	// Ended: the reason no longer applies. The chat stays held until its owner
	// continues it.
	Ended bool
}

// HeldLiveChat is a held chat something of which still reads pending or
// running: one to pause, or to settle once every reason has ended.
type HeldLiveChat struct {
	ChatID, UserID string
	// WorkflowID is the chat's root run and RunID its current execution, ""
	// when none is recorded.
	WorkflowID, RunID string
	// RootLive is false when only something beside the root run is live, as a
	// compaction, and for a root run that was never started.
	RootLive bool
	// Lasting: a reason still applies.
	Lasting bool
	// PauseSent is when the run was last about to be sent its pause for a
	// reason, zero when it never was.
	PauseSent time.Time
	// Overdue: the hold began more than ten minutes ago, or ended that long
	// ago, and the run still reads live.
	Overdue bool
	// SendSettled: a pause about to be sent then has arrived or never will.
	SendSettled bool
}

// HoldCount is how many chats there is a reason to hold, by what they run. A
// chat counts once in each kind that fits it. OnPool is those that take up a
// place on a machine of a pool, which a paused run keeps.
type HoldCount struct {
	Chats, Live, Paused, Queued, OnPool int
}

// Same reports whether nothing happened to the chat between two reads of it.
// What only the clock changes does not count.
func (c HeldLiveChat) Same(other HeldLiveChat) bool {
	return c.ChatID == other.ChatID && c.WorkflowID == other.WorkflowID && c.RunID == other.RunID &&
		c.RootLive == other.RootLive && c.Lasting == other.Lasting && c.PauseSent.Equal(other.PauseSent)
}
