// Copyright (c) 2027 Reliant Labs

package store

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// NewGrants is the authz.Grants read from db: a person's level on a chat
// (chat_members), their role on projects and a project's owners
// (project_members and projects.user_id), all uncached.
func NewGrants(db orm.Context) authz.Grants { return grants{db: db} }

type grants struct{ db orm.Context }

func (g grants) ChatMemberRole(ctx context.Context, chatID, userID string) (core.ChatMemberRole, error) {
	return ChatMemberRole(ctx, g.db, chatID, userID)
}

func (g grants) ProjectGrants(ctx context.Context, userID string, projectIDs []string) (map[string]core.ProjectRole, error) {
	return ProjectGrants(ctx, g.db, userID, projectIDs)
}

func (g grants) ProjectOwners(ctx context.Context, projectID string) ([]string, error) {
	return ProjectOwners(ctx, g.db, projectID)
}
