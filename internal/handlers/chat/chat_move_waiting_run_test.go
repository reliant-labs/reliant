// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/machinewait"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// moveSignalClient hands every signal the api-server sends to onSignal.
// Embeds client.Client so any other SDK call is a panic.
type moveSignalClient struct {
	client.Client
	onSignal func(ctx context.Context, workflowID, name string, arg interface{}) error
}

func (c *moveSignalClient) SignalWorkflow(ctx context.Context, workflowID, _, name string, arg interface{}) error {
	return c.onSignal(ctx, workflowID, name, arg)
}

type waitingRunFixture struct {
	ctx                    context.Context
	repo                   *db.TestDB
	svc                    *Service
	chatID                 string
	oldMachine, newMachine string
}

// newWaitingRunFixture is a chat on oldMachine whose run is live, and a user who
// also owns newMachine.
func newWaitingRunFixture(t *testing.T, temporal client.Client) waitingRunFixture {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Active())
	f := waitingRunFixture{ctx: ctx, repo: repo, chatID: fx.chatID, oldMachine: uuid.NewString(), newMachine: uuid.NewString()}
	for _, id := range []string{f.oldMachine, f.newMachine} {
		require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: "test-user"}))
	}
	require.NoError(t, store.NewChatExtStore(repo.ORM()).UpdateChatActiveDaemon(ctx, fx.chatID, &f.oldMachine))
	f.svc = &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), Temporal: temporal}}
	return f
}

func (f waitingRunFixture) move(machine string) error {
	_, err := f.svc.SetChatDaemon(f.ctx, connect.NewRequest(&reliantv1.SetChatDaemonRequest{ChatId: f.chatID, DaemonId: machine}))
	return err
}

func (f waitingRunFixture) machine(t *testing.T) string {
	t.Helper()
	chat, err := store.GetChat(f.ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	if chat.ActiveDaemonID == nil {
		return ""
	}
	return *chat.ActiveDaemonID
}

// Moving a chat whose run waits for its machine asks that run to check now,
// once the move is stored. Nothing else SetChatDaemon does sends a signal, and
// a signal that fails leaves the move standing.
func TestSetChatDaemon_AsksAWaitingRunToCheckItsNewMachine(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		waiting   bool
		to        func(waitingRunFixture) string
		signalErr error
		signals   int
	}{
		"moved while waiting":              {waiting: true, to: func(f waitingRunFixture) string { return f.newMachine }, signals: 1},
		"moved while waiting, signal lost": {waiting: true, to: func(f waitingRunFixture) string { return f.newMachine }, signalErr: errors.New("temporal is down"), signals: 1},
		"moved while working":              {to: func(f waitingRunFixture) string { return f.newMachine }},
		"set to the machine it has":        {waiting: true, to: func(f waitingRunFixture) string { return f.oldMachine }},
		"machine cleared":                  {waiting: true, to: func(waitingRunFixture) string { return "" }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var f waitingRunFixture
			var signals []machinewait.Signal
			f = newWaitingRunFixture(t, &moveSignalClient{onSignal: func(ctx context.Context, workflowID, name string, arg interface{}) error {
				assert.Equal(t, f.chatID, workflowID)
				assert.Equal(t, machinewait.SignalName, name)
				assert.Equal(t, f.newMachine, f.machine(t), "the run's check reads the stored machine, so the move is stored first")
				_, bounded := ctx.Deadline()
				assert.True(t, bounded, "a Temporal that does not answer cannot hold the move")
				signals = append(signals, arg.(machinewait.Signal))
				return tc.signalErr
			}})
			require.NoError(t, rowreads.WithRepo(f.repo).SetChatDaemonBlocked(f.ctx, f.chatID, tc.waiting))

			require.NoError(t, f.move(tc.to(f)))

			assert.Equal(t, tc.to(f), f.machine(t))
			require.Len(t, signals, tc.signals)
			for _, s := range signals {
				assert.Equal(t, machinewait.Signal{Reason: machinewait.ReasonChatMoved}, s, "a check, not an end to the wait")
			}
		})
	}
}

// oneMachineUp is a router whose only connected machine is up; waking any
// other leaves it still starting.
type oneMachineUp struct {
	toolexec.DaemonRouter
	up string
}

func (r *oneMachineUp) IsDaemonOnline(_ context.Context, _ string, sel *toolexec.DaemonSelector) (bool, error) {
	return sel != nil && sel.ID == r.up, nil
}

func (r *oneMachineUp) EnsureAwake(_ context.Context, _ string, sel *toolexec.DaemonSelector) (string, error) {
	return sel.ID, nil
}

