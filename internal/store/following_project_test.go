// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// The database stores "same as its project", and still refuses every other
// value, an empty string, and either shared value on a chat with no org.
func TestChatVisibilityConstraint(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	set := func(q string, args ...any) error {
		_, err := repo.ORM().Bun().NewRaw(q, args...).Exec(context.Background())
		return err
	}
	require.NoError(t, set(`UPDATE chats SET visibility = 'project' WHERE id = ?`, f.PrivateChatID))
	for _, bad := range []string{"", "members", "Project"} {
		err := set(`UPDATE chats SET visibility = ? WHERE id = ?`, bad, f.PrivateChatID)
		assert.ErrorContains(t, err, "chats_visibility_valid", "%q", bad)
	}
	for _, shared := range []string{"org", "project"} {
		err := set(`UPDATE chats SET visibility = ?, org_id = NULL WHERE id = ?`, shared, f.PrivateChatID)
		assert.ErrorContains(t, err, "chats_visibility_valid", "%q with no org", shared)
	}
}

// The shared list holds the chats shared on their own and those that follow a
// project shared with the org, and no follower of anything else.
func TestListSharedChatsListsFollowingChats(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := repo.ORM().Bun().NewRaw(q, args...).Exec(ctx)
		require.NoError(t, err, q)
	}
	// Every listed row carries its project's sharing, as it is.
	list := func(project core.Visibility) []string {
		t.Helper()
		chats, err := store.ListSharedChats(ctx, repo.ORM(), core.SharedChatFilters{OrgID: viewertest.OrgID, ViewerUserID: f.ViewerID})
		require.NoError(t, err)
		ids := []string{}
		for _, c := range chats {
			ids = append(ids, c.ID)
			assert.Equal(t, project, c.ProjectVisibility, "%s carries its project's sharing", c.ID)
		}
		sort.Strings(ids)
		return ids
	}
	both := []string{f.PrivateChatID, f.ChatID}
	sort.Strings(both)
	exec(`UPDATE chats SET visibility = 'project' WHERE id = ?`, f.PrivateChatID)
	assert.Equal(t, both, list(core.VisibilityOrg), "the follower of a shared project is listed")

	exec(`UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID)
	assert.Equal(t, []string{f.ChatID}, list(core.VisibilityPrivate), "not once the project is private")

	exec(`UPDATE projects SET org_id = ?, visibility = 'org', shared_at = NOW() WHERE id = ?`, viewertest.OtherOrgID, f.ProjectID)
	assert.Equal(t, []string{f.ChatID}, list(core.VisibilityOrg), "nor when it is another org's")

	exec(`UPDATE projects SET org_id = ?, delete_after = NOW() + INTERVAL '7 days', deleted_by = user_id WHERE id = ?`, viewertest.OrgID, f.ProjectID)
	assert.Empty(t, list(core.VisibilityOrg), "a deleted project lists nothing")
}

// A by-id read carries the project's sharing, and so does a list of the
// owner's own for the chats that follow it: that is what lets either be shown
// as shared. The other chats of a list carry none, which reads as private.
func TestChatReadsCarryTheProjectsSharing(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	ctx := context.Background()
	_, err := repo.ORM().Bun().NewRaw(`UPDATE chats SET visibility = 'project' WHERE id = ?`, f.PrivateChatID).Exec(ctx)
	require.NoError(t, err)

	byID, err := store.GetChat(ctx, repo.ORM(), f.PrivateChatID)
	require.NoError(t, err)
	row, err := store.GetChatRow(ctx, repo.ORM(), f.PrivateChatID)
	require.NoError(t, err)
	assert.Equal(t, core.VisibilityOrg, byID.ProjectVisibility)
	assert.Equal(t, core.VisibilityOrg, row.ProjectVisibility)
	require.NotNil(t, byID.ProjectOrgID)
	require.NotNil(t, row.ProjectOrgID)
	assert.Equal(t, viewertest.OrgID, *byID.ProjectOrgID)
	assert.Equal(t, viewertest.OrgID, *row.ProjectOrgID)

	listed, err := store.ListChats(ctx, repo.ORM(), core.ChatFilters{UserID: f.OwnerID, Limit: 10})
	require.NoError(t, err)
	shared := map[string]core.Visibility{}
	for _, c := range listed {
		shared[c.ID] = c.ProjectVisibility
	}
	assert.Equal(t, core.VisibilityOrg, shared[f.PrivateChatID], "the follower")
	assert.Equal(t, core.VisibilityPrivate, shared[f.ChatID], "read for followers alone")
}

// The shared list reads an org's shared and following chats from their partial
// index, not by scanning its chats.
func TestSharedChatListUsesItsIndex(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := repo.ORM().Bun().NewRaw(q, args...).Exec(ctx)
		require.NoError(t, err, q)
	}
	// An org's chats are nearly all private.
	exec(`INSERT INTO chats (id, title, project_id, user_id, org_id, created_at, updated_at, last_active, visibility)
		SELECT 'bulk-' || n, 'chat', ?, ?, ?, now(), now(), now() - n * interval '1 second',
			CASE n % 500 WHEN 0 THEN 'org' WHEN 1 THEN 'project' END
		FROM generate_series(1, 20000) n`, f.ProjectID, f.OwnerID, viewertest.OrgID)
	exec(`ANALYZE chats, projects`)

	query := store.SharedChatsQuery(repo.ORM(), core.SharedChatFilters{OrgID: viewertest.OrgID, ViewerUserID: f.ViewerID, Limit: 50})
	var raw string
	require.NoError(t, repo.ORM().QueryRow(ctx, `EXPLAIN (FORMAT JSON) `+query).Scan(&raw))
	var plan []map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &plan))
	assert.True(t, strings.Contains(raw, "chats_shared_or_following_by_org"), "the plan does not use the index:\n%s", raw)
}

// The chats a person was invited to are read from their grants
// (chat_members_user), not by scanning the org's chats.
func TestGrantedChatListReadsFromTheGrants(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := repo.ORM().Bun().NewRaw(q, args...).Exec(ctx)
		require.NoError(t, err, q)
	}
	exec(`INSERT INTO chats (id, title, project_id, user_id, org_id, created_at, updated_at, last_active)
		SELECT 'bulk-' || n, 'chat', ?, ?, ?, now(), now(), now() - n * interval '1 second'
		FROM generate_series(1, 20000) n`, f.ProjectID, f.OwnerID, viewertest.OrgID)
	// Other people's invitations, and a few of the viewer's.
	exec(`INSERT INTO chat_members (chat_id, user_id, role, granted_by)
		SELECT 'bulk-' || n, CASE WHEN n % 4000 = 0 THEN ? ELSE 'person-' || n % 500 END, 'view', ?
		FROM generate_series(1, 20000) n`, f.ViewerID, f.OwnerID)
	exec(`ANALYZE chats, projects, chat_members`)

	filters := core.GrantedChatFilters{OrgID: viewertest.OrgID, ViewerUserID: f.ViewerID, Limit: 50}
	listed, err := store.ListChatsGrantedTo(ctx, repo.ORM(), filters)
	require.NoError(t, err)
	require.Len(t, listed, 5)
	assert.Equal(t, "bulk-4000", listed[0].ID, "most recently active first")
	assert.Equal(t, core.VisibilityOrg, listed[0].ProjectVisibility, "every row carries its project's sharing")

	var raw string
	require.NoError(t, repo.ORM().QueryRow(ctx, `EXPLAIN (FORMAT JSON) `+store.GrantedChatsQuery(repo.ORM(), filters)).Scan(&raw))
	assert.Contains(t, raw, "chat_members_user", "the plan does not start from the person's grants")
	assert.Contains(t, raw, "chats_pkey", "each granted chat is read by its id, not found by scanning the org's")
}
