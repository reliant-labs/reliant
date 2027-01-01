// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for ProjectGroup. The generated project_group_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: projectGroupRepo (a *crud.Repo[ProjectGroup]) and the
//     package-level GetProjectGroupByID / ListProjectGroup / CreateProjectGroup / UpdateProjectGroup / DeleteProjectGroup
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     ProjectGroup struct (or your own row type).
//     Placeholders follow the path: bun's `?` off db.Bun() (builders,
//     NewRaw); postgres's $1, $2, … in db.Exec / db.Query / db.QueryRow,
//     which send the SQL as written (`?` there is the jsonb operator).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Each exported func(ctx context.Context, db orm.Context, …) in this file is
// also a method of ProjectGroupExtStore (project_group_ext_store_gen.go, regenerated
// from this file every forge generate), the handle bound: name that in a
// service's Deps — forge wires and mocks it — instead of hand-writing an
// adapter over these functions.
//
// Example (uncomment and adapt):
//
//	func FindProjectGroupBy(ctx context.Context, db orm.Context, /* args */) ([]*ProjectGroup, error) {
//		var rows []*ProjectGroup
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("org_id = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveProjectGroups(ctx context.Context, db orm.Context) ([]*ProjectGroup, error) {
//		return ListProjectGroup(ctx, db, orm.WhereEq("org_id", true))
//	}
//
// A write over many rows is ONE set-based statement, never List then an
// UpdateProjectGroupMasked per row (N round trips: it times out at scale). The
// generated UpdateProjectGroupWhere(ctx, db, values, fields, filters...) is that
// statement over List's own filters. For one it cannot express, go through
// db.Bun() like any raw query (there is no orm.Ident — name columns in the
// SQL, values as `?` arguments):
//
//	func MoveProjectGroups(ctx context.Context, db orm.Context, from, to any) (int64, error) {
//		res, err := db.Bun().NewUpdate().Model((*ProjectGroup)(nil)).
//			Set("org_id = ?", to).
//			Set("updated_at = now()"). // a builder write is not the generated path: stamp it
//			Where("org_id = ?", from).
//			Exec(ctx)
//		if err != nil {
//			return 0, err
//		}
//		return res.RowsAffected()
//	}
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// PROJECT GROUPS (project_groups, project_group_members).
//
// These are rows, not decisions: a group's members are project ids, and
// nothing here intersects them with what a viewer may read. internal/authz
// decides who sees and edits a group, and internal/projectgroups resolves its
// members for one viewer. The visibility predicate of
// ListProjectGroupsVisibleTo is a filter the caller confirms through authz.
//
// VISIBILITY AND folder_saved_at. An ORG group is stored as visibility
// 'private' with folder_saved_at equal to updated_at, so the release before
// folders, which shows an 'org' group to the whole org, shows it to its
// creator alone. That release saves a group without naming folder_saved_at
// and stamps updated_at, so its save ends the equality: a group changed
// there is private here too. Rows written before folders store 'org' until
// saved. This file maps both to core.ProjectGroupOrg and back, and never
// writes 'org'. A query that filters on the column counts folder_saved_at =
// updated_at as 'org'.

// ErrProjectGroupNotFound is a group that does not exist.
var ErrProjectGroupNotFound = svcerr.NotFound("project group")

// InsertProjectGroup stores a new group and, for an explicit group, its
// members in g.MemberIDs order, as one unit (a transaction of its own unless
// ctx already carries one). created_at and updated_at are stamped now.
func InsertProjectGroup(ctx context.Context, db orm.Context, g *core.ProjectGroup) error {
	return db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		now := projectGroupNow()
		g.CreatedAt, g.UpdatedAt = now, now
		if err := CreateProjectGroup(ctx, db, projectGroupFromCore(g)); err != nil {
			return fmt.Errorf("create project group: %w", err)
		}
		return insertProjectGroupMembers(ctx, db, g.ID, g.MemberIDs)
	})
}

// GetProjectGroup returns the group with its stored members, in position
// order, or ErrProjectGroupNotFound.
func GetProjectGroup(ctx context.Context, db orm.Context, id string) (*core.ProjectGroup, error) {
	return getProjectGroup(ctx, db, id, false)
}

// LockProjectGroup is GetProjectGroup taking the group's row lock (FOR
// UPDATE) in ctx's transaction: an edit reads, decides and writes the group
// with no other edit in between. It must run inside a transaction.
func LockProjectGroup(ctx context.Context, db orm.Context, id string) (*core.ProjectGroup, error) {
	if !orm.InTx(ctx) {
		return nil, errors.New("LockProjectGroup must run inside a transaction")
	}
	return getProjectGroup(ctx, db, id, true)
}

