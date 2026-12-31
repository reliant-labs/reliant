// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
	"gopkg.in/yaml.v3"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

const briefWorkflow = "builtin://daily-brief"

// briefNode is one top-level node of the daily brief, as its file has it.
func briefNode(t *testing.T, id string) map[string]any {
	t.Helper()
	src, err := builtin.BuiltinWorkflowsFS.ReadFile("daily-brief.yaml")
	require.NoError(t, err)
	var doc struct {
		Nodes []map[string]any `yaml:"nodes"`
	}
	require.NoError(t, yaml.Unmarshal(src, &doc))
	for _, n := range doc.Nodes {
		if n["id"] == id {
			return n
		}
	}
	t.Fatalf("the daily brief has no node %q", id)
	return nil
}

func briefEval(t *testing.T, template, chatID string, nodes, iter map[string]any) any {
	t.Helper()
	ctx := &wfcel.EdgeEvalContext{
		Nodes: nodes, Inputs: map[string]any{"app_url": "https://app.test", "sections": []any{"work", "email"}},
		Workflow: &model.WorkflowContext{ID: chatID, Name: briefWorkflow, ChatID: chatID},
	}
	if iter != nil {
		ctx.Iter = &model.IterContext{Item: iter["item"]}
	}
	v, err := wfcel.EvaluateTemplate(template, ctx)
	require.NoError(t, err, template)
	return v
}

