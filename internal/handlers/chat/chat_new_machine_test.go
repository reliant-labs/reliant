// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/machinecatalog"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// spreadEnv is a user with machines that all have the project and are
// connected, with a router whose default is the first.
func spreadEnv(t *testing.T, machines int) (*startDaemonEnv, []string) {
	t.Helper()
	e := newStartDaemonEnv(t)
	known := map[string]bool{}
	ids := make([]string, machines)
	for i := range ids {
		ids[i] = e.daemon(t, "test-user")
		known[ids[i]] = true
		reads := rowreads.Of(e.repo)
		require.NoError(t, reads.UpsertProjectDaemon(e.ctx, e.projectID, ids[i], "/work/project", nil))
		installed, err := reads.MarkProjectDaemonInstalledInScope(e.ctx, e.projectID, ids[i], nil)
		require.NoError(t, err)
		require.True(t, installed)
		e.exec(t, `INSERT INTO daemon_attachment (daemon_id, user_id, source, attached_at) VALUES (?, 'test-user', 'inbound', now() - interval '1 hour')`, ids[i])
		e.exec(t, `UPDATE project_daemons SET verified_at = now() WHERE daemon_id = ?`, ids[i])
	}
	e.svc.deps.Router = &placingRouter{wakeRecordingRouter: e.router, defaultID: ids[0], known: known}
	return e, ids
}

func (e *startDaemonEnv) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := e.repo.ORM().Bun().NewRaw(query, args...).Exec(context.Background())
	require.NoError(t, err)
}

// machineOf is the machine a started chat is stored on, which its run and the
// attended wake must also name.
func (e *startDaemonEnv) machineOf(t *testing.T, resp *connect.Response[reliantv1.StartChatResponse], err error) string {
	t.Helper()
	require.NoError(t, err)
	chat, err := store.GetChat(e.ctx, e.repo.ORM(), resp.Msg.GetChat().GetId())
	require.NoError(t, err)
	require.NotNil(t, chat.ActiveDaemonID)
	last := e.temporal.inputs[len(e.temporal.inputs)-1]
	assert.Equal(t, *chat.ActiveDaemonID, last.Inputs["session_daemon_id"])
	woken := e.router.selectors[len(e.router.selectors)-1]
	require.NotNil(t, woken)
	assert.Equal(t, *chat.ActiveDaemonID, woken.ID, "the machine woken is the machine it runs on")
	return *chat.ActiveDaemonID
}

func (e *startDaemonEnv) preview(t *testing.T, workflow string) *reliantv1.GetNewChatMachineResponse {
	t.Helper()
	resp, err := e.svc.GetNewChatMachine(e.ctx, connect.NewRequest(&reliantv1.GetNewChatMachineRequest{ProjectId: e.projectID, Workflow: workflow}))
	require.NoError(t, err)
	return resp.Msg
}

// The owner's report: three machines with the project, nearly every chat on
// one of them. Each new chat goes to the one with the fewest live runs, and
// the preview names it first.
func TestNewChatsSpreadOverTheUsersMachines(t *testing.T) {
	e, ids := spreadEnv(t, 3)
	count := map[string]int{}
	for range 6 {
		preview := e.preview(t, "builtin://agent")
		assert.True(t, preview.GetAutomatic())
		assert.Equal(t, preview.GetDaemonId(), preview.GetLeastBusyDaemonId())
		resp, err := e.start(t, nil)
		got := e.machineOf(t, resp, err)
		assert.Equal(t, preview.GetDaemonId(), got, "the chat goes where the picker said")
		count[got]++
	}
	for _, id := range ids {
		assert.Equal(t, 2, count[id])
	}
}

func TestNewChatKeepsAnExplicitMachine(t *testing.T) {
	e, ids := spreadEnv(t, 3)
	for range 3 {
		resp, err := e.start(t, func(r *reliantv1.StartChatRequest) { r.DaemonId = ptr.Of(ids[1]) })
		assert.Equal(t, ids[1], e.machineOf(t, resp, err))
	}
}

func TestNewChatKeepsTheUsersDefaultUnlessLeastBusyIsAsked(t *testing.T) {
	e, ids := spreadEnv(t, 3)
	e.exec(t, `UPDATE daemons SET is_default = true WHERE id = ?`, ids[1])
	for range 3 {
		resp, err := e.start(t, nil)
		assert.Equal(t, ids[1], e.machineOf(t, resp, err))
	}
	preview := e.preview(t, "")
	assert.Equal(t, ids[1], preview.GetDaemonId())
	assert.False(t, preview.GetAutomatic())
	assert.NotEqual(t, ids[1], preview.GetLeastBusyDaemonId())

	resp, err := e.start(t, func(r *reliantv1.StartChatRequest) { r.LeastBusyMachine = true })
	assert.Equal(t, preview.GetLeastBusyDaemonId(), e.machineOf(t, resp, err))
}

