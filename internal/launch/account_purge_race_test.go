// Copyright (c) 2026 Reliant Labs
package launch

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/accountpurge/purgetest"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

func countRows(t *testing.T, repo *db.TestDB, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, repo.ORM().Bun().NewRaw(query, args...).Scan(context.Background(), &n))
	return n
}

// A chat start that is under way when the account's data goes is waited for,
// so its run is recorded as deleted (internal/purgedruns ends it by that
// record). The start already holds its worktree and its project by then, and
// neither side deadlocks. A start that comes afterwards finds no project.
func TestLaunch_AStartDuringAnAccountPurgeIsRecordedAsDeleted(t *testing.T) {
	repo, ctx, projectID, _ := launchFixture(t)
	launcher, _ := newTestLauncher(t, catalogpintest.Repo(t, repo), &fakeStarter{})
	purger := purgetest.New(t, repo)
	purged := make(chan error, 1)
	chatID := uuid.NewString()
	spec := Spec{
		OwnerUserID: launchTestUserID, ProjectID: projectID, NewChatID: chatID,
		Workflow: "builtin://agent", Params: mockModelParams(t), Messages: userSeed("hello"),
		OnChatCreated: func(context.Context, *db.Chat) error {
			go func() {
				_, err := purger.Purge(context.Background(), launchTestUserID)
				purged <- err
			}()
			testkit.Eventually(t, "the purge waits for the start", func() bool {
				return countRows(t, repo, `SELECT count(*) FROM pg_stat_activity
					WHERE datname = current_database() AND wait_event_type = 'Lock'`) > 0
			})
			return nil
		},
	}

	// Its commit lets the purge go on, so what follows the commit may already
	// find the chat gone.
	_, launchErr := launcher.Launch(ctx, chatStartEvent(), spec)
	require.NoError(t, testkit.Receive(t, "the purge", purged), "launch: %v", launchErr)

	assert.Equal(t, 1, countRows(t, repo, `SELECT count(*) FROM purged_workflows WHERE workflow_id = ?`, chatID))
	assert.Zero(t, countRows(t, repo, `SELECT count(*) FROM workflows WHERE id = ?`, chatID))
	assert.Zero(t, countRows(t, repo, `SELECT count(*) FROM chats WHERE id = ?`, chatID))

	late := spec
	late.NewChatID, late.OnChatCreated = uuid.NewString(), nil
	_, err := launcher.Launch(ctx, chatStartEvent(), late)
	require.Error(t, err)
	assert.Zero(t, countRows(t, repo, `SELECT count(*) FROM workflows WHERE id = ?`, late.NewChatID))
}

// The run's row is committed before Temporal is asked for the execution.
// internal/purgedruns relies on it: an open execution without a row is one whose
// row was deleted, never one that is about to get it.
func TestLaunch_TheRunsRowIsCommittedBeforeItsExecutionExists(t *testing.T) {
	repo, ctx, projectID, _ := launchFixture(t)
	starter := &fakeStarter{}
	visible := map[string]bool{}
	starter.beforeRootStart = func(id string) {
		_, err := store.LoadWorkflow(context.Background(), repo.ORM(), id)
		visible[id] = err == nil
	}
	launcher, _ := newTestLauncher(t, catalogpintest.Repo(t, repo), starter)
	chatID := uuid.NewString()

	_, err := launcher.Launch(ctx, chatStartEvent(), Spec{
		OwnerUserID: launchTestUserID, ProjectID: projectID, NewChatID: chatID,
		Workflow: "builtin://agent", Params: mockModelParams(t), Messages: userSeed("hello"),
	})

	require.NoError(t, err)
	assert.Equal(t, map[string]bool{chatID: true}, visible)
}
