// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/machinecatalog"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/catalogreads"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// countingRepo counts the reads a workflow resolution makes.
type countingRepo struct {
	catalogpin.Repo
	catalogs, drafts, draftBatches atomic.Int64
	// workflowFiles counts reads of every machine's workflow files of a
	// project to say where a missed workflow is.
	workflowFiles atomic.Int64
}

func (r *countingRepo) ProjectWorkflowFiles(ctx context.Context, projectID string) (*catalogreads.WorkflowFiles, error) {
	r.workflowFiles.Add(1)
	return r.Catalog.ProjectWorkflowFiles(ctx, projectID)
}

func (r *countingRepo) WorkflowSourceDiagnostic(ctx context.Context, projectID, daemonID, ref string) (string, error) {
	r.workflowFiles.Add(1)
	return r.Catalog.WorkflowSourceDiagnostic(ctx, projectID, daemonID, ref)
}

func (r *countingRepo) GetWorkflowDraftsBySlugs(ctx context.Context, userID string, slugs []string) (*db.WorkflowDraftsBySlug, error) {
	r.draftBatches.Add(1)
	return r.Drafts.GetWorkflowDraftsBySlugs(ctx, userID, slugs)
}

func (r *countingRepo) GetProjectMachineWorkflowsJSON(ctx context.Context, projectID, daemonID string) (*string, bool, error) {
	r.catalogs.Add(1)
	return r.Catalog.GetProjectMachineWorkflowsJSON(ctx, projectID, daemonID)
}

func (r *countingRepo) GetUsableWorkflowBySlug(ctx context.Context, userID, slug string) (*db.WorkflowDraft, error) {
	r.drafts.Add(1)
	return r.Repo.GetUsableWorkflowBySlug(ctx, userID, slug)
}

func (r *countingRepo) GetWorkflowDraftBySlug(ctx context.Context, userID, slug string) (*db.WorkflowDraft, error) {
	r.drafts.Add(1)
	return r.Drafts.GetWorkflowDraftBySlug(ctx, userID, slug)
}

// Prod (2026-11-01): ListTriggers for a user with 20 activations made 41
// reads of one machine catalog row and 70 account-draft reads, p50 4.9s
// (trace d16638c2…): every activation re-read its workflow, the workflow's
// children, and, for its definition source, all of it again. A list reads
// each catalog and draft once, and renders every activation exactly as
// GetTrigger renders it alone.
func TestListTriggersReadsEachCatalogOnce(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	env := setupTriggerTest(t)
	ctx := context.Background()
	// Each workflow runs a shared child, so resolution reads beyond the root.
	child := "name: shared-step\nentry: [a]\nnodes:\n  - id: a\n    type: approval\n    args: {title: ok}\n"
	stored := []projectconfig.StoredWorkflow{{Slug: "shared-step", Name: "shared-step", RelativePath: ".reliant/workflows/shared-step.yaml", YAMLContent: child}}
	const workflows = 4
	for i := 0; i < workflows; i++ {
		slug := fmt.Sprintf("triage-%d", i)
		yaml := strings.Replace(declaringWorkflowYAML, "name: triage\n", "name: "+slug+"\n", 1)
		yaml = strings.Replace(yaml, "    type: approval\n    args: {title: ok}\n",
			"    type: workflow\n    ref: shared-step\n", 1)
		stored = append(stored, projectconfig.StoredWorkflow{Slug: slug, Name: slug, RelativePath: ".reliant/workflows/" + slug + ".yaml", YAMLContent: yaml})
	}
	wj, err := projectconfig.EncodeCatalogJSON(stored)
	require.NoError(t, err)
	db.HoldProjectOnMachineForTest(t, env.repo, env.projectID, env.daemonID)
	_, err = machinecatalog.NewFromORM(env.repo.ORM(), env.repo).SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
		ProjectID: env.projectID, DaemonID: env.daemonID, ProjectWorkflowsJSON: wj, PushedAt: time.Now().UTC(),
	}, true, nil)

	require.NoError(t, err)

	for i := 0; i < workflows; i++ {
		for _, name := range []string{"nightly", "after-deploy"} {
			env.create(t, env.activation(name, func(d *reliantv1.TriggerDefinition) {
				d.Name = fmt.Sprintf("%s of triage-%d", name, i)
				d.Workflow = fmt.Sprintf("triage-%d", i)
			}))
		}
	}

	// A different owner's draft of a requested slug must not become a
	// shadowed account source (or otherwise affect rendered workflows).
	before, err := env.svc.ListTriggers(env.ctx, connect.NewRequest(&reliantv1.ListTriggersRequest{ProjectId: &env.projectID}))
	require.NoError(t, err)
	foreignID := uuid.NewString()
	const foreignName = "foreign-account-workflow-must-not-leak"
	now := time.Now().UTC()
	require.NoError(t, workflowdraftstest.New(t, env.repo).CreateWorkflowDraft(ctx, &db.WorkflowDraft{
		ID: foreignID, UserID: uuid.NewString(), Name: foreignName, Slug: "triage-0",
		Status: db.WorkflowDraftStatusComplete, Definition: declaringWorkflowYAML,
		CreatedAt: now, UpdatedAt: now,
	}))

	counting := &countingRepo{Repo: catalogpintest.Repo(t, env.repo)}
	env.configure(t, func(d *Deps) { d.Repo = counting })

	resp, err := env.svc.ListTriggers(env.ctx, connect.NewRequest(&reliantv1.ListTriggersRequest{ProjectId: &env.projectID}))
	require.NoError(t, err)
	listed := resp.Msg.GetTriggers()
	require.Len(t, listed, 2*workflows)
	t.Logf("reads: catalogs=%d drafts=%d draft batches=%d", counting.catalogs.Load(), counting.drafts.Load(), counting.draftBatches.Load())
	require.EqualValues(t, 1, counting.catalogs.Load(),
		"every activation resolves against the one machine catalog; the list must read it once")
	// Prod (2026-11-27, trace dfc1d42c…): 36 draft lookups a call, one at a
	// time, before the activations' drafts were read together.
	require.EqualValues(t, 1, counting.draftBatches.Load(), "the activations' account workflows are read in one query")
	require.LessOrEqual(t, counting.drafts.Load(), int64(2),
		"only shared-step, which no activation names, is read alone (once per lookup method)")

	// Compare by ID rather than relying on list ordering. Neither workflow
	// nor source information may change after adding a foreign draft.
	baseline := make(map[string]*reliantv1.Trigger)
	for _, got := range before.Msg.GetTriggers() {
		baseline[got.GetId()] = got
	}
	require.Len(t, baseline, len(listed))
	for _, got := range listed {
		require.NotContains(t, got.String(), foreignID)
		require.NotContains(t, got.String(), foreignName)
		require.True(t, proto.Equal(baseline[got.GetId()], got), "foreign draft changed activation %s", got.GetName())
	}

	// Reading once changes nothing about what is rendered.
	for _, got := range listed {
		require.NotEqual(t, reliantv1.TriggerHealthStatus_TRIGGER_HEALTH_STATUS_BROKEN, got.GetHealth().GetStatus(), got.GetHealth().GetLastFailureDetail())
		require.NotNil(t, got.GetDefinitionSource(), "%s has no definition source", got.GetName())
		one, err := env.svc.GetTrigger(env.ctx, connect.NewRequest(&reliantv1.GetTriggerRequest{Id: got.GetId()}))
		require.NoError(t, err)
		require.True(t, proto.Equal(one.Msg.GetTrigger().GetHealth(), got.GetHealth()), "health of %s", got.GetName())
		require.True(t, proto.Equal(one.Msg.GetTrigger().GetDefinitionSource(), got.GetDefinitionSource()), "definition source of %s", got.GetName())
	}
}

