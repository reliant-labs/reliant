// Copyright (c) 2027 Reliant Labs
package core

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
