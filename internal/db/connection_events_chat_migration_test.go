// Copyright (c) 2026 Reliant Labs
package db

import (
	"context"
	"database/sql"
	"io/fs"
	"strconv"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/migratekit"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	forgedb "github.com/reliant-labs/reliant/db"
)

// embeddedVersionOf is the version of the embedded migration called name.
func embeddedVersionOf(t *testing.T, name string) uint {
	t.Helper()
	files, err := fs.Glob(forgedb.Source(), forgedb.SourceDir+"/*_"+name+".up.sql")
	require.NoError(t, err)
	require.Len(t, files, 1, name)
	base := files[0][strings.LastIndex(files[0], "/")+1:]
	version, err := strconv.ParseUint(strings.TrimSuffix(base, "_"+name+".up.sql"), 10, 64)
	require.NoError(t, err, base)
	return uint(version)
}

// The previous release's rows survive the migrations that give a connection
// event its chat, and its insert still works on the new schema: it names
// neither new column, and both kinds of row read as "no chat recorded" and
// "person not deleted".
func TestMigrate_ConnectionEventsChat(t *testing.T) {
	testkit.Slow(t, "builds a fresh database through every migration")
	t.Parallel()

	first := embeddedVersionOf(t, "connection_events_chat")
	dsn := newEmptyTestDB(t)
	raw := openTestDSN(t, dsn)
	_, err := migratekit.Apply(context.Background(), raw, embeddedUpTo(t, first-1, nil), forgedb.SourceDir)
	require.NoError(t, err)
	require.Less(t, migrationState(t, raw).Version, first)

	const previousInsert = `INSERT INTO connection_events (connection_id, user_id, kind, run_id, actor)
		VALUES ('conn', 'dana', 'used', $1, 'user:dana')`
	_, err = raw.Exec(previousInsert, "before")
	require.NoError(t, err)

	_, err = migrate(dsn)
	require.NoError(t, err)
	require.Equal(t, latestEmbedded(t), migrationState(t, raw).Version)
	_, err = raw.Exec(previousInsert, "after")
	require.NoError(t, err, "the previous release still records a use")

	for _, run := range []string{"before", "after"} {
		var chat sql.NullString
		var deleted bool
		require.NoError(t, raw.QueryRow(`SELECT chat_id, person_deleted FROM connection_events WHERE run_id = $1`, run).
			Scan(&chat, &deleted), run)
		require.False(t, chat.Valid, run)
		require.False(t, deleted, run)
	}

	for index, want := range map[string]struct{ key, where string }{
		"connection_events_user": {"user_id", ""},
		"connection_events_chat": {"chat_id", "(chat_id IS NOT NULL)"},
	} {
		var valid, ready bool
		var key, where string
		require.NoError(t, raw.QueryRow(`
			SELECT indisvalid, indisready, pg_get_indexdef(indexrelid, 1, true), COALESCE(pg_get_expr(indpred, indrelid), '')
			FROM pg_index WHERE indexrelid = to_regclass('public.' || $1)`, index).Scan(&valid, &ready, &key, &where), index)
		require.True(t, valid, "a failed concurrent build must not leave an invalid %s", index)
		require.True(t, ready, index)
		require.Equal(t, want.key, key, index)
		require.Equal(t, want.where, where, index)
	}
}
