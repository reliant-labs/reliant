// Copyright (c) 2025 Reliant Labs
package app

import (
	"context"

	"github.com/reliant-labs/reliant/internal/chatactivity"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/streaming"
)

// hubPublisher is core.UpdatePublisher over the two update hubs: each
// committed user and chat update goes out to the web clients watching it. It
// is the graph's UpdatePublisher node (NewUpdatePublisher).
type hubPublisher struct {
	users *UserUpdateHub
	chats *ChatUpdateHub
}

func (p hubPublisher) PublishChat(chatID string, seq int64, update core.ChatUpdate) {
	p.chats.Publish(context.Background(), streaming.UpdateEvent[core.ChatUpdate]{Key: chatID, SequenceNumber: seq, Payload: update})
}

func (p hubPublisher) PublishUser(update *core.UserUpdate) {
	p.users.Publish(context.Background(), streaming.UpdateEvent[core.UserUpdate]{Key: update.UserID, SequenceNumber: update.SequenceNumber, Payload: *update})
}

// updatesOver is the update streams over repo, publishing through pub
// (internal/chatupdates).
func updatesOver(repo *db.Repo, pub core.UpdatePublisher) chatupdates.Service {
	return chatupdates.NewFromORM(repo.ORM(), repo, pub)
}

// activityOver is the chat activity announcer over repo, publishing through
// pub (internal/chatactivity).
func activityOver(repo *db.Repo, pub core.UpdatePublisher) chatactivity.Service {
	return chatactivity.NewFromORM(repo.ORM(), repo, pub)
}
