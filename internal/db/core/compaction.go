// Copyright (c) 2026 Reliant Labs
package core

import "github.com/google/uuid"

// CompactWorkflowName is the workflow that compacts a thread on request
// (CompactChat). It summarizes a thread beside the chat's own run and is never
// that run: the chat does not name it, and the thread stays its own run's.
const CompactWorkflowName = "builtin://compact"

// compactionWorkflowIDSpace is the UUID namespace of CompactionWorkflowID.
// Changing it lets a compaction started before the change run beside one
// started after it.
var compactionWorkflowIDSpace = uuid.MustParse("6f0b7c55-6d0e-4b5c-9a6e-3f1f6c0f2a57")

// CompactionWorkflowID is the workflow id of chatID's compactions, the same
// for each of them: Temporal refuses a second while one is open, and whoever
// must know whether one is running can ask for it by the chat alone.
func CompactionWorkflowID(chatID string) string {
	return uuid.NewSHA1(compactionWorkflowIDSpace, []byte(chatID)).String()
}
