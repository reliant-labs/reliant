// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for Project. The generated project_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: projectRepo (a *crud.Repo[Project]) and the
//     package-level GetProjectByID / ListProject / CreateProject / UpdateProject / DeleteProject
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     Project struct (or your own row type).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Example (uncomment and adapt):
//
//	func FindProjectBy(ctx context.Context, db orm.Context, /* args */) ([]*Project, error) {
//		var rows []*Project
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("name = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveProjects(ctx context.Context, db orm.Context) ([]*Project, error) {
//		return ListProject(ctx, db, orm.WhereEq("name", true))
//	}
package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/gitremote"
)

// ProjectExtra carries fields on Project that are NOT columns — computed
// values, transient state, anything derived rather than stored. Project is
// embedded on ProjectExtra (see project_orm.go), so a field added here is a field on
// every Project value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type ProjectExtra struct {
}

// InsertProject stores a new project, with the created_at, updated_at and
// last_active the caller set (the generated Create keeps a caller-set
// timestamp). A remote URL is stored without credentials.
func InsertProject(ctx context.Context, db orm.Context, p *core.Project) error {
	// One transaction (or the caller's): a create that fails keeps the
	// path's dismissal, and one that lands clears it.
	return db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if err := CreateProject(ctx, db, projectFromCore(p)); err != nil {
			return fmt.Errorf("failed to create project: %w", err)
		}
		return clearProjectPathDismissal(ctx, db, p.UserID, p.OrgID, p.Path)
	})
}

// GetProject returns the project, or an error naming it when there is none.
func GetProject(ctx context.Context, db orm.Context, id string) (*core.Project, error) {
	row, err := GetProjectByID(ctx, db, id)
	if errors.Is(err, orm.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", svcerr.NotFound("project"), id)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get project: %w", err)
	}
	return projectToCore(row), nil
}

// ListProjectsByIDs returns the projects with these ids, in one query and in
// no particular order; an id with no project is simply absent. Like
// GetProject it reads every row, a project scheduled for deletion included,
// and checks no owner: the caller decides each row (authz.CanReadProject).
func ListProjectsByIDs(ctx context.Context, db orm.Context, ids []string) ([]*core.Project, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var rows []*Project
	err := db.Bun().NewSelect().Model(&rows).
		Where("id IN (?)", bun.List(ids)).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list projects by id: %w", err)
	}
	out := make([]*core.Project, len(rows))
	for i, row := range rows {
		out[i] = projectToCore(row)
	}
	return out, nil
}

// GetProjectByPath returns a project registered at path, or an error naming
// the path when there is none.
func GetProjectByPath(ctx context.Context, db orm.Context, path string) (*core.Project, error) {
	p, err := firstProject(ctx, db, orm.WhereEq(ProjectFieldPath, path))
	if err != nil {
		return nil, fmt.Errorf("failed to get project by path: %w", err)
	}
	if p == nil {
		return nil, fmt.Errorf("%w: %s", svcerr.NotFound("project"), path)
	}
	return p, nil
}

// GetProjectByPathAndUser returns the user's project at path in any org (the
// oldest, when the path is a project in several), or an error naming the
// path when there is none.
func GetProjectByPathAndUser(ctx context.Context, db orm.Context, path, userID string) (*core.Project, error) {
	return GetProjectByPathAndUserInScope(ctx, db, path, userID, nil)
}

// GetProjectByRemoteURLAndUser returns the user's project cloned from
// remoteURL (compared without credentials) in any org (the oldest, when the
// repo is a project in several), or an error naming the URL when there is
// none.
func GetProjectByRemoteURLAndUser(ctx context.Context, db orm.Context, remoteURL, userID string) (*core.Project, error) {
	return GetProjectByRemoteURLAndUserInScope(ctx, db, remoteURL, userID, nil)
}

