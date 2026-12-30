// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/planningtest"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// branchPlans is a chat with a plan, and a second chat whose thread continues
// from the first chat's thread, as a branch's does.
type branchPlans struct {
	*dependencyBoards
	source dependencyBoard
}

func newBranchPlans(t *testing.T) *branchPlans {
	t.Helper()
	testkit.Slow(t, "DB-backed: builds branched chats' plans in pgtest's Postgres")
	b := newDependencyBoards(t)
	source := b.board("test-user", "org-one", "Source A", "Source B")
	require.Contains(t, b.add(source.ctx, "1", "2"), "Dependency created")
	return &branchPlans{dependencyBoards: b, source: source}
}

// branch is the context of a new chat of userID whose thread continues from
// parent.
func (b *branchPlans) branch(userID, orgID string, parent *rctx.ToolContext) *rctx.ToolContext {
	b.t.Helper()
	ensureThread(b.t, b.repo, parent.ChatID, parent.Thread)
	chat := b.chat(userID, orgID)
	thread := uuid.New().String()
	_, err := rowreads.Of(b.repo).CreateThread(context.Background(), &db.Thread{
		ID: thread, ChatID: chat, ParentThreadID: &parent.Thread,
		Origin: core.ThreadOriginFork, Status: core.ThreadStatusRunning, CreatedAt: time.Now().UTC(),
	})
	require.NoError(b.t, err)
	return createTestContextForThread(b.t, chat, thread)
}

func (b *branchPlans) run(tool Tool, ctx *rctx.ToolContext, params any) string {
	b.t.Helper()
	return callTool(b.t, tool, ctx, params)
}

// reads is what the three read tools answer.
func (b *branchPlans) reads(ctx *rctx.ToolContext) []string {
	b.t.Helper()
	store, plans := rowreads.WithRepo(b.repo), planningtest.New(b.t, b.repo)
	return []string{
		b.run(NewGetPlanTool(store, plans), ctx, GetPlanParams{}),
		b.run(NewListTasksTool(store, plans), ctx, ListTasksParams{}),
		b.run(NewListReadyTasksTool(store, plans), ctx, ListReadyTasksParams{}),
	}
}

// writes is what every tool that writes answers when pointed at the source
// chat's plan, by id and by position.
func (b *branchPlans) writes(ctx *rctx.ToolContext) map[string]string {
	b.t.Helper()
	store, plans := rowreads.WithRepo(b.repo), planningtest.New(b.t, b.repo)
	first, second := b.source.tasks[0], b.source.tasks[1]
	return map[string]string{
		"update_task by id": b.run(NewUpdateTaskTool(store, plans, nil), ctx,
			UpdateTaskParams{TaskID: first, Status: "completed", Assignee: "other", Description: "other"}),
		"create_subtask":    b.run(NewCreateSubtaskTool(store, plans, nil), ctx, CreateSubtaskParams{ParentTaskID: first, Title: "other"}),
		"add_dependency":    b.add(ctx, second, first),
		"remove_dependency": b.remove(ctx, first, second),
	}
}

// writesByPosition is the writes that name no id: they act on whatever plan
// the thread sees.
func (b *branchPlans) writesByPosition(ctx *rctx.ToolContext) map[string]string {
	b.t.Helper()
	store, plans := rowreads.WithRepo(b.repo), planningtest.New(b.t, b.repo)
	return map[string]string{
		"update_task":       b.run(NewUpdateTaskTool(store, plans, nil), ctx, UpdateTaskParams{TaskID: "1", Status: "completed"}),
		"add_dependency":    b.add(ctx, "2", "1"),
		"remove_dependency": b.remove(ctx, "1", "2"),
		"add_task":          b.run(NewAddTaskTool(store, plans, nil), ctx, AddTaskParams{Title: "other"}),
		"update_plan":       b.run(NewUpdatePlanTool(store, plans, nil), ctx, UpdatePlanParams{Title: "other"}),
	}
}

// sourceRows is the source chat's plan, task rows and dependencies.
func (b *branchPlans) sourceRows() []any {
	b.t.Helper()
	plans := planningtest.New(b.t, b.repo)
	plan, err := plans.GetPlan(context.Background(), b.source.planID)
	require.NoError(b.t, err)
	tasks, err := plans.ListTasksByPlan(context.Background(), b.source.planID)
	require.NoError(b.t, err)
	rows := []any{*plan}
	for _, task := range tasks {
		rows = append(rows, *task)
	}
	return append(rows, b.links(b.source))
}

// A branch with no plan of its own reads its source chat's plan, and writes
// none of it. Neither does a sub-agent of the branch.
func TestPlanAcrossChats_ABranchReadsAndDoesNotWrite(t *testing.T) {
	t.Parallel()
	b := newBranchPlans(t)
	branch := b.branch("test-user", "org-one", b.source.ctx)
	agent := createTestContextForThread(t, branch.ChatID, spawnChildThread(t, b.repo, branch.ChatID, branch.Thread))
	before := b.sourceRows()

	for name, ctx := range map[string]*rctx.ToolContext{"branch": branch, "branch's sub-agent": agent} {
		read := b.reads(ctx)
		assert.Contains(t, read[0], b.source.planID, "%s: get_plan", name)
		assert.Contains(t, read[1], "Source A", "%s: list_tasks", name)
		assert.Contains(t, read[2], "Source A", "%s: list_ready_tasks", name)
		for tool, got := range b.writes(ctx) {
			assert.Contains(t, got, "branched from", "%s: %s", name, tool)
		}
		for tool, got := range b.writesByPosition(ctx) {
			assert.Contains(t, got, "branched from", "%s: %s by position", name, tool)
		}
	}
	assert.Equal(t, before, b.sourceRows())
}

