package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/store"
)

// recordRunSource and readRunSource record and read a run's workflow source
// as its callers do: the store's workflows queries over the source's codec.
func recordRunSource(ctx context.Context, repo *TestDB, id string, src RunWorkflowSource) (bool, error) {
	encoded, err := src.Encode()
	if err != nil {
		return false, err
	}
	return store.RecordWorkflowSource(ctx, repo.ORM(), id, encoded)
}

func readRunSource(ctx context.Context, repo *TestDB, id string) (*RunWorkflowSource, error) {
	raw, err := store.GetWorkflowSourceJSON(ctx, repo.ORM(), id)
	if err != nil {
		return nil, err
	}
	return DecodeRunWorkflowSource(raw)
}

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
	require.NoError(t, store.InsertProject(ctx, repo.ORM(), &Project{
		ID: projectID, UserID: userID, Name: "labs", Path: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	chatID := "chat-" + uuid.NewString()
	require.NoError(t, store.InsertChat(ctx, repo.ORM(), &Chat{
		ID: chatID, UserID: userID, ProjectID: projectID, Title: "run",
		State: ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	runID := uuid.NewString()
	require.NoError(t, workflowWrites(repo).CreateWorkflow(ctx, &Workflow{
		ID: runID, ChatID: chatID, WorkflowName: "release", Thread: runID, Status: Active(), CreatedAt: now,
	}))

	got, err := readRunSource(ctx, repo, runID)
	require.NoError(t, err)
	assert.Nil(t, got, "a run that recorded no source")

	first := RunWorkflowSource{
		Kind: RunSourceMachine, CatalogPin: "pin-1", DaemonID: "cicd",
		Repos: []projectconfig.SyncedRepoState{{Repo: "control-plane", Branch: "main", Commit: "abc123"}},
		Root:  RunRootDefinition{Ref: "release", Source: "project", Path: ".reliant/workflows/release.yaml", ContentHash: "h1"},
	}
	changed, err := recordRunSource(ctx, repo, runID, first)
	require.NoError(t, err)
	assert.True(t, changed)
	changed, err = recordRunSource(ctx, repo, runID, first)
	require.NoError(t, err)
	assert.False(t, changed, "a successor carrying the run's pin records the same source")
	got, err = readRunSource(ctx, repo, runID)
	require.NoError(t, err)
	assert.Equal(t, &first, got)

	repinned := first
	repinned.CatalogPin = "pin-2"
	changed, err = recordRunSource(ctx, repo, runID, repinned)
	require.NoError(t, err)
	assert.True(t, changed, "a successor that pinned anew records its own")
	got, err = readRunSource(ctx, repo, runID)
	require.NoError(t, err)
	assert.Equal(t, &repinned, got)

	changed, err = recordRunSource(ctx, repo, uuid.NewString(), first)
	require.NoError(t, err)
	assert.False(t, changed, "no run has the id")
	_, err = readRunSource(ctx, repo, uuid.NewString())
	assert.True(t, svcerr.IsNotFound(err), "an unknown run is not found: %v", err)

	// Listing a chat's runs never reads the source.
	runs, err := store.ListChatWorkflows(ctx, repo.ORM(), chatID)
	require.NoError(t, err)
	require.Len(t, runs, 1)
}
