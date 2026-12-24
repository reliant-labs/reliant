// Copyright (c) 2026 Reliant Labs
package db

import (
	"io/fs"
	"path"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/migratekit/compat"
	"github.com/reliant-labs/forge/pkg/testkit"
	forgedb "github.com/reliant-labs/reliant/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 20261223222444_daily_brief_acts_as_owner moves every daily brief acting as
// the app to its owner, so its memory step runs owner-private. Other
// workflows' triggers, and briefs already acting as the owner, are left alone.
const beforeDailyBriefActsAsOwner = 20261223183024 // chats_no_root_workflow_index, the newest before it

func TestDailyBriefActsAsOwnerMigrationHasShortExecutionBound(t *testing.T) {
	t.Parallel()
	body, err := fs.ReadFile(forgedb.Source(), path.Join(forgedb.SourceDir, "20261223222444_daily_brief_acts_as_owner.up.sql"))
	require.NoError(t, err)
	limits, err := compat.ParseTimeouts(string(body))
	require.NoError(t, err)
	require.NotNil(t, limits.Statement)
	assert.Equal(t, 5*time.Second, *limits.Statement)
}

func TestMigrate_DailyBriefActsAsOwner(t *testing.T) {
	testkit.Slow(t, "builds a database through every migration, then migrates it")
	t.Parallel()

	dsn, raw := schemaAt(t, beforeDailyBriefActsAsOwner)
	for _, q := range []string{
		`INSERT INTO projects (id, user_id, name, path, created_at, updated_at, last_active)
			VALUES ('brief-project', 'brief-user', 'p', '/brief-project', now(), now(), now())`,
		`INSERT INTO triggers (id, user_id, project_id, name, kind, workflow, acting_identity, updated_at) VALUES
			('brief-app', 'brief-user', 'brief-project', 'Daily brief', 'schedule', 'builtin://daily-brief', 'app', '2026-01-01'),
			('brief-owner', 'brief-user', 'brief-project', 'Daily brief 2', 'schedule', 'builtin://daily-brief', 'owner', '2026-01-01'),
			('other-app', 'brief-user', 'brief-project', 'Nightly', 'schedule', 'builtin://agent', 'app', '2026-01-01')`,
	} {
		_, err := raw.Exec(q)
		require.NoError(t, err, q)
	}

	_, err := migrate(dsn)
	require.NoError(t, err)
	require.Equal(t, latestEmbedded(t), migrationState(t, raw).Version)

	got := map[string]string{}
	rows, err := raw.Query(`SELECT id, acting_identity FROM triggers`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var id, identity string
		require.NoError(t, rows.Scan(&id, &identity))
		got[id] = identity
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, map[string]string{"brief-app": "owner", "brief-owner": "owner", "other-app": "app"}, got)
	assert.Equal(t, 3, countRows(t, raw, `SELECT count(*) FROM triggers WHERE updated_at = '2026-01-01'`),
		"no person edited them: updated_at is unchanged")
}
