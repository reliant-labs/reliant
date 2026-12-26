// Copyright (c) 2026 Reliant Labs

package store_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// An org is found by the person's projects, by what they review there and by
// being named, and only while GTM work waits in it.
func TestListGtmReviewOrgIDs(t *testing.T) {
	ctx := context.Background()
	env := storetest.New(t)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := env.SQL.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	item := func(org, status, reviewer, hash string) {
		t.Helper()
		exec(`INSERT INTO gtm_items (id, org_id, title, format, status, reviewer_user_id, approval_hash)
			VALUES (gen_random_uuid()::text, $1, 't', 'GTM_ITEM_FORMAT_EMAIL', $2, nullif($3, ''), $4)`, org, status, reviewer, hash)
	}
	const review, approved = "GTM_ITEM_STATUS_REVIEW", "GTM_ITEM_STATUS_APPROVED"
	item("reviewed", review, "alice", "")
	item("held", approved, "alice", "h")
	item("done", approved, "alice", "")
	item("named", review, "", "")
	item("unknown", review, "bob", "")
	item("project", review, "bob", "")
	exec(`INSERT INTO projects (id, user_id, name, path, org_id, created_at, updated_at, last_active) VALUES ('p-alice', 'alice', 'p', '/p', 'project', now(), now(), now())`)

	got, err := store.ListGtmReviewOrgIDs(ctx, env.ORM, "alice", []string{"named", "empty"})
	require.NoError(t, err)
	assert.Equal(t, []string{"held", "named", "project", "reviewed"}, got)

	got, err = store.ListGtmReviewOrgIDs(ctx, env.ORM, "bob", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"project", "unknown"}, got)

	_, err = store.ListGtmReviewOrgIDs(ctx, env.ORM, "", nil)
	require.Error(t, err)
}
