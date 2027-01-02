package store_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
)

// TestAppProjectNamesEveryProjectColumn holds the list complete: every column
// of the migrated schema that holds a project id (one named *project_id, or a
// foreign key to projects) is named in appProjectColumns once, with a reason,
// and every column it names exists. A migration that adds such a column fails
// here until somebody decides whether its rows keep an app's project.
func TestAppProjectNamesEveryProjectColumn(t *testing.T) {
	w := newLinkWorld(t)
	rows, err := w.env.SQL.QueryContext(context.Background(), `
		SELECT c.table_name || '.' || c.column_name
		FROM information_schema.columns c
		JOIN information_schema.tables tb ON tb.table_schema = c.table_schema AND tb.table_name = c.table_name
		WHERE c.table_schema = 'public' AND tb.table_type = 'BASE TABLE' AND c.column_name LIKE '%project\_id'
		  AND c.table_name <> 'projects'
		UNION
		SELECT con.conrelid::regclass::text || '.' || a.attname
		FROM pg_constraint con
		JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = ANY (con.conkey)
		WHERE con.contype = 'f' AND con.confrelid = 'projects'::regclass`)
	require.NoError(t, err)
	defer rows.Close()
	inSchema := map[string]bool{}
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		inSchema[name] = true
	}
	require.NoError(t, rows.Err())
	require.NotEmpty(t, inSchema)

	named := map[string]bool{}
	for _, c := range store.AppProjectColumns() {
		assert.False(t, named[c.Name], "%s is listed twice", c.Name)
		named[c.Name] = true
		assert.NotEmpty(t, c.Why, "%s says no reason", c.Name)
		assert.True(t, inSchema[c.Name], "%s is listed, but the schema has no such project column: remove it", c.Name)
	}
	for name := range inSchema {
		assert.True(t, named[name],
			"%s holds a project id: say in appProjectColumns (project_app_contents.go) whether its rows keep the project of a deleted app", name)
	}
}

// appProjectContentRows is a row a person or an agent makes, by the column of
// appProjectColumns that it keeps the project by. $1 is the project, $2 its
// owner.
var appProjectContentRows = map[string]string{
	"triggers.project_id":     `INSERT INTO triggers (id, user_id, project_id, name, kind, workflow) VALUES ('t-1', $2, $1, 'nightly', 'schedule', 'agent')`,
	"plans.project_id":        `INSERT INTO plans (id, title, project_id, created_at, updated_at) VALUES ('pl-1', 'Launch by ' || $2, $1, now(), now())`,
	"memory_items.project_id": `INSERT INTO memory_items (id, scope, owner_user_id, project_id, kind, subject, body, author_kind, content_hash) VALUES ('m-1', 'project', $2, $1, 'fact', 'CI', 'runs migrations', 'agent', 'h-1')`,
	"settings.project_id":     `INSERT INTO settings (id, user_id, project_id, key, value, value_type, created_at, updated_at) VALUES ('s-1', $2, $1, 'project.prompts', '[]', 'string', now(), now())`,
	"presets.project_id":      `INSERT INTO presets (id, user_id, project_id, name, slug, tag, params, created_at, updated_at) VALUES ('ps-1', $2, $1, 'Fast', 'fast', 'agent', '{}', now(), now())`,
	"command_favorites.project_id": `INSERT INTO command_favorites (id, user_id, project_id, command_key, created_at)
		VALUES ('f-1', $2, $1, 'npm:test', now())`,
	"project_members.project_id": `INSERT INTO project_members (project_id, user_id, granted_by) VALUES ($1, 'erin', $2)`,
	"project_group_members.project_id": `WITH g AS (INSERT INTO project_groups (id, created_by, name) VALUES ('g-1', $2, 'Shop') RETURNING id)
		INSERT INTO project_group_members (group_id, project_id, position) SELECT id, $1, 0 FROM g`,
	"work_task_projects.project_id": `WITH l AS (
		INSERT INTO work_lanes (id, org_id, name, category, position) VALUES ('wl-1', 'org-a', 'Ready', 'ready', 0) RETURNING id
	), t AS (
		INSERT INTO work_tasks (id, org_id, number, title, lane_id, created_by_kind, created_by_user_id)
		SELECT 'wt-1', 'org-a', 1, 'Ship shop', id, 'person', $2 FROM l RETURNING id
	)
		INSERT INTO work_task_projects (org_id, task_id, project_id) SELECT 'org-a', id, $1 FROM t`,
	"worktrees.project_id": `INSERT INTO worktrees (id, name, path, branch, base_branch, project_id, created_at, updated_at, last_active, deleted_at)
		VALUES ('w-1', 'fix', '/w/fix-' || $2, 'fix', 'main', $1, now(), now(), now(), now())`,
	"worktree_recoveries.project_id": `INSERT INTO worktree_recoveries (id, owner_user_id, source_worktree_id, project_id, daemon_id, capture_id, fence, activity_generation, observation_id, manifest_digest, idempotency_key)
		VALUES ('r-1', $2, 'w-gone', $1, 'd', 'c', 'f', 0, 'o', 'm', 'k')`,
	"background_processes.project_id": `INSERT INTO background_processes (id, command, working_dir, project_id, user_id) VALUES ('b-1', 'npm run dev', '/w', $1, $2)`,
	"connection_grants.project_id": `WITH c AS (INSERT INTO connections (id, user_id, integration_id, auth_kind, name, status) VALUES ('cn-1', $2, 'github', 'oauth2', 'n', 'active') RETURNING id)
		INSERT INTO connection_grants (id, connection_id, principal_kind, workflow_source, project_id, path, definition_digest, granted_by)
		SELECT 'cg-1', id, 'workflow', 'project', $1, 'bot.yaml', 'd', $2 FROM c`,
	"connection_grant_requests.project_id": `WITH c AS (INSERT INTO connections (id, user_id, integration_id, auth_kind, name, status) VALUES ('cn-1', $2, 'github', 'oauth2', 'n', 'active') RETURNING id)
		INSERT INTO connection_grant_requests (id, connection_id, workflow_source, project_id, path, definition_digest, requested_by)
		SELECT 'cr-1', id, 'project', $1, 'bot.yaml', 'd', $2 FROM c`,
	"connection_grant_requests.context_project_id": `WITH c AS (INSERT INTO connections (id, user_id, integration_id, auth_kind, name, status) VALUES ('cn-1', $2, 'github', 'oauth2', 'n', 'active') RETURNING id)
		INSERT INTO connection_grant_requests (id, connection_id, workflow_source, workflow_id, context_project_id, definition_digest, requested_by)
		SELECT 'cr-1', id, 'account', 'wf-1', $1, 'd', $2 FROM c`,
	"pipeline_repos.project_id": `INSERT INTO pipeline_repos (id, org_id, project_id, provider, account_key, repository_id, repository, created_by_user_id)
		VALUES ('pr-1', 'org-a', $1, 'github', 'i', '1', 'acme/shop', $2)`,
	"pipeline_project_settings.project_id": `INSERT INTO pipeline_project_settings (project_id, org_id, updated_by_user_id) VALUES ($1, 'org-a', $2)`,
	"releases.project_id": `INSERT INTO releases (id, org_id, project_id, version, components_json)
		VALUES ('rl-1', 'org-a', $1, '1.0.0', jsonb_build_object('by', $2::text))`,
	"incidents.project_id": `INSERT INTO incidents (id, org_id, project_id, source, fingerprint, severity) VALUES ('i-1', 'org-a', $1, 'main', 'fp-' || $2, 'high')`,
	"project_configs.project_id": `INSERT INTO project_configs (id, project_id, daemon_id, project_memory_md, pushed_at)
		VALUES ('cf-1', $1, 'd-1', 'Notes of ' || $2, now())`,
	"project_machine_catalogs.project_id": `WITH d AS (INSERT INTO daemons (id, user_id, name) VALUES ('d-1', $2, 'd-1') RETURNING id)
		INSERT INTO project_machine_catalogs (project_id, daemon_id, pushed_at) SELECT $1, id, now() FROM d`,
}

