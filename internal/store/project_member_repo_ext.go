// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// The custom-query seam for ProjectMember (project_members: the people on a
// project, as viewers or owners). The generated project_member_orm_gen.go
// is a live projection of the migrations; hand-written queries belong here.

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// ProjectGrants is userID's role on each of projectIDs they hold one on, in
// one statement: the role of their project_members row, and owner for a
// project whose user_id they are. A project absent from the answer is one they
// hold nothing on. It is the project half of the authz.Grants reader, and reads
// uncached (on the pool, or in the transaction ctx carries), so a removal bites
// at the next decision. It says nothing of whether the role admits anyone:
// that is authz's.
func ProjectGrants(ctx context.Context, db orm.Context, userID string, projectIDs []string) (map[string]core.ProjectRole, error) {
	if userID == "" || len(projectIDs) == 0 {
		return nil, nil
	}
	var rows []struct {
		ProjectID string `bun:"project_id"`
		Role      string `bun:"role"`
	}
	if err := db.Bun().NewRaw(`SELECT project_id, role FROM project_members WHERE user_id = ?0 AND project_id = ANY(?1)
		UNION ALL
		SELECT id, ?2 FROM projects WHERE user_id = ?0 AND id = ANY(?1)`,
		userID, pgdialect.Array(projectIDs), string(core.ProjectRoleOwner)).
		Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("project member: reading grants: %w", err)
	}
	held := make(map[string]core.ProjectRole, len(rows))
	for _, r := range rows {
		if held[r.ProjectID] != core.ProjectRoleOwner {
			held[r.ProjectID] = core.ProjectRole(r.Role)
		}
	}
	return held, nil
}

// ProjectOwners is every owner of projectID: its user_id first, then the
// people holding an owner row, oldest first. It is the ONE place that list is
// put together. It says nothing of whether an owner is still a member of the
// project's org: a caller that cares asks authz. A project that does not exist
// has no owners.
func ProjectOwners(ctx context.Context, db orm.Context, projectID string) ([]string, error) {
	if projectID == "" {
		return nil, nil
	}
	var ids []string
	if err := db.Bun().NewRaw(`SELECT user_id FROM (
			SELECT user_id, 0 AS place, created_at FROM projects WHERE id = ?0
			UNION ALL
			SELECT m.user_id, 1, m.created_at FROM project_members m JOIN projects p ON p.id = m.project_id
			WHERE m.project_id = ?0 AND m.role = ?1 AND m.user_id <> p.user_id
		) o ORDER BY place, created_at, user_id`,
		projectID, string(core.ProjectRoleOwner)).
		Scan(ctx, &ids); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("project member: reading owners: %w", err)
	}
	return ids, nil
}

// ProjectMemberProjectIDs is the projects userID was named on, newest name
// first, at most 200: candidates for a list that crosses organizations. Like
// ProjectGrants it says nothing of whether a name admits anyone; the caller
// decides each project through authz.
func ProjectMemberProjectIDs(ctx context.Context, db orm.Context, userID string) ([]string, error) {
	if userID == "" {
		return nil, nil
	}
	var ids []string
	if err := db.Bun().NewSelect().TableExpr(ProjectMemberTableName).Column(ProjectMemberFieldProjectID).
		Where("user_id = ?", userID).
		OrderExpr("created_at DESC").Limit(200).
		Scan(ctx, &ids); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("project member: reading the projects naming a person: %w", err)
	}
	return ids, nil
}

// ProjectMemberExtra carries fields on ProjectMember that are NOT columns —
// computed values, transient state, anything derived rather than stored.
//
// Every field MUST carry the `bun:"-"` tag.
type ProjectMemberExtra struct {
}
