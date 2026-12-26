// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolinput"
)

func pausedMetadata(t *testing.T, extra map[string]any) string {
	t.Helper()
	md := toolinput.Encode(&toolinput.InputRequired{
		Source:       toolinput.SourceVendor,
		Integration:  "google_drive",
		Tool:         "google_drive__create_file",
		Key:          "approval_choice",
		Title:        "Google Drive: Allow creating a file?",
		BodyMarkdown: "Create **report.txt**",
		Options:      toolinput.OptionsFromChoices([]string{"ALLOW_ONCE", "DENY_ONCE"}, []string{"Allow once", "Don't allow"}),
		RequestState: "secret-request-state",
	})
	for k, v := range extra {
		md[k] = v
	}
	b, err := json.Marshal(md)
	require.NoError(t, err)
	return string(b)
}

// A paused call's payload leaves its metadata: collected by tool call id for
// a workflow that replays it, never left under the tool's name, where
// response_data would carry the request state.
func TestLiftInputRequiredCollects(t *testing.T) {
	results := []message.ToolResult{
		{ToolCallID: "g", Name: "google_drive__create_file", Content: "Waiting for approval", Metadata: pausedMetadata(t, map[string]any{"kept": "yes"})},
		{ToolCallID: "x", Name: "read_file", Content: "ok", Metadata: `{"lines":3}`},
	}
	paused := liftInputRequired(results, true)
	require.Len(t, paused, 1)
	ir, ok := toolinput.Decode(map[string]any{toolinput.MetadataKey: paused["g"]})
	require.True(t, ok)
	require.Equal(t, "secret-request-state", ir.RequestState)
	require.Equal(t, `{"kept":"yes"}`, results[0].Metadata)
	require.Equal(t, "Waiting for approval", results[0].Content)
	require.False(t, results[0].IsError)
	require.Equal(t, `{"lines":3}`, results[1].Metadata)
}

// Without a workflow that asks, a paused call is answered as needing an
// approval the run cannot ask for, and its payload is dropped.
func TestLiftInputRequiredWithoutCollecting(t *testing.T) {
	results := []message.ToolResult{{ToolCallID: "g", Name: "google_drive__create_file", Content: "Waiting for approval", Metadata: pausedMetadata(t, nil)}}
	require.Nil(t, liftInputRequired(results, false))
	require.True(t, results[0].IsError)
	require.Equal(t, InputRequiredUnhandledContent, results[0].Content)
	require.Empty(t, results[0].Metadata)
}

// A payload that does not decode is no pause, but it is still dropped.
func TestLiftInputRequiredUndecodable(t *testing.T) {
	results := []message.ToolResult{{ToolCallID: "g", Name: "t", Content: "done", Metadata: `{"input_required":{"source":"who","request_state":"s"}}`}}
	require.Nil(t, liftInputRequired(results, true))
	require.Empty(t, results[0].Metadata)
	require.Equal(t, "done", results[0].Content)
	require.False(t, results[0].IsError)
}

// An input card's options and body are recorded in the approval's metadata,
// under toolinput.ApprovalMetadata's keys.
func TestApprovalCreateActivity_RecordsInputCard(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	userID, projectID, chatID, workflowID := uuid.New().String(), uuid.New().String(), uuid.New().String(), uuid.New().String()
	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	h.CreateTestWorkflow(ctx, workflowID, chatID)

	// The workflow sends toolinput.ApprovalMetadata's map as activity input.
	ir := &toolinput.InputRequired{
		Source: toolinput.SourceVendor, Key: "approval_choice", BodyMarkdown: "Create **report.txt**",
		Options:      toolinput.OptionsFromChoices([]string{"ALLOW_ONCE", "DENY_ONCE"}, []string{"Allow once", "Don't allow"}),
		RequestState: "secret-request-state",
	}
	raw := map[string]any{"chat_id": chatID, "workflow_id": workflowID, "temporal_workflow_id": workflowID, "step_id": "agent_loop",
		"title": "Google Drive: Allow creating a file?", "tool_call_id": "call-1", "tool_name": "google_drive__create_file"}
	for k, v := range toolinput.ApprovalMetadata(ir) {
		raw[k] = v
	}
	b, err := json.Marshal(raw)
	require.NoError(t, err)
	var input ApprovalCreateInput
	require.NoError(t, json.Unmarshal(b, &input))

	var output ApprovalCreateOutput
	require.NoError(t, h.ExecuteActivity(NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo()))).Execute, input, &output))
	stored, err := store.GetApproval(ctx, h.Repo().ORM(), output.ApprovalID)
	require.NoError(t, err)
	require.NotNil(t, stored.Metadata)
	var md map[string]any
	require.NoError(t, json.Unmarshal([]byte(*stored.Metadata), &md))
	require.Equal(t, "Create **report.txt**", md["body_markdown"])
	require.Equal(t, []any{
		map[string]any{"value": "ALLOW_ONCE", "label": "Allow once", "description": "", "denies": false},
		map[string]any{"value": "DENY_ONCE", "label": "Don't allow", "description": "", "denies": true},
	}, md["options"])
	require.Equal(t, "call-1", md["tool_call_id"])
	require.NotContains(t, *stored.Metadata, "secret-request-state")
}