// Prod (2026-12-22, trace f7be4804…): one ListTriggers over 3 projects read
// every machine's workflow files 11 times, because each workflow its machine
// no longer has asked where it went with a read of its own. A list reads a
// project's files once, and still says of each activation what GetTrigger
// says of it alone.
func TestListTriggersReadsAProjectsWorkflowFilesOnce(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	ctx := context.Background()
	other := uuid.NewString()
	otherHost := "other"
	require.NoError(t, rowreads.Of(env.repo).UpsertDaemon(ctx, &db.Daemon{ID: other, UserID: env.userID, Hostname: &otherHost}))
	pushedAt := time.Now().UTC().Add(-time.Hour)
	push := func(daemonID string, slugs ...string) {
		t.Helper()
		var stored []projectconfig.StoredWorkflow
		for _, slug := range slugs {
			stored = append(stored, projectconfig.StoredWorkflow{
				Slug: slug, Name: slug, RelativePath: ".reliant/workflows/" + slug + ".yaml",
				YAMLContent: strings.Replace(declaringWorkflowYAML, "name: triage\n", "name: "+slug+"\n", 1),
			})
		}
		wj, err := projectconfig.EncodeCatalogJSON(stored)
		require.NoError(t, err)
		db.HoldProjectOnMachineForTest(t, env.repo, env.projectID, daemonID)
		pushedAt = pushedAt.Add(time.Minute)
		_, err = machinecatalog.NewFromORM(env.repo.ORM(), env.repo).SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
			ProjectID: env.projectID, DaemonID: daemonID, ProjectWorkflowsJSON: wj, PushedAt: pushedAt,
		}, true, nil)
		require.NoError(t, err)
	}

	push(env.daemonID, "kept", "moved", "deleted-1", "deleted-2")
	for _, slug := range []string{"kept", "moved", "deleted-1", "deleted-2"} {
		env.create(t, env.activation("nightly", func(d *reliantv1.TriggerDefinition) { d.Name, d.Workflow = slug, slug }))
	}
	push(other, "moved")
	push(env.daemonID, "kept")

	counting := &countingRepo{Repo: catalogpintest.Repo(t, env.repo)}
	env.configure(t, func(d *Deps) { d.Repo = counting })
	resp, err := env.svc.ListTriggers(env.ctx, connect.NewRequest(&reliantv1.ListTriggersRequest{ProjectId: &env.projectID}))
	require.NoError(t, err)
	require.EqualValues(t, 1, counting.workflowFiles.Load(),
		"three missing workflows are diagnosed from one read of the project's files")

	details := map[string]string{}
	for _, got := range resp.Msg.GetTriggers() {
		details[got.GetName()] = got.GetHealth().GetLastFailureDetail()
		one, err := env.svc.GetTrigger(env.ctx, connect.NewRequest(&reliantv1.GetTriggerRequest{Id: got.GetId()}))
		require.NoError(t, err)
		require.True(t, proto.Equal(one.Msg.GetTrigger().GetHealth(), got.GetHealth()), "health of %s", got.GetName())
		require.True(t, proto.Equal(one.Msg.GetTrigger().GetDefinitionSource(), got.GetDefinitionSource()), "definition source of %s", got.GetName())
	}
	require.Len(t, details, 4)
	require.Empty(t, details["kept"])
	require.Contains(t, details["moved"], `it is defined on machine "other" at .reliant/workflows/moved.yaml`)
	for _, slug := range []string{"deleted-1", "deleted-2"} {
		require.Contains(t, details[slug], "it was last synced from .reliant/workflows/"+slug+".yaml", "each miss names its own file")
	}
}
