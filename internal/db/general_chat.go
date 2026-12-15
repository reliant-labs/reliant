package db

import (
	"context"

	"github.com/reliant-labs/reliant/internal/store"
)

// EnsureGeneralChatProject returns the caller's system conversation backing project.
func (r *Repo) EnsureGeneralChatProject(ctx context.Context, userID, orgID string) (string, error) {
	return store.EnsureGeneralChatProject(ctx, r.ORM(), userID, orgID)
}
