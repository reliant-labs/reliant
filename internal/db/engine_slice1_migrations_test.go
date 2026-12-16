// Copyright (c) 2025 Reliant Labs
package db

import (
	"database/sql"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

// TestEngineSlice1Migrations proves, against a migrated database, what the
// Reliant Engine slice-1 migrations leave behind and that the previous
<<<<<<< HEAD
// release keeps working on it: 20261216031324_webhook_endpoints,
// 20261216031325_published_workflow_catalog,
// 20261216031326_engine_app_projects, 20261216031327_projects_engine_app_index
// and 20261216031328_projects_kind_check_validate.
=======
// release keeps working on it: 20261215215846_webhook_endpoints,
// 20261215215847_published_workflow_catalog,
// 20261215215848_engine_app_projects, 20261215215849_projects_engine_app_index
// and 20261215215850_projects_kind_check_validate.
>>>>>>> refs/remotes/origin/main
func TestEngineSlice1Migrations(t *testing.T) {
	testkit.Slow(t, "a DB-backed test with many round trips to pgtest's Postgres")
	t.Parallel()

	_, raw, cleanup := SetupTestDBWithRawDB(t)
	defer cleanup()

	t.Run("projects.kind", func(t *testing.T) { checkProjectKindMigration(t, raw) })
	t.Run("chats.engine_app_id", func(t *testing.T) { checkChatEngineAppMigration(t, raw) })
	t.Run("webhooks", func(t *testing.T) { checkWebhookMigration(t, raw) })
	t.Run("published catalog", func(t *testing.T) { checkPublishedCatalogMigration(t, raw) })
}

// projects.kind and its CHECK, validated, and the partial unique index of
// at most one Engine app project per service account, which never constrains
// an ordinary project.
func checkProjectKindMigration(t *testing.T, raw *sql.DB) {
	var validated bool
	require.NoError(t, raw.QueryRow(`SELECT convalidated FROM pg_constraint
		  WHERE conname = 'projects_kind_check' AND conrelid = 'projects'::regclass`).Scan(&validated),
		"projects_kind_check is missing after the migration chain")
	require.True(t, validated, "projects_kind_check is NOT VALID: its VALIDATE migration did not run")

	var valid, ready, unique bool
	var key, predicate string
	require.NoError(t, raw.QueryRow(`
		SELECT i.indisvalid, i.indisready, i.indisunique,
		       pg_get_indexdef(i.indexrelid, 1, true), pg_get_expr(i.indpred, i.indrelid)
		  FROM pg_index i
		 WHERE i.indexrelid = to_regclass('public.projects_engine_app_key')
		   AND i.indrelid = 'public.projects'::regclass`).Scan(&valid, &ready, &unique, &key, &predicate),
		"projects_engine_app_key is missing after the migration chain")
	require.True(t, valid, "a failed concurrent build must not leave an invalid index")
	require.True(t, ready)
	require.True(t, unique)
	require.Equal(t, "user_id", key)
	require.Contains(t, predicate, "'engine_app'")

	// The previous release names neither kind nor engine_app_id: its inserts
	// succeed, as often as before for one owner, and are ordinary projects.
	insert := func(id, path string, kind any) error {
		_, err := raw.Exec(`INSERT INTO projects (id, name, path, user_id, is_git_repo, is_forge, created_at, updated_at, last_active, org_id, kind)
			VALUES ($1, 'p', $2, 'mig-user', FALSE, FALSE, now(), now(), now(), 'mig-org', $3)`, id, path, kind)
		return err
	}
	_, err := raw.Exec(`INSERT INTO projects (id, name, path, user_id, is_git_repo, is_forge, created_at, updated_at, last_active, org_id)
		VALUES ('mig-old-1', 'p', '/mig/old-1', 'mig-user', FALSE, FALSE, now(), now(), now(), 'mig-org'),
		       ('mig-old-2', 'p', '/mig/old-2', 'mig-user', FALSE, FALSE, now(), now(), now(), 'mig-org')`)
	require.NoError(t, err, "the previous release's project insert")
	var kinds int
	require.NoError(t, raw.QueryRow(`SELECT count(*) FROM projects WHERE id LIKE 'mig-old-%' AND kind IS NULL`).Scan(&kinds))
	require.Equal(t, 2, kinds, "a project the previous release writes is an ordinary one")

	require.NoError(t, insert("mig-app-1", "engine-app://mig-user", "engine_app"))
	err = insert("mig-app-2", "engine-app://mig-user-2", "engine_app")
	require.Error(t, err, "a second app project for one service account")
	require.Contains(t, err.Error(), "projects_engine_app_key")
	err = insert("mig-other", "/mig/other", "other")
	require.Error(t, err, "a kind the CHECK does not allow")
	require.Contains(t, err.Error(), "projects_kind_check")
}

// chats.engine_app_id is a nullable text column: every chat the previous
// release writes has none.
func checkChatEngineAppMigration(t *testing.T, raw *sql.DB) {
	var dataType, nullable string
	var hasDefault bool
	require.NoError(t, raw.QueryRow(`SELECT data_type, is_nullable, column_default IS NOT NULL
		  FROM information_schema.columns
		 WHERE table_schema = 'public' AND table_name = 'chats' AND column_name = 'engine_app_id'`).Scan(&dataType, &nullable, &hasDefault),
		"chats.engine_app_id is missing after the migration chain")
	require.Equal(t, "text", dataType)
	require.Equal(t, "YES", nullable, "the previous release's chat inserts never name it")
	require.False(t, hasDefault, "NULL is 'not started by an Engine app'")
}

// The webhook tables: one delivery per endpoint and run event, a closed
// status set, and an endpoint's deletion taking its secrets, deliveries and
// their attempts with it.
func checkWebhookMigration(t *testing.T, raw *sql.DB) {
	exec := func(q string, args ...any) error {
		_, err := raw.Exec(q, args...)
		return err
	}
	require.NoError(t, exec(`INSERT INTO webhook_endpoints (id, org_id, created_by, url) VALUES ('mig-ep', 'mig-org', 'mig-user', 'https://example.test/hook')`))
	require.NoError(t, exec(`INSERT INTO webhook_endpoint_secrets (id, endpoint_id, org_id, secret_sealed) VALUES ('mig-sec', 'mig-ep', 'mig-org', '\x00')`))
	require.NoError(t, exec(`INSERT INTO webhook_deliveries (id, endpoint_id, org_id, run_id, seq, event_type) VALUES ('mig-d1', 'mig-ep', 'mig-org', 'mig-run', 1, 'run.completed')`))
	require.NoError(t, exec(`INSERT INTO webhook_delivery_attempts (delivery_id, attempt, attempted_at, succeeded) VALUES ('mig-d1', 1, now(), FALSE)`))

	err := exec(`INSERT INTO webhook_deliveries (id, endpoint_id, org_id, run_id, seq, event_type) VALUES ('mig-d2', 'mig-ep', 'mig-org', 'mig-run', 1, 'run.completed')`)
	require.Error(t, err, "a second delivery of one run event to one endpoint")
	require.Contains(t, err.Error(), "webhook_deliveries_endpoint_event_key")
	err = exec(`INSERT INTO webhook_deliveries (id, endpoint_id, org_id, run_id, seq, event_type, status) VALUES ('mig-d3', 'mig-ep', 'mig-org', 'mig-run', 2, 'run.completed', 'sent')`)
	require.Error(t, err, "a status outside the closed set")
	require.Contains(t, err.Error(), "webhook_deliveries_status_check")
	err = exec(`INSERT INTO webhook_endpoints (id, org_id, created_by, url) VALUES ('mig-ep-blank', '', 'mig-user', 'https://example.test/hook')`)
	require.Error(t, err, "an endpoint with no org")
	require.Contains(t, err.Error(), "webhook_endpoints_ids_not_blank")

	require.NoError(t, exec(`DELETE FROM webhook_endpoints WHERE id = 'mig-ep'`))
	var left int
	require.NoError(t, raw.QueryRow(`SELECT
		(SELECT count(*) FROM webhook_endpoint_secrets WHERE endpoint_id = 'mig-ep') +
		(SELECT count(*) FROM webhook_deliveries WHERE endpoint_id = 'mig-ep') +
		(SELECT count(*) FROM webhook_delivery_attempts WHERE delivery_id = 'mig-d1')`).Scan(&left))
	require.Zero(t, left, "deleting an endpoint leaves its secrets, deliveries or attempts behind")
}

// The published catalog: a version belongs to a published workflow and is
// unique by number, a label points at an existing version, and deleting the
// workflow takes its versions and labels with it.
func checkPublishedCatalogMigration(t *testing.T, raw *sql.DB) {
	exec := func(q string, args ...any) error {
		_, err := raw.Exec(q, args...)
		return err
	}
	version := func(id string, n int, name string) error {
		return exec(`INSERT INTO published_workflow_versions (id, org_id, name, version, bundle_hash, workflows_json, size_bytes, published_by)
			VALUES ($1, 'mig-org', $2, $3, 'h', '[]', 2, 'mig-user')`, id, name, n)
	}
	err := version("mig-v0", 1, "unpublished")
	require.Error(t, err, "a version of a workflow that was never published")
	require.Contains(t, err.Error(), "published_workflow_versions_workflow_fkey")

	require.NoError(t, exec(`INSERT INTO published_workflows (org_id, name, latest_version, created_by) VALUES ('mig-org', 'wf', 1, 'mig-user')`))
	require.NoError(t, version("mig-v1", 1, "wf"))
	err = version("mig-v1b", 1, "wf")
	require.Error(t, err, "a second version 1")
	require.Contains(t, err.Error(), "published_workflow_versions_version_key")
	err = version("mig-v0b", 0, "wf")
	require.Error(t, err, "a version 0")
	require.Contains(t, err.Error(), "published_workflow_versions_version_check")

	require.NoError(t, exec(`INSERT INTO published_workflow_labels (org_id, name, label, version, updated_by) VALUES ('mig-org', 'wf', 'prod', 1, 'mig-user')`))
	err = exec(`INSERT INTO published_workflow_labels (org_id, name, label, version, updated_by) VALUES ('mig-org', 'wf', 'beta', 2, 'mig-user')`)
	require.Error(t, err, "a label at a version that does not exist")
	require.Contains(t, err.Error(), "published_workflow_labels_version_fkey")

	require.NoError(t, exec(`DELETE FROM published_workflows WHERE org_id = 'mig-org' AND name = 'wf'`))
	var left int
	require.NoError(t, raw.QueryRow(`SELECT
		(SELECT count(*) FROM published_workflow_versions WHERE org_id = 'mig-org') +
		(SELECT count(*) FROM published_workflow_labels WHERE org_id = 'mig-org')`).Scan(&left))
	require.Zero(t, left, "deleting a published workflow leaves its versions or labels behind")
}

// beforeEngineSlice1 is projects_one_general_chat_per_user_org, the newest migration before
<<<<<<< HEAD
// 20261216031324_webhook_endpoints.
=======
// 20261215215846_webhook_endpoints.
>>>>>>> refs/remotes/origin/main
const beforeEngineSlice1 = 20261215023952

// TestEngineSlice1MigrationsKeepExistingRows boots the slice-1 migrations
// over a database that already holds people's projects, chats and runs, as
// production does: every old row survives unchanged, satisfies each new
// constraint (projects_kind_check validates over it), and stays writable the
// way the previous release writes it.
func TestEngineSlice1MigrationsKeepExistingRows(t *testing.T) {
	testkit.Slow(t, "builds a database through every migration, then migrates it")
	t.Parallel()
	dsn, raw := schemaAt(t, beforeEngineSlice1)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := raw.Exec(q, args...)
		require.NoError(t, err, q)
	}
	for _, p := range []string{"proj-1", "proj-2"} {
		exec(`INSERT INTO projects (id, user_id, name, path, created_at, updated_at, last_active)
			VALUES ($1, 'u1', $1, '/p/'||$1, now(), now(), now())`, p)
	}
	exec(`INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
		VALUES ('chat-1', 't', 'proj-1', 'u1', now(), now(), now())`)
	exec(`INSERT INTO workflows (id, chat_id, workflow_name, thread, state, created_at)
		VALUES ('run-1', 'chat-1', 'triage', 'main', 2, now())`)

	_, err := migrate(dsn)
	require.NoError(t, err)
	require.Equal(t, latestEmbedded(t), migrationState(t, raw).Version)

	for _, table := range []string{
		"webhook_endpoints", "webhook_endpoint_secrets", "webhook_outbox", "webhook_deliveries", "webhook_delivery_attempts",
		"published_workflows", "published_workflow_versions", "published_workflow_labels", "published_workflow_publish_keys",
	} {
		require.True(t, tableExists(t, raw, table), "%s exists", table)
		require.Equal(t, 0, countRows(t, raw, `SELECT count(*) FROM `+table), "%s starts empty", table)
	}

	// Every old row is an ordinary project and a person's chat, and the
	// CHECK was validated over them.
	require.Equal(t, 2, countRows(t, raw, `SELECT count(*) FROM projects WHERE kind IS NULL`), "old projects have no kind")
	require.Equal(t, 1, countRows(t, raw, `SELECT count(*) FROM chats WHERE engine_app_id IS NULL`), "old chats have no Engine app")
	require.Equal(t, 1, countRows(t, raw, `SELECT count(*) FROM workflows WHERE id = 'run-1' AND chat_id = 'chat-1'`), "the old run is untouched")
	require.Equal(t, 1, countRows(t, raw, `SELECT count(*) FROM pg_constraint
		WHERE conname = 'projects_kind_check' AND conrelid = 'projects'::regclass AND convalidated`), "projects_kind_check validated over the old rows")
	var valid, ready bool
	require.NoError(t, raw.QueryRow(`SELECT indisvalid, indisready FROM pg_index
		WHERE indexrelid = 'public.projects_engine_app_key'::regclass`).Scan(&valid, &ready))
	require.True(t, valid && ready, "projects_engine_app_key built over the old rows is valid and ready")

	// The previous release's writes still go through: a project and a chat
	// that name neither new column, and updates of old rows.
	exec(`INSERT INTO projects (id, user_id, name, path, created_at, updated_at, last_active)
		VALUES ('proj-3', 'u1', 'proj-3', '/p/proj-3', now(), now(), now())`)
	exec(`INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
		VALUES ('chat-2', 't', 'proj-2', 'u1', now(), now(), now())`)
	exec(`UPDATE projects SET name = 'renamed' WHERE id = 'proj-1'`)
	exec(`UPDATE chats SET title = 'renamed' WHERE id = 'chat-1'`)
	require.Equal(t, 3, countRows(t, raw, `SELECT count(*) FROM projects WHERE user_id = 'u1' AND kind IS NULL`))

	// An app project and its chat sit beside the old rows of the same owner.
	exec(`INSERT INTO projects (id, user_id, name, path, kind, created_at, updated_at, last_active)
		VALUES ('app-1', 'u1', 'app', '', 'engine_app', now(), now(), now())`)
	exec(`INSERT INTO chats (id, title, project_id, user_id, engine_app_id, created_at, updated_at, last_active)
		VALUES ('chat-3', 't', 'app-1', 'u1', 'u1', now(), now(), now())`)
}
