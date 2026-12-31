// Copyright (c) 2025 Reliant Labs
package inbox

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/machinecatalog"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
)

const releaseWorkflow = `name: release
triggers:
  - name: merged
    schedule: {cron: "0 9 * * *"}
    prompt: release
entry: [a]
nodes:
  - id: a
    type: approval
    args: {title: ok}
`

// The incident: project workflow `release` lives in control-plane's
// .reliant/workflows, checked out on machine "default" only. Machine "cicd"
// syncs the project without it, after default. The activation pointed at
// cicd is BROKEN and its inbox item says where the workflow is; the one on
// default is fine — the union of both machines still has the workflow.
func TestListInbox_ActivationOnAMachineWithoutItsWorkflowIsBroken(t *testing.T) {
	f := newInboxFixture(t)
	defaultID, cicdID := uuid.NewString(), uuid.NewString()
	for id, host := range map[string]string{defaultID: "default", cicdID: "cicd"} {
		h := host
		require.NoError(t, rowreads.Of(f.repo).UpsertDaemon(f.ctx, &db.Daemon{ID: id, UserID: f.userID, Hostname: &h}))
	}
	push := func(daemonID string, at int64, workflows []projectconfig.StoredWorkflow) {
		t.Helper()
		wj, err := projectconfig.EncodeCatalogJSON(workflows)
		require.NoError(t, err)
		db.HoldProjectOnMachineForTest(t, f.repo, f.project(), daemonID)
		_, err = machinecatalog.NewFromORM(f.repo.ORM(), f.repo).SyncProjectConfigSnapshot(f.ctx, &db.ProjectConfigRecord{
			ProjectID: f.project(), DaemonID: daemonID, ProjectWorkflowsJSON: wj, PushedAt: time.UnixMilli(at).UTC(),
		}, false, nil)

		require.NoError(t, err)
	}
	const releasePath = "control-plane/.reliant/workflows/release.yaml"
	push(defaultID, 1000, []projectconfig.StoredWorkflow{{Slug: "release", Name: "release", RelativePath: releasePath, YAMLContent: releaseWorkflow}})
	push(cicdID, 2000, nil)

	activate := func(id, daemonID string) {
		t.Helper()
		name := "merged"
		cfg, _ := json.Marshal(core.ScheduleConfig{Cron: []string{"0 9 * * *"}})
		now := time.Now().UTC().Truncate(time.Microsecond)
		require.NoError(t, triggertest.Create(f.ctx, f.repo, &core.Trigger{
			ID: id, UserID: f.userID, ProjectID: f.project(), Name: "Release " + id,
			Kind: core.TriggerKindSchedule, Enabled: true, Workflow: "release", WorkflowTrigger: &name,
			DaemonID: daemonID, Presets: map[string]string{}, Params: map[string]any{}, Config: cfg,
			CreatedAt: now, UpdatedAt: now,
		}))
	}
	activate("on-cicd", cicdID)
	activate("on-default", defaultID)

	items := brokenItems(f.list(t, nil).Items)
	require.Len(t, items, 1, "only the activation whose machine lacks the workflow")
	assert.Equal(t, "on-cicd", items[0].TriggerId)
	detail := items[0].GetAutomationFailing().GetHealth().GetLastFailureDetail()
	assert.Contains(t, detail, `declared trigger "merged" of workflow "release"`)
	assert.Contains(t, detail, `machine "cicd" has no workflow "release"; it is defined on machine "default" at `+releasePath)

	// Checking the repository out on cicd fixes it on cicd's next push.
	push(cicdID, 3000, []projectconfig.StoredWorkflow{{Slug: "release", Name: "release", RelativePath: releasePath, YAMLContent: releaseWorkflow}})
	assert.Empty(t, brokenItems(f.list(t, nil).Items))
}

// Fail closed: when the run's machine's newest copy of a workflow does not
// parse, the activation is broken and says which file and why. It must not
// fall back to another copy of the same name (the project root's beside the
// nested repo's), which would run an older version because the newest is
// broken.
func TestListInbox_ActivationWhoseWorkflowDoesNotParseIsBroken(t *testing.T) {
	f := newInboxFixture(t)
	cicdID := uuid.NewString()
	host := "cicd"
	require.NoError(t, rowreads.Of(f.repo).UpsertDaemon(f.ctx, &db.Daemon{ID: cicdID, UserID: f.userID, Hostname: &host}))
	const brokenPath = ".reliant/workflows/release.yaml"
	wj, err := projectconfig.EncodeCatalogJSON([]projectconfig.StoredWorkflow{
		{Slug: "release", Name: "release", RelativePath: "control-plane/.reliant/workflows/release.yaml", YAMLContent: releaseWorkflow},
		{RelativePath: brokenPath, YAMLContent: "name: release\nentry: [a\n"},
	})
	require.NoError(t, err)
	db.HoldProjectOnMachineForTest(t, f.repo, f.project(), cicdID)
	_, err = machinecatalog.NewFromORM(f.repo.ORM(), f.repo).SyncProjectConfigSnapshot(f.ctx, &db.ProjectConfigRecord{
		ProjectID: f.project(), DaemonID: cicdID, ProjectWorkflowsJSON: wj, PushedAt: time.UnixMilli(1000).UTC(),
	}, false, nil)

	require.NoError(t, err)

	name := "merged"
	cfg, _ := json.Marshal(core.ScheduleConfig{Cron: []string{"0 9 * * *"}})
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, triggertest.Create(f.ctx, f.repo, &core.Trigger{
		ID: "on-cicd", UserID: f.userID, ProjectID: f.project(), Name: "Release",
		Kind: core.TriggerKindSchedule, Enabled: true, Workflow: "release", WorkflowTrigger: &name,
		DaemonID: cicdID, Presets: map[string]string{}, Params: map[string]any{}, Config: cfg,
		CreatedAt: now, UpdatedAt: now,
	}))

	// The broken version is listed once, as the definition it is, naming the
	// newest file rather than falling back to the older copy.
	items := f.list(t, nil).Items
	assert.Empty(t, brokenItems(items), "the definition item replaces the activation's own")
	defs := inboxByKind(items, reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_DEFINITION_BROKEN)
	require.Len(t, defs, 1)
	def := defs[0].GetAutomationDefinitionBroken().GetDefinition()
	assert.Equal(t, brokenPath, def.GetPath())
	assert.Contains(t, def.GetError(), `release.yaml does not parse, so workflow "release" cannot run until it is fixed`)
}
