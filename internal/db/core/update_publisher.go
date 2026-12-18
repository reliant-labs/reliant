// Copyright (c) 2025 Reliant Labs
package core

// UpdatePublisher pushes a committed chat or user update to the clients
// streaming it (the server's update hubs). A write calls it only after its
// transaction commits.
type UpdatePublisher interface {
	PublishChat(chatID string, seq int64, update ChatUpdate)
	PublishUser(update *UserUpdate)
}
