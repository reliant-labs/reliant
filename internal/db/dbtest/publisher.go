// Copyright (c) 2025 Reliant Labs
package dbtest

import "github.com/reliant-labs/reliant/internal/db/core"

// Publisher is a core.UpdatePublisher of two funcs, for a test that counts or
// checks what a repository publishes (db.Repo.SetUpdatePublisher). A nil func
// ignores its stream.
type Publisher struct {
	Chat func(chatID string, seq int64, update core.ChatUpdate)
	User func(update *core.UserUpdate)
}

// PublishChat calls Chat.
func (p Publisher) PublishChat(chatID string, seq int64, update core.ChatUpdate) {
	if p.Chat != nil {
		p.Chat(chatID, seq, update)
	}
}

// PublishUser calls User.
func (p Publisher) PublishUser(update *core.UserUpdate) {
	if p.User != nil {
		p.User(update)
	}
}
