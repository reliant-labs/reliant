// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// originRecordingExecutor keeps the requests it is asked to run.
type originRecordingExecutor struct{ reqs []*toolexec.ToolRequest }

func (e *originRecordingExecutor) ExecuteTool(_ context.Context, req *toolexec.ToolRequest) (*toolexec.ToolResult, error) {
	e.reqs = append(e.reqs, req)
	return &toolexec.ToolResult{Success: true, Content: `{"exit_code":0}`}, nil
}

func (e *originRecordingExecutor) Close() error { return nil }

// A chat's run is its root workflow and the trigger activation that launched
// it; a chat a person started names its workflow alone, and a chat with
// neither names no run.
func TestChatRunOrigin(t *testing.T) {
	workflow, trigger := "pr", "trg-1"
	assert.Equal(t, &daemon.RunOrigin{Workflow: "pr", TriggerID: "trg-1"}, chatRunOrigin(&db.Chat{WorkflowName: &workflow, TriggerID: &trigger}))
	assert.Equal(t, &daemon.RunOrigin{Workflow: "pr"}, chatRunOrigin(&db.Chat{WorkflowName: &workflow}))
	assert.Nil(t, chatRunOrigin(&db.Chat{}))
	assert.Nil(t, chatRunOrigin(nil))
}

// Both ways a chat's commands reach a machine carry its run: a model's tool
// call (execute_tools) and a workflow run node's command (the run executor:
// every PR check).
func TestToolRequestsCarryTheChatsRun(t *testing.T) {
	workflow, trigger := "pr", "trg-1"
	chat := &db.Chat{ID: "c", WorkflowName: &workflow, TriggerID: &trigger}
	want := &daemon.RunOrigin{Workflow: "pr", TriggerID: "trg-1"}

	tec := &toolExecutionContext{chat: chat, project: &db.Project{ID: "p", UserID: "u"}, worktree: &rctx.WorktreeInfo{}}
	assert.Equal(t, want, tec.buildToolRequest().Origin, "a model's tool call")

	rec := &originRecordingExecutor{}
	exec := NewRemoteRunExecutor(rec)
	exec.SetContext(RunExecutorContext{UserID: "u", ProjectPath: "/tmp/proj", chat: chat})
	_, _ = exec.ExecuteCommand(context.Background(), "bash check.sh", "/tmp/proj", 300000, nil)
	require.Len(t, rec.reqs, 1)
	assert.Equal(t, want, rec.reqs[0].Origin, "a run node's command")
}
