// Copyright (c) 2026 Reliant Labs
package tools

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

// In an end user's run list_runs and get_run answer with that end user's runs
// only; a run with no end user is not narrowed.
func TestRunTools_AnEndUsersRunReadsOnlyThatEndUsersRuns(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	seed := func(endUser string) string {
		t.Helper()
		id := uuid.NewString()
		seedRun(t, repo, runSeed{id: id, user: runTestUser, title: "run", status: db.Completed()})
		if endUser != "" {
			_, err := repo.DB().Exec(`UPDATE chats SET end_user_id = $2 WHERE id = $1`, id, endUser)
			require.NoError(t, err)
		}
		return id
	}
	for _, id := range []string{"eu-a", "eu-b"} {
		_, err := repo.DB().Exec(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES ($1, 'o1', $1)`, id)
		require.NoError(t, err)
	}
	callerA, earlierA, otherB, own := seed("eu-a"), seed("eu-a"), seed("eu-b"), seed("")

	listed := listRuns(t, repo, callerA, ListRunsParams{})
	assert.Contains(t, listed, earlierA)
	assert.NotContains(t, listed, otherB)
	assert.NotContains(t, listed, own)

	getRun := NewGetRunTool(WithChats(repo), store.NewWorkflowExtStore(repo.ORM()))
	read := func(caller, target string) ToolResponse {
		t.Helper()
		return callRunTool(t, getRun, callerRC(caller, "tc-"+target), GetRunToolName, GetRunParams{RunID: target})
	}
	assert.False(t, read(callerA, earlierA).IsError)
	missing := read(callerA, uuid.NewString())
	require.True(t, missing.IsError)
	for _, target := range []string{otherB, own} {
		resp := read(callerA, target)
		require.True(t, resp.IsError, resp.Content)
		assert.Contains(t, resp.Content, "not found")
	}

	// Nor can it message or stop another's run, though one owner has them all.
	ctl := &fakeRunController{delivered: true}
	control, send := NewControlRunTool(WithChats(repo), ctl), NewSendToRunTool(WithChats(repo), ctl)
	for _, target := range []string{otherB, own} {
		for name, resp := range map[string]ToolResponse{
			"cancel": callRunTool(t, control, callerRC(callerA, "tc-c-"+target), ControlRunToolName, ControlRunParams{RunID: target, Action: "cancel"}),
			"send":   callRunTool(t, send, callerRC(callerA, "tc-s-"+target), SendToRunToolName, SendToRunParams{RunID: target, Message: "hi"}),
		} {
			require.True(t, resp.IsError, "%s: %s", name, resp.Content)
			assert.Contains(t, resp.Content, "not found", name)
		}
	}
	assert.Empty(t, ctl.cancels)
	assert.Empty(t, ctl.deliveries)

	everything := listRuns(t, repo, own, ListRunsParams{})
	for _, id := range []string{callerA, earlierA, otherB} {
		assert.Contains(t, everything, id)
		assert.False(t, read(own, id).IsError)
	}
}
