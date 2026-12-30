// Copyright (c) 2025 Reliant Labs
package launch

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/machinecatalog"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/rowreads"

	"github.com/reliant-labs/reliant/internal/daemonplacement"

	"github.com/reliant-labs/reliant/internal/projectaccess"

	"github.com/reliant-labs/reliant/internal/store"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A launch on a machine builds its inputs from that machine's presets and
// admits its workflow against that machine's catalog, the same catalog the
// run's own loads read. The union is newest-push-wins per file, so a laptop
// that pushed last must not decide what a run on cicd executes.
func TestLaunchOnAMachineReadsThatMachinesCatalog(t *testing.T) {
	repo, ctx, projectID, _ := launchFixture(t)
	cicd, laptop := uuid.NewString(), uuid.NewString()
	for _, id := range []string{cicd, laptop} {
		require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: launchTestUserID}))
	}
	push := func(daemonID string, at time.Time, mode string, workflows []projectconfig.StoredWorkflow) {
		pj, err := projectconfig.EncodeCatalogJSON([]projectconfig.StoredPreset{
			{Name: "house", RelativePath: ".reliant/presets/house.yaml", YAMLContent: "name: house\ntag: agent\nparams:\n  mode: " + mode + "\n"},
		})
		require.NoError(t, err)
		wj, err := projectconfig.EncodeCatalogJSON(workflows)
		require.NoError(t, err)
		db.HoldProjectOnMachineForTest(t, repo, projectID, daemonID)
		_, err = machinecatalog.NewFromORM(repo.ORM(), repo).SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
			ProjectID: projectID, DaemonID: daemonID, ProjectPresetsJSON: pj, ProjectWorkflowsJSON: wj, PushedAt: at,
		}, true, nil)

		require.NoError(t, err)
	}
	now := time.Now().UTC()
	push(cicd, now.Add(-time.Hour), "plan", nil)
	push(laptop, now, "build", []projectconfig.StoredWorkflow{{
		Slug: "laptop-only", Name: "laptop-only", RelativePath: ".reliant/workflows/laptop-only.yaml",
		YAMLContent: "name: laptop-only\napiVersion: v2\nentry: [x]\nnodes:\n  - id: x\n    type: save_message\n    args: {role: assistant, content: hi}\n",
	}})

	starter := &fakeStarter{}
	launcher, _ := newTestLauncher(t, catalogpintest.Repo(t, repo), starter)

	_, err := launcher.Launch(ctx, chatStartEvent(), Spec{
		OwnerUserID: launchTestUserID, ProjectID: projectID, Workflow: "builtin://agent", DaemonID: cicd,
		Presets: map[string]string{"default": "house"},
		Params:  mockModelParams(t), Messages: userSeed("go"),
	})
	require.NoError(t, err)
	assert.Equal(t, "plan", starter.lastRootInput(t).Inputs["mode"], "cicd's preset, not the union's newest (the laptop's)")

	_, err = launcher.Launch(ctx, chatStartEvent(), Spec{
		OwnerUserID: launchTestUserID, ProjectID: projectID, Workflow: "laptop-only", DaemonID: cicd,
		Params: mockModelParams(t), Messages: userSeed("go"),
	})
	require.Error(t, err, "a workflow only the laptop provides cannot run on cicd")

	_, err = launcher.Launch(ctx, chatStartEvent(), Spec{
		OwnerUserID: launchTestUserID, ProjectID: projectID, Workflow: "laptop-only", DaemonID: laptop,
		Params: mockModelParams(t), Messages: userSeed("go"),
	})
	require.NoError(t, err, "on the laptop it runs")

	// Two definitions of one workflow with conflicting input schemas: cicd's
	// defaults env, the laptop's (newer, so the union's) requires it. A
	// launch on cicd is admitted, defaulted and validated against cicd's.
	deploy := func(inputs string) projectconfig.StoredWorkflow {
		return projectconfig.StoredWorkflow{Slug: "deploy", Name: "deploy", RelativePath: ".reliant/workflows/deploy.yaml",
			YAMLContent: "name: deploy\napiVersion: v2\ninputs:\n" + inputs + "entry: [x]\nnodes:\n  - id: x\n    type: save_message\n    args: {role: assistant, content: hi}\n"}
	}
	push(cicd, now.Add(time.Minute), "plan", []projectconfig.StoredWorkflow{deploy("  env: {type: string, default: prod}\n")})
	push(laptop, now.Add(2*time.Minute), "build", []projectconfig.StoredWorkflow{deploy("  env: {type: string, required: true}\n  region: {type: string, default: eu}\n")})

	_, err = launcher.Launch(ctx, chatStartEvent(), Spec{
		OwnerUserID: launchTestUserID, ProjectID: projectID, Workflow: "deploy", DaemonID: cicd,
		Messages: userSeed("go"),
	})
	require.NoError(t, err, "the laptop's required env must not reject a launch on cicd")
	inputs := starter.lastRootInput(t).Inputs
	assert.Equal(t, "prod", inputs["env"], "cicd's default")
	assert.NotContains(t, inputs, "region", "the laptop's default is not cicd's")
}

