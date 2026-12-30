// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// What a chat, a run or a file may do is decided from its end_user_id, which
// therefore outlives the end user: a foreign key would clear it, or refuse the
// rows that copy it.
func TestNoEndUserIDColumnHasAForeignKey(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	var columns, keys []string
	require.NoError(t, env.ORM.Bun().NewRaw(`SELECT table_name FROM information_schema.columns
		WHERE table_schema = 'public' AND column_name = 'end_user_id' ORDER BY 1`).Scan(context.Background(), &columns))
	require.Subset(t, columns, []string{"chats", "workflows"})
	require.NoError(t, env.ORM.Bun().NewRaw(`SELECT c.conname FROM pg_constraint c
		JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = ANY(c.conkey)
		WHERE c.contype = 'f' AND a.attname = 'end_user_id' ORDER BY 1`).Scan(context.Background(), &keys))
	require.Empty(t, keys)
}
