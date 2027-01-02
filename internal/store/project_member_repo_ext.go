// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// The custom-query seam for ProjectMember (project_members: the people a
// project's owner named to read it). The generated project_member_orm_gen.go
// is a live projection of the migrations; hand-written queries belong here.

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun/dialect/pgdialect"
)

// ProjectGrants is which of projectIDs userID holds a grant on, in one
// statement. It is the project half of the authz.Grants reader, and reads
// uncached (on the pool, or in the transaction ctx carries), so a removal bites
// at the next decision. It says nothing of whether the grant admits anyone:
// that is authz's.
func ProjectGrants(ctx context.Context, db orm.Context, userID string, projectIDs []string) (map[string]bool, error) {
	if userID == "" || len(projectIDs) == 0 {
		return nil, nil
	}
	var ids []string
	if err := db.Bun().NewSelect().TableExpr(ProjectMemberTableName).Column(ProjectMemberFieldProjectID).
		Where("user_id = ?", userID).
		Where("project_id = ANY(?)", pgdialect.Array(projectIDs)).
		Scan(ctx, &ids); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("project member: reading grants: %w", err)
	}
	held := make(map[string]bool, len(ids))
	for _, id := range ids {
		held[id] = true
	}
	return held, nil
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