// End to end through the real workflow, the real machine check and the real
// move: a run waiting for a machine that never comes up goes on as soon as its
// chat is moved to one that is up, not at its next check minutes later.
func TestSetChatDaemon_AWaitingRunGoesOnAsSoonAsItsChatIsMoved(t *testing.T) {
	t.Parallel()

	// The run checks at 0s, 30s, 90s, 210s, 450s and then 750s.
	const movedAfter = 8 * time.Minute

	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	// Activities read the database in real time; the suite's 3s default trips
	// on a loaded host.
	env.SetTestTimeout(30 * time.Second)
	f := newWaitingRunFixture(t, &moveSignalClient{onSignal: func(_ context.Context, workflowID, name string, arg interface{}) error {
		return env.SignalWorkflowByID(workflowID, name, arg)
	}})
	start := env.Now()

	wf := &reliantv1.Workflow{
		Name:  "needs-a-machine",
		Entry: []string{"build"},
		Nodes: []*reliantv1.Node{{
			Id: "build", Type: model.NodeTypeRun,
			Args: &reliantv1.Node_Run{Run: &reliantv1.RunArgs{
				Command: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "make"}},
			}},
		}},
	}
	workflowBytes, err := protojson.Marshal(wf)
	require.NoError(t, err)

	var mu sync.Mutex
	var checks []time.Duration
	var ranAfter time.Duration
	check := handlers.NewPreflightDaemonCheckActivity(rowreads.WithRepo(f.repo), handlers.NewTriggerReads(f.repo.ORM()),
		handlers.NewWorkspaceRows(f.repo.ORM()), toolexec.NewRemoteExecutor(&oneMachineUp{up: f.newMachine}))
	env.RegisterActivityWithOptions(func(ctx context.Context, in handlers.PreflightDaemonCheckInput) (handlers.PreflightDaemonCheckOutput, error) {
		mu.Lock()
		checks = append(checks, env.Now().Sub(start))
		mu.Unlock()
		in.WaitSeconds = 0 // one look: the activity polls in real time
		return check.Execute(ctx, in)
	}, activity.RegisterOptions{Name: check.Name()})
	env.RegisterActivityWithOptions(func(_ context.Context, _ map[string]interface{}) (map[string]interface{}, error) {
		mu.Lock()
		ranAfter = env.Now().Sub(start)
		mu.Unlock()
		return map[string]interface{}{"stdout": "ok", "exit_code": 0}, nil
	}, activity.RegisterOptions{Name: "ExecuteRunStep"})
	env.RegisterActivityWithOptions(func(_ context.Context, _ types.LoadWorkflowInput) (v2.LoadedWorkflow, error) {
		return v2.LoadedWorkflow{WorkflowJSON: workflowBytes}, nil
	}, activity.RegisterOptions{Name: "ActivityLoadWorkflow"})
	env.RegisterActivityWithOptions(func(_ context.Context, _ map[string]interface{}) (interface{}, error) { return nil, nil },
		activity.RegisterOptions{Name: "WorkflowStatus"})
	env.RegisterActivityWithOptions(func(_ context.Context, _ types.WorkflowCheckpointInput) (map[string]interface{}, error) {
		return map[string]interface{}{"success": true}, nil
	}, activity.RegisterOptions{Name: "WorkflowCheckpoint"})
	env.RegisterActivityWithOptions(func(_ context.Context, _ map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{}, nil
	}, activity.RegisterOptions{Name: "Cleanup"})
	env.RegisterDelayedCallback(func() { assert.NoError(t, f.move(f.newMachine)) }, movedAfter)

	env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: f.chatID})
	env.ExecuteWorkflow(v2.DynamicWorkflow, v2.WorkflowInput{
		ChatID: f.chatID, WorkflowName: wf.Name,
		// The machine the chat was on at launch: a waiting run keeps this
		// input, and must follow the chat all the same.
		Inputs: map[string]interface{}{"session_daemon_id": f.oldMachine},
		ExecContext: &v2.ExecutionContext{
			ChatID: f.chatID, Thread: f.chatID, ThreadMode: model.ThreadModeNew, WorkflowName: wf.Name,
		},
	})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	mu.Lock()
	defer mu.Unlock()
	require.GreaterOrEqual(t, len(checks), 3, "the run was waiting before the move")
	assert.Less(t, checks[len(checks)-2], movedAfter, "one check after the move is enough")
	assert.InDelta(t, movedAfter.Seconds(), checks[len(checks)-1].Seconds(), 1, "the run checks when its chat is moved, not at its next recheck")
	assert.InDelta(t, movedAfter.Seconds(), ranAfter.Seconds(), 1, "and goes on to its first step")
}