type placementLoads []core.MachineLoadRow

func (rows placementLoads) ListMachineLoads(context.Context, string, string, []string) ([]core.MachineLoadRow, error) {
	return rows, nil
}

func TestPlacementAndStartRequireTheMachinesWholeWorkflowTree(t *testing.T) {
	repo, ctx, projectID, _ := launchFixture(t)
	idle, busy := uuid.NewString(), uuid.NewString()
	root := projectconfig.StoredWorkflow{Slug: "deploy", Name: "deploy", RelativePath: ".reliant/workflows/deploy.yaml",
		YAMLContent: "name: deploy\nentry: [child]\nnodes:\n  - {id: child, type: workflow, ref: 'project://child'}\n"}
	child := projectconfig.StoredWorkflow{Slug: "child", Name: "child", RelativePath: ".reliant/workflows/child.yaml",
		YAMLContent: "name: child\nentry: [x]\nnodes:\n  - id: x\n    type: save_message\n    args: {role: assistant, content: hi}\n"}
	push := func(id string, workflows []projectconfig.StoredWorkflow) {
		wj, err := projectconfig.EncodeCatalogJSON(workflows)
		require.NoError(t, err)
		_, err = machinecatalog.NewFromORM(repo.ORM(), repo).SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
			ProjectID: projectID, DaemonID: id, ProjectWorkflowsJSON: wj, PushedAt: time.Now().UTC(),
		}, true, nil)
		require.NoError(t, err)
	}
	for _, id := range []string{idle, busy} {
		require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: launchTestUserID}))
		db.HoldProjectOnMachineForTest(t, repo, projectID, id)
	}
	push(idle, []projectconfig.StoredWorkflow{root})
	push(busy, []projectconfig.StoredWorkflow{root, child})
	starter := &fakeStarter{}
	launcher, _ := newTestLauncher(t, catalogpintest.Repo(t, repo), starter)
	spec := Spec{OwnerUserID: launchTestUserID, ProjectID: projectID, Workflow: "project://deploy", Messages: userSeed("go")}
	provides := launcher.ProvidesWorkflow(ctx, core.TriggerEventKindChatStart, spec)
	loads := placementLoads{
		{DaemonID: idle, Connected: true, Verified: true, CPUs: 4},
		{DaemonID: busy, Connected: true, Verified: true, CPUs: 4, LiveRuns: 2},
	}
	placed, err := daemonplacement.PlaceNewChat(ctx, daemonplacement.NewRecords(repo.ORM()), loads, nil, daemonplacement.NewChat{
		UserID: launchTestUserID, ProjectID: projectID, Provides: provides, LeastBusy: true,
	})
	require.NoError(t, err)
	require.Equal(t, busy, placed.DaemonID, "the idle machine has the root but not its child")
	require.True(t, placed.Automatic)
	spec.DaemonID = placed.DaemonID
	_, err = launcher.Launch(ctx, chatStartEvent(), spec)
	require.NoError(t, err)
	require.NotEmpty(t, starter.calls)

	// Re-syncing the missing child invalidates the cached missing verdict.
	push(idle, []projectconfig.StoredWorkflow{root, child})
	require.True(t, launcher.ProvidesWorkflow(ctx, core.TriggerEventKindChatStart, spec)(ctx, idle))
}

