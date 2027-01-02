// Copyright (c) 2027 Reliant Labs

package store_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

func memberFixture(t *testing.T) (*db.TestDB, *viewertest.Fixture, func(string, ...any) error, func(string) int) {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	exec := func(q string, args ...any) error {
		_, err := repo.ORM().Bun().NewRaw(q, args...).Exec(context.Background())
		return err
	}
	count := func(q string) int {
		t.Helper()
		var n int
		require.NoError(t, repo.ORM().Bun().NewRaw(q).Scan(context.Background(), &n), q)
		return n
	}
	return repo, f, exec, count
}

const nameOnProject = `INSERT INTO project_members (project_id, user_id, granted_by) VALUES (?, ?, 'owner')`

// A project names at most core.MaxProjectMembers people, held by the database.
func TestProjectHasAtMostTheMemberLimit(t *testing.T) {
	_, f, exec, count := memberFixture(t)
	for i := range core.MaxProjectMembers {
		require.NoError(t, exec(nameOnProject, f.ProjectID, fmt.Sprintf("person-%d", i)))
	}
	assert.Equal(t, "project_members_at_most_25", orm.ConstraintName(exec(nameOnProject, f.ProjectID, "one-too-many")))
	// Naming someone already named is no new person.
	require.NoError(t, exec(nameOnProject+` ON CONFLICT DO NOTHING`, f.ProjectID, "person-0"))
	assert.Equal(t, core.MaxProjectMembers, count(`SELECT count(*) FROM project_members`))
}

// A person's roles and a project's owners: the project's user_id is an owner
// without a row, and the database takes no role but viewer and owner. A row
// written without a role, as a server without roles writes it, is a viewer.
func TestProjectRolesAndOwners(t *testing.T) {
	repo, f, exec, _ := memberFixture(t)
	ctx := context.Background()
	require.NoError(t, exec(nameOnProject, f.ProjectID, f.ViewerID))
	require.NoError(t, exec(nameOnProject, f.ProjectID, f.AdminID))

	roles := func(userID string) map[string]core.ProjectRole {
		t.Helper()
		held, err := store.ProjectGrants(ctx, repo.ORM(), userID, []string{f.ProjectID, "no-such-project"})
		require.NoError(t, err)
		return held
	}
	owners := func() []string {
		t.Helper()
		ids, err := store.ProjectOwners(ctx, repo.ORM(), f.ProjectID)
		require.NoError(t, err)
		return ids
	}
	assert.Equal(t, map[string]core.ProjectRole{f.ProjectID: core.ProjectRoleViewer}, roles(f.ViewerID))
	assert.Equal(t, map[string]core.ProjectRole{f.ProjectID: core.ProjectRoleOwner}, roles(f.OwnerID))
	assert.Empty(t, roles(f.OutsiderID))
	assert.Equal(t, []string{f.OwnerID}, owners())

	require.NoError(t, exec(`UPDATE project_members SET role = 'owner' WHERE user_id = ?`, f.AdminID))
	assert.Equal(t, map[string]core.ProjectRole{f.ProjectID: core.ProjectRoleOwner}, roles(f.AdminID))
	assert.Equal(t, []string{f.OwnerID, f.AdminID}, owners(), "the user_id first")
	// A row for the user_id adds no second owner and takes nothing from them.
	require.NoError(t, exec(nameOnProject, f.ProjectID, f.OwnerID))
	assert.Equal(t, []string{f.OwnerID, f.AdminID}, owners())
	assert.Equal(t, map[string]core.ProjectRole{f.ProjectID: core.ProjectRoleOwner}, roles(f.OwnerID))

	assert.Equal(t, "project_members_role_check",
		orm.ConstraintName(exec(`UPDATE project_members SET role = 'editor' WHERE user_id = ?`, f.ViewerID)))

	none, err := store.ProjectOwners(ctx, repo.ORM(), "no-such-project")
	require.NoError(t, err)
	assert.Empty(t, none)
}

// A project keeps no name across orgs, whoever moves it.
func TestProjectOrgChangeKeepsNoMember(t *testing.T) {
	_, f, exec, count := memberFixture(t)
	require.NoError(t, exec(nameOnProject, f.ProjectID, f.ViewerID))
	require.NoError(t, exec(`UPDATE projects SET org_id = org_id, name = 'renamed' WHERE id = ?`, f.ProjectID))
	require.Equal(t, 1, count(`SELECT count(*) FROM project_members`), "an update that moves nothing keeps them")
	require.NoError(t, exec(`UPDATE projects SET org_id = ? WHERE id = ?`, viewertest.OtherOrgID, f.ProjectID))
	assert.Zero(t, count(`SELECT count(*) FROM project_members`))
}

// Deleting a project takes its names with it.
func TestProjectDeleteTakesItsMembers(t *testing.T) {
	repo, f, exec, count := memberFixture(t)
	require.NoError(t, exec(nameOnProject, f.ProjectID, f.ViewerID))
	require.NoError(t, store.DeleteUserProject(context.Background(), repo.ORM(), f.ProjectID, f.OwnerID))
	assert.Zero(t, count(`SELECT count(*) FROM projects WHERE id LIKE 'shared-project-%'`))
	assert.Zero(t, count(`SELECT count(*) FROM project_members`))
}

// The shared projects are found by index, not by reading every project.
func TestSharedProjectListReadsNoWholeTable(t *testing.T) {
	repo, f, exec, _ := memberFixture(t)
	require.NoError(t, exec(`INSERT INTO projects (id, user_id, org_id, name, path, created_at, updated_at, last_active, visibility)
		SELECT 'bulk-' || n, 'someone', ?, 'p', '/bulk/' || n, now(), now(), now(), CASE n % 500 WHEN 0 THEN 'org' END
		FROM generate_series(1, 20000) n`, viewertest.OrgID))
	require.NoError(t, exec(nameOnProject, "bulk-1", f.ViewerID))
	require.NoError(t, exec(`ANALYZE projects, project_members`))

	query := store.SharedProjectsQuery(repo.ORM(), core.SharedProjectFilters{OrgID: viewertest.OrgID, ViewerUserID: f.ViewerID, Limit: 50})
	var plan []string
	require.NoError(t, repo.ORM().Bun().NewRaw("EXPLAIN (COSTS OFF) "+query).Scan(context.Background(), &plan))
	assert.NotContains(t, strings.Join(plan, "\n"), "Seq Scan on projects", "%s", query)
}
