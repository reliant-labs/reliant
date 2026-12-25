package db

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

func TestMigrate_ChatsByProjectGroupIndex(t *testing.T) {
	testkit.Slow(t, "builds a fresh database through every migration")
	t.Parallel()

	_, raw := newMigratedTestDB(t)
	var valid, ready, correctTable bool
	var method, firstKey, secondKey, thirdKey, predicate string
	var keyCount, attributeCount, firstOptions, secondOptions, thirdOptions int
	err := raw.QueryRow(`
		SELECT i.indisvalid, i.indisready,
		       i.indrelid = 'public.chats'::regclass,
		       am.amname, i.indnkeyatts, i.indnatts,
		       pg_get_indexdef(i.indexrelid, 1, true),
		       pg_get_indexdef(i.indexrelid, 2, true),
		       pg_get_indexdef(i.indexrelid, 3, true),
		       pg_get_expr(i.indpred, i.indrelid),
		       i.indoption[0], i.indoption[1], i.indoption[2]
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_am am ON am.oid = c.relam
		WHERE i.indexrelid = to_regclass('public.chats_by_project_group')
	`).Scan(&valid, &ready, &correctTable, &method, &keyCount, &attributeCount,
		&firstKey, &secondKey, &thirdKey, &predicate, &firstOptions, &secondOptions, &thirdOptions)
	require.NoError(t, err, "the project group chats index must exist after migration")
	require.True(t, valid, "a failed concurrent build must not leave an invalid index")
	require.True(t, ready)
	require.True(t, correctTable)
	require.Equal(t, "btree", method)
	require.Equal(t, 3, keyCount)
	require.Equal(t, 3, attributeCount)
	require.Equal(t, "user_id", firstKey)
	require.Equal(t, "project_group_id", secondKey)
	require.Equal(t, "last_active", thirdKey)
	require.Equal(t, "(project_group_id IS NOT NULL)", predicate)
	require.Equal(t, 0, firstOptions, "user_id ASC NULLS LAST")
	require.Equal(t, 0, secondOptions, "project_group_id ASC NULLS LAST")
	require.Equal(t, 3, thirdOptions, "last_active DESC NULLS FIRST")
}