// A selected preset only another machine synced is not this run's: the
// launch is refused before anything is stored, rather than run on schema
// defaults without the preset's tools, prompt and provider policy.
func TestLaunchRefusesAPresetOnlyAnotherMachineSynced(t *testing.T) {
	repo, ctx, projectID, _ := launchFixture(t)
	cicd, laptop := uuid.NewString(), uuid.NewString()
	for _, id := range []string{cicd, laptop} {
		require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: launchTestUserID}))
	}
	now := time.Now().UTC()
	for daemonID, presets := range map[string][]projectconfig.StoredPreset{
		cicd:   {{Name: "other", RelativePath: ".reliant/presets/other.yaml", YAMLContent: "name: other\ntag: agent\nparams:\n  mode: plan\n"}},
		laptop: {{Name: "laptop-only", RelativePath: ".reliant/presets/laptop-only.yaml", YAMLContent: "name: laptop-only\ntag: agent\nparams:\n  mode: auto\n"}},
	} {
		pj, err := projectconfig.EncodeCatalogJSON(presets)
		require.NoError(t, err)
		db.HoldProjectOnMachineForTest(t, repo, projectID, daemonID)
		_, err = machinecatalog.NewFromORM(repo.ORM(), repo).SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
			ProjectID: projectID, DaemonID: daemonID, ProjectPresetsJSON: pj, PushedAt: now,
		}, true, nil)

		require.NoError(t, err)
	}

	starter := &fakeStarter{}
	launcher, _ := newTestLauncher(t, catalogpintest.Repo(t, repo), starter)
	spec := func(daemonID string) Spec {
		return Spec{
			OwnerUserID: launchTestUserID, ProjectID: projectID, Workflow: "builtin://agent", DaemonID: daemonID,
			Presets: map[string]string{"default": "laptop-only"},
			Params:  mockModelParams(t), Messages: userSeed("go"),
		}
	}
	_, err := launcher.Launch(ctx, chatStartEvent(), spec(cicd))
	require.Error(t, err, "cicd never synced laptop-only")
	var ve *ValidationError
	require.ErrorAs(t, err, &ve)
	assert.Equal(t, ValidationFailedPrecondition, ve.Kind)
	assert.Contains(t, ve.Reason, `"laptop-only"`)
	assert.Empty(t, starter.calls, "nothing started")

	_, err = launcher.Launch(ctx, chatStartEvent(), spec(laptop))
	require.NoError(t, err, "on the laptop the preset resolves")
	assert.Equal(t, "auto", starter.lastRootInput(t).Inputs["mode"])
}

