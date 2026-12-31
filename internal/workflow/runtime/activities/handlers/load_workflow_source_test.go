// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/machinecatalog"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/closuredigest"
)

// A run records where its definitions come from: its root load describes the
// catalog it pinned, whose machine that is, and the definition its root ref
// resolved to, and its "started" status records that on the run's row
// (#1829 stage 1c). A child load describes nothing; a successor's root load
// that carries the run's pin records the same source however the machine's
// files moved on; one that pins anew records the new catalog.
func TestLoadWorkflowActivity_RootLoadRecordsTheRunsWorkflowSource(t *testing.T) {
	t.Parallel()

	repo := db.NewTestRepo(t)
	defer repo.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	userID := "user-" + uuid.NewString()
	projectID := "project-" + uuid.NewString()
	cicd := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: cicd, UserID: userID}))
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: userID, Name: "labs", Path: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	push := func(version string) string {
		t.Helper()
		// The root declares who decides its approvals (Reliant Engine
		// §4.4): the run records it with its source.
		release := "name: release\ndescription: " + version + "\napiVersion: v2\napproval:\n  decider: org_member\nentry: [s]\nnodes:\n  - id: s\n    type: workflow\n    ref: step\n"
		step := "name: step\napiVersion: v2\nentry: [x]\nnodes:\n  - id: x\n    type: save_message\n    args: {role: assistant, content: hi}\n"
		wj, err := projectconfig.EncodeCatalogJSON([]projectconfig.StoredWorkflow{
			{Slug: "release", Name: "release", RelativePath: ".reliant/workflows/release.yaml", YAMLContent: release},
			{Slug: "step", Name: "step", RelativePath: ".reliant/workflows/step.yaml", YAMLContent: step},
		})
		require.NoError(t, err)
		db.HoldProjectOnMachineForTest(t, repo, projectID, cicd)
		_, err = machinecatalog.NewFromORM(repo.ORM(), repo).SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
			ProjectID: projectID, DaemonID: cicd, ProjectWorkflowsJSON: wj, PushedAt: time.Now().UTC(),
		}, true, nil)
		require.NoError(t, err)
		return release
	}
	original := push("v1")
	noShadow := ""

	newChat := func(daemonID *string) string {
		t.Helper()
		chatID := "chat-" + uuid.NewString()
		require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
			ID: chatID, UserID: userID, ProjectID: projectID, Title: "run",
			State: db.ChatStateIdle, ActiveDaemonID: daemonID,
			CreatedAt: now, UpdatedAt: now, LastActive: now,
		}))
		return chatID
	}
	loads := NewLoadWorkflowActivity(catalogpintest.Repo(t, repo), workspaceRowsOf(repo)).WithSources(store.NewWorkflowExtStore(repo.ORM()))
	statuses := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, repo)))
	// start is a run's root load and its "started" status, as the runtime
	// sends them (DynamicWorkflow, STEP 5 and STEP 6.5).
	start := func(chatID, runID, ref, pin string) *LoadWorkflowOutput {
		t.Helper()
		out, err := loads.Execute(ctx, LoadWorkflowInput{ChatID: chatID, WorkflowName: ref, CatalogPin: pin, Root: true})
		require.NoError(t, err)
		_, err = statuses.Execute(ctx, WorkflowStatusInput{
			ChatID: chatID, WorkflowID: runID, WorkflowName: ref, Status: "started", Thread: runID,
			WorkflowSource: out.WorkflowSource,
		})
		require.NoError(t, err)
		return out
	}
	recorded := func(runID string) *db.RunWorkflowSource {
		t.Helper()
		got, err := readRunSource(ctx, repo, runID)
		require.NoError(t, err)
		return got
	}

	chatID := newChat(&cicd)
	runID := uuid.NewString()
	root := start(chatID, runID, "release", "")
	digest := root.WorkflowSource.Root.ClosureDigest
	require.True(t, strings.HasPrefix(digest, closuredigest.Prefix), "a root that runs `step` has a closure digest: %q", digest)
	want := &db.RunWorkflowSource{
		Kind: db.RunSourceMachine, CatalogPin: root.CatalogPin, DaemonID: cicd,
		Root: db.RunRootDefinition{
			Ref: "release", Source: "project", Path: ".reliant/workflows/release.yaml",
			ContentHash: projectconfig.DefinitionHash([]byte(original)), Shadowed: &noShadow, ClosureDigest: digest,
		},
		ApprovalDecider: db.ApprovalDeciderOrgMember,
	}
	assert.Equal(t, want, root.WorkflowSource)
	assert.Equal(t, want, recorded(runID), "a new run records its source on the row \"started\" creates")

	// A child load describes nothing, and a successor's root load carrying
	// the run's pin records the source the run started with, after a push.
	child, err := loads.Execute(ctx, LoadWorkflowInput{ChatID: chatID, WorkflowName: "step", CatalogPin: root.CatalogPin})
	require.NoError(t, err)
	assert.Nil(t, child.WorkflowSource)
	push("v2")
	start(chatID, runID, "release", root.CatalogPin)
	assert.Equal(t, want, recorded(runID), "the pinned successor executes, and records, what the run started with")

	// A successor that starts afresh (a late wake, the chat's next turn)
	// pins the current catalog and records it.
	fresh := start(chatID, runID, "release", "")
	require.NotEqual(t, root.CatalogPin, fresh.CatalogPin)
	got := recorded(runID)
	assert.Equal(t, fresh.CatalogPin, got.CatalogPin)
	assert.Equal(t, fresh.ProjectDefinition.ContentHash, got.Root.ContentHash)
	assert.NotEqual(t, digest, got.Root.ClosureDigest, "the child the pin did not have is another closure")

	// A run with no machine resolves the union of every machine's catalog,
	// and a builtin root says so.
	unionRun := uuid.NewString()
	builtin := start(newChat(nil), unionRun, "builtin://agent", "")
	assert.Equal(t, &db.RunWorkflowSource{
		Kind: db.RunSourceUnion, CatalogPin: builtin.CatalogPin,
		Root: db.RunRootDefinition{
			Ref: "builtin://agent", Source: "builtin", ContentHash: projectconfig.DefinitionHash(builtin.YAML),
			Shadowed: &noShadow, ClosureDigest: builtin.WorkflowSource.Root.ClosureDigest,
		},
	}, recorded(unionRun))
	assert.True(t, strings.HasPrefix(builtin.WorkflowSource.Root.ClosureDigest, closuredigest.Prefix))

	// A "started" from a workflow that predates the source records nothing.
	oldRun := uuid.NewString()
	_, err = statuses.Execute(ctx, WorkflowStatusInput{ChatID: chatID, WorkflowID: oldRun, WorkflowName: "release", Status: "started", Thread: oldRun})
	require.NoError(t, err)
	assert.Nil(t, recorded(oldRun))
}