func getProjectGroup(ctx context.Context, db orm.Context, id string, lock bool) (*core.ProjectGroup, error) {
	if id == "" {
		return nil, ErrProjectGroupNotFound
	}
	q := db.Bun().NewSelect().Model((*ProjectGroup)(nil)).Where("id = ?", id)
	if lock {
		q = q.For("UPDATE")
	}
	var rows []*ProjectGroup
	if err := q.Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("get project group: %w", err)
	}
	if len(rows) == 0 {
		return nil, ErrProjectGroupNotFound
	}
	groups, err := withProjectGroupMembers(ctx, db, rows)
	if err != nil {
		return nil, err
	}
	return groups[0], nil
}

// ListProjectGroupsVisibleTo lists the groups userID may see in orgID, by
// name: the org's ORG groups and userID's own there. An empty orgID (a
// deployment without orgs) lists userID's groups that have no org. It is a
// visibility predicate; the caller confirms each group through authz (an ORG
// group of another person is seen only by a live member who can read a
// project in it, and a member who has left the org sees none).
func ListProjectGroupsVisibleTo(ctx context.Context, db orm.Context, orgID, userID string) ([]*core.ProjectGroup, error) {
	if userID == "" {
		return []*core.ProjectGroup{}, nil
	}
	var rows []*ProjectGroup
	q := db.Bun().NewSelect().Model(&rows)
	if orgID == "" {
		q = q.Where("org_id IS NULL AND created_by = ? AND visibility = ?", userID, string(core.ProjectGroupPrivate))
	} else {
		q = q.Where("org_id = ?", orgID).
			WhereGroup(" AND ", func(sq *bun.SelectQuery) *bun.SelectQuery {
				return sq.Where("visibility = ?", string(core.ProjectGroupOrg)).
					WhereOr("folder_saved_at = updated_at").
					WhereOr("created_by = ?", userID)
			})
	}
	if err := q.OrderExpr("lower(name), id").Scan(ctx); err != nil {
		return nil, fmt.Errorf("list project groups: %w", err)
	}
	return withProjectGroupMembers(ctx, db, rows)
}

// LockListedProjects locks the rows of the projects a group change lists,
// shares or rewrites (FOR NO KEY UPDATE, in id order) for ctx's transaction,
// before it locks the group, never after. Two changes adding one project to
// two groups take turns on it, so the second sees the first's row, and neither
// a merge nor a move of the project runs in between. An id that names no
// project is ignored.
func LockListedProjects(ctx context.Context, db orm.Context, projectIDs []string) error {
	if !orm.InTx(ctx) {
		return errors.New("LockListedProjects must run inside a transaction")
	}
	if len(projectIDs) == 0 {
		return nil
	}
	var locked []string
	err := db.Bun().NewRaw(`SELECT id FROM projects WHERE id IN (?) ORDER BY id FOR NO KEY UPDATE`, bun.List(projectIDs)).
		Scan(ctx, &locked)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("lock the listed projects: %w", err)
	}
	return nil
}

// RemoveProjectsFromOtherGroups takes projectIDs out of every group but
// keepGroupID. The caller holds their locks (LockListedProjects), which every
// change to their member rows takes first.
func RemoveProjectsFromOtherGroups(ctx context.Context, db orm.Context, projectIDs []string, keepGroupID string) error {
	if len(projectIDs) == 0 {
		return nil
	}
	if _, err := db.Bun().NewDelete().Model((*ProjectGroupMember)(nil)).
		Where("project_id IN (?)", bun.List(projectIDs)).
		Where("group_id <> ?", keepGroupID).
		Exec(ctx); err != nil {
		return fmt.Errorf("take projects out of their other groups: %w", err)
	}
	return nil
}

// ReplaceProjectGroup writes g's name, visibility, membership, tag rule,
// creator and share-added flag, replaces its member list with g.MemberIDs (in order), and stamps
// updated_at, as one unit. A group that does not exist is
// ErrProjectGroupNotFound.
func ReplaceProjectGroup(ctx context.Context, db orm.Context, g *core.ProjectGroup) error {
	return db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		g.UpdatedAt = projectGroupNow()
		res, err := db.Bun().NewUpdate().Model(projectGroupFromCore(g)).
			Column(ProjectGroupFieldName, ProjectGroupFieldVisibility, ProjectGroupFieldFolderSavedAt, ProjectGroupFieldMembership,
				ProjectGroupFieldTagRule, ProjectGroupFieldCreatedBy, ProjectGroupFieldShareAddedProjects,
				ProjectGroupFieldUpdatedAt).
			WherePK().
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("update project group: %w", err)
		}
		if n, err := res.RowsAffected(); err == nil && n == 0 {
			return ErrProjectGroupNotFound
		}
		if _, err := db.Bun().NewDelete().Model((*ProjectGroupMember)(nil)).Where("group_id = ?", g.ID).Exec(ctx); err != nil {
			return fmt.Errorf("replace project group members: %w", err)
		}
		return insertProjectGroupMembers(ctx, db, g.ID, g.MemberIDs)
	})
}

