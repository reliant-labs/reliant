// Copyright (c) 2026 Reliant Labs
package store

// ChatPurgeStatements are the statements that empty a chat before it is
// deleted (chatPurgeSteps), and the one that deletes it.
func ChatPurgeStatements() []string {
	out := []string{deleteChatsSQL}
	for _, step := range chatPurgeSteps {
		out = append(out, step.sql)
	}
	return out
}
