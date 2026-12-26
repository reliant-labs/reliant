// Copyright (c) 2026 Reliant Labs
package workersetup_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workersetup"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

const restartNamespace = "reliant-run-step-restart"

// TestToolCallWorkerProcess is a worker in a process of its own, for a test
// that kills it. It does nothing unless that test started it, and ends with
// that test: its stdin closes.
func TestToolCallWorkerProcess(t *testing.T) {
	queue := os.Getenv("TOOL_CALL_WORKER_QUEUE")
	if queue == "" {
		t.Skip("only the process TestToolCallAcrossAWorkerRestart starts")
	}
	pool, err := sql.Open("pgx", os.Getenv("TOOL_CALL_WORKER_DSN"))
	require.NoError(t, err)
	c, err := client.Dial(client.Options{HostPort: os.Getenv("TOOL_CALL_WORKER_TEMPORAL"), Namespace: restartNamespace})
	require.NoError(t, err)
	rig := &restartRig{repo: db.TestDBOver(t, pool), temporal: c, natsURL: os.Getenv("TOOL_CALL_WORKER_NATS")}
	rig.startWorker(t, queue)
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func (r *restartRig) startWorkerProcess(t *testing.T, queue string) *exec.Cmd {
	t.Helper()
	log, err := os.Create(filepath.Join(t.TempDir(), "worker.log"))
	require.NoError(t, err)
	cmd := exec.Command(os.Args[0], "-test.run=^TestToolCallWorkerProcess$", "-test.v")
	cmd.Env = append(os.Environ(), "TOOL_CALL_WORKER_QUEUE="+queue, "TOOL_CALL_WORKER_DSN="+r.dsn,
		"TOOL_CALL_WORKER_TEMPORAL="+r.hostPort, "TOOL_CALL_WORKER_NATS="+r.natsURL)
	cmd.Stdout, cmd.Stderr = log, log
	_, err = cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if out, err := os.ReadFile(log.Name()); t.Failed() && err == nil {
			t.Logf("the worker process wrote:\n%s", out)
		}
		_ = log.Close()
	})
	return cmd
}

// dispatchToolCall starts the shim workflow with one shell call of a model.
func (r *restartRig) dispatchToolCall(t *testing.T, c *stepCommand, toolCallID string) client.WorkflowRun {
	t.Helper()
	input, err := json.Marshal(map[string]any{"command": "echo $$ > '" + c.dir + "'/pid; " + c.script(), "timeout": 300_000})
	require.NoError(t, err)
	shimQueue, activityQueue := c.queue+"-workflow", workersetup.TaskQueueName(c.queue)
	shim := worker.New(r.temporal, shimQueue, temporaltest.WorkerOptions(worker.Options{}))
	shim.RegisterWorkflowWithOptions(func(ctx workflow.Context, in activitytypes.ActivityInput) (*reliantv1.ExecuteToolsOutput, error) {
		// A graph step's options (StepExecutor.activityOptions).
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			TaskQueue: activityQueue, StartToCloseTimeout: time.Hour, HeartbeatTimeout: 60 * time.Second,
			RetryPolicy: &temporal.RetryPolicy{InitialInterval: time.Second, BackoffCoefficient: 2, MaximumInterval: time.Minute, MaximumAttempts: 5},
		})
		out := &reliantv1.ExecuteToolsOutput{}
		err := workflow.ExecuteActivity(ctx, "ExecuteTools", in).Get(ctx, out)
		return out, err
	}, workflow.RegisterOptions{Name: "ToolCallWorkerRestartShim"})
	require.NoError(t, shim.Start())
	t.Cleanup(shim.Stop)
	wfID := "tool-call-restart-" + c.name + "-" + uuid.NewString()[:8]
	run, err := r.temporal.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{ID: wfID, TaskQueue: shimQueue, WorkflowExecutionTimeout: 10 * time.Minute},
		"ToolCallWorkerRestartShim", activitytypes.ActivityInput{
			Runtime: activitytypes.RuntimeContext{ChatID: r.chatID, Thread: r.chatID, WorkflowID: wfID, StepID: "execute_tools"},
			Node: &reliantv1.Node{Id: "execute_tools", Args: &reliantv1.Node_ExecuteTools{ExecuteTools: &reliantv1.ExecuteToolsArgs{
				ResolvedToolCalls: []*reliantv1.ToolCallMsg{{Id: toolCallID, Name: tools.ShellToolName, Input: string(input)}},
			}}},
		})
	require.NoError(t, err)
	return run
}

