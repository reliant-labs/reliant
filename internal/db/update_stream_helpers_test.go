// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"encoding/json"
	"fmt"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/store"
)

// enrichMessageUpdate writes update's data as a message update of its
// message's chat and reads it back through the update stream, which completes
// a message update written without its content blocks
// (chatupdates.Service.GetUpdatesSince). A read that comes back without
// content_blocks is an error: the stream sends such an update as written when
// completing it fails.
func enrichMessageUpdate(ctx context.Context, repo *TestDB, update ChatUpdate) (json.RawMessage, error) {
	msg, err := store.FindMessage(ctx, repo.ORM(), update.EntityID)
	if err != nil || msg == nil {
		return nil, fmt.Errorf("message %s: %v", update.EntityID, err)
	}
	updates := chatupdates.Over(repo)
	before, err := updates.GetLatestUpdateSequence(ctx, msg.ChatID)
	if err != nil {
		return nil, err
	}
	if err := chatupdates.Over(repo).CreateChatUpdate(ctx, msg.ChatID, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_MESSAGE, update.EntityID, string(update.Data)); err != nil {
		return nil, err
	}
	read, err := updates.GetUpdatesSince(ctx, msg.ChatID, before, 1)
	if err != nil {
		return nil, err
	}
	if len(read) != 1 {
		return nil, fmt.Errorf("read %d updates after %d, want the one written", len(read), before)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(read[0].Data, &keys); err != nil {
		return nil, err
	}
	if _, ok := keys["content_blocks"]; !ok {
		return nil, fmt.Errorf("message update %s was not completed: %s", update.EntityID, read[0].Data)
	}
	return read[0].Data, nil
}
