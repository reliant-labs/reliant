// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// Execute the real start_run tool, without requiring a worker or Temporal server.
type startRunNodeExecutor struct{ tool tools.Tool }

func (e startRunNodeExecutor) ExecuteTool(ctx context.Context, req *toolexec.ToolRequest) (*toolexec.ToolResult, error) {
	resp, err := e.tool.Run(rctx.NewToolContext(ctx, req.ChatID, req.Thread, nil, nil), tools.ToolCall{
		ID: req.ToolCallID, Name: req.ToolName, Input: req.ToolInput,
	})
	if err != nil {
		return nil, err
	}
	return &toolexec.ToolResult{Success: !resp.IsError, IsError: resp.IsError, Content: resp.Content, Metadata: resp.Metadata}, nil
}
func (e startRunNodeExecutor) Close() error { return nil }

type nodeRunStarter struct {
	t        *testing.T
	repo     *db.TestDB
	requests []tools.StartRunRequest
}

func (s *nodeRunStarter) StartRun(ctx context.Context, req tools.StartRunRequest) (tools.StartedRun, error) {
	s.requests = append(s.requests, req)
	childID := uuid.NewString()
	require.NoError(s.t, rowreads.Of(s.repo).CreateChat(ctx, &db.Chat{ID: childID, ProjectID: req.ProjectID, UserID: req.OwnerUserID}))
	// Record the launch just as the launcher does, so retries exercise the
	// tool's durable deduplication rather than a fake executor's cache.
	created, err := rowreads.Of(s.repo).CreateTriggerEvent(ctx, &core.TriggerEvent{
		ID: uuid.NewString(), UserID: req.OwnerUserID, Kind: core.TriggerEventKindAgentStartRun,
		DedupeKey: req.DedupeKey, OccurredAt: time.Now().UTC(),
		Payload: map[string]any{"parent_chat_id": req.ParentChatID},
		Outcome: core.TriggerEventLaunched, ChatID: &childID,
	})
	require.NoError(s.t, err)
	require.True(s.t, created)
	return tools.StartedRun{ChatID: childID}, nil
}

func TestInvokeTool_StartRunFreshEntriesAndResumes(t *testing.T) {
	testkit.Slow(t, "runs invoke_tool and start_run against pgtest's Postgres")
	h, chatID := newValidationChat(t)
	repo := h.Repo()
	starter := &nodeRunStarter{t: t, repo: repo}
	executor := startRunNodeExecutor{tool: tools.NewStartRunTool(tools.WithChats(repo), store.NewTriggerEventExtStore(repo.ORM()), starter)}
	a := NewInvokeToolActivityWithDeps(ExecuteToolsDeps{
		Store: catalogpintest.Repo(t, repo), Rows: workspaceRowsOf(repo), ToolCalls: toolCallsOf(repo),
		ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(repo.ORM()),
	})
	var last reliantv1.InvokeToolOutput
	run := func(runID, message string, extra ...string) {
		t.Helper()
		params := map[string]*structpb.Value{"workflow": structpb.NewStringValue("builtin://agent"), "message": structpb.NewStringValue(message)}
		if len(extra) > 0 {
			params["dedupe_key"] = structpb.NewStringValue(extra[0])
		}
		var out reliantv1.InvokeToolOutput
		require.NoError(t, h.ExecuteActivity(a.Execute, ActivityInput{
			Runtime: RuntimeContext{ChatID: chatID, Thread: chatID, WorkflowID: chatID, StepID: "launch", Telemetry: &activitytypes.RunTelemetry{RunID: runID}},
			Node: &reliantv1.Node{Id: "launch", Type: "invoke_tool", Args: &reliantv1.Node_InvokeTool{InvokeTool: &reliantv1.InvokeToolArgs{
				Tool:   &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: tools.StartRunToolName}},
				Params: params,
			}}},
		}, &out))
		require.False(t, out.IsError, out.Content)
		last.Data = out.Data
	}
	run("entry-1", "audit the repository")
	run("entry-1", "audit the repository")   // activity retry
	run("entry-2", "fix the audit findings") // fresh follow-up, same chat and node
	run("entry-2", "fix the audit findings") // checkpoint resume carries the logical ID
	require.Len(t, starter.requests, 2)
	assert.Equal(t, "audit the repository", starter.requests[0].Message)
	assert.Equal(t, "fix the audit findings", starter.requests[1].Message)
	assert.NotEqual(t, starter.requests[0].DedupeKey, starter.requests[1].DedupeKey)

	// A dedupe_key holds across the chat's runs: the next run's node attaches
	// to the run the first started.
	run("entry-3", "fix the flake", "fix:flake-12")
	started := last.Data.AsMap()["chat_id"]
	require.NotEmpty(t, started)
	run("entry-4", "fix the flake again", "fix:flake-12")
	require.Len(t, starter.requests, 3)
	assert.Equal(t, started, last.Data.AsMap()["chat_id"])
	assert.Equal(t, true, last.Data.AsMap()["already_started"])
}
