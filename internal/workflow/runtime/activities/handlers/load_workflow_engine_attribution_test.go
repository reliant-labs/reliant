package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
)

// A run's root load reports its Reliant Engine attribution from its chat:
// the end user it was started for (chats.end_user_id) and the app that
// started it (chats.engine_app_id). The workflow stamps both on every metered
// call (RunAttribution). Only the root load does; a chat with neither reports
// none.
func TestLoadWorkflowActivity_RootLoadReportsTheEngineAttribution(t *testing.T) {
	t.Parallel()
	repo := db.NewTestRepo(t)
	defer repo.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	app := "svc-" + uuid.NewString()
	projectID := "project-" + uuid.NewString()
	endUser := "eu-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: app, Name: "app", Path: "engine-app://" + app, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err := repo.ORM().Bun().NewRaw(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES (?0, 'org-1', 'cust-1')`, endUser).Exec(ctx)
	require.NoError(t, err)

	newChat := func(endUserID, appID *string) string {
		t.Helper()
		id := "chat-" + uuid.NewString()
		require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
			ID: id, UserID: app, ProjectID: projectID, Title: "run", State: db.ChatStateIdle, NoMachine: true,
			EndUserID: endUserID, EngineAppID: appID, CreatedAt: now, UpdatedAt: now, LastActive: now,
		}))
		return id
	}
	loads := NewLoadWorkflowActivity(catalogpintest.Repo(t, repo), workspaceRowsOf(repo)).WithChatRows(store.NewChatExtStore(repo))

	engineChat := newChat(&endUser, &app)
	out, err := loads.Execute(ctx, LoadWorkflowInput{WorkflowName: "builtin://agent", ChatID: engineChat, Root: true})
	require.NoError(t, err)
	require.Equal(t, endUser, out.EndUserID)
	require.Equal(t, app, out.EngineAppID)

	// A run that goes on after the end user was deleted loads again from the
	// chat (continue-as-new): it is still theirs.
	_, err = repo.ORM().Bun().NewRaw(`DELETE FROM engine_end_users WHERE id = ?0`, endUser).Exec(ctx)
	require.NoError(t, err)
	out, err = loads.Execute(ctx, LoadWorkflowInput{WorkflowName: "builtin://agent", ChatID: engineChat, Root: true})
	require.NoError(t, err)
	require.Equal(t, endUser, out.EndUserID)

	out, err = loads.Execute(ctx, LoadWorkflowInput{WorkflowName: "builtin://agent", ChatID: engineChat})
	require.NoError(t, err)
	require.Empty(t, out.EndUserID, "only the root load reports it")
	require.Empty(t, out.EngineAppID)

	plain := newChat(nil, nil)
	out, err = loads.Execute(ctx, LoadWorkflowInput{WorkflowName: "builtin://agent", ChatID: plain, Root: true})
	require.NoError(t, err)
	require.Empty(t, out.EndUserID)
	require.Empty(t, out.EngineAppID)
}
