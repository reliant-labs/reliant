package db

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
)

// snapshotChatsView captures the fully migrated view before an older migration
// replaces or drops it. Restoring the actual definition avoids replaying later
// migrations' unrelated schema or data changes and handles dynamic view SQL.
func snapshotChatsView(t *testing.T, raw *sql.DB) func() {
	t.Helper()
	var definition string
	err := raw.QueryRow(`SELECT pg_get_viewdef('chats_with_activity'::regclass, true)`).Scan(&definition)
	require.NoError(t, err)

	return func() {
		t.Helper()
		// CREATE OR REPLACE cannot remove or reorder columns from the old view.
		_, err := raw.Exec(`DROP VIEW IF EXISTS chats_with_activity`)
		require.NoError(t, err)
		_, err = raw.Exec(`CREATE VIEW chats_with_activity AS ` + definition)
		require.NoError(t, err)
	}
}
