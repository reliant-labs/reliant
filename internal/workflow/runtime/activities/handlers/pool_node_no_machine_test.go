// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/nomachine"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// What a node that names a pool does in a run of an owner's chat with no
// machine: the real workflow, placement activity and run step.

// dispatchRecorder is the tool executor a run step sends its command through:
// it keeps the machine each command was sent to.
type dispatchRecorder struct{ machines []string }

func (d *dispatchRecorder) ExecuteTool(_ context.Context, req *toolexec.ToolRequest) (*toolexec.ToolResult, error) {
	id := ""
	if req.DaemonSelector != nil {
		id = req.DaemonSelector.ID
	}
	d.machines = append(d.machines, id)
	return &toolexec.ToolResult{Content: `{"stdout":"ok","stderr":"","exit_code":0}`}, nil
}

func (d *dispatchRecorder) Close() error { return nil }

type pooledRun struct {
	// placed is the member each placement answered with; steps each run
	// step's output.
	placed []string
	steps  []ExecuteRunStepOutput
	sent   *dispatchRecorder
	repo   *db.TestDB
	chatID string
}

// runPooledNode runs a workflow whose run node "build", iterations times over,
// names the pool "gpus", whose one member is testMachine. afterFirstStep runs
// when the first of them has answered.
func runPooledNode(t *testing.T, iterations string, afterFirstStep func(*testing.T, *pooledRun)) *pooledRun {
	t.Helper()
	ctx, now := context.Background(), time.Now().UTC()
	repo := setupTestRepo(t)
	run := &pooledRun{repo: repo, chatID: createTestChat(t, repo), sent: &dispatchRecorder{}}
	_, err := repo.ORM().Bun().NewRaw(`UPDATE chats SET no_machine = true WHERE id = ?`, run.chatID).Exec(ctx)
	require.NoError(t, err)

	ok, err := store.SetDaemonLabels(ctx, repo.ORM(), "test-user", testMachine, map[string]string{"gpu": "1"})
	require.NoError(t, err)
	require.True(t, ok)
	_, err = store.UpsertDaemonAttachment(ctx, repo.ORM(), &core.DaemonAttachment{DaemonID: testMachine, UserID: "test-user",
		Source: core.DaemonAttachmentSourceInbound, AttachedAt: now.Add(-time.Hour), LastStreamActivity: now})
	require.NoError(t, err)
	_, err = store.PutMachinePool(ctx, repo.ORM(), &core.MachinePool{UserID: "test-user", Name: "gpus",
		Selector: map[string]string{"gpu": "1"}, MaxRunsPerMember: 8}, uuid.NewString(), now)
	require.NoError(t, err)

	chat, err := store.GetChat(ctx, repo.ORM(), run.chatID)
	require.NoError(t, err)
	_, err = repo.ORM().Bun().NewRaw(`INSERT INTO project_machine_catalogs (project_id, daemon_id, workflows_json, pushed_at, updated_at)
VALUES (?, ?, '[{"slug":"pooled","content_hash":"A"}]', now(), now())`, chat.ProjectID, testMachine).Exec(ctx)
	require.NoError(t, err)

	wf, err := wfyaml.ParseWorkflow([]byte(`
name: pooled
entry: [gate]
nodes:
  - id: gate
    type: loop
    while: iter.iteration < ` + iterations + `
    inline:
      entry: [build]
      nodes:
        - id: build
          type: run
          command: make
`))
	require.NoError(t, err)
	wf.GetNodes()[0].GetLoop().GetInline().GetNodes()[0].Daemon = &reliantv1.CelDaemonSelector{
		Value: &reliantv1.CelDaemonSelector_Literal{Literal: &reliantv1.DaemonSelectorProto{Pool: "gpus"}}}
	workflowJSON, err := protojson.Marshal(wf)
	require.NoError(t, err)

	env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(func(context.Context, activitytypes.LoadWorkflowInput) (runtime.LoadedWorkflow, error) {
		return runtime.LoadedWorkflow{WorkflowJSON: workflowJSON}, nil
	}, activity.RegisterOptions{Name: "ActivityLoadWorkflow"})
	for name, out := range map[string]map[string]any{
		"WorkflowStatus": {}, "Cleanup": {},
		"PreflightDaemonCheck": {"daemon_available": true}, "MachineResumeWake": {"ready": true},
		runtime.PreflightRequirementsActivityName: {},
	} {
		env.RegisterActivityWithOptions(func(context.Context, map[string]any) (map[string]any, error) { return out, nil },
			activity.RegisterOptions{Name: name})
	}

	env.RegisterActivityWithOptions(func(context.Context, activitytypes.WorkflowCheckpointInput) (map[string]any, error) {
		return map[string]any{"success": true}, nil
	}, activity.RegisterOptions{Name: "WorkflowCheckpoint"})

	// Stands in for FailStep, so a step the run could not start says why.
	env.RegisterActivityWithOptions(func(_ context.Context, in map[string]any) (map[string]any, error) {
		t.Errorf("a step failed: %v", in["error"])
		return map[string]any{}, nil
	}, activity.RegisterOptions{Name: "FailStep"})

	placer := machinepool.NewRunPlacer(store.NewMachinePoolExtStore(repo.ORM()), store.NewRunMachinePlacementExtStore(repo.ORM()), repo.ORM()).
		WithQueue(store.NewMachinePoolWaiterExtStore(repo.ORM()))
	placing := machinepool.PlaceRunActivity{Chats: store.NewRunMachinePlacementExtStore(repo.ORM()), Projects: store.NewProjectExtStore(repo.ORM()), Placer: placer}
	env.RegisterActivityWithOptions(func(ctx context.Context, in machinepool.PlaceRunInput) (machinepool.PlaceRunOutput, error) {
		out, err := placing.Execute(ctx, in)
		run.placed = append(run.placed, out.DaemonID)
		return out, err
	}, activity.RegisterOptions{Name: machinepool.PlaceRunActivityName})

	step := NewExecuteRunStepActivity(rowreads.WithRepo(repo), workspaceRowsOf(repo), run.sent, nil)
	env.RegisterActivityWithOptions(func(ctx context.Context, in ExecuteRunStepInput) (ExecuteRunStepOutput, error) {
		out, err := step.Execute(ctx, in)
		run.steps = append(run.steps, out)
		if len(run.steps) == 1 && afterFirstStep != nil {
			afterFirstStep(t, run)
		}
		return out, err
	}, activity.RegisterOptions{Name: "ExecuteRunStep"})

	env.ExecuteWorkflow(runtime.DynamicWorkflow, runtime.WorkflowInput{
		ChatID: run.chatID, WorkflowName: "pooled", Inputs: map[string]any{},
		ExecContext: &runtime.ExecutionContext{
			WorkflowID: "wf-1", ChatID: run.chatID, Thread: "thread-1", ThreadMode: model.ThreadModeNew, WorkflowName: "pooled",
		},
	})
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	return run
}