func TestNewChatPassesOverAMachineThatWentAway(t *testing.T) {
	e, ids := spreadEnv(t, 2)
	e.exec(t, `UPDATE daemon_attachment SET last_stream_activity = now() - interval '10 minutes' WHERE daemon_id = ?`, ids[0])
	for range 3 {
		resp, err := e.start(t, nil)
		assert.Equal(t, ids[1], e.machineOf(t, resp, err))
	}
	assert.Equal(t, "offline", e.preview(t, "").GetMachines()[0].GetPassedOver())
}

// A branch workspace is a checkout on one machine: its chat goes there,
// however busy it is.
func TestNewChatInABranchWorkspaceStaysOnItsMachine(t *testing.T) {
	e, ids := spreadEnv(t, 3)
	worktreeID := uuid.NewString()
	e.exec(t, `INSERT INTO worktrees (id, project_id, name, path, branch, base_branch, status, is_main, daemon_id, created_at, updated_at, last_active)
		SELECT ?, project_id, 'feature', '/work/feature', 'feature', 'main', status, false, ?, now(), now(), now() FROM worktrees WHERE project_id = ? AND is_main LIMIT 1`,
		worktreeID, ids[2], e.projectID)
	for range 2 {
		resp, err := e.start(t, func(r *reliantv1.StartChatRequest) { r.WorktreeId = &worktreeID; r.LeastBusyMachine = true })
		assert.Equal(t, ids[2], e.machineOf(t, resp, err))
	}
}

// A repeat of a send is the chat the first attempt started, on the machine it
// was given, though another is the least busy by now.
func TestRepeatedStartKeepsTheMachine(t *testing.T) {
	e, _ := spreadEnv(t, 3)
	id := uuid.NewString()
	send := func(r *reliantv1.StartChatRequest) { r.ClientMessageId = &id }
	resp, err := e.start(t, send)
	first := e.machineOf(t, resp, err)
	again, err := e.start(t, send)
	assert.Equal(t, resp.Msg.GetChat().GetId(), again.Msg.GetChat().GetId())
	assert.Equal(t, first, e.machineOf(t, again, err))
}

func TestLeastBusyMachineRefusesAnotherMachineChoice(t *testing.T) {
	e, ids := spreadEnv(t, 1)
	for name, mutate := range map[string]func(*reliantv1.StartChatRequest){
		"daemon_id":  func(r *reliantv1.StartChatRequest) { r.DaemonId = ptr.Of(ids[0]) },
		"no_machine": func(r *reliantv1.StartChatRequest) { r.NoMachine = ptr.Of(true) },
		"chat_id":    func(r *reliantv1.StartChatRequest) { r.ChatId = ptr.Of(uuid.NewString()) },
	} {
		_, err := e.start(t, func(r *reliantv1.StartChatRequest) { r.LeastBusyMachine = true; mutate(r) })
		require.Error(t, err, name)
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), name)
	}
	assert.Empty(t, e.temporal.inputs)
}