// Re-deriving a live run's provider policy when one of its presets no longer
// resolves keeps the policy the run holds. Rebuilding it from the presets that
// remain would drop a preset's wait and account pin and let the Settings
// default (fallback to another provider) take over.
func TestResolveProviderPolicyKeepsTheRunsPolicyWhenAPresetIsGone(t *testing.T) {
	repo, ctx, projectID, _ := launchFixture(t)
	cicd := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: cicd, UserID: launchTestUserID}))
	pj, err := projectconfig.EncodeCatalogJSON([]projectconfig.StoredPreset{{
		Name: "guarded", RelativePath: ".reliant/presets/guarded.yaml",
		YAMLContent: "name: guarded\ntag: agent\nproviders:\n  prefer: [\"claude:work@acme.com\"]\n  on_limit: wait\n",
	}})
	require.NoError(t, err)
	db.HoldProjectOnMachineForTest(t, repo, projectID, cicd)
	_, err = machinecatalog.NewFromORM(repo.ORM(), repo).SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
		ProjectID: projectID, DaemonID: cicd, ProjectPresetsJSON: pj, PushedAt: time.Now().UTC(),
	}, true, nil)

	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(repo).CreateSetting(ctx, &db.Setting{
		ID: uuid.NewString(), UserID: launchTestUserID, Key: ProviderPolicyDefaultsKey, ValueType: "json",
		Value:     `{"claude": {"on_limit": "fallback", "fallback_model": "gpt-5.6-sol@codex"}}`,
		CreatedAt: now, UpdatedAt: now,
	}))

	launcher, _ := newTestLauncher(t, catalogpintest.Repo(t, repo), &fakeStarter{})
	chat := &db.Chat{ID: uuid.NewString(), UserID: launchTestUserID, ProjectID: projectID, ActiveDaemonID: &cicd}
	held := types.RunProviderPolicy{OnLimit: "wait", PreferredAccount: map[string]string{"claude": "work@acme.com"}}
	inputs := map[string]interface{}{
		"model":                   map[string]interface{}{"id": claudeOpus},
		v2.InputKeyProviderPolicy: held.Value(),
	}

	chat.SelectedPresets = map[string]string{"default": "guarded"}
	assert.Equal(t, held, launcher.ResolveProviderPolicy(ctx, launchTestUserID, chat, inputs), "the preset's policy beats the Settings default")

	chat.SelectedPresets = map[string]string{"default": "guarded", "reviewer": "gone"}
	assert.Equal(t, held, launcher.ResolveProviderPolicy(ctx, launchTestUserID, chat, inputs),
		"a preset that no longer resolves must not hand the run to the Settings default's fallback")
}

// fixedPinner places every unpinned chat on one machine.
type fixedPinner struct {
	repo *db.TestDB
	id   string
}

func (p fixedPinner) Target(context.Context, *db.Chat) string { return p.id }

func (p fixedPinner) Pin(ctx context.Context, chat *db.Chat) {
	if chat.ActiveDaemonID != nil && *chat.ActiveDaemonID != "" {
		return
	}
	if stored, err := rowreads.WithRepo(p.repo).PinChatDaemonIfUnset(ctx, chat.ID, p.id); err == nil && stored != "" {
		chat.ActiveDaemonID = &stored
	}
}

// An unpinned pending chat started without a daemon is pinned when it starts,
// so it is admitted, defaulted and validated against the machine that pin
// chooses, not the union.
func TestLaunchUnpinnedPendingChatReadsTheMachineItWillBePinnedTo(t *testing.T) {
	repo, ctx, projectID, mainWorktreeID := launchFixture(t)
	cicd, laptop := uuid.NewString(), uuid.NewString()
	for _, id := range []string{cicd, laptop} {
		require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: launchTestUserID}))
	}
	now := time.Now().UTC()
	for daemonID, push := range map[string]struct {
		at     time.Time
		inputs string
	}{
		cicd:   {now.Add(-time.Hour), "  env: {type: string, default: prod}\n"},
		laptop: {now, "  env: {type: string, required: true}\n  region: {type: string, default: eu}\n"},
	} {
		wj, err := projectconfig.EncodeCatalogJSON([]projectconfig.StoredWorkflow{{Slug: "deploy", Name: "deploy", RelativePath: ".reliant/workflows/deploy.yaml",
			YAMLContent: "name: deploy\napiVersion: v2\ninputs:\n" + push.inputs + "entry: [x]\nnodes:\n  - id: x\n    type: save_message\n    args: {role: assistant, content: hi}\n"}})
		require.NoError(t, err)
		db.HoldProjectOnMachineForTest(t, repo, projectID, daemonID)
		_, err = machinecatalog.NewFromORM(repo.ORM(), repo).SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
			ProjectID: projectID, DaemonID: daemonID, ProjectWorkflowsJSON: wj, PushedAt: push.at,
		}, true, nil)

		require.NoError(t, err)
	}
	chatID := pendingBranch(t, repo, ctx, projectID, mainWorktreeID)

	starter := &fakeStarter{}
	launcher := New(Deps{Store: catalogpintest.Repo(t, repo), Locks: locks.NewFromORM(repo.ORM()), Messages: messagewrite.Over(repo), MachineBinding: store.NewChatExtStore(repo.ORM()), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), Installs: daemonplacement.NewRecords(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Projects: projectaccess.NewFromORM(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Threads: threads.New(threads.Deps{Repo: rowreads.WithRepo(repo), Messages: store.NewMessageExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM())}), Temporal: starter, Runs: &recordingRunRecorder{repo: rowreads.WithRepo(repo), chats: store.NewChatsWithActivityExtStore(repo.ORM())}, TaskQueue: "test-task-queue", Pinner: fixedPinner{repo: repo, id: cicd}})
	_, err := launcher.Launch(ctx, Event{Kind: core.TriggerEventKindChatStart, DedupeKey: chatID}, Spec{
		OwnerUserID: launchTestUserID, ChatID: chatID, Workflow: "deploy", Messages: userSeed("go"),
	})
	require.NoError(t, err, "the laptop's required env must not reject a start the pin puts on cicd")
	inputs := starter.lastRootInput(t).Inputs
	assert.Equal(t, "prod", inputs["env"])
	assert.NotContains(t, inputs, "region")
	chat, err := store.GetChat(ctx, repo.ORM(), chatID)
	require.NoError(t, err)
	require.NotNil(t, chat.ActiveDaemonID)
	assert.Equal(t, cicd, *chat.ActiveDaemonID)
}

