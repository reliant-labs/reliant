// Copyright (c) 2026 Reliant Labs
package activities

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/toolexec/toolexectest"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// detachedDaemon is a machine whose commands do not end with the caller's
// wait, as the real daemon's do not: each runs under its own context, which
// only a tool cancel for its tool call id ends.
type detachedDaemon struct {
	toolexectest.Stub
	local *toolexec.LocalToolExecutor

	mu       sync.Mutex
	running  map[string]context.CancelFunc
	received []string
	cancels  []string
	results  map[string]*toolexec.ExecutionResult
}

func newDetachedDaemon() *detachedDaemon {
	local := toolexec.NewLocalToolExecutor(tools.NewToolsFactory(&tools.ToolsOptions{ShellPlatform: tools.ShellPlatformUnix}))
	local.SetDaemonClient(daemon.NewLocalClient())
	return &detachedDaemon{local: local, running: map[string]context.CancelFunc{}, results: map[string]*toolexec.ExecutionResult{}}
}

func (d *detachedDaemon) SendToolRequestSync(ctx context.Context, _ string, req *toolexec.ToolExecutionRequest) (*toolexec.ToolExecutionResponse, error) {
	wire, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var got toolexec.ToolExecutionRequest
	if err := json.Unmarshal(wire, &got); err != nil {
		return nil, err
	}
	execCtx, cancel := context.WithCancel(context.Background())
	d.mu.Lock()
	d.received = append(d.received, got.ToolCallID)
	d.running[got.ToolCallID] = cancel
	d.mu.Unlock()
	done := make(chan *toolexec.ExecutionResult, 1)
	go func() {
		defer cancel()
		res := d.local.ExecuteTool(execCtx, got.ToolName, got.ToolInput, got.ToolCallID, got.TimeoutMs, got.Context)
		d.mu.Lock()
		d.results[got.ToolCallID] = res
		d.mu.Unlock()
		done <- res
	}()
	select {
	case res := <-done:
		return &toolexec.ToolExecutionResponse{RequestID: got.RequestID, Success: res.Success, IsError: res.IsError,
			Content: res.Content, Metadata: res.Metadata, ErrorMessage: res.ErrorMessage, ErrorCode: res.ErrorCode}, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("tool request via NATS failed: %w", ctx.Err())
	}
}

func (d *detachedDaemon) SendToolRequestSyncWithSelector(ctx context.Context, user string, req *toolexec.ToolExecutionRequest, _ *toolexec.DaemonSelector) (*toolexec.ToolExecutionResponse, error) {
	return d.SendToolRequestSync(ctx, user, req)
}

func (d *detachedDaemon) SendToolExecutionCancel(_ context.Context, _, toolCallID, reason string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cancels = append(d.cancels, toolCallID+": "+reason)
	if cancel := d.running[toolCallID]; cancel != nil {
		cancel()
	}
	return nil
}

func (d *detachedDaemon) result(toolCallID string) *toolexec.ExecutionResult {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.results[toolCallID]
}

