// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"

	"github.com/reliant-labs/reliant/internal/store"
)

// DetachChatProject removes an attachment; one that is not there is not an
// error.
func (r *Repo) DetachChatProject(ctx context.Context, chatID, projectID string) error {
	return store.DeleteChatProject(ctx, r.ORM(), chatID, projectID)
}

// CopyChatProjects gives toChatID fromChatID's attachments (a branch of a
// chat works in the same projects).
func (r *Repo) CopyChatProjects(ctx context.Context, fromChatID, toChatID string) error {
	return store.CopyChatProjects(ctx, r.ORM(), fromChatID, toChatID)
}