// GetProjectByPathAndUserInScope is GetProjectByPathAndUser kept to scope:
// the user's project at path in that org (and, when the scope includes them,
// one with no org yet). A nil scope is every org's, as GetProjectByPathAndUser.
// Projects are unique per (org, user, path), so the same path may be a
// project in several orgs; when more than one matches, the oldest is
// returned, so the answer never depends on the plan.
func GetProjectByPathAndUserInScope(ctx context.Context, db orm.Context, path, userID string, scope *core.OrgScope) (*core.Project, error) {
	if path == "" {
		return nil, fmt.Errorf("project path cannot be empty")
	}
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	opts := []orm.QueryOption{orm.WhereEq(ProjectFieldPath, path), orm.WhereEq(ProjectFieldUserID, userID)}
	if scope != nil {
		opts = append(opts, whereOrg(ProjectFieldOrgID, scope))
	}
	p, err := firstProject(ctx, db, append(opts, oldestProjectFirst...)...)
	if err != nil {
		return nil, fmt.Errorf("failed to get project by path and user: %w", err)
	}
	if p == nil {
		return nil, fmt.Errorf("%w: %s", svcerr.NotFound("project"), path)
	}
	return p, nil
}

// GetProjectByRemoteURLAndUserInScope is GetProjectByRemoteURLAndUser kept
// to scope, as GetProjectByPathAndUserInScope is to its path.
func GetProjectByRemoteURLAndUserInScope(ctx context.Context, db orm.Context, remoteURL, userID string, scope *core.OrgScope) (*core.Project, error) {
	if remoteURL == "" {
		return nil, fmt.Errorf("remote URL cannot be empty")
	}
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	opts := []orm.QueryOption{
		orm.WhereEq(ProjectFieldRemoteURL, gitremote.StripCredentials(remoteURL)),
		orm.WhereEq(ProjectFieldUserID, userID),
	}
	if scope != nil {
		opts = append(opts, whereOrg(ProjectFieldOrgID, scope))
	}
	p, err := firstProject(ctx, db, append(opts, oldestProjectFirst...)...)
	if err != nil {
		return nil, fmt.Errorf("failed to get project by remote_url and user: %w", err)
	}
	if p == nil {
		return nil, fmt.Errorf("%w for remote_url: %s", svcerr.NotFound("project"), remoteURL)
	}
	return p, nil
}

// GetProjectByRemoteKeyAndUserInScope returns the user's project of the
// repository remoteURL names, in any form of its remote known to name it (on
// github.com, gitlab.com and bitbucket.org: ssh://, scp-like, https://, a
// trailing .git, any case; elsewhere only the same server and path):
// projects.remote_key = git_remote_key(remoteURL), the one definition of the
// key, in the database (20261125034821_projects_remote_key). Scope as
// GetProjectByRemoteURLAndUserInScope; the oldest when several match (a
// user's duplicates from before the key, or one per org with a nil scope).
// A project scheduled for deletion is returned like any other: the caller
// decides what it means. NotFound when none matches, and when remoteURL names
// no server, such as a local path (its key is NULL, which equals nothing).
func GetProjectByRemoteKeyAndUserInScope(ctx context.Context, db orm.Context, remoteURL, userID string, scope *core.OrgScope) (*core.Project, error) {
	remoteURL = strings.TrimSpace(remoteURL)
	if remoteURL == "" {
		return nil, fmt.Errorf("remote URL cannot be empty")
	}
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	opts := []orm.QueryOption{
		whereRemoteKeyOf(gitremote.StripCredentials(remoteURL)),
		orm.WhereEq(ProjectFieldUserID, userID),
	}
	if scope != nil {
		opts = append(opts, whereOrg(ProjectFieldOrgID, scope))
	}
	p, err := firstProject(ctx, db, append(opts, oldestProjectFirst...)...)
	if err != nil {
		return nil, fmt.Errorf("failed to get project by remote key and user: %w", err)
	}
	if p == nil {
		return nil, fmt.Errorf("%w for remote: %s", svcerr.NotFound("project"), gitremote.Redacted(remoteURL))
	}
	return p, nil
}

// whereRemoteKeyOf matches the projects whose remote_key is remoteURL's.
func whereRemoteKeyOf(remoteURL string) orm.QueryOption {
	return func(q *bun.SelectQuery) {
		q.Where("? = git_remote_key(?)", bun.Ident(ProjectFieldRemoteKey), remoteURL)
	}
}

// GetProjectBySameRemoteAndUserInScope uses the database's repository identity
// for main's alternate-spelling lookup as well.
func GetProjectBySameRemoteAndUserInScope(ctx context.Context, db orm.Context, remoteURL, userID string, scope *core.OrgScope) (*core.Project, error) {
	return GetProjectByRemoteKeyAndUserInScope(ctx, db, remoteURL, userID, scope)
}

