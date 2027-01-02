// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// weightRecordingExecutor keeps the requests it is asked to run.
type weightRecordingExecutor struct{ reqs []*toolexec.ToolRequest }

func (e *weightRecordingExecutor) ExecuteTool(_ context.Context, req *toolexec.ToolRequest) (*toolexec.ToolResult, error) {
	e.reqs = append(e.reqs, req)
	return &toolexec.ToolResult{Success: true, Content: `{"exit_code":0}`}, nil
}

func (e *weightRecordingExecutor) Close() error { return nil }

// Both ways a run's commands reach a machine carry its CPU weight: a model's
// tool call (execute_tools, from the batch's runtime context) and a workflow
// run node's command (the run executor: every PR check).
func TestToolRequestsCarryTheRunsCPUWeight(t *testing.T) {
	ctx := context.WithValue(context.Background(), runCPUWeightKey{}, 600)
	tec := &toolExecutionContext{chat: &db.Chat{ID: "c", UserID: "u"}, project: &db.Project{ID: "p", UserID: "u"}, worktree: &rctx.WorktreeInfo{}, cpuWeight: runCPUWeightOf(ctx)}
	assert.Equal(t, 600, tec.buildToolRequest().CPUWeight, "a model's tool call")
	assert.Zero(t, runCPUWeightOf(context.Background()), "a batch with no weight")

	rec := &weightRecordingExecutor{}
	exec := NewRemoteRunExecutor(rec)
	exec.SetContext(RunExecutorContext{UserID: "u", ProjectPath: "/tmp/proj", CPUWeight: 600})
	_, _ = exec.ExecuteCommand(context.Background(), "bash check.sh", "/tmp/proj", 300000, nil)
	require.Len(t, rec.reqs, 1)
	assert.Equal(t, 600, rec.reqs[0].CPUWeight, "a run node's command")
}

// Both ways carry the run's CPU tier too.
func TestToolRequestsCarryTheRunsCPUTier(t *testing.T) {
	ctx := context.WithValue(context.Background(), runCPUTierKey{}, "pr")
	tec := &toolExecutionContext{chat: &db.Chat{ID: "c", UserID: "u"}, project: &db.Project{ID: "p", UserID: "u"}, worktree: &rctx.WorktreeInfo{}, cpuTier: runCPUTierOf(ctx)}
	assert.Equal(t, "pr", tec.buildToolRequest().CPUTier, "a model's tool call")
	assert.Empty(t, runCPUTierOf(context.Background()), "a batch with no tier")

	rec := &weightRecordingExecutor{}
	exec := NewRemoteRunExecutor(rec)
	exec.SetContext(RunExecutorContext{UserID: "u", ProjectPath: "/tmp/proj", CPUTier: "pr"})
	_, _ = exec.ExecuteCommand(context.Background(), "bash check.sh", "/tmp/proj", 300000, nil)
	require.Len(t, rec.reqs, 1)
	assert.Equal(t, "pr", rec.reqs[0].CPUTier, "a run node's command")
}