// The pool places a member for the node, and the node still runs nothing
// there: the chat has no machine.
func TestNoMachineRunAtAPoolNodeRunsNothingOnTheMemberPlaced(t *testing.T) {
	t.Parallel()
	run := runPooledNode(t, "1", nil)

	assert.Equal(t, []string{testMachine}, run.placed, "a member was placed")
	require.Len(t, run.steps, 1)
	assert.Equal(t, -1, run.steps[0].ExitCode)
	assert.Equal(t, nomachine.Refusal("run"), run.steps[0].Stderr)
	assert.Empty(t, run.sent.machines, "no command reaches a machine")
}

// The owner connects a machine while the run goes on. The node keeps the
// member its pool placed it on, and does not move to the connected machine.
func TestAMachineConnectedMidRunDoesNotTakeOverAPoolNode(t *testing.T) {
	t.Parallel()
	const connected = "connected-later"
	run := runPooledNode(t, "2", func(t *testing.T, run *pooledRun) {
		ctx := context.Background()
		require.NoError(t, rowreads.Of(run.repo).UpsertDaemon(ctx, &db.Daemon{ID: connected, UserID: "test-user"}))
		chat, err := store.GetChat(ctx, run.repo.ORM(), run.chatID)
		require.NoError(t, err)
		require.NoError(t, rowreads.Of(run.repo).UpsertProjectDaemon(ctx, chat.ProjectID, connected, "/tmp/test", nil))
		id := connected
		require.NoError(t, store.UpdateChatActiveDaemon(ctx, run.repo.ORM(), run.chatID, &id))
	})

	assert.Equal(t, []string{testMachine}, run.placed, "placed once")
	require.Len(t, run.steps, 2)
	assert.Equal(t, -1, run.steps[0].ExitCode, "refused while the chat had no machine")
	assert.Equal(t, 0, run.steps[1].ExitCode, "stderr: %s", run.steps[1].Stderr)
	assert.Equal(t, []string{testMachine}, run.sent.machines, "the command goes to the pool member")
}
