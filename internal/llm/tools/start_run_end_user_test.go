// Copyright (c) 2026 Reliant Labs
package tools

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A run an agent starts from an end user's chat acts for the same end user.
func TestStartRun_CarriesTheCallersEndUser(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	// The app's own run names no end user, as before.
	own := newCaller(t, repo)
	_, err := repo.DB().Exec(`UPDATE chats SET engine_app_id = $2 WHERE id = $1`, own, runTestUser)
	require.NoError(t, err)
	theirs := newCaller(t, repo)
	_, err = repo.DB().Exec(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES ('eu-a', 'o1', 'eu-a')`)
	require.NoError(t, err)
	_, err = repo.DB().Exec(`UPDATE chats SET end_user_id = 'eu-a', engine_app_id = $2 WHERE id = $1`, theirs, runTestUser)
	require.NoError(t, err)

	starter := &fakeRunStarter{}
	for i, caller := range []string{own, theirs} {
		resp := startRunCall(t, repo, starter, caller, "toolu_"+caller, StartRunParams{Workflow: "builtin://agent", Message: "go"})
		require.False(t, resp.IsError, "%d: %s", i, resp.Content)
	}
	calls := starter.calls()
	require.Len(t, calls, 2)
	assert.Empty(t, calls[0].EndUserID)
	assert.Empty(t, calls[0].EngineAppID)
	assert.Equal(t, "eu-a", calls[1].EndUserID)
	assert.Equal(t, runTestUser, calls[1].EngineAppID)
}
