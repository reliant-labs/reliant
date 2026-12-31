// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rundiagnostics"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// ============================================================================
// A delegated save's "<node>-save" step row stores which message was written,
// not the message: the text, tool calls and tool results are in the message
// itself and in the producing activity's own row.
// ============================================================================

// echoingMessageWriter answers as the SaveMessage write path does
// (handlers/save_message.go): the message's role and text, its tool calls and
// its tool results come back in the output. It keeps every output it returned,
// by step id, which is what a "<node>-save" row stored before it was reduced.
type echoingMessageWriter struct {
	mu      sync.Mutex
	outputs map[string]*reliantv1.SaveMessageOutput
}

func (w *echoingMessageWriter) WriteMessage(
	_ context.Context,
	rtx types.RuntimeContext,
	args *reliantv1.SaveMessageNodeArgs,
	_ types.MessageIdentity,
) (*reliantv1.SaveMessageOutput, error) {
	out := &reliantv1.SaveMessageOutput{
		MessageId:        "msg-" + rtx.StepID,
		Thread:           rtx.Thread,
		ToolCalls:        args.GetResolvedToolCalls(),
		ToolResults:      args.GetResolvedToolResults(),
		ThreadTokenCount: 4242,
		MessageCount:     7,
		Message:          &reliantv1.MessageOutput{Role: args.GetResolvedRole(), Text: args.GetResolvedContent()},
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.outputs == nil {
		w.outputs = map[string]*reliantv1.SaveMessageOutput{}
	}
	w.outputs[rtx.StepID] = out
	return out, nil
}

func (w *echoingMessageWriter) output(stepID string) *reliantv1.SaveMessageOutput {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.outputs[stepID]
}

// turnFixture is one agent turn plus a user-facing step, each with the
// save_message its node declares, run through the real ActivityWrapper.
type turnFixture struct {
	repo   *wrapperTestRepo
	writer *echoingMessageWriter
	// results are what the workflow received from each activity, by step id.
	results map[string]map[string]interface{}
}

var (
	longAssistantText = strings.Repeat("The answer, at some length. ", 4096)     // ~112 KB
	largeToolResult   = strings.Repeat("a line of a large tool result\n", 16384) // ~480 KB
	largeToolInput    = `{"file_path":"a.go","content":"` + strings.Repeat("x", 8192) + `"}`
	largeRunStdout    = strings.Repeat("a line of the command's output\n", 2048) // ~62 KB
)

// runTurn runs call_llm, execute_tools and a run step ("check") through the
// wrapper with agent.yaml's save_message for each.
func runTurn(t *testing.T) *turnFixture {
	t.Helper()
	f := &turnFixture{repo: &wrapperTestRepo{}, writer: &echoingMessageWriter{}, results: map[string]map[string]interface{}{}}
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.SetDataConverter(rtemporal.NewFlexibleDataConverter())
	registry := NewActivityRegistry(ActivityRegistryDeps{Store: f.repo, Workflows: f.repo})
	registry.SetMessageWriter(f.writer)

	registerWrapped(env, registry, "CallLLM", func(context.Context, types.ActivityInput) (*reliantv1.CallLLMOutput, error) {
		return &reliantv1.CallLLMOutput{
			Message:      &reliantv1.MessageOutput{Role: "assistant", Text: longAssistantText},
			ResponseText: longAssistantText,
			ToolCalls: []*reliantv1.ToolCallMsg{
				{Id: "tc1", Name: "write", Input: largeToolInput},
				{Id: "tc2", Name: "shell", Input: `{"command":"go test ./..."}`},
			},
			TokenCount: 1234,
		}, nil
	})
	registerWrapped(env, registry, "ExecuteTools", func(context.Context, types.ActivityInput) (*reliantv1.ExecuteToolsOutput, error) {
		return &reliantv1.ExecuteToolsOutput{
			ToolResults: []*reliantv1.ToolResultMsg{
				{ToolCallId: "tc1", Name: "write", Content: "wrote a.go"},
				{ToolCallId: "tc2", Name: "shell", Content: largeToolResult, IsError: true},
			},
			ThreadTokenCount: 4242,
			TotalResultChars: int32(len(largeToolResult)),
		}, nil
	})
	registerWrapped(env, registry, "ExecuteRunStep", func(context.Context, types.ActivityInput) (*reliantv1.RunOutput, error) {
		return &reliantv1.RunOutput{ExitCode: 0, Stdout: largeRunStdout}, nil
	})

	run := func(activity, stepID, nodeType string, config *reliantv1.SaveMessageConfig) {
		input := callLLMInput(saveRequest(config, nil))
		input.Runtime.StepID = stepID
		input.Node = &reliantv1.Node{Id: stepID, Type: nodeType}
		val, err := env.ExecuteActivity(activity, input)
		require.NoError(t, err, activity)
		var out map[string]interface{}
		require.NoError(t, val.Get(&out))
		f.results[stepID] = out
	}
	run("CallLLM", "call_llm", model.NodeTypeCallLLM, agentAssistantSave())
	// agent.yaml's execute_tools save_message.
	run("ExecuteTools", "execute_tools", model.NodeTypeExecuteTools, &reliantv1.SaveMessageConfig{
		Role:        celExpr("tool"),
		Content:     celExpr(""),
		ToolResults: celExpr("{{output.tool_results}}"),
	})
	run("ExecuteRunStep", "check", model.NodeTypeRun, &reliantv1.SaveMessageConfig{
		Role:    celExpr("assistant"),
		Content: celExpr("{{output.stdout}}"),
	})
	return f
}

func (f *turnFixture) row(t *testing.T, stepID string) *db.StepExecution {
	t.Helper()
	for _, row := range f.repo.stepRows() {
		if row.StepID == stepID {
			return row
		}
	}
	t.Fatalf("no step row %q among %d", stepID, len(f.repo.stepRows()))
	return nil
}

// rowsAsBefore are the turn's rows as they were stored before the "-save" row
// was reduced: the same rows, each "-save" row holding the whole output the
// save returned (what buildStepExecution marshalled from it).
func (f *turnFixture) rowsAsBefore(t *testing.T) []*db.StepExecution {
	t.Helper()
	var rows []*db.StepExecution
	for _, row := range f.repo.stepRows() {
		copied := *row
		if strings.HasSuffix(row.StepID, "-save") {
			full, err := json.Marshal(f.writer.output(row.StepID))
			require.NoError(t, err)
			copied.OutputJSON = ptr.Of(string(full))
		}
		rows = append(rows, &copied)
	}
	return rows
}

func TestSaveStepRow_StoresNoContentButStillNamesTheMessage(t *testing.T) {
	t.Parallel()
	f := runTurn(t)

	for _, c := range []struct {
		step        string
		role        string
		toolCalls   float64
		toolResults float64
		toolErrors  float64
		mustNotHave []string
	}{
		{step: "call_llm-save", role: "assistant", toolCalls: 2, mustNotHave: []string{"The answer", `"input"`, "xxxxxxxx", `"text"`}},
		{step: "execute_tools-save", role: "tool", toolResults: 2, toolErrors: 1, mustNotHave: []string{"large tool result", "wrote a.go", `"content"`, `"tool_results"`}},
		{step: "check-save", role: "assistant", mustNotHave: []string{"command's output", `"text"`}},
	} {
		t.Run(c.step, func(t *testing.T) {
			row := f.row(t, c.step)
			assert.Equal(t, "SaveMessage", row.ActivityName)
			stored := ptr.From(row.OutputJSON)
			for _, s := range c.mustNotHave {
				// Not NotContains: on failure it would print the whole row.
				assert.False(t, strings.Contains(stored, s), "the save row stores the message's content (%q, %d bytes)", s, len(stored))
			}
			assert.Less(t, len(stored), 512, "the save row is bookkeeping, not the message")

			var got map[string]interface{}
			require.NoError(t, json.Unmarshal([]byte(stored), &got), "a JSON object, as the saved_message_id generated column requires")
			// saved_message_id is output_json->>'message_id' on a "%-save" row.
			assert.Equal(t, "msg-"+c.step, got["message_id"])
			assert.Equal(t, "thread-1", got["thread"])
			assert.Equal(t, map[string]interface{}{"role": c.role}, got["message"])
			assert.Equal(t, float64(4242), got["thread_token_count"])
			assert.Equal(t, float64(7), got["message_count"])
			assert.Equal(t, true, got["content_in_message"], "readers can tell the content was left out on purpose")
			counts := map[string]float64{"tool_call_count": c.toolCalls, "tool_result_count": c.toolResults, "tool_error_count": c.toolErrors}
			for key, want := range counts {
				if want == 0 {
					assert.NotContains(t, got, key)
					continue
				}
				assert.Equal(t, want, got[key], key)
			}
			// No exit_code or is_error: the row claims what it claimed before.
			assert.NotContains(t, got, "exit_code")
			assert.NotContains(t, got, "is_error")
			assert.Nil(t, row.ExitCode)
			assert.Equal(t, ptr.Of(true), row.Success)
		})
	}

	// The producing activities' own rows and what the workflow received are
	// whole: only the save row changed.
	assert.Contains(t, ptr.From(f.row(t, "call_llm").OutputJSON), "The answer, at some length.")
	assert.Contains(t, ptr.From(f.row(t, "execute_tools").OutputJSON), "a line of a large tool result")
	assert.Equal(t, longAssistantText, f.results["call_llm"]["response_text"])
	results, _ := f.results["execute_tools"]["tool_results"].([]interface{})
	require.Len(t, results, 2)
	assert.Equal(t, largeToolResult, results[1].(map[string]interface{})["content"])
}

// A save_message node runs the SaveMessage activity itself; its row is that
// activity's result, which get_run reads ({message,text}), and stays whole.
func TestSaveStepRow_SaveMessageNodeRowIsUnchanged(t *testing.T) {
	t.Parallel()
	full := &reliantv1.SaveMessageOutput{
		MessageId:        "msg-report",
		Thread:           "thread-1",
		Message:          &reliantv1.MessageOutput{Role: "assistant", Text: longAssistantText},
		ToolResults:      []*reliantv1.ToolResultMsg{{ToolCallId: "tc1", Name: "shell", Content: largeToolResult}},
		ThreadTokenCount: 4242,
		MessageCount:     7,
	}
	repo := &wrapperTestRepo{}
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.SetDataConverter(rtemporal.NewFlexibleDataConverter())
	registry := NewActivityRegistry(ActivityRegistryDeps{Store: repo, Workflows: repo})
	registry.SetMessageWriter(&echoingMessageWriter{})
	registerWrapped(env, registry, "SaveMessage", func(context.Context, types.ActivityInput) (*reliantv1.SaveMessageOutput, error) {
		return full, nil
	})
	_, err := env.ExecuteActivity("SaveMessage", types.ActivityInput{
		Runtime: types.RuntimeContext{ChatID: "chat-1", Thread: "thread-1", WorkflowID: "wf-1", StepID: "report"},
		Node:    &reliantv1.Node{Id: "report", Type: model.NodeTypeSaveMessage},
	})
	require.NoError(t, err)

	want, err := json.Marshal(full)
	require.NoError(t, err)
	rows := repo.stepRows()
	require.Len(t, rows, 1)
	assert.Equal(t, "report", rows[0].StepID)
	assert.Equal(t, string(want), ptr.From(rows[0].OutputJSON))
}

// The readers of these rows answer as they did when the save row held the
// whole output: the chat timeline (both views of GetWorkflowExecutions), get_run
// and the handled-failure read. Only the raw record (ListStepExecutions, which
// the builder's Run tab reads and filters SaveMessage out of) is shorter.
//
// One database holds the run twice, as its chat "chat-BEFORE" (save rows as
// they were stored) and "chat-AFTER" (as they are stored now); each answer is
// compared with the variant's name taken out of its ids.
func TestSaveStepRow_ReadersAnswerAsBefore(t *testing.T) {
	t.Parallel()
	f := runTurn(t)
	ctx := context.Background()
	env := storetest.New(t)

	seed := func(variant string, rows []*db.StepExecution) {
		at := rows[0].CreatedAt
		require.NoError(t, store.CreateChat(ctx, env.ORM, &store.Chat{
			ID: "chat-" + variant, Title: variant, ProjectID: storetest.SeedProjectID, UserID: storetest.SeedUserID,
			CreatedAt: at, UpdatedAt: at, LastActive: at,
		}))
		require.NoError(t, store.InsertWorkflowIfAbsent(ctx, env.ORM, &core.Workflow{
			ID: "wf-" + variant, ChatID: "chat-" + variant, WorkflowName: "builtin://agent", Thread: "thread-1", Status: core.Active(), CreatedAt: at,
		}))
		for _, row := range rows {
			copied := *row
			copied.ID = variant + ":" + row.ID
			// An activity's own row names its Temporal execution (the test
			// environment's default-test-workflow-id); in a run that is the
			// run's workflow id, the one its save row names.
			copied.WorkflowID = "wf-" + variant
			require.NoError(t, store.InsertStepExecution(ctx, env.ORM, &copied), row.StepID)
		}
	}
	seed("BEFORE", f.rowsAsBefore(t))
	seed("AFTER", f.repo.stepRows())

	// render is an answer as JSON with the variant's name taken out.
	render := func(variant string, answer any) string {
		encoded, err := json.Marshal(answer)
		require.NoError(t, err)
		return strings.ReplaceAll(string(encoded), variant, "RUN")
	}
	same := func(what string, read func(variant string) (any, error)) {
		t.Helper()
		was, err := read("BEFORE")
		require.NoError(t, err, what)
		is, err := read("AFTER")
		require.NoError(t, err, what)
		assert.Equal(t, render("BEFORE", was), render("AFTER", is), "%s answers differently", what)
	}

	same("chat timeline, basic view", func(variant string) (any, error) {
		steps, err := store.ListBasicChatStepExecutions(ctx, env.ORM, "chat-"+variant)
		if err == nil && variant == "AFTER" {
			// The user-facing step renders as the message its save wrote
			// (the save row is written before the step's own row).
			require.Len(t, steps, 2)
			assert.Equal(t, []string{"check-save", "check"}, []string{steps[0].StepID, steps[1].StepID})
			assert.Equal(t, ptr.Of("msg-check-save"), steps[0].SavedMessageID)
		}
		return steps, err
	})
	same("chat timeline, full view", func(variant string) (any, error) {
		steps, err := store.ListChatStepExecutions(ctx, env.ORM, "chat-"+variant, model.InternalActivities)
		if err == nil && variant == "AFTER" {
			saved := map[string]string{}
			for _, step := range steps {
				if step.SavedMessageID != nil {
					saved[step.StepID] = *step.SavedMessageID
				}
			}
			assert.Equal(t, map[string]string{
				"call_llm-save": "msg-call_llm-save", "execute_tools-save": "msg-execute_tools-save", "check-save": "msg-check-save",
			}, saved, "saved_message_id is derived from the reduced row")
		}
		return steps, err
	})
	same("get_run nodes", func(variant string) (any, error) {
		rows, err := store.ListRunNodeExecutions(ctx, env.ORM, "wf-"+variant, rundiagnostics.RecordLimit+1)
		return rundiagnostics.Nodes(rows), err
	})
	same("handled node failure", func(variant string) (any, error) {
		return store.FirstHandledNodeFailure(ctx, env.ORM, "wf-"+variant, "", time.Time{})
	})

	// The raw record differs only in the save rows' output_json.
	records := func(variant string) []*core.StepExecution {
		rows, err := store.ListStepExecutionRecordsForChat(ctx, env.ORM, "chat-"+variant, "", 100)
		require.NoError(t, err)
		return rows
	}
	was, is := records("BEFORE"), records("AFTER")
	require.Len(t, is, len(was))
	for i := range was {
		w, g := *was[i], *is[i]
		if strings.HasSuffix(w.StepID, "-save") {
			assert.Greater(t, len(ptr.From(w.OutputJSON)), len(ptr.From(g.OutputJSON)))
			assert.Contains(t, ptr.From(g.OutputJSON), `"content_in_message":true`)
			w.OutputJSON, g.OutputJSON = nil, nil
		}
		assert.Equal(t, render("BEFORE", w), render("AFTER", g), "record %s", w.StepID)
	}
}