// oldestProjectFirst orders a lookup that may match one project per org.
var oldestProjectFirst = []orm.QueryOption{
	orm.WithOrderBy(ProjectFieldCreatedAt, orm.Asc),
	orm.WithOrderBy(ProjectFieldID, orm.Asc),
}

// GetProjectWithUserCheck returns the project when it is the user's, else
// core.ErrProjectNotFound.
func GetProjectWithUserCheck(ctx context.Context, db orm.Context, id, userID string) (*core.Project, error) {
	p, err := firstProject(ctx, db, orm.WhereEq(ProjectFieldID, id), orm.WhereEq(ProjectFieldUserID, userID))
	if err != nil {
		return nil, fmt.Errorf("failed to get project: %w", err)
	}
	if p == nil {
		return nil, core.ErrProjectNotFound
	}
	return p, nil
}

// ListProjects returns the user's projects, most recently active first,
// leaving out those scheduled for deletion (ListDeletedProjects lists them).
// A zero limit is 100, unless All requests every match in one read.
func ListProjects(ctx context.Context, db orm.Context, filters core.ProjectFilters) ([]*core.Project, error) {
	limit := filters.Limit
	if limit == 0 {
		limit = 100
	}
	// A project with a kind (an Engine app's hidden app project) is never
	// listed: no person's list, sidebar or picker shows it.
	opts := []orm.QueryOption{orm.WhereEq(ProjectFieldUserID, filters.UserID), orm.WhereIsNull(ProjectFieldDeleteAfter), orm.WhereIsNull(ProjectFieldKind)}
	if filters.Org != nil {
		opts = append(opts, whereOrg(ProjectFieldOrgID, filters.Org))
	}
	opts = append(opts, orm.WithOrderBy(ProjectFieldLastActive, orm.Desc), orm.WithOrderBy(ProjectFieldID, orm.Asc))
	if !filters.All {
		opts = append(opts, orm.WithLimit(limit), orm.WithOffset(filters.Offset))
	}
	rows, err := ListProject(ctx, db, opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to list projects: %w", err)
	}
	out := make([]*core.Project, len(rows))
	for i, row := range rows {
		out[i] = projectToCore(row)
	}
	return out, nil
}

// ReplaceProject rewrites the user's project's mutable columns from p and
// stamps updated_at. A project that is missing or another user's is left
// alone, without an error.
func ReplaceProject(ctx context.Context, db orm.Context, p *core.Project, userID string) error {
	_, err := db.Bun().NewUpdate().Model(projectFromCore(p)).
		Column(ProjectFieldName, ProjectFieldDescription, ProjectFieldIsGitRepo, ProjectFieldDefaultBranch,
			ProjectFieldRemoteURL, ProjectFieldIsForge, ProjectFieldForgeProjectName, ProjectFieldLastActive).
		Set("updated_at = NOW()").
		Where("id = ?", p.ID).
		Where("user_id = ?", userID).
		Exec(ctx)
	return err
}

// SetProjectForgeName records forge's name for a project (forge.yaml `name`)
// and marks it a forge project. It reports whether it wrote: when both
// already hold it is a no-op, with no updated_at churn, so callers can run it
// on every successful forge read.
func SetProjectForgeName(ctx context.Context, db orm.Context, id, userID, forgeProjectName string) (bool, error) {
	res, err := db.Bun().NewUpdate().Model((*Project)(nil)).
		Set("is_forge = TRUE").
		Set("forge_project_name = ?", forgeProjectName).
		Set("updated_at = NOW()").
		Where("id = ?", id).
		Where("user_id = ?", userID).
		Where("(NOT is_forge OR forge_project_name IS DISTINCT FROM ?)", forgeProjectName).
		Exec(ctx)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// TouchProject stamps the user's project as active now.
func TouchProject(ctx context.Context, db orm.Context, id, userID string) error {
	_, err := db.Bun().NewUpdate().Model((*Project)(nil)).
		Set("last_active = NOW()").
		Set("updated_at = NOW()").
		Where("id = ?", id).
		Where("user_id = ?", userID).
		Exec(ctx)
	return err
}

// SetProjectTags replaces a project's tags (already normalized:
// core.NormalizeProjectTags) and stamps updated_at. It checks no owner: the
// caller decided it may change the project (authz.CanWriteProject). A
// project that does not exist is left alone, without an error.
func SetProjectTags(ctx context.Context, db orm.Context, id string, tags []string) error {
	if tags == nil {
		tags = []string{}
	}
	_, err := db.Bun().NewUpdate().Model((*Project)(nil)).
		Set("tags = ?", pgdialect.Array(tags)).
		Set("updated_at = NOW()").
		Where("id = ?", id).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("set project tags: %w", err)
	}
	return nil
}

