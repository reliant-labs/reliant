// Copyright (c) 2026 Reliant Labs
//
// The lookups memory.ScopeFor makes BEFORE a memscope.ReadScope exists, and
// the per-person and per-org memory settings rows. None of them returns a
// fact's content: they return a chat's context, ids, and switches. Every id
// they return is re-authorised by internal/authz before it enters a scope
// (a project by CanReadProject, an org by live membership), so a lookup can
// only ever propose, never grant. The fact queries themselves, every one
// scoped, are in memory_repo_ext.go.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

// MemoryChatContext is what memory's scoping needs to know about a chat
// beyond what authz decides from its row.
type MemoryChatContext struct {
	ChatID string
	// SeenOnlyByOwner is true while no one but the chat's owner can read it:
	// its visibility is NULL (private), and it has no chat_members grant. Any
	// other value counts as seen by others, one this build does not know
	// included, and so does a chat that follows a private project. Personal
	// memory is read only in such a chat (MEMORY_DESIGN.md §3.2 rule 1).
	SeenOnlyByOwner bool
	// ProjectIDs are the chat's projects: its own and every chat_projects row.
	ProjectIDs []string
}

// GetMemoryChatContext reads chatID's memory context; NotFound when there is
// no such chat.
func GetMemoryChatContext(ctx context.Context, db orm.Context, chatID string) (*MemoryChatContext, error) {
	out := &MemoryChatContext{}
	var projects orm.StringArray
	err := db.QueryRow(ctx, `SELECT c.id,
  (c.visibility IS NULL AND NOT EXISTS (SELECT 1 FROM chat_members cm WHERE cm.chat_id = c.id)),
  ARRAY(SELECT p FROM (SELECT c.project_id AS p UNION SELECT cp.project_id FROM chat_projects cp WHERE cp.chat_id = c.id) x
        WHERE p IS NOT NULL AND p <> '' ORDER BY p)
FROM chats c WHERE c.id = $1`, chatID).Scan(&out.ChatID, &out.SeenOnlyByOwner, &projects)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, svcerr.NotFound("chat")
	}
	if err != nil {
		return nil, fmt.Errorf("memory chat context: %w", err)
	}
	out.ProjectIDs = []string(projects)
	return out, nil
}

func memoryStrings(ctx context.Context, db orm.Context, what, query string, args ...any) ([]string, error) {
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ListMemoryRepoKeysOfProjects returns the repositories repo facts were
// learned about in these projects (a project's nested repos included).
func ListMemoryRepoKeysOfProjects(ctx context.Context, db orm.Context, projectIDs []string) ([]string, error) {
	return memoryStrings(ctx, db, "memory repo keys", `SELECT DISTINCT repo_key FROM memory_items
WHERE scope = 'repo' AND project_id = ANY($1::text[]) AND status IN ('candidate', 'active') ORDER BY repo_key LIMIT 200`, projectIDs)
}

// ListMemoryOriginProjects returns projects holding live repo facts about
// one of these repositories: candidates for the repo fan-out, each still to
// be checked with authz.CanReadProject.
func ListMemoryOriginProjects(ctx context.Context, db orm.Context, repoKeys []string) ([]string, error) {
	return memoryStrings(ctx, db, "memory origin projects", `SELECT DISTINCT project_id FROM memory_items
WHERE scope = 'repo' AND repo_key = ANY($1::text[]) AND status IN ('candidate', 'active') ORDER BY project_id LIMIT 200`, repoKeys)
}

// ListMemoryOwnedProjects returns the projects of userID's own live project
// and repo facts (the weekly review's projects, still to be authorised).
func ListMemoryOwnedProjects(ctx context.Context, db orm.Context, userID string) ([]string, error) {
	return memoryStrings(ctx, db, "memory owned projects", `SELECT DISTINCT project_id FROM memory_items
WHERE owner_user_id = $1 AND project_id IS NOT NULL AND status IN ('candidate', 'active') ORDER BY project_id LIMIT 500`, userID)
}

// ListMemoryOwnedOrgs returns the orgs of userID's own live org facts and of
// the personal facts they learned in an org.
func ListMemoryOwnedOrgs(ctx context.Context, db orm.Context, userID string) ([]string, error) {
	return memoryStrings(ctx, db, "memory owned orgs", `SELECT DISTINCT org_id FROM memory_items
WHERE owner_user_id = $1 AND org_id IS NOT NULL AND status IN ('candidate', 'active') ORDER BY org_id LIMIT 200`, userID)
}

// ListMemoryProposalOrgs returns orgs with org facts awaiting a person's
// approval: candidates for the weekly review's admin check.
func ListMemoryProposalOrgs(ctx context.Context, db orm.Context) ([]string, error) {
	return memoryStrings(ctx, db, "memory proposal orgs", `SELECT DISTINCT org_id FROM memory_items
WHERE scope = 'org' AND status = 'candidate' ORDER BY org_id LIMIT 200`)
}

// MemoryShareLearnedFacts reports orgID's "Share learned project facts with
// the team" setting; an org with no row shares (the default).
func MemoryShareLearnedFacts(ctx context.Context, db orm.Context, orgID string) (bool, error) {
	var share bool
	err := db.QueryRow(ctx, `SELECT share_learned_facts FROM memory_org_settings WHERE org_id = $1`, orgID).Scan(&share)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("memory org sharing: %w", err)
	}
	return share, nil
}

// SetMemoryShareLearnedFacts records an org admin's sharing switch (the
// caller decided they may: authz.RequireOrgAdmin). Each change bumps the
// row's revision.
func SetMemoryShareLearnedFacts(ctx context.Context, db orm.Context, orgID string, share bool, by string) error {
	if _, err := db.Exec(ctx, `INSERT INTO memory_org_settings (org_id, share_learned_facts, updated_by) VALUES ($1, $2, $3)
ON CONFLICT (org_id) DO UPDATE SET share_learned_facts = EXCLUDED.share_learned_facts, updated_by = EXCLUDED.updated_by,
  revision = memory_org_settings.revision + 1, updated_at = now()`, orgID, share, by); err != nil {
		return fmt.Errorf("set memory org sharing: %w", err)
	}
	return nil
}
