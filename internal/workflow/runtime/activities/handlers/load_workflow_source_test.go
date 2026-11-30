// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
)

// A run's root load records on the run where its definitions come from: the
// catalog it pinned, whose machine that is, and the definition its root ref
// resolved to (#1829 stage 1c). A child load records nothing; a successor's
// root load that carries the run's pin leaves the record as it is, however
// the machine's files moved on; one that pins anew records the new catalog.
func TestLoadWorkflowActivity_RootLoadRecordsTheRunsWorkflowSource(t *testing.T) {
	t.Parallel()

	repo := db.NewTestRepo(t)
	defer repo.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	userID := "user-" + uuid.NewString()
	projectID := "project-" + uuid.NewString()
	cicd := uuid.NewString()
	require.NoError(t, repo.UpsertDaemon(ctx, &db.Daemon{ID: cicd, UserID: userID}))
	require.NoError(t, repo.CreateProject(ctx, &db.Project{
		ID: projectID, UserID: userID, Name: "labs", Path: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	push := func(version string) string {
		t.Helper()
		release := "name: release\ndescription: " + version + "\napiVersion: v2\nentry: [s]\nnodes:\n  - id: s\n    type: workflow\n    ref: step\n"
		step := "name: step\napiVersion: v2\nentry: [x]\nnodes:\n  - id: x\n    type: save_message\n    args: {role: assistant, content: hi}\n"
		wj, err := config.EncodeCatalogJSON([]config.StoredWorkflow{
			{Slug: "release", Name: "release", RelativePath: ".reliant/workflows/release.yaml", YAMLContent: release},
			{Slug: "step", Name: "step", RelativePath: ".reliant/workflows/step.yaml", YAMLContent: step},
		})
		require.NoError(t, err)
		db.HoldProjectOnMachineForTest(t, repo, projectID, cicd)
		_, err = repo.SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
			ProjectID: projectID, DaemonID: cicd, ProjectWorkflowsJSON: wj, PushedAt: time.Now().UTC(),
		}, true, nil)
		require.NoError(t, err)
		return release
	}
	original := push("v1")

	newRun := func(chat *db.Chat, ref string) string {
		t.Helper()
		require.NoError(t, repo.CreateChat(ctx, chat))
		runID := uuid.NewString()
		require.NoError(t, repo.CreateWorkflow(ctx, &db.Workflow{
			ID: runID, ChatID: chat.ID, WorkflowName: ref, Thread: runID, Status: db.Active(), CreatedAt: now,
		}))
		return runID
	}
	chatID := "chat-" + uuid.NewString()
	runID := newRun(&db.Chat{
		ID: chatID, UserID: userID, ProjectID: projectID, Title: "run",
		State: db.ChatStateIdle, ActiveDaemonID: &cicd,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}, "release")
	activity := NewLoadWorkflowActivity(repo, workspaceRowsOf(repo))

	root, err := activity.Execute(ctx, LoadWorkflowInput{ChatID: chatID, WorkflowName: "release", WorkflowID: runID})
	require.NoError(t, err)
	want := &db.RunWorkflowSource{
		Kind: db.RunSourceMachine, CatalogPin: root.CatalogPin, DaemonID: cicd,
		Root: db.RunRootDefinition{
			Ref: "release", Source: "project", Path: ".reliant/workflows/release.yaml",
			ContentHash: config.DefinitionHash([]byte(original)),
		},
	}
	got, err := repo.GetRunWorkflowSource(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, want, got)

	// A child load records nothing, and a successor's root load carrying the
	// run's pin records the source the run started with, after a push.
	_, err = activity.Execute(ctx, LoadWorkflowInput{ChatID: chatID, WorkflowName: "step", CatalogPin: root.CatalogPin})
	require.NoError(t, err)
	push("v2")
	_, err = activity.Execute(ctx, LoadWorkflowInput{ChatID: chatID, WorkflowName: "release", WorkflowID: runID, CatalogPin: root.CatalogPin})
	require.NoError(t, err)
	got, err = repo.GetRunWorkflowSource(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, want, got, "the pinned successor executes, and records, what the run started with")

	// A successor that starts afresh (a late wake) pins the current catalog
	// and records it.
	fresh, err := activity.Execute(ctx, LoadWorkflowInput{ChatID: chatID, WorkflowName: "release", WorkflowID: runID})
	require.NoError(t, err)
	require.NotEqual(t, root.CatalogPin, fresh.CatalogPin)
	got, err = repo.GetRunWorkflowSource(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, fresh.CatalogPin, got.CatalogPin)
	assert.Equal(t, fresh.ProjectDefinition.ContentHash, got.Root.ContentHash)

	// A run with no machine resolves the union of every machine's catalog;
	// a builtin root says so.
	unionChat := "chat-" + uuid.NewString()
	unionRun := newRun(&db.Chat{
		ID: unionChat, UserID: userID, ProjectID: projectID, Title: "run",
		State: db.ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}, "builtin://agent")
	builtin, err := activity.Execute(ctx, LoadWorkflowInput{ChatID: unionChat, WorkflowName: "builtin://agent", WorkflowID: unionRun})
	require.NoError(t, err)
	got, err = repo.GetRunWorkflowSource(ctx, unionRun)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, db.RunSourceUnion, got.Kind)
	assert.Equal(t, builtin.CatalogPin, got.CatalogPin)
	assert.Empty(t, got.DaemonID)
	assert.Equal(t, db.RunRootDefinition{Ref: "builtin://agent", Source: "builtin", ContentHash: config.DefinitionHash(builtin.YAML)}, got.Root)

	// A run that recorded nothing reads as nil, and a load naming a run with
	// no row still loads: the record is provenance, never a gate.
	unrecorded := newRun(&db.Chat{
		ID: "chat-" + uuid.NewString(), UserID: userID, ProjectID: projectID, Title: "run",
		State: db.ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}, "release")
	got, err = repo.GetRunWorkflowSource(ctx, unrecorded)
	require.NoError(t, err)
	assert.Nil(t, got)
	_, err = activity.Execute(ctx, LoadWorkflowInput{ChatID: chatID, WorkflowName: "release", WorkflowID: uuid.NewString()})
	require.NoError(t, err)
}