// RemoveProjectGroup deletes a group and its member rows (the cascade). A
// group that does not exist is ErrProjectGroupNotFound.
func RemoveProjectGroup(ctx context.Context, db orm.Context, id string) error {
	res, err := db.Bun().NewDelete().Model((*ProjectGroup)(nil)).Where("id = ?", id).Exec(ctx)
	if err != nil {
		return fmt.Errorf("delete project group: %w", err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrProjectGroupNotFound
	}
	return nil
}

func insertProjectGroupMembers(ctx context.Context, db orm.Context, groupID string, projectIDs []string) error {
	if len(projectIDs) == 0 {
		return nil
	}
	rows := make([]*ProjectGroupMember, len(projectIDs))
	for i, id := range projectIDs {
		rows[i] = &ProjectGroupMember{GroupID: groupID, ProjectID: id, Position: int32(i)}
	}
	if _, err := db.Bun().NewInsert().Model(&rows).Exec(ctx); err != nil {
		return fmt.Errorf("insert project group members: %w", err)
	}
	return nil
}

// withProjectGroupMembers maps rows to core groups, reading every explicit
// group's members in one query.
func withProjectGroupMembers(ctx context.Context, db orm.Context, rows []*ProjectGroup) ([]*core.ProjectGroup, error) {
	out := make([]*core.ProjectGroup, len(rows))
	byID := make(map[string]*core.ProjectGroup, len(rows))
	ids := make([]string, 0, len(rows))
	for i, row := range rows {
		out[i] = projectGroupToCore(row)
		byID[row.ID] = out[i]
		ids = append(ids, row.ID)
	}
	if len(ids) == 0 {
		return out, nil
	}
	var members []*ProjectGroupMember
	if err := db.Bun().NewSelect().Model(&members).
		Where("group_id IN (?)", bun.List(ids)).
		OrderExpr("group_id, position, project_id").
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("list project group members: %w", err)
	}
	for _, m := range members {
		if g := byID[m.GroupID]; g != nil {
			g.MemberIDs = append(g.MemberIDs, m.ProjectID)
		}
	}
	return out, nil
}

// projectGroupNow is a write's time at the precision the column keeps, so
// updated_at and folder_saved_at are stored equal.
func projectGroupNow() time.Time {
	return time.Now().UTC().Truncate(time.Microsecond)
}

func projectGroupFromCore(g *core.ProjectGroup) *ProjectGroup {
	// Never a stored 'org' (VISIBILITY AND folder_saved_at, above).
	visibility := string(g.Visibility)
	var folderSavedAt *time.Time
	if g.Visibility == core.ProjectGroupOrg {
		visibility = string(core.ProjectGroupPrivate)
		savedAt := g.UpdatedAt
		folderSavedAt = &savedAt
	}
	tags := g.TagRule
	if tags == nil {
		tags = []string{}
	}
	return &ProjectGroup{
		ID:            g.ID,
		OrgID:         g.OrgID,
		CreatedBy:     g.CreatedBy,
		Name:          g.Name,
		Visibility:    &visibility,
		FolderSavedAt: folderSavedAt,
		Membership:    string(g.Membership),
		TagRule:       tags,
		CreatedAt:     g.CreatedAt,
		UpdatedAt:     g.UpdatedAt,
		// Written by both the insert and ReplaceProjectGroup.
		ShareAddedProjects: g.ShareAddedProjects,
	}
}

func projectGroupToCore(row *ProjectGroup) *core.ProjectGroup {
	g := &core.ProjectGroup{
		ID:         row.ID,
		OrgID:      row.OrgID,
		CreatedBy:  row.CreatedBy,
		Name:       row.Name,
		Visibility: core.ProjectGroupPrivate,
		Membership: core.ProjectGroupMembership(row.Membership),
		TagRule:    append([]string(nil), row.TagRule...),
		CreatedAt:  row.CreatedAt,
		UpdatedAt:  row.UpdatedAt,

		ShareAddedProjects: row.ShareAddedProjects,
	}
	if row.Visibility != nil {
		g.Visibility = core.ProjectGroupVisibility(*row.Visibility)
	}
	if row.FolderSavedAt != nil && row.FolderSavedAt.Equal(row.UpdatedAt) {
		g.Visibility = core.ProjectGroupOrg
	}
	return g
}

// ProjectGroupExtra carries fields on ProjectGroup that are NOT columns — computed
// values, transient state, anything derived rather than stored. ProjectGroup is
// embedded on ProjectGroupExtra (see project_group_orm.go), so a field added here is a field on
// every ProjectGroup value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type ProjectGroupExtra struct {
}
