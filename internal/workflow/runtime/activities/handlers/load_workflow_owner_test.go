// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
)

// The definition load names the chat's owner: the only user whose session
// the run may hold (runtime's run_session.go). With no chat it names none.
func TestLoadWorkflowActivity_ReportsTheChatsOwner(t *testing.T) {
	t.Parallel()
	repo := db.NewTestRepo(t)
	defer repo.Close()
	ctx := context.Background()
	owner := "user-" + uuid.NewString()
	now := time.Now().UTC()
	projectID := "project-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: owner, Name: "Owner", Path: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	chatID := "chat-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: chatID, UserID: owner, ProjectID: projectID, Title: "test",
		State: db.ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	activity := NewLoadWorkflowActivity(catalogpintest.Repo(t, repo), workspaceRowsOf(repo))

	out, err := activity.Execute(ctx, LoadWorkflowInput{ChatID: chatID, WorkflowName: "builtin://agent", Root: true})
	require.NoError(t, err)
	assert.Equal(t, owner, out.OwnerUserID)

	out, err = NewLoadWorkflowActivity(nil, nil).Execute(ctx, LoadWorkflowInput{WorkflowName: "builtin://agent"})
	require.NoError(t, err)
	assert.Empty(t, out.OwnerUserID)
}
