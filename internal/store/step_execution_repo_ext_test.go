// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// Run diagnostics is scoped to the workflow tree, not every root of a chat,
// and never projects resolved inputs or arbitrary output fields.
func TestListRunNodeExecutions(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	seedSteps(t, env)
	rows, err := store.ListRunNodeExecutions(context.Background(), env.ORM, "wf-s1", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 {
		t.Fatalf("got %d rows, want 4 graph attempts", len(rows))
	}
	for _, row := range rows {
		if row.WorkflowID == "wf-other" || row.InputJSON != nil || strings.Contains(fromPtr(row.OutputJSON), "tokens") || strings.Contains(fromPtr(row.OutputJSON), "answer") {
			t.Fatalf("unwanted data: %+v", row)
		}
	}
	if _, err := env.SQL.ExecContext(context.Background(), `UPDATE step_executions SET run_id='run-s' WHERE workflow_id='wf-s2'`); err != nil {
		t.Fatal(err)
	}
	rows, err = store.ListRunNodeExecutions(context.Background(), env.ORM, "wf-s2", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].WorkflowID != "wf-s2" || fromPtr(rows[0].RunID) != "run-s" {
		t.Fatalf("subtree and limit: %+v", rows)
	}
}

// get_run answers without the attempts when their read passes its deadline, and
// tells that by the error: the driver's must be context.DeadlineExceeded. The
// lock keeps the read from ever finishing, on a connection that has yet to
// prepare the statement and on one that has it prepared.
func TestListRunNodeExecutionsReportsItsDeadline(t *testing.T) {
	t.Parallel()
	for name, prepared := range map[string]bool{"first read": false, "prepared": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := storetest.New(t)
			reader := env.Probe(t).ORM // its own pool: the lock takes none of its connections
			if prepared {
				if _, err := store.ListRunNodeExecutions(context.Background(), reader, "wf-s1", 20); err != nil {
					t.Fatal(err)
				}
			}
			env.HoldLocks(t, `LOCK TABLE step_executions IN ACCESS EXCLUSIVE MODE`)
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			if _, err := store.ListRunNodeExecutions(ctx, reader, "wf-s1", 20); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("got %v, want context.DeadlineExceeded", err)
			}
		})
	}
}

func TestRunDiagnosticsBoundsBeforeJSONAndPreservesSkip(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	seedSteps(t, env)
	ctx := context.Background()
	// A huge JSON string and huge malformed JSON must both be omitted before
	// any JSON cast, never transferred whole to the API process.
	for i, raw := range []string{`{"stdout":"` + strings.Repeat("secret", 400000) + `"}`, strings.Repeat("bad json", 300000), `{"skipped":true}`} {
		_, err := env.SQL.ExecContext(ctx, `INSERT INTO step_executions(id,workflow_id,step_id,activity_name,output_json,created_at) VALUES($1,'wf-s1',$1,'CustomAction',$2,now())`, fmt.Sprintf("bounded-%d", i), raw)
		if err != nil {
			t.Fatal(err)
		}
	}
	rows, err := store.ListRunNodeExecutions(ctx, env.ORM, "wf-s1", 20)
	if err != nil {
		t.Fatal(err)
	}
	foundSkip := false
	for _, row := range rows {
		if len(fromPtr(row.OutputJSON)) > 16384 {
			t.Fatalf("unbounded fetch: %d", len(fromPtr(row.OutputJSON)))
		}
		if row.ID == "bounded-2" {
			foundSkip = strings.Contains(fromPtr(row.OutputJSON), `"skipped" : true`)
		}
		if row.ID == "bounded-0" || row.ID == "bounded-1" {
			if fromPtr(row.OutputJSON) != `{"_diagnostic_omitted":true}` {
				t.Fatalf("unsafe output: %s", fromPtr(row.OutputJSON))
			}
		}
	}
	if !foundSkip {
		t.Fatal("explicit skipped flag lost in SQL projection")
	}
	// Parent pointers alone must not grant access to another chat's records.
	_, err = env.SQL.ExecContext(ctx, `UPDATE workflows SET parent_id='wf-s1' WHERE id='wf-other'`)
	if err != nil {
		t.Fatal(err)
	}
	rows, err = store.ListRunNodeExecutions(ctx, env.ORM, "wf-s1", 201)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.WorkflowID == "wf-other" {
			t.Fatal("cross-chat child leaked")
		}
	}
	// Budget is cumulative as well as per-row. Empty errors stay empty,
	// otherwise an omitted successful attempt could read as a failure.
	for i := 0; i < 20; i++ {
		_, err = env.SQL.ExecContext(ctx, `INSERT INTO step_executions(id,workflow_id,step_id,activity_name,output_json,created_at) VALUES($1,'wf-s1',$1,'ExecuteRunStep',$2,now())`, fmt.Sprintf("budget-%d", i), `{"stdout":"`+strings.Repeat("x", 14000)+`"}`)
		if err != nil {
			t.Fatal(err)
		}
	}
	rows, err = store.ListRunNodeExecutions(ctx, env.ORM, "wf-s1", 201)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	omitted := 0
	for _, row := range rows {
		total += len(fromPtr(row.OutputJSON)) + len(fromPtr(row.ErrorMessage))
		if strings.Contains(fromPtr(row.OutputJSON), "_diagnostic_omitted") {
			omitted++
		}
	}
	if total > 140000 || omitted == 0 {
		t.Fatalf("fetch budget not enforced: bytes=%d omitted=%d", total, omitted)
	}
}

