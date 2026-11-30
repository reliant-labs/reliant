package db

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

func TestMigrate_StepExecutionsRunIndex(t *testing.T) {
	testkit.Slow(t, "builds a fresh database through every migration")
	t.Parallel()

	_, raw := newMigratedTestDB(t)
	var valid, ready, correctTable bool
	var method, firstKey, secondKey, predicate string
	var keyCount, attributeCount, firstOptions, secondOptions int
	err := raw.QueryRow(`
		SELECT i.indisvalid, i.indisready,
		       i.indrelid = 'public.step_executions'::regclass,
		       am.amname, i.indnkeyatts, i.indnatts,
		       pg_get_indexdef(i.indexrelid, 1, true),
		       pg_get_indexdef(i.indexrelid, 2, true),
		       pg_get_expr(i.indpred, i.indrelid), i.indoption[0], i.indoption[1]
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_am am ON am.oid = c.relam
		WHERE i.indexrelid = to_regclass('public.idx_step_executions_run')
	`).Scan(&valid, &ready, &correctTable, &method, &keyCount, &attributeCount,
		&firstKey, &secondKey, &predicate, &firstOptions, &secondOptions)
	require.NoError(t, err, "the run-outcome index must exist after migration")
	require.True(t, valid, "a failed concurrent build must not leave an invalid index")
	require.True(t, ready)
	require.True(t, correctTable)
	require.Equal(t, "btree", method)
	require.Equal(t, 2, keyCount)
	require.Equal(t, 2, attributeCount)
	require.Equal(t, "run_id", firstKey)
	require.Equal(t, "workflow_id", secondKey)
	require.Equal(t, "(run_id IS NOT NULL)", predicate)
	require.Equal(t, 0, firstOptions, "run_id ASC NULLS LAST")
	require.Equal(t, 0, secondOptions, "workflow_id ASC NULLS LAST")
}