// A model's shell call runs on the machine while the worker waiting for it
// goes away. Nobody stopped the call, so the agent is not told "cancelled": it
// is told that the outcome is unknown, which holds whatever became of the
// command, and the call is not run again. The rig is the one of
// TestRunStepSurvivesAWorkerRestart, with ExecuteTools as the activity.
func TestToolCallAcrossAWorkerRestart(t *testing.T) {
	testkit.Slow(t, "boots a Temporal dev server, NATS, a daemon gateway and a daemon, and waits out a killed worker's heartbeat timeout")
	rig := newRestartRig(t)
	ctx := context.Background()
	_, err := rowreads.Of(rig.repo).CreateThread(ctx, &db.Thread{ID: rig.chatID, ChatID: rig.chatID})
	require.NoError(t, err)

	const stoppedWorker = "Outcome unknown: the Reliant worker waiting for this call was stopped before the result came back."
	for _, tc := range []struct {
		name string
		// start starts the first worker and returns what takes it away.
		start func(t *testing.T, queue string) (goAway func())
		told  string
		// commandStops: the machine is told to end the command.
		commandStops bool
	}{
		{"drained", func(t *testing.T, queue string) func() {
			w := rig.startWorker(t, queue)
			return func() { w.drain(t) }
		}, stoppedWorker, true},
		// The next attempt answers it, on a worker that never saw it run.
		{"killed", func(t *testing.T, queue string) func() {
			p := rig.startWorkerProcess(t, queue)
			return func() {
				require.NoError(t, p.Process.Kill())
				_ = p.Wait()
				rig.startWorker(t, queue)
			}
		}, handlers.InterruptedToolResultContent, false},
		// Last: the rig's gateway does not come back.
		{"drained-without-a-gateway", func(t *testing.T, queue string) func() {
			w := rig.startWorker(t, queue)
			return func() {
				rig.gatewayNC.Close()
				w.drain(t)
			}
		}, stoppedWorker, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := rig.newCommand(t, tc.name)
			id := "toolu_" + uuid.NewString()
			goAway := tc.start(t, cmd.queue)
			run := rig.dispatchToolCall(t, cmd, id)
			cmd.waitFor(t, "started")
			goAway()

			waitCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			out := &reliantv1.ExecuteToolsOutput{}
			require.NoError(t, run.Get(waitCtx, out), "the turn goes on")
			call, err := rowreads.Of(rig.repo).GetToolCall(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, core.ToolCallStatusFailed, call.Status)
			var recorded string
			require.NoError(t, rig.repo.ORM().Bun().QueryRowContext(ctx, `SELECT content FROM tool_call_results WHERE tool_call_id = ?`, id).Scan(&recorded))
			assert.Contains(t, recorded, tc.told, "history reads the answer from here")

			if tc.commandStops {
				pid := cmd.pid(t)
				require.Eventually(t, func() bool { return syscall.Kill(pid, 0) != nil }, time.Minute, 20*time.Millisecond, "the machine ended the command")
				assert.NoFileExists(t, filepath.Join(cmd.dir, "finished"))
			} else {
				cmd.release(t)
				cmd.waitFor(t, "finished")
			}
			runs, err := os.ReadFile(filepath.Join(cmd.dir, "runs"))
			require.NoError(t, err)
			assert.Equal(t, "ran\n", string(runs), "the command ran exactly once")
		})
	}
}

// pid is the process id of the command's shell.
func (c *stepCommand) pid(t *testing.T) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(c.dir, "pid"))
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	require.NoError(t, err)
	return pid
}