// A branch's own plan is its own, and the source chat's task ids, which its
// history holds, do not write the source's plan.
func TestPlanAcrossChats_ABranchWithItsOwnPlan(t *testing.T) {
	t.Parallel()
	b := newBranchPlans(t)
	branch := b.branch("test-user", "org-one", b.source.ctx)
	mine := b.plan(branch, "Branch A", "Branch B")
	before := b.sourceRows()

	for tool, got := range b.writes(branch) {
		assert.Contains(t, got, "branched from", tool)
	}
	for tool, got := range b.writesByPosition(branch) {
		assert.NotContains(t, got, "branched from", tool)
	}
	assert.Equal(t, before, b.sourceRows())
	task, err := planningtest.New(t, b.repo).GetTask(context.Background(), mine.tasks[0])
	require.NoError(t, err)
	assert.Equal(t, int32(db.TaskStatusCompleted), task.Status, "position 1 is the branch's own task")
}

// A branch's link to its source chat is followed as the history walk follows
// it.
func TestPlanAcrossChats_FollowsTheHistoryWalksRule(t *testing.T) {
	t.Parallel()
	b := newBranchPlans(t)
	exec := func(query string, args ...any) {
		_, err := b.repo.ORM().Bun().NewRaw(query, args...).Exec(context.Background())
		require.NoError(t, err)
	}
	endUser := uuid.New().String()
	exec("INSERT INTO engine_end_users (id, org_id, external_id) VALUES (?, ?, ?)", endUser, "org-one", endUser)
	second := b.branch("user-two", "org-one", b.source.ctx)
	third := b.branch("test-user", "org-one", b.source.ctx)
	exec("UPDATE chats SET end_user_id = ? WHERE id = ?", endUser, third.ChatID)
	before := b.sourceRows()

	for name, ctx := range map[string]*rctx.ToolContext{"second chat": second, "third chat": third} {
		for _, got := range b.reads(ctx) {
			assert.Contains(t, got, "No plan found", name)
			assert.NotContains(t, got, "Source", name)
			assert.NotContains(t, got, b.source.planID, name)
		}
		for tool, got := range b.writes(ctx) {
			assert.NotContains(t, got, "Source", "%s: %s", name, tool)
			assert.NotContains(t, got, "successfully", "%s: %s", name, tool)
		}
		for tool, got := range b.writesByPosition(ctx) {
			assert.Contains(t, strings.ToLower(got), "no plan", "%s: %s by position", name, tool)
		}
	}
	assert.Equal(t, before, b.sourceRows())
}

// An id that names no task is answered as one on a plan outside the thread's
// chain, and add_task takes a parent only from the plan it adds to.
func TestPlanTasks_IDsResolveOnTheThreadsPlans(t *testing.T) {
	t.Parallel()
	b := newBranchPlans(t)
	other := b.board("test-user", "org-one", "Other A")
	store, plans := rowreads.WithRepo(b.repo), planningtest.New(t, b.repo)
	unknown := uuid.New().String()

	for name, call := range map[string]func(id string) string{
		"update_task": func(id string) string {
			return b.run(NewUpdateTaskTool(store, plans, nil), b.source.ctx, UpdateTaskParams{TaskID: id, Status: "completed"})
		},
		"create_subtask": func(id string) string {
			return b.run(NewCreateSubtaskTool(store, plans, nil), b.source.ctx, CreateSubtaskParams{ParentTaskID: id, Title: "sub"})
		},
		"add_task": func(id string) string {
			return b.run(NewAddTaskTool(store, plans, nil), b.source.ctx, AddTaskParams{Title: "child", ParentID: id})
		},
	} {
		foreign, missing := call(other.tasks[0]), call(unknown)
		assert.Equal(t, missing, strings.ReplaceAll(foreign, other.tasks[0], unknown), name)
		assert.NotContains(t, foreign, "successfully", name)
	}
	assert.Len(t, b.sourceRows(), 4, "nothing was added") // plan, two tasks, links

	got := b.run(NewAddTaskTool(store, plans, nil), b.source.ctx, AddTaskParams{Title: "child", ParentID: b.source.tasks[0]})
	assert.Contains(t, got, "Task added successfully")
}

// callTool runs tool as the model calls it: params as JSON.
func callTool(t *testing.T, tool Tool, ctx *rctx.ToolContext, params any) string {
	t.Helper()
	input, err := json.Marshal(params)
	require.NoError(t, err)
	resp, err := tool.Run(ctx, ToolCall{ID: uuid.NewString(), Name: tool.Name(), Input: string(input)})
	require.NoError(t, err)
	return resp.Content
}
