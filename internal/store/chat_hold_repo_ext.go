// Copyright (c) 2027 Reliant Labs

// This is the custom-query seam for ChatHold (chat_holds): the reasons a chat
// is held for. The reads every start makes are beside LoadWorkflow
// (ListChatHolds, ListRunHolds), and ReleaseEndedChatHolds beside the other
// writes to a chat.
package store

// ChatHoldExtra carries fields on ChatHold that are not columns; each needs
// the `bun:"-"` tag.
type ChatHoldExtra struct {
}