// A row of each table that keeps the project does, alone, and the answer names
// the table for the log. Every such column of the list has a case.
func TestDeleteProjectCreatedForApp_KeepsAProjectWithContent(t *testing.T) {
	for _, c := range store.AppProjectColumns() {
		if c.Keeps != store.AppProjectKeptHasContent {
			assert.NotContains(t, appProjectContentRows, c.Name)
			continue
		}
		t.Run(c.Name, func(t *testing.T) {
			insert, ok := appProjectContentRows[c.Name]
			require.True(t, ok, "add a row of %s to appProjectContentRows", c.Name)
			w := newLinkWorld(t)
			id := w.linkApp(shopApp(withRemote)).ProjectID
			w.exec(insert, id, linkOwner)
			res := w.deleteCreated("shop", "app-1")
			assert.Equal(t, store.AppProjectKept, res.Outcome)
			assert.Equal(t, store.AppProjectKeptHasContent, res.Reason)
			table, _, _ := strings.Cut(c.Name, ".")
			assert.Equal(t, table, res.KeptBy)
			assert.Empty(t, w.deletedBy(id))
		})
	}

	for name, set := range map[string]string{
		"description": `UPDATE projects SET description = 'Our shop' WHERE id = $1`,
		"tags":        `UPDATE projects SET tags = '{team:web}' WHERE id = $1`,
		"sharing":     `UPDATE projects SET visibility = 'org', shared_at = now() WHERE id = $1`,
	} {
		t.Run("the project's "+name, func(t *testing.T) {
			w := newLinkWorld(t)
			id := w.linkApp(shopApp(nil)).ProjectID
			w.exec(set, id)
			assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectKept, ProjectID: id,
				Reason: store.AppProjectKeptHasContent, KeptBy: "projects"}, w.deleteCreated("shop", "app-1"))
		})
	}
}

// What is made without a person asking, and another project's content, do not
// keep it.
func TestDeleteProjectCreatedForApp_AutomaticRowsDoNotKeepIt(t *testing.T) {
	w := newLinkWorld(t)
	id := w.linkApp(shopApp(withRemote)).ProjectID
	w.exec(`INSERT INTO project_configs (id, project_id, daemon_id, pushed_at) VALUES ('cf-seed', $1, 'seed', now())`, id)
	w.project("p-other", linkOwner, linkOrg)
	for name, insert := range appProjectContentRows {
		if name != "connection_grants.project_id" && name != "connection_grant_requests.project_id" {
			w.exec(insert, "p-other", linkOwner)
		}
	}
	assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectDeleted, ProjectID: id}, w.deleteCreated("shop", "app-1"))
}
