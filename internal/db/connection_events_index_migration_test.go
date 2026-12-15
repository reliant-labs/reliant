package db

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

func TestMigrate_ConnectionEventsRetentionBRINIndex(t *testing.T) {
	testkit.Slow(t, "builds a fresh database through every migration")
	t.Parallel()

	_, raw := newMigratedTestDB(t)
	var valid, ready, correctTable, unfiltered bool
	var method, key string
	var keyCount, attributeCount int
	err := raw.QueryRow(`
		SELECT i.indisvalid, i.indisready,
		       i.indrelid = 'public.connection_events'::regclass,
		       am.amname, i.indnkeyatts, i.indnatts,
		       pg_get_indexdef(i.indexrelid, 1, true), i.indpred IS NULL
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_am am ON am.oid = c.relam
		WHERE i.indexrelid = to_regclass('public.connection_events_at_brin')
	`).Scan(&valid, &ready, &correctTable, &method, &keyCount, &attributeCount, &key, &unfiltered)
	require.NoError(t, err, "the retention index must exist after migration")
	require.True(t, valid, "a failed concurrent build must not leave an invalid index")
	require.True(t, ready)
	require.True(t, correctTable)
	require.Equal(t, "brin", method)
	require.Equal(t, 1, keyCount)
	require.Equal(t, 1, attributeCount)
	require.Equal(t, "at", key)
	require.True(t, unfiltered, "retention must cover every audit row")
}
