// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/commandusage"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// A run's total is its own tree's: every step's figures and the background
// commands started on its threads while it ran, none of another run's.
func TestSumRunCommandUsage(t *testing.T) {
	t.Parallel()
	env, ctx := storetest.New(t), context.Background()
	seedSteps(t, env) // wf-s1 with its child wf-s2, and wf-other of another chat

	if got, err := store.SumRunCommandUsage(ctx, env.ORM, "wf-s1"); err != nil || got.Known() {
		t.Fatalf("a run with no figures = %+v, %v; want none known", got, err)
	}

	step := func(id, workflow string, cpu, peak, written *int64) {
		t.Helper()
		if err := store.InsertStepExecution(ctx, env.ORM, &core.StepExecution{
			ID: id, WorkflowID: workflow, StepID: "build", ActivityName: "ExecuteRunStep", CreatedAt: l2Base,
			CPUMs: cpu, PeakMemoryBytes: peak, WrittenBytes: written,
		}); err != nil {
			t.Fatal(err)
		}
	}
	step("u1", "wf-s1", ptr(int64(100)), ptr(int64(900)), ptr(int64(5000)))
	step("u2", "wf-s2", ptr(int64(20)), ptr(int64(1000)), nil)
	step("u3", "wf-other", ptr(int64(7)), ptr(int64(9999)), ptr(int64(7)))

	mustExec(t, env, `INSERT INTO threads (id, chat_id, origin, created_at) VALUES ('wf-s1', 'chat-steps', 'root', $1) ON CONFLICT DO NOTHING`, l2Base)
	background := func(id string, at time.Time, cpu int64) {
		t.Helper()
		if err := store.UpsertToolCall(ctx, env.ORM, &core.ToolCall{
			ID: id, ChatID: "chat-steps", ThreadID: ptr("wf-s1"), ToolName: "shell", Status: core.ToolCallStatusCompleted,
			RequestedAt: at, CompletedAt: &at, CreatedAt: at, UpdatedAt: at, CPUMs: &cpu, WrittenBytes: ptr(int64(1)),
		}); err != nil {
			t.Fatal(err)
		}
	}
	background("tc-in", l2Base.Add(time.Minute), 3)
	background("tc-before", l2Base.Add(-time.Minute), 500)

	want := commandusage.Usage{CPUMs: ptr(int64(123)), PeakMemoryBytes: ptr(int64(1000)), WrittenBytes: ptr(int64(5001))}
	got, err := store.SumRunCommandUsage(ctx, env.ORM, "wf-s1")
	if err != nil {
		t.Fatal(err)
	}
	requireSame(t, "the run's total", got, want)

	rows, err := store.ListRunNodeExecutions(ctx, env.ORM, "wf-s2", 1)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows = %d, %v", len(rows), err)
	}
	for _, r := range rows {
		if r.ID == "u2" && (r.CPUMs == nil || *r.CPUMs != 20 || r.WrittenBytes != nil) {
			t.Errorf("the step's own figures = %v, %v; want 20 and none", r.CPUMs, r.WrittenBytes)
		}
	}
}