// A worker that stops (every release does it) while a model's shell command
// runs on the machine: the production ExecuteTools activity in its production
// wrapper, a real database, a real shell command. A sibling of the same turn
// that had finished keeps its answer.
func TestToolCallRunningWhenTheWorkerStops(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	dir := t.TempDir()

	userID, projectID, chatID, machine := "user-"+uuid.NewString(), "project-"+uuid.NewString(), "chat-"+uuid.NewString(), uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{ID: projectID, UserID: userID, Name: "Stop", Path: dir}))
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: machine, UserID: userID}))
	require.NoError(t, rowreads.Of(repo).UpsertProjectDaemon(ctx, projectID, machine, dir, nil))
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{ID: chatID, ProjectID: projectID, UserID: userID}))
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: chatID, ChatID: chatID})
	require.NoError(t, err)

	machineRouter := newDetachedDaemon()
	executor := toolexec.NewRemoteExecutor(machineRouter)
	executor.SetServerExecutor(toolexec.NewLocalToolExecutor(tools.NewToolsFactory(&tools.ToolsOptions{Repo: repo.ORM()})))
	registry := v2.NewActivityRegistry(v2.ActivityRegistryDeps{Store: rowreads.WithRepo(repo), Workflows: store.NewWorkflowExtStore(repo.ORM())})
	RegisterAll(registry, &Activities{Repo: repo.ORM(), CatalogPins: catalogpintest.New(t, repo), ToolsFactory: tools.NewToolsFactory(&tools.ToolsOptions{Repo: repo.ORM()}), ToolExecutor: executor, ConfigProvider: emptyConfigProvider{}})
	fn, err := registry.Get("ExecuteTools")
	require.NoError(t, err)

	started, gate, finished := filepath.Join(dir, "started"), filepath.Join(dir, "gate"), filepath.Join(dir, "finished")
	command := fmt.Sprintf(`touch %s; i=0; until [ -e %s ]; do i=$((i+1)); [ $i -lt 1500 ] || exit 9; sleep 0.02; done; touch %s; echo the real output`, started, gate, finished)
	input, err := json.Marshal(map[string]any{"command": command, "timeout": 60_000})
	require.NoError(t, err)
	longCall, quickCall := "toolu_"+uuid.NewString(), "toolu_"+uuid.NewString()

	run := func(stop chan struct{}) error {
		var suite temporaltest.WorkflowTestSuite
		env := suite.NewTestActivityEnvironment()
		env.SetTestTimeout(time.Minute)
		env.SetDataConverter(rtemporal.NewFlexibleDataConverter())
		env.SetWorkerStopChannel(stop)
		env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: "ExecuteTools"})
		_, err := env.ExecuteActivity("ExecuteTools", types.ActivityInput{
			Runtime: types.RuntimeContext{ChatID: chatID, Thread: chatID, WorkflowID: chatID, StepID: "execute_tools"},
			Node: &reliantv1.Node{Id: "execute_tools", Args: &reliantv1.Node_ExecuteTools{ExecuteTools: &reliantv1.ExecuteToolsArgs{
				ResolvedToolCalls: []*reliantv1.ToolCallMsg{
					{Id: longCall, Name: tools.ShellToolName, Input: string(input)},
					{Id: quickCall, Name: tools.ShellToolName, Input: `{"command":"echo quick"}`},
				},
			}}},
		})
		return err
	}

	// The worker stops once the long command runs and its sibling's answer is
	// recorded.
	stop, ended := make(chan struct{}), make(chan error, 1)
	go func() { ended <- run(stop) }()
	testkit.Eventually(t, "the long command runs and the quick call is recorded", func() bool {
		_, statErr := os.Stat(started)
		call, err := store.FindToolCall(ctx, repo.ORM(), quickCall)
		return statErr == nil && err == nil && call != nil && call.Status == core.ToolCallStatusCompleted
	})
	close(stop)
	require.NoError(t, testkit.Receive(t, "the activity to end", ended), "the turn goes on")

	for _, want := range []struct {
		id, content string
		status      core.ToolCallStatus
	}{
		{longCall, "Outcome unknown: the Reliant worker waiting for this call was stopped", core.ToolCallStatusFailed},
		{quickCall, "quick", core.ToolCallStatusCompleted},
	} {
		call, err := store.FindToolCall(ctx, repo.ORM(), want.id)
		require.NoError(t, err)
		assert.Equal(t, want.status, call.Status)
		recorded, err := store.FindToolCallResult(ctx, repo.ORM(), want.id)
		require.NoError(t, err)
		require.NotNil(t, recorded)
		assert.Contains(t, recorded.Content, want.content, "history reads the answer from here")
	}

	// The machine was told to end the long command alone, and did.
	testkit.Eventually(t, "the long command ends", func() bool { return machineRouter.result(longCall) != nil })
	assert.NoFileExists(t, finished)
	machineRouter.mu.Lock()
	defer machineRouter.mu.Unlock()
	assert.ElementsMatch(t, []string{longCall, quickCall}, machineRouter.received, "each ran once")
	require.Len(t, machineRouter.cancels, 1)
	assert.Contains(t, machineRouter.cancels[0], longCall)
}
