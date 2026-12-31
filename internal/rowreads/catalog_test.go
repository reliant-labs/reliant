// Copyright (c) 2025 Reliant Labs
package rowreads_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/machinecatalog"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
)

// Provenance, machine names and source diagnostics are read by assertion:
// launch's per-request resolver, the trigger batch, describeDefinition and
// workflowsource each ask the store they hold whether it can say. A store
// that cannot still compiles and quietly attributes nothing, so this holds
// the store every launch wiring site builds (rowreads.WithRepo) to answering
// all three, with what the database says.
func TestRepoAnswersTheCatalogReadsCallersAssertFor(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	daemonID, projectID := uuid.NewString(), uuid.NewString()
	name := "cicd"
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: daemonID, UserID: "test-user", Hostname: &name}))
	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{ID: projectID, UserID: "test-user", Name: "p", Path: "/p/" + projectID, CreatedAt: now, UpdatedAt: now, LastActive: now}))
	db.HoldProjectOnMachineForTest(t, repo, projectID, daemonID)
	workflows, err := projectconfig.EncodeCatalogJSON([]projectconfig.StoredWorkflow{{Name: "release", RelativePath: ".reliant/workflows/release.yaml", YAMLContent: "name: release\n"}})
	require.NoError(t, err)
	_, err = machinecatalog.NewFromORM(repo.ORM(), repo).SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
		ProjectID: projectID, DaemonID: daemonID, ProjectWorkflowsJSON: workflows, PushedAt: now,
	}, false, nil)
	require.NoError(t, err)

	var store any = rowreads.WithRepo(repo)

	provenance, ok := store.(launch.WorkflowProvenanceReader)
	require.True(t, ok, "rowreads.Repo lost ProjectWorkflowProvenance: triggers would attribute no machine")
	copies, err := provenance.ProjectWorkflowProvenance(ctx, projectID)
	require.NoError(t, err)
	require.Len(t, copies, 1)
	require.Equal(t, daemonID, copies[0].DaemonID)
	require.Equal(t, name, copies[0].Machine)

	namer, ok := store.(launch.MachineNamer)
	require.True(t, ok, "rowreads.Repo lost MachineDisplayName")
	require.Equal(t, name, namer.MachineDisplayName(ctx, daemonID))

	diagnostics, ok := store.(workflowsource.SourceDiagnostics)
	require.True(t, ok, "rowreads.Repo lost WorkflowSourceDiagnostic: a missed workflow would say nothing about where it lives")
	hint, err := diagnostics.WorkflowSourceDiagnostic(ctx, projectID, "", "missing")
	require.NoError(t, err)
	require.Contains(t, hint, `no machine provides a workflow "missing"`)
}