// The brief reads its own earlier runs with the tool, not from a mock: each of
// them succeeded, so its automation archived it, and a listing that leaves
// archived runs out shows a brief that runs every day as one that never ran.
// Then a brief whose memory fails reads a week of mail again, the last card
// stays in the Inbox beside the new one, and it is reported as a question that
// waits on the person.
func TestDailyBrief_FindsItsArchivedEarlierRuns(t *testing.T) {
	testkit.Slow(t, "runs list_runs, list_inbox and the question activity against pgtest's Postgres")
	t.Parallel()
	ctx := context.Background()
	f := newStreakFixture(t, false)
	repo := f.h.Repo()

	// A brief's run as production leaves it: launched by its schedule, a card
	// posted, then the run's own success archives the chat.
	asks := newQuestionAsyncActivity(f.h)
	post := func(chatID, key, question string) string {
		t.Helper()
		var out QuestionAsyncOutput
		require.NoError(t, f.h.ExecuteActivity(asks.Execute, QuestionAsyncInput{
			ChatID: chatID, WorkflowID: chatID, TemporalWorkflowID: chatID, ThreadID: chatID, StepID: "ask-" + key, Key: key,
			Metadata: `{"type":"ask_user","questions":[{"question":"` + question + `","options":[{"label":"Yes"},{"label":"No"}]}]}`,
		}, &out))
		require.Equal(t, AsyncQuestionStatusPending, out.Status)
		return out.QuestionID
	}
	run := func(workflow string) string {
		t.Helper()
		id := f.launch(core.TriggerEventKindSchedule, db.Active())
		_, err := f.h.DB().ExecContext(ctx, `UPDATE workflows SET workflow_name = $1 WHERE id = $2`, workflow, id)
		require.NoError(t, err)
		return id
	}
	succeed := func(id string) {
		t.Helper()
		require.Equal(t, db.ChatStateArchived, f.archiveState(id, "completed", "", true), "precondition: its automation archives a run that succeeded")
		_, err := f.h.DB().ExecContext(ctx, `UPDATE workflows SET state = 3, stop_reason = 1, completed_at = now() WHERE id = $1`, id)
		require.NoError(t, err)
	}
	// Named as the brief's `ask` step names it.
	key := func(id string) string {
		return briefEval(t, briefNode(t, "ask")["args"].(map[string]any)["key"].(string), id, nil, nil).(string)
	}
	yesterday := run(briefWorkflow)
	card := post(yesterday, key(yesterday), "Start any of these?")
	succeed(yesterday)
	another := run("builtin://agent")
	asked := post(another, "deploy:42", "Deploy it?")
	succeed(another)
	today := run(briefWorkflow)

	// The two steps that read them, with the parameters the file gives them.
	executor := toolexec.NewRemoteExecutor(newDaemonRunningRouter())
	executor.SetServerExecutor(toolexec.NewLocalToolExecutor(tools.NewToolsFactory(&tools.ToolsOptions{Repo: repo.ORM()})))
	invoke := NewInvokeToolActivityWithDeps(ExecuteToolsDeps{
		Store: catalogpintest.Repo(t, repo), Rows: workspaceRowsOf(repo), ToolCalls: toolCallsOf(repo),
		ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(repo.ORM()),
	})
	read := func(id string) map[string]any {
		t.Helper()
		n := briefNode(t, id)
		params := map[string]*structpb.Value{}
		for name, v := range n["params"].(map[string]any) {
			if s, ok := v.(string); ok {
				v = briefEval(t, s, today, nil, nil)
			}
			value, err := structpb.NewValue(v)
			require.NoError(t, err)
			params[name] = value
		}
		var out reliantv1.InvokeToolOutput
		require.NoError(t, f.h.ExecuteActivity(invoke.Execute, ActivityInput{
			Runtime: RuntimeContext{ChatID: today, Thread: today, WorkflowID: today, StepID: id},
			Node: &reliantv1.Node{Id: id, Type: "invoke_tool", Args: &reliantv1.Node_InvokeTool{InvokeTool: &reliantv1.InvokeToolArgs{
				Tool:   &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: n["tool"].(string)}},
				Params: params,
			}}},
		}, &out))
		require.False(t, out.IsError, out.Content)
		raw, err := protojson.Marshal(out.GetData())
		require.NoError(t, err)
		var data map[string]any
		require.NoError(t, json.Unmarshal(raw, &data))
		return map[string]any{"tool": n["tool"], "is_error": false, "data": data}
	}
	nodes := map[string]any{
		"route":          map[string]any{"at": time.Now().UTC().Add(time.Minute).Format(time.RFC3339), "label": "Wed 16 Dec"},
		"earlier":        read("earlier"),
		"inbox":          read("inbox"),
		"memory":         map[string]any{"status": "unavailable"},
		"memory_prepare": map[string]any{"is_error": true},
		"card":           map[string]any{"questions": []any{map[string]any{"question": "A new one"}}},
	}
	output := func(id, name string) string { return briefNode(t, id)["outputs"].(map[string]any)[name].(string) }

	assert.Equal(t, true, briefEval(t, output("since_kind", "later"), today, nodes, nil),
		"memory failed and a brief ran yesterday: one day of mail, never the week again")

	var waiting []string
	for _, raw := range briefEval(t, output("from_inbox", "items"), today, nodes, nil).([]any) {
		waiting = append(waiting, raw.(map[string]any)["title"].(string))
	}
	assert.Equal(t, []string{"Deploy it?"}, waiting, "yesterday's card is not a question that waits; another automation's is")

	old := briefNode(t, "old_cards")
	items := briefEval(t, old["items"].(string), today, nodes, nil)
	require.Equal(t, []any{yesterday}, items, "the card to withdraw is yesterday's, and only a brief's")
	withdraw := old["inline"].(map[string]any)["nodes"].([]any)[0].(map[string]any)["args"].(map[string]any)
	for _, item := range items.([]any) {
		var out QuestionAsyncOutput
		require.NoError(t, f.h.ExecuteActivity(asks.Execute, QuestionAsyncInput{
			ChatID: today, WorkflowID: today, TemporalWorkflowID: today, ThreadID: today, StepID: "withdraw",
			Mode: withdraw["mode"].(string), Key: briefEval(t, withdraw["key"].(string), today, nodes, map[string]any{"item": item}).(string),
			WithdrawReason: withdraw["withdraw_reason"].(string),
		}, &out))
	}
	status := func(id string) int {
		q, err := store.NewQuestionExtStore(repo.ORM()).GetQuestion(ctx, id)
		require.NoError(t, err)
		return int(q.Status)
	}
	assert.NotEqual(t, db.QuestionStatusPending, status(card), "yesterday's card is withdrawn")
	assert.Equal(t, db.QuestionStatusPending, status(asked), "a question the brief did not post stays")
}