type stepSeed struct {
	id, workflow, step, activity, nodePath string
	output                                 string
	loopNode                               string
	loopIteration                          int64
}

// seedSteps writes the steps of two workflows of one chat, plus a third
// workflow in another chat that no chat read may return. Step i (0-based, in
// the order below) is created i seconds after l2Base, takes i*10 ms, exits
// with code i when i is even (NULL otherwise), succeeds when i%3 == 0 (NULL
// for i == 4), has input {"i":i} (NULL for i == 1), and attempt 1.
func seedSteps(t *testing.T, env *storetest.Env) {
	t.Helper()
	ctx := context.Background()
	seedChat(t, env, "chat-steps")
	seedChat(t, env, "chat-other")
	for _, w := range []*core.Workflow{
		newWorkflow("wf-s1", "chat-steps", nil, core.Active(), l2Base),
		newWorkflow("wf-s2", "chat-steps", ptr("wf-s1"), core.Active(), l2Base),
		newWorkflow("wf-other", "chat-other", nil, core.Active(), l2Base),
	} {
		if err := store.InsertWorkflowIfAbsent(ctx, env.ORM, w); err != nil {
			t.Fatal(err)
		}
	}
	seeds := []stepSeed{
		{id: "s1", workflow: "wf-s1", step: "agent", activity: "RunAgent", nodePath: "agent", output: `{"answer":1}`},
		{id: "s2", workflow: "wf-s1", step: "agent-save", activity: "SaveMessage", output: `{"message_id":"msg-1"}`},
		{id: "s3", workflow: "wf-s1", step: "call_llm", activity: "CallLLM", nodePath: "agent.agent_loop.call_llm", output: `{"tokens":3}`},
		{id: "s4", workflow: "wf-s2", step: "loop_body", activity: "Shell", nodePath: "loop.body", output: `{"exit":0}`, loopNode: "loop", loopIteration: 1},
		{id: "s5", workflow: "wf-s2", step: "loop_body-save", activity: "SaveMessage", output: `{"message_id":"msg-2"}`, loopNode: "loop", loopIteration: 1},
		{id: "s6", workflow: "wf-s2", step: "loop_body-save", activity: "SaveMessage", output: `{"message_id":"msg-3"}`, loopNode: "loop", loopIteration: 2},
		{id: "s7", workflow: "wf-s1", step: "agent", activity: "RunAgent", nodePath: "agent", output: `not json`},
		{id: "s8", workflow: "wf-other", step: "agent", activity: "RunAgent", nodePath: "agent", output: `{}`},
	}
	for i, s := range seeds {
		exec := &core.StepExecution{
			ID: s.id, WorkflowID: s.workflow, StepID: s.step, ActivityName: s.activity,
			OutputJSON: nstr(s.output),
			DurationMs: nint(10 * int64(i)),
			CreatedAt:  l2Base.Add(time.Duration(i) * time.Second),
			Attempt:    ptr(int32(1)),
		}
		if i%2 == 0 {
			exec.ExitCode = nint(int64(i))
		}
		if i != 4 {
			exec.Success = nbool(i%3 == 0)
		}
		if i != 1 {
			exec.InputJSON = nstr(fmt.Sprintf(`{"i":%d}`, i))
		}
		if s.nodePath != "" {
			exec.NodePath = nstr(s.nodePath)
		}
		if s.loopNode != "" {
			exec.LoopNodeID = nstr(s.loopNode)
			exec.LoopIteration = nint(s.loopIteration)
		}
		if i == 3 {
			exec.ErrorMessage = nstr("boom")
		}
		if err := store.InsertStepExecution(ctx, env.ORM, exec); err != nil {
			t.Fatalf("seed step %s: %v", s.id, err)
		}
	}
}

func stepIDs[T any](rows []T, id func(T) string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = id(r)
	}
	return out
}

