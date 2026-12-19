// Copyright (c) 2025 Reliant Labs
package db

import (
	"github.com/reliant-labs/reliant/internal/db/core"
)

// SetUpdatePublisher sets where the update streams written over this
// repository publish what they commit (chatupdates.Over, messagewrite.Over,
// ChatActivity): the server's update hubs. It is set after the repository is
// built, because the hubs are built after it; nil (tests, the CLI) publishes
// nothing.
func (r *Repo) SetUpdatePublisher(p core.UpdatePublisher) {
	r.publisher = p
}

// UpdatePublisher is the repository's update publisher (SetUpdatePublisher),
// read when an update commits, so a service built before the publisher was
// set still publishes through it. With none set it publishes nothing.
func (r *Repo) UpdatePublisher() core.UpdatePublisher {
	return repoPublisher{r}
}

// repoPublisher is core.UpdatePublisher over the repository's publisher, read
// at publish time.
type repoPublisher struct{ r *Repo }

func (p repoPublisher) PublishChat(chatID string, seq int64, update core.ChatUpdate) {
	if p.r.publisher != nil {
		p.r.publisher.PublishChat(chatID, seq, update)
	}
}

func (p repoPublisher) PublishUser(update *core.UserUpdate) {
	if p.r.publisher != nil {
		p.r.publisher.PublishUser(update)
	}
}
