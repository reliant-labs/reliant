// Copyright (c) 2027 Reliant Labs

package store

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// NewGrants is the authz.Grants read from db: a person's level on a chat
// (chat_members) and the projects they were named on (project_members), both
// uncached.
func NewGrants(db orm.Context) authz.Grants { return grants{db: db} }

type grants struct{ db orm.Context }

func (g grants) ChatMemberRole(ctx context.Context, chatID, userID string) (core.ChatMemberRole, error) {
	return ChatMemberRole(ctx, g.db, chatID, userID)
}

func (g grants) ProjectGrants(ctx context.Context, userID string, projectIDs []string) (map[string]bool, error) {
	return ProjectGrants(ctx, g.db, userID, projectIDs)
}