// nstr is nil for "", the way an unset nullable text column reads back.
func nstr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
func nint(i int64) *int64 { return &i }
func nbool(b bool) *bool  { return &b }
func fromPtr[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func TestLoadStepExecution(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedSteps(t, env)
	at := func(i int) time.Time { return l2Base.Add(time.Duration(i) * time.Second) }

	want := map[string]*core.StepExecution{
		// A plain step: every nullable column set.
		"s1": {ID: "s1", WorkflowID: "wf-s1", StepID: "agent", ActivityName: "RunAgent", OutputJSON: nstr(`{"answer":1}`),
			ExitCode: nint(0), Success: nbool(true), DurationMs: nint(0), CreatedAt: at(0),
			InputJSON: nstr(`{"i":0}`), Attempt: ptr(int32(1)), NodePath: nstr("agent")},
		// A save step: saved_message_id comes from the output, not from the writer; no exit code,
		// failed, no input and no node path.
		"s2": {ID: "s2", WorkflowID: "wf-s1", StepID: "agent-save", ActivityName: "SaveMessage", OutputJSON: nstr(`{"message_id":"msg-1"}`),
			Success: nbool(false), DurationMs: nint(10), CreatedAt: at(1), SavedMessageID: nstr("msg-1"),
			Attempt: ptr(int32(1))},
		// A failed loop step: error message, loop scope, and no exit code.
		"s4": {ID: "s4", WorkflowID: "wf-s2", StepID: "loop_body", ActivityName: "Shell", OutputJSON: nstr(`{"exit":0}`),
			Success: nbool(true), DurationMs: nint(30), CreatedAt: at(3), LoopNodeID: nstr("loop"), LoopIteration: nint(1),
			InputJSON: nstr(`{"i":3}`), ErrorMessage: nstr("boom"), Attempt: ptr(int32(1)), NodePath: nstr("loop.body")},
		// Success unknown (NULL), and a loop save.
		"s5": {ID: "s5", WorkflowID: "wf-s2", StepID: "loop_body-save", ActivityName: "SaveMessage", OutputJSON: nstr(`{"message_id":"msg-2"}`),
			ExitCode: nint(4), DurationMs: nint(40), CreatedAt: at(4), LoopNodeID: nstr("loop"), LoopIteration: nint(1),
			SavedMessageID: nstr("msg-2"), InputJSON: nstr(`{"i":4}`), Attempt: ptr(int32(1))},
		// Output that is not JSON is stored as given, and saves nothing.
		"s7": {ID: "s7", WorkflowID: "wf-s1", StepID: "agent", ActivityName: "RunAgent", OutputJSON: nstr("not json"),
			ExitCode: nint(6), Success: nbool(true), DurationMs: nint(60), CreatedAt: at(6),
			InputJSON: nstr(`{"i":6}`), Attempt: ptr(int32(1)), NodePath: nstr("agent")},
	}
	for id, w := range want {
		got, err := store.LoadStepExecution(ctx, env.ORM, id)
		if err != nil {
			t.Fatalf("LoadStepExecution(%s): %v", id, err)
		}
		requireSame(t, "step "+id, got, w)
	}
	if _, err := store.LoadStepExecution(ctx, env.ORM, "missing"); err == nil || err.Error() != "step execution not found: missing" {
		t.Fatalf("LoadStepExecution(missing) = %v, want \"step execution not found: missing\"", err)
	}

	// saved_message_id is generated: whatever the writer sets is ignored.
	forged := &core.StepExecution{ID: "forged", WorkflowID: "wf-s1", StepID: "x-save", ActivityName: "SaveMessage",
		OutputJSON: nstr(`{"message_id":"real"}`), SavedMessageID: nstr("forged"), CreatedAt: at(20)}
	if err := store.InsertStepExecution(ctx, env.ORM, forged); err != nil {
		t.Fatal(err)
	}
	if got, _ := store.LoadStepExecution(ctx, env.ORM, "forged"); fromPtr(got.SavedMessageID) != "real" {
		t.Fatalf("saved_message_id = %+v, want the one derived from the output", got.SavedMessageID)
	}
	// A "-save" step whose output has no message id, or is not an object, saves nothing.
	for id, out := range map[string]string{"nomsg": `{"other":1}`, "arr": `[1]`, "text": `plain`} {
		if err := store.InsertStepExecution(ctx, env.ORM, &core.StepExecution{ID: id, WorkflowID: "wf-s1", StepID: "y-save", ActivityName: "SaveMessage",
			OutputJSON: nstr(out), CreatedAt: at(21)}); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
		if got, _ := store.LoadStepExecution(ctx, env.ORM, id); got.SavedMessageID != nil {
			t.Fatalf("%s saved %+v, want no message", id, got.SavedMessageID)
		}
	}
}

func TestStepExecutionLists(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedSteps(t, env)
	full := func(s *core.StepExecution) string { return s.ID }

	for _, c := range []struct {
		name string
		wf   string
		want string
	}{
		{"every step of a workflow, oldest first", "wf-s1", "[s1 s2 s3 s7]"},
		{"a second workflow", "wf-s2", "[s4 s5 s6]"},
		{"a workflow with no steps", "wf-none", "[]"},
	} {
		got, err := store.ListWorkflowStepExecutions(ctx, env.ORM, c.wf)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if g := fmt.Sprint(stepIDs(got, full)); g != c.want {
			t.Fatalf("%s: listed %s, want %s", c.name, g, c.want)
		}
	}
	// The list carries the whole row, not just the key.
	byStep, _ := store.ListWorkflowStepExecutions(ctx, env.ORM, "wf-s1")
	if fromPtr(byStep[3].OutputJSON) != "not json" || fromPtr(byStep[3].InputJSON) != `{"i":6}` || fromPtr(byStep[0].NodePath) != "agent" {
		t.Fatalf("listed rows lost columns: %+v", byStep)
	}
}

func TestStepExecutionRecordsForChat(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedSteps(t, env)
	full := func(s *core.StepExecution) string { return s.ID }

	records := []struct {
		name     string
		chat     string
		nodePath string
		limit    int
		want     string
	}{
		{"whole chat, newest first", "chat-steps", "", 50, "[s7 s6 s5 s4 s3 s2 s1]"},
		{"limit cuts the oldest", "chat-steps", "", 2, "[s7 s6]"},
		{"limit of one", "chat-steps", "", 1, "[s7]"},
		{"limit zero", "chat-steps", "", 0, "[]"},
		{"limit equal to the rows", "chat-steps", "", 7, "[s7 s6 s5 s4 s3 s2 s1]"},
		// The node, what ran inside it, and (for rows written before node_path
		// existed) its step id and its "-save".
		{"a node and everything inside it", "chat-steps", "agent", 50, "[s7 s3 s2 s1]"},
		{"a node, limited", "chat-steps", "agent", 2, "[s7 s3]"},
		{"a loop node: only its inner paths", "chat-steps", "loop", 50, "[s4]"},
		{"an inner node", "chat-steps", "loop.body", 50, "[s4]"},
		{"a nested node", "chat-steps", "agent.agent_loop", 50, "[s3]"},
		{"a node nothing ran in", "chat-steps", "nowhere", 50, "[]"},
		{"a prefix of a node is not the node", "chat-steps", "agen", 50, "[]"},
		{"another chat", "chat-other", "", 50, "[s8]"},
		{"a chat with no steps", "chat-none", "", 50, "[]"},
	}
	for _, r := range records {
		got, err := store.ListStepExecutionRecordsForChat(ctx, env.ORM, r.chat, r.nodePath, r.limit)
		if err != nil {
			t.Fatalf("%s: %v", r.name, err)
		}
		if g := fmt.Sprint(stepIDs(got, full)); g != r.want {
			t.Fatalf("%s: records(%q, %q, %d) = %s, want %s", r.name, r.chat, r.nodePath, r.limit, g, r.want)
		}
	}
	// A record carries the output that the chat views withhold for internal activities.
	got, _ := store.ListStepExecutionRecordsForChat(ctx, env.ORM, "chat-steps", "agent.agent_loop.call_llm", 1)
	if len(got) != 1 || got[0].ID != "s3" || fromPtr(got[0].OutputJSON) != `{"tokens":3}` || fromPtr(got[0].InputJSON) != `{"i":2}` {
		t.Fatalf("record of the LLM call = %+v, want its output and input", got)
	}

	// node ids are full of underscores, which LIKE would read as wildcards; and
	// rows created at the same instant order by id, newest first.
	seedChat(t, env, "chat-wild")
	if err := store.InsertWorkflowIfAbsent(ctx, env.ORM, newWorkflow("wf-wild", "chat-wild", nil, core.Active(), l2Base)); err != nil {
		t.Fatal(err)
	}
	for _, w := range []struct{ id, path string }{{"w1", "a_b"}, {"w2", "a_b.c"}, {"w3", "aXb"}, {"w4", "aXb.c"}} {
		if err := store.InsertStepExecution(ctx, env.ORM, &core.StepExecution{ID: w.id, WorkflowID: "wf-wild", StepID: w.id, ActivityName: "Shell",
			NodePath: nstr(w.path), CreatedAt: l2Base}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.ListStepExecutionRecordsForChat(ctx, env.ORM, "chat-wild", "a_b", 50)
	if err != nil {
		t.Fatal(err)
	}
	if g := fmt.Sprint(stepIDs(got, full)); g != "[w2 w1]" {
		t.Fatalf("records of a_b = %s, want [w2 w1] (aXb must not match, ties newest id first)", g)
	}
}

func TestChatStepExecutionViews(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedSteps(t, env)
	at := func(i int) time.Time { return l2Base.Add(time.Duration(i) * time.Second) }
	chatStep := func(id, wf, step, activity string, i int, exit *int64, success *bool, loop string, iter int64, saved, output string) *core.ChatStepExecution {
		c := &core.ChatStepExecution{ID: id, WorkflowID: wf, StepID: step, ActivityName: activity, ExitCode: exit, Success: success,
			DurationMs: nint(10 * int64(i)), CreatedAt: at(i), SavedMessageID: nstr(saved), OutputJSON: output}
		if loop != "" {
			c.LoopNodeID, c.LoopIteration = nstr(loop), nint(iter)
		}
		return c
	}
	var none *int64
	var unknown *bool

	// The FULL view: every step of both workflows of the chat, by workflow and
	// time, with the output only for user-facing activities. Empty means withheld.
	wantFull := []*core.ChatStepExecution{
		chatStep("s1", "wf-s1", "agent", "RunAgent", 0, nint(0), nbool(true), "", 0, "", `{"answer":1}`),
		chatStep("s2", "wf-s1", "agent-save", "SaveMessage", 1, none, nbool(false), "", 0, "msg-1", ""),
		chatStep("s3", "wf-s1", "call_llm", "CallLLM", 2, nint(2), nbool(false), "", 0, "", ""),
		chatStep("s7", "wf-s1", "agent", "RunAgent", 6, nint(6), nbool(true), "", 0, "", "not json"),
		chatStep("s4", "wf-s2", "loop_body", "Shell", 3, none, nbool(true), "loop", 1, "", `{"exit":0}`),
		chatStep("s5", "wf-s2", "loop_body-save", "SaveMessage", 4, nint(4), unknown, "loop", 1, "msg-2", ""),
		chatStep("s6", "wf-s2", "loop_body-save", "SaveMessage", 5, none, nbool(false), "loop", 2, "msg-3", ""),
	}
	gotFull, err := store.ListChatStepExecutions(ctx, env.ORM, "chat-steps", model.InternalActivities)
	if err != nil {
		t.Fatal(err)
	}
	requireSame(t, "full view", gotFull, wantFull)

	// With no internal activities named, every output is shipped; a nil list is the same.
	for _, internal := range [][]string{nil, {}} {
		all, err := store.ListChatStepExecutions(ctx, env.ORM, "chat-steps", internal)
		if err != nil {
			t.Fatal(err)
		}
		var outputs []string
		for _, s := range all {
			outputs = append(outputs, s.OutputJSON)
		}
		if want := `[{"answer":1} {"message_id":"msg-1"} {"tokens":3} not json {"exit":0} {"message_id":"msg-2"} {"message_id":"msg-3"}]`; fmt.Sprint(outputs) != want {
			t.Fatalf("outputs with internal=%#v: %v, want %s", internal, outputs, want)
		}
	}
	// A narrower list withholds only what it names.
	some, _ := store.ListChatStepExecutions(ctx, env.ORM, "chat-steps", []string{"RunAgent"})
	if some[0].OutputJSON != "" || some[3].OutputJSON != "" || some[4].OutputJSON != `{"exit":0}` || some[2].OutputJSON != `{"tokens":3}` {
		t.Fatalf("withholding RunAgent only: %q %q %q %q", some[0].OutputJSON, some[2].OutputJSON, some[3].OutputJSON, some[4].OutputJSON)
	}

	// The BASIC view: the user-facing steps, each followed by the save of its
	// own loop scope. s2 is listed once per "agent" attempt (s1 and s7), and
	// s6, iteration 2's save, belongs to no visible step. Saves carry no output.
	wantBasic := []*core.ChatStepExecution{
		wantFull[0],
		chatStep("s2", "wf-s1", "agent-save", "SaveMessage", 1, none, nbool(false), "", 0, "msg-1", ""),
		chatStep("s2", "wf-s1", "agent-save", "SaveMessage", 1, none, nbool(false), "", 0, "msg-1", ""),
		wantFull[3],
		wantFull[4],
		chatStep("s5", "wf-s2", "loop_body-save", "SaveMessage", 4, nint(4), unknown, "loop", 1, "msg-2", ""),
	}
	gotBasic, err := store.ListBasicChatStepExecutions(ctx, env.ORM, "chat-steps")
	if err != nil {
		t.Fatal(err)
	}
	requireSame(t, "basic view", gotBasic, wantBasic)

	// A chat with no steps, and the other chat's one step.
	for _, chat := range []string{"chat-none", "chat-other"} {
		full, err := store.ListChatStepExecutions(ctx, env.ORM, chat, model.InternalActivities)
		if err != nil {
			t.Fatal(err)
		}
		basic, err := store.ListBasicChatStepExecutions(ctx, env.ORM, chat)
		if err != nil {
			t.Fatal(err)
		}
		wantN := 0
		if chat == "chat-other" {
			wantN = 1
		}
		if len(full) != wantN || len(basic) != wantN {
			t.Fatalf("%s: %d full, %d basic steps, want %d each", chat, len(full), len(basic), wantN)
		}
	}
}

// literalNotInList matches `activity_name NOT IN ( 'A', 'B', ... )`.
var literalNotInList = regexp.MustCompile(`(?s)activity_name\s+NOT\s+IN\s*\(([^)]*)\)`)

// TestUserFacingStepIndexPredicateMatchesInternalActivities: the BASIC step
// query repeats the internal-activity list as a literal, as does the partial
// index it relies on, because a partial index is only usable when the
// planner can prove its predicate from the query text. The two literals and
// workflowmodel.InternalActivities are one set in three places; if they
// drift the failure is a silent seq scan (or a missing indicator), not an
// error, so this pins them.
func TestUserFacingStepIndexPredicateMatchesInternalActivities(t *testing.T) {
	t.Parallel()
	want := append([]string(nil), model.InternalActivities...)
	sort.Strings(want)

	read := func(path string) string {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	split := func(list string) []string {
		var names []string
		for _, part := range strings.Split(list, ",") {
			part = strings.TrimSuffix(strings.TrimSpace(part), "::text")
			names = append(names, strings.Trim(part, "'"))
		}
		sort.Strings(names)
		return names
	}

	query := literalNotInList.FindAllStringSubmatch(read("step_execution_repo_ext.go"), -1)
	if len(query) < 2 {
		t.Fatalf("expected the BASIC query's two literal NOT IN lists in step_execution_repo_ext.go, found %d", len(query))
	}
	for _, m := range query {
		requireSame(t, "BASIC step query literal", split(m[1]), want)
	}

	// The index is in the baseline, which is pg_dump output: it renders the
	// predicate as <> ALL (ARRAY[...]).
	baselines, err := filepath.Glob("../../db/migrations/*_baseline.up.sql")
	if err != nil || len(baselines) != 1 {
		t.Fatalf("expected exactly one baseline in db/migrations: %v, %v", baselines, err)
	}
	m := regexp.MustCompile(`idx_step_executions_user_facing ON [^;]*?ARRAY\[([^\]]*)\]`).FindStringSubmatch(read(baselines[0]))
	if m == nil {
		t.Fatalf("idx_step_executions_user_facing missing from %s", baselines[0])
	}
	requireSame(t, "index predicate", split(m[1]), want)
}

// A save_message NODE is a run node (only "<node>-save" companions are not),
// and its text is projected; MarkDeclaredFailureNode marks the newest attempt
// of the top-level node once, never a row that already has an error, and
// reports false for a node with no attempt.
func TestRunDiagnosticsSaveMessageNodeAndDeclaredFailure(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	seedSteps(t, env)
	ctx := context.Background()
	for i, id := range []string{"stopped-1", "stopped-2"} {
		_, err := env.SQL.ExecContext(ctx, `INSERT INTO step_executions(id,workflow_id,step_id,activity_name,output_json,success,created_at)
VALUES($1,'wf-s1','stopped','SaveMessage',$2,1,now() + $3 * interval '1 second')`, id, `{"message":{"text":"why `+id+`"},"message_id":"m"}`, i)
		if err != nil {
			t.Fatal(err)
		}
	}
	marked, err := store.MarkDeclaredFailureNode(ctx, env.ORM, "wf-s1", "stopped")
	if err != nil || !marked {
		t.Fatalf("mark: %v %v", marked, err)
	}
	if again, err := store.MarkDeclaredFailureNode(ctx, env.ORM, "wf-s1", "stopped"); err != nil || again {
		t.Fatalf("re-mark must be a no-op: %v %v", again, err)
	}
	if none, err := store.MarkDeclaredFailureNode(ctx, env.ORM, "wf-s1", "verdict"); err != nil || none {
		t.Fatalf("no attempt: %v %v", none, err)
	}
	rows, err := store.ListRunNodeExecutions(ctx, env.ORM, "wf-s1", 20)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]*core.StepExecution{}
	for _, row := range rows {
		byID[row.ID] = row
		if strings.HasSuffix(row.StepID, "-save") {
			t.Fatalf("companion row listed: %+v", row)
		}
	}
	newest, older := byID["stopped-2"], byID["stopped-1"]
	if newest == nil || older == nil {
		t.Fatalf("save_message node rows missing: %v", rows)
	}
	if fromPtr(newest.Success) || fromPtr(newest.ErrorMessage) != store.DeclaredFailureError || !strings.Contains(fromPtr(newest.OutputJSON), "why stopped-2") {
		t.Fatalf("newest attempt: %+v", newest)
	}
	if !fromPtr(older.Success) || older.ErrorMessage != nil || strings.Contains(fromPtr(older.OutputJSON), "message_id") {
		t.Fatalf("older attempt must be untouched and keep only the projection: %+v", older)
	}
}

// A NUL in a step's output is written by encoding/json as the escape \u0000,
// which jsonb refuses (SQLSTATE 22P05). step_executions casts output_json to
// jsonb in its generated saved_message_id column, so in prod a SaveMessage
// step whose tool output held a NUL failed its INSERT and lost its history.
// The row is stored with U+FFFD in the NUL's place, the message id is still
// derived, and an escaped backslash followed by "u0000" (text, not a NUL)
// survives as written.
func TestInsertStepExecutionStoresEscapedNUL(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	out, err := json.Marshal(map[string]any{"message_id": "m-nul", "message": map[string]any{"text": "a\x00b"}})
	if err != nil {
		t.Fatal(err)
	}
	literal := `{"message_id":"m-lit","note":"C:\\u0000dir"}`
	for id, body := range map[string]string{"nul": string(out), "literal": literal} {
		if err := store.InsertStepExecution(ctx, env.ORM, &core.StepExecution{ID: id, WorkflowID: "wf-nul", StepID: "execute_tools-save",
			ActivityName: "SaveMessage", OutputJSON: nstr(body), InputJSON: nstr(body), ErrorMessage: nstr("bad\x00byte"), CreatedAt: time.Now()}); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	got, err := store.LoadStepExecution(ctx, env.ORM, "nul")
	if err != nil {
		t.Fatal(err)
	}
	if fromPtr(got.SavedMessageID) != "m-nul" {
		t.Fatalf("saved_message_id = %v, want m-nul", got.SavedMessageID)
	}
	var decoded struct{ Message struct{ Text string } }
	if err := json.Unmarshal([]byte(fromPtr(got.OutputJSON)), &decoded); err != nil || decoded.Message.Text != "a\uFFFDb" {
		t.Fatalf("output_json = %q (%v), want the NUL stored as U+FFFD", fromPtr(got.OutputJSON), err)
	}
	if fromPtr(got.ErrorMessage) != "bad\uFFFDbyte" {
		t.Fatalf("error_message = %q, want the NUL stored as U+FFFD", fromPtr(got.ErrorMessage))
	}
	got, err = store.LoadStepExecution(ctx, env.ORM, "literal")
	if err != nil {
		t.Fatal(err)
	}
	if fromPtr(got.OutputJSON) != literal || fromPtr(got.InputJSON) != literal || fromPtr(got.SavedMessageID) != "m-lit" {
		t.Fatalf("an escaped backslash before u0000 was rewritten: output %q input %q saved %v", fromPtr(got.OutputJSON), fromPtr(got.InputJSON), got.SavedMessageID)
	}
}

// What the turns recorded under a workflow stated about the group folder is read
// back newest first. A turn that failed, one that stated nothing, another
// activity and another workflow are not read.
func TestRecentGroupFolderStatements(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	seedSteps(t, env)
	ctx := context.Background()
	for i, s := range []struct {
		workflow, activity, output string
		failed                     bool
	}{
		{workflow: "wf-s1", activity: "CallLLM", output: `{"group_folder":{"path":"/one"}}`},
		{workflow: "wf-s1", activity: "CallLLM", output: `{"group_folder":{"path":"/two"}}`},
		{workflow: "wf-s1", activity: "CallLLM", output: `{"response_text":"none"}`},
		{workflow: "wf-s1", activity: "CallLLM", output: `not json`},
		{workflow: "wf-s1", activity: "CallLLM", output: `{"group_folder":{"path":"/failed"}}`, failed: true},
		{workflow: "wf-s1", activity: "RunAgent", output: `{"group_folder":{"path":"/activity"}}`},
		{workflow: "wf-s2", activity: "CallLLM", output: `{"group_folder":{"path":"/sub"}}`},
	} {
		if err := store.InsertStepExecution(ctx, env.ORM, &core.StepExecution{
			ID: fmt.Sprintf("gf-%d", i), WorkflowID: s.workflow, StepID: "call_llm", ActivityName: s.activity,
			OutputJSON: nstr(s.output), Success: nbool(!s.failed), CreatedAt: l2Base.Add(time.Duration(i+20) * time.Second),
		}); err != nil {
			t.Fatal(err)
		}
	}
	for workflow, want := range map[string]string{"wf-s1": "/two /one", "wf-s2": "/sub", "wf-other": ""} {
		rows, err := store.RecentGroupFolderStatements(ctx, env.ORM, workflow)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, row := range rows {
			var st struct{ Path string }
			if err := json.Unmarshal([]byte(row), &st); err != nil {
				t.Fatal(err)
			}
			got = append(got, st.Path)
		}
		if strings.Join(got, " ") != want {
			t.Fatalf("workflow %q read %v, want %q", workflow, got, want)
		}
	}
}

// The statements are read on the largest chats with nothing cached, so the
// rows read must not grow with the chat's workflows, with its history, or with
// a history that holds no CallLLM step at all (a sub-agent's own workflow).
func TestRecentGroupFolderStatementsReadsABoundedNumberOfRows(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	seedSteps(t, env)
	ctx := context.Background()
	steps := func(workflow, activity string, from, to int) {
		mustExec(t, env, `INSERT INTO step_executions (id, workflow_id, step_id, activity_name, output_json, success, created_at)
			SELECT $1 || '-' || $2 || '-' || n, $1, 'step', $2, '{"group_folder":{"path":"/f"}}', 1, now() + n * interval '1 second' FROM generate_series($3::int, $4::int) n`,
			workflow, activity, from, to)
	}
	const most = 400 + 60 // the index entries walked and the outputs read
	measure := func(what string) {
		t.Helper()
		mustExec(t, env, `ANALYZE workflows, step_executions`)
		for _, workflow := range []string{"wf-s1", "wf-s2", "wf-other"} {
			var lines []string
			if err := env.ORM.Bun().NewRaw(`EXPLAIN (ANALYZE, TIMING OFF, FORMAT JSON) `+store.GroupFolderStatementsSQL, workflow).Scan(ctx, &lines); err != nil {
				t.Fatal(err)
			}
			plan := strings.Join(lines, "\n")
			var out []struct{ Plan planNode }
			if err := json.Unmarshal([]byte(plan), &out); err != nil {
				t.Fatal(err)
			}
			if read := out[0].Plan.read(); read > most {
				t.Errorf("%s: %s read %.0f rows, want at most %d\n%s", what, workflow, read, most, plan)
			}
		}
	}

	steps("wf-s1", "CallLLM", 1, 3000)
	steps("wf-s2", "SaveMessage", 1, 3000)
	// 60 calls among 400 steps, one of them seedSteps' own: the most that both
	// limits let it read.
	steps("wf-other", "CallLLM", 1, 60)
	steps("wf-other", "SaveMessage", 61, 399)
	measure("two workflows")
	mustExec(t, env, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, state)
		SELECT 'sub-' || n, 'chat-steps', 'wf', 'sub-' || n, now(), 2 FROM generate_series(1, 300) n`)
	mustExec(t, env, `INSERT INTO step_executions (id, workflow_id, step_id, activity_name, output_json, success, created_at)
		SELECT 'sub-' || w || '-' || n, 'sub-' || w, 'step', 'SaveMessage', '{}', 1, now() + n * interval '1 second' FROM generate_series(1, 300) w, generate_series(1, 30) n`)
	measure("300 more workflows")
	steps("wf-s1", "CallLLM", 3001, 12000)
	measure("four times the history")
}

// An action or invoke_tool attempt that reported is_error completed its
// activity, so its output is the only record of the failure: the read carries
// the flag and the content it reported, and nothing else of any output.
func TestListRunNodeExecutionsReportedErrors(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	seedSteps(t, env)
	ctx := context.Background()
	outputs := map[string]struct{ activity, output string }{
		"action-error": {"Action", `{"content":"requires a trusted root trigger","is_error":true,"error_code":"permission_denied","data":{"private":"field"}}`},
		"tool-error":   {"InvokeTool", `{"tool":"private-tool","content":"HTTP 503","is_error":true}`},
		"action-ok":    {"Action", `{"content":"private answer","is_error":false}`},
		"tool-ok":      {"InvokeTool", `{"content":"private answer"}`},
		"tools":        {"ExecuteTools", `{"content":"private results","is_error":true}`},
		"oversized":    {"Action", `{"content":"` + strings.Repeat("x", 20000) + `","is_error":true}`},
	}
	for id, row := range outputs {
		if _, err := env.SQL.ExecContext(ctx, `INSERT INTO step_executions(id,workflow_id,step_id,activity_name,output_json,success,created_at)
VALUES($1,'wf-s1',$1,$2,$3,1,now())`, id, row.activity, row.output); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := store.ListRunNodeExecutions(ctx, env.ORM, "wf-s1", 20)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]map[string]any{}
	for _, row := range rows {
		if _, ok := outputs[row.ID]; !ok {
			continue
		}
		var output map[string]any
		if err := json.Unmarshal([]byte(fromPtr(row.OutputJSON)), &output); err != nil {
			t.Fatalf("%s: %v", row.ID, err)
		}
		got[row.ID] = output
	}
	// The projection of an output that reported no error.
	plain := map[string]any{"skipped": nil, "stdout": nil, "stderr": nil, "message": nil}
	want := map[string]map[string]any{
		"action-error": {"is_error": true, "content": "requires a trusted root trigger"},
		"tool-error":   {"is_error": true, "content": "HTTP 503"},
		"action-ok":    plain,
		"tool-ok":      plain,
		"tools":        plain,
		"oversized":    {"_diagnostic_omitted": true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("projection:\n got %v\nwant %v", got, want)
	}
}
