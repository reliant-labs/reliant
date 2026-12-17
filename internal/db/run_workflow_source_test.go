package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/store"
)

// A run's workflow source is what its latest root load recorded: recording
// the same source again changes nothing, a run that recorded none reads as
// nil, and an unknown run is not found.
func TestRunWorkflowSourceIsWhatTheRootLoadRecorded(t *testing.T) {
	t.Parallel()
	repo := NewTestRepo(t)
	defer repo.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	userID := "user-" + uuid.NewString()
	projectID := "project-" + uuid.NewString()
	require.NoError(t, repo.CreateProject(ctx, &Project{
		ID: projectID, UserID: userID, Name: "labs", Path: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	chatID := "chat-" + uuid.NewString()
	require.NoError(t, repo.CreateChat(ctx, &Chat{
		ID: chatID, UserID: userID, ProjectID: projectID, Title: "run",
		State: ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	runID := uuid.NewString()
	require.NoError(t, workflowWrites(repo).CreateWorkflow(ctx, &Workflow{
		ID: runID, ChatID: chatID, WorkflowName: "release", Thread: runID, Status: Active(), CreatedAt: now,
	}))

	got, err := repo.GetRunWorkflowSource(ctx, runID)
	require.NoError(t, err)
	assert.Nil(t, got, "a run that recorded no source")

	first := RunWorkflowSource{
		Kind: RunSourceMachine, CatalogPin: "pin-1", DaemonID: "cicd",
		Repos: []config.SyncedRepoState{{Repo: "control-plane", Branch: "main", Commit: "abc123"}},
		Root:  RunRootDefinition{Ref: "release", Source: "project", Path: ".reliant/workflows/release.yaml", ContentHash: "h1"},
	}
	changed, err := repo.RecordRunWorkflowSource(ctx, runID, first)
	require.NoError(t, err)
	assert.True(t, changed)
	changed, err = repo.RecordRunWorkflowSource(ctx, runID, first)
	require.NoError(t, err)
	assert.False(t, changed, "a successor carrying the run's pin records the same source")
	got, err = repo.GetRunWorkflowSource(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, &first, got)

	repinned := first
	repinned.CatalogPin = "pin-2"
	changed, err = repo.RecordRunWorkflowSource(ctx, runID, repinned)
	require.NoError(t, err)
	assert.True(t, changed, "a successor that pinned anew records its own")
	got, err = repo.GetRunWorkflowSource(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, &repinned, got)

	changed, err = repo.RecordRunWorkflowSource(ctx, uuid.NewString(), first)
	require.NoError(t, err)
	assert.False(t, changed, "no run has the id")
	_, err = repo.GetRunWorkflowSource(ctx, uuid.NewString())
	assert.True(t, svcerr.IsNotFound(err), "an unknown run is not found: %v", err)

	// Listing a chat's runs never reads the source.
	runs, err := store.ListChatWorkflows(ctx, repo.ORM(), chatID)
	require.NoError(t, err)
	require.Len(t, runs, 1)
}