// SetProjectTagsIfAuthorized refuses a stale authorization snapshot. The update
// predicate is checked atomically with the write, including after a concurrent
// update of the project has committed.
func SetProjectTagsIfAuthorized(ctx context.Context, db orm.Context, project *core.Project, tags []string) error {
	if tags == nil {
		tags = []string{}
	}
	res, err := db.Bun().NewUpdate().Model((*Project)(nil)).
		Set("tags = ?", pgdialect.Array(tags)).
		Set("updated_at = NOW()").
		Where("id = ?", project.ID).
		Where("user_id = ?", project.UserID).
		Where("org_id IS NOT DISTINCT FROM ?", project.OrgID).
		Where("COALESCE(visibility, '') = ?", string(project.Visibility)).
		Where("delete_after IS NULL").
		Where("purge_started_at IS NULL").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("set authorized project tags: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set authorized project tags rows affected: %w", err)
	}
	if n == 0 {
		return svcerr.NotFound("project")
	}
	return nil
}

// firstProject returns the first project matching opts, or nil when none
// does.
func firstProject(ctx context.Context, db orm.Context, opts ...orm.QueryOption) (*core.Project, error) {
	rows, err := ListProject(ctx, db, append(opts, orm.WithLimit(1))...)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return projectToCore(rows[0]), nil
}

func projectFromCore(p *core.Project) *Project {
	isGitRepo := p.IsGitRepo
	return &Project{
		ID:               p.ID,
		Name:             p.Name,
		Path:             p.Path,
		UserID:           p.UserID,
		Description:      p.Description,
		IsGitRepo:        &isGitRepo,
		DefaultBranch:    p.DefaultBranch,
		RemoteURL:        gitremote.StripCredentialsPtr(p.RemoteURL),
		IsForge:          p.IsForge,
		ForgeProjectName: p.ForgeProjectName,
		OrgID:            p.OrgID,
		Kind:             p.Kind,
		CreatedAt:        p.CreatedAt,
		UpdatedAt:        p.UpdatedAt,
		LastActive:       p.LastActive,
		// Never nil: bun writes a nil slice as NULL, and the column is NOT
		// NULL (an insert stores the project with no tags).
		Tags:              append([]string{}, p.Tags...),
		NoCheckout:        p.NoCheckout,
		SystemGeneralChat: p.SystemGeneralChat,
	}
}

func projectToCore(row *Project) *core.Project {
	return &core.Project{
		ID:                row.ID,
		Name:              row.Name,
		Path:              row.Path,
		UserID:            row.UserID,
		Description:       row.Description,
		IsGitRepo:         row.IsGitRepo != nil && *row.IsGitRepo,
		DefaultBranch:     row.DefaultBranch,
		RemoteURL:         gitremote.StripCredentialsPtr(row.RemoteURL),
		RemoteKey:         row.RemoteKey,
		IsForge:           row.IsForge,
		ForgeProjectName:  row.ForgeProjectName,
		OrgID:             row.OrgID,
		CreatedAt:         row.CreatedAt,
		UpdatedAt:         row.UpdatedAt,
		LastActive:        row.LastActive,
		Visibility:        visibilityOf(row.Visibility),
		SharedAt:          row.SharedAt,
		DeleteAfter:       row.DeleteAfter,
		DeletedBy:         row.DeletedBy,
		PurgeStartedAt:    row.PurgeStartedAt,
		Tags:              append([]string(nil), row.Tags...),
		NoCheckout:        row.NoCheckout,
		SystemGeneralChat: row.SystemGeneralChat,
		Kind:              row.Kind,
	}
}
