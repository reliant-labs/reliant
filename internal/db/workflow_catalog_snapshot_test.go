// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
)

// The position checkpoint carries the run's catalog pin, so a restart from it
// can load the definitions the run started with.
func TestWorkflowCheckpointRecordsTheCatalogPin(t *testing.T) {
	repo := NewTestRepo(t)
	defer repo.Close()
	ctx := context.Background()
	workflowID := "wf-" + uuid.NewString()
	require.NoError(t, store.SaveWorkflowCheckpoint(ctx, repo.ORM(), &WorkflowCheckpoint{
		WorkflowID: workflowID, ChatID: "chat-" + uuid.NewString(), NodeID: "loop", LoopIteration: 2, CatalogPin: "pin-1",
	}))
	cp, err := store.LoadWorkflowCheckpoint(ctx, repo.ORM(), workflowID)
	require.NoError(t, err)
	assert.Equal(t, "pin-1", cp.CatalogPin)

	require.NoError(t, store.SaveWorkflowCheckpoint(ctx, repo.ORM(), &WorkflowCheckpoint{WorkflowID: workflowID, ChatID: cp.ChatID, NodeID: "loop"}))
	cp, err = store.LoadWorkflowCheckpoint(ctx, repo.ORM(), workflowID)
	require.NoError(t, err)
	assert.Empty(t, cp.CatalogPin, "a run with no pin records none")
}