func TestGetNewChatMachineHidesAnotherUsersProject(t *testing.T) {
	e, _ := spreadEnv(t, 1)
	e.exec(t, `UPDATE projects SET user_id = 'someone-else' WHERE id = ?`, e.projectID)
	_, err := e.svc.GetNewChatMachine(e.ctx, connect.NewRequest(&reliantv1.GetNewChatMachineRequest{ProjectId: e.projectID}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
}

// syncCatalog stores what a machine synced of the project: its workflows and
// presets, by name.
func (e *startDaemonEnv) syncCatalog(t *testing.T, daemonID string, workflows, presets map[string]string) {
	t.Helper()
	var storedWorkflows []projectconfig.StoredWorkflow
	for slug, yaml := range workflows {
		storedWorkflows = append(storedWorkflows, projectconfig.StoredWorkflow{Slug: slug, Name: slug, RelativePath: ".reliant/workflows/" + slug + ".yaml", YAMLContent: yaml})
	}
	var storedPresets []projectconfig.StoredPreset
	for name, yaml := range presets {
		storedPresets = append(storedPresets, projectconfig.StoredPreset{Name: name, RelativePath: ".reliant/presets/" + name + ".yaml", YAMLContent: yaml})
	}
	workflowsJSON, err := projectconfig.EncodeCatalogJSON(storedWorkflows)
	require.NoError(t, err)
	presetsJSON, err := projectconfig.EncodeCatalogJSON(storedPresets)
	require.NoError(t, err)
	_, err = machinecatalog.NewFromORM(e.repo.ORM(), e.repo).SyncProjectConfigSnapshot(e.ctx, &db.ProjectConfigRecord{
		ProjectID: e.projectID, DaemonID: daemonID, ProjectWorkflowsJSON: workflowsJSON, ProjectPresetsJSON: presetsJSON, PushedAt: time.Now().UTC(),
	}, true, nil)
	require.NoError(t, err)
}

func leafWorkflow(name string) string {
	return "name: " + name + "\napiVersion: v2\nentry: [x]\nnodes:\n  - id: x\n    type: save_message\n    args: {role: assistant, content: hi}\n"
}

// A run reads a project workflow from its own machine's synced copy, so a
// machine without the workflow is passed over rather than refusing the start.
func TestNewChatGoesToAMachineWithItsWorkflow(t *testing.T) {
	e, ids := spreadEnv(t, 2)
	e.syncCatalog(t, ids[0], map[string]string{"other": leafWorkflow("other")}, nil)
	e.syncCatalog(t, ids[1], map[string]string{"other": leafWorkflow("other"), "deploy": leafWorkflow("deploy")}, nil)

	for range 2 {
		preview := e.preview(t, "project://deploy")
		assert.Equal(t, ids[1], preview.GetDaemonId())
		assert.Equal(t, "can't run this workflow", preview.GetMachines()[0].GetPassedOver())
	}
	for _, m := range e.preview(t, "project://other").GetMachines() {
		assert.Empty(t, m.GetPassedOver())
	}
}

// The launch admits a workflow with everything it reaches, read from the chat's
// machine. So a machine that has the workflow but not one it runs, or whose
// preset of a builtin's is broken, is passed over however idle it is: choosing
// it would refuse a start another machine can take.
func TestNewChatGoesToAMachineWithAllOfItsWorkflow(t *testing.T) {
	deploy := "name: deploy\napiVersion: v2\nentry: [run]\nnodes:\n  - id: run\n    type: workflow\n    ref: project://smoke\n"
	for name, tc := range map[string]struct {
		workflow    string
		noParams    bool // it declares no model input
		idle, busy  map[string]string
		idlePresets map[string]string
	}{
		"a child workflow is missing": {
			workflow: "project://deploy",
			noParams: true,
			idle:     map[string]string{"deploy": deploy},
			busy:     map[string]string{"deploy": deploy, "smoke": leafWorkflow("smoke")},
		},
		"a preset a builtin uses is broken": {
			workflow:    "builtin://pitch-deck",
			idlePresets: map[string]string{"researcher": "params: ["},
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, ids := spreadEnv(t, 2)
			e.syncCatalog(t, ids[0], tc.idle, tc.idlePresets)
			e.syncCatalog(t, ids[1], tc.busy, nil)
			resp, err := e.start(t, func(r *reliantv1.StartChatRequest) { r.DaemonId = ptr.Of(ids[1]) })
			require.Equal(t, ids[1], e.machineOf(t, resp, err))
			require.Equal(t, ids[0], e.preview(t, "builtin://agent").GetDaemonId(), "the other machine is the least busy")

			run := func(r *reliantv1.StartChatRequest) {
				r.Workflow = tc.workflow
				if tc.noParams {
					r.WorkflowParams = nil
				}
			}
			_, err = e.start(t, func(r *reliantv1.StartChatRequest) { run(r); r.DaemonId = ptr.Of(ids[0]) })
			require.Error(t, err, "the launch refuses the least busy machine")

			preview := e.preview(t, tc.workflow)
			assert.Equal(t, ids[1], preview.GetDaemonId())
			assert.Equal(t, "can't run this workflow", preview.GetMachines()[0].GetPassedOver())
			resp, err = e.start(t, run)
			assert.Equal(t, ids[1], e.machineOf(t, resp, err))
		})
	}
}

// A preset selected for the chat is read from its machine too.
func TestNewChatGoesToAMachineWithItsSelectedPreset(t *testing.T) {
	e, ids := spreadEnv(t, 2)
	e.syncCatalog(t, ids[0], nil, map[string]string{"other": "params: {mode: plan}"})
	e.syncCatalog(t, ids[1], nil, map[string]string{"house": "params: {mode: plan}"})
	for range 2 {
		resp, err := e.start(t, func(r *reliantv1.StartChatRequest) { r.SelectedPresets = map[string]string{"": "house"} })
		assert.Equal(t, ids[1], e.machineOf(t, resp, err))
	}
}