// A pending no-machine branch started with a daemon named at its first send
// is admitted against that daemon's catalog: its tree, presets and input
// schema. The input check used to keep the chat's no-machine flag and read
// the union, so the laptop's newer schema rejected a valid start on cicd.
func TestLaunchPendingNoMachineBranchStartedOnAMachineReadsThatMachine(t *testing.T) {
	repo, ctx, projectID, mainWorktreeID := launchFixture(t)
	cicd, laptop := uuid.NewString(), uuid.NewString()
	for _, id := range []string{cicd, laptop} {
		require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: launchTestUserID}))
	}
	deploy := func(inputs string) *string {
		wj, err := projectconfig.EncodeCatalogJSON([]projectconfig.StoredWorkflow{{Slug: "deploy", Name: "deploy", RelativePath: ".reliant/workflows/deploy.yaml",
			YAMLContent: "name: deploy\napiVersion: v2\ninputs:\n" + inputs + "entry: [x]\nnodes:\n  - id: x\n    type: save_message\n    args: {role: assistant, content: hi}\n"}})
		require.NoError(t, err)
		return wj
	}
	now := time.Now().UTC()
	for daemonID, push := range map[string]struct {
		at     time.Time
		inputs string
	}{
		cicd:   {now.Add(-time.Hour), "  env: {type: string, default: prod}\n"},
		laptop: {now, "  env: {type: string, required: true}\n"},
	} {
		db.HoldProjectOnMachineForTest(t, repo, projectID, daemonID)
		_, err := machinecatalog.NewFromORM(repo.ORM(), repo).SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
			ProjectID: projectID, DaemonID: daemonID, ProjectWorkflowsJSON: deploy(push.inputs), PushedAt: push.at,
		}, true, nil)

		require.NoError(t, err)
	}
	chatID := pendingBranch(t, repo, ctx, projectID, mainWorktreeID)
	_, err := repo.ORM().Exec(ctx, `UPDATE chats SET no_machine = true WHERE id = $1`, chatID)
	require.NoError(t, err)

	starter := &fakeStarter{}
	launcher, _ := newTestLauncher(t, catalogpintest.Repo(t, repo), starter)
	_, err = launcher.Launch(ctx, Event{Kind: core.TriggerEventKindChatStart, DedupeKey: chatID}, Spec{
		OwnerUserID: launchTestUserID, ChatID: chatID, Workflow: "deploy", DaemonID: cicd, Messages: userSeed("go"),
	})
	require.NoError(t, err, "the laptop's required env must not reject a start on cicd")
	assert.Equal(t, "prod", starter.lastRootInput(t).Inputs["env"])
}
