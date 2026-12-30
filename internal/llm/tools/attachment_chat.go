// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"errors"
	"fmt"

	"github.com/reliant-labs/reliant/internal/db"
)

// chatGetter reads a chat by id; every attachment-writing tool's store is one.
type chatGetter interface {
	GetChat(ctx context.Context, id string) (*db.Chat, error)
}

// storingChat is chatID's row, which an attachment the chat's run makes is
// stamped from (chatattach.Stamp), or why nothing can be stored for it.
func storingChat(ctx context.Context, chats chatGetter, chatID string) (*db.Chat, error) {
	if chatID == "" {
		return nil, errors.New("there is no chat to store the file for")
	}
	chat, err := chats.GetChat(ctx, chatID)
	if err != nil {
		return nil, fmt.Errorf("the calling chat could not be read: %w", err)
	}
	if chat == nil || chat.UserID == "" {
		return nil, errors.New("the calling chat could not be read")
	}
	return chat, nil
}
