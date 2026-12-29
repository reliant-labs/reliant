// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// AddDependencyTool allows agents to create typed dependencies between tasks
type AddDependencyTool struct {
	repo    addDependencyStore
	refetch Refetcher
	plans   addDependencyPlanning
}

func NewAddDependencyTool(repo addDependencyStore, plans addDependencyPlanning, refetch Refetcher) Tool {
	return NewToolWrapper(&AddDependencyTool{repo: repo, refetch: refetch, plans: plans})
}

func (t *AddDependencyTool) Name() string { return "add_dependency" }

func (t *AddDependencyTool) Description() string {
	return `Create a dependency between two tasks in the current plan.

Only the thread that owns a plan changes its dependencies. On a plan you were
spawned from they are read-only, as with create_subtask.

DEPENDENCY TYPES:
- blocks: from_task must complete before to_task can start
- related: informational link, no execution constraint
- parallel_with: explicitly marks tasks as parallelizable

EXAMPLES:
- Task A blocks Task B: add_dependency(from_task="A-id", to_task="B-id", type="blocks")
  Means B cannot start until A completes.

- Tasks can run together: add_dependency(from_task="A-id", to_task="B-id", type="parallel_with")
  Explicitly marks A and B as safe to run in parallel.

- Informational link: add_dependency(from_task="A-id", to_task="B-id", type="related")
  No execution constraint, just documents a relationship.

USE WITH list_ready_tasks:
After adding 'blocks' dependencies, use list_ready_tasks to see which tasks
have no unresolved blockers and are ready to work on.`
}

type AddDependencyParams struct {
	FromTask string `json:"from_task"` // Task ID (or ordinal) that is the source
	ToTask   string `json:"to_task"`   // Task ID (or ordinal) that is the target
	Type     string `json:"type"`      // blocks, related, parallel_with
}

func (t *AddDependencyTool) RequiresPermission(params AddDependencyParams) (bool, error) {
	return false, nil
}

// parseDependencyType converts a string dependency type to its int32 proto enum value.
func parseDependencyType(s string) (int32, bool) {
	switch s {
	case "blocks":
		return core.DependencyTypeBlocks, true
	case "related":
		return core.DependencyTypeRelated, true
	case "parallel_with":
		return core.DependencyTypeParallelWith, true
	default:
		return 0, false
	}
}

func (t *AddDependencyTool) Execute(rctx *rctx.ToolContext, params AddDependencyParams) (ToolResponse, error) {
	if t.repo == nil || t.plans == nil {
		return NewTextErrorResponse("This tool requires a database connection and is not available in daemon-only mode"), nil
	}

	if params.FromTask == "" || params.ToTask == "" {
		return NewTextErrorResponse("Both from_task and to_task are required"), nil
	}

	// Validate and convert type
	depType, ok := parseDependencyType(params.Type)
	if !ok {
		return NewTextErrorResponse(fmt.Sprintf("Invalid dependency type: %s. Must be one of: blocks, related, parallel_with", params.Type)), nil
	}

	if rctx.Thread == "" {
		return NewTextErrorResponse("No thread context available"), nil
	}

	fromTask, refusal := resolveDependencyTask(rctx.Context, t.repo, t.plans, rctx.Thread, "from_task", params.FromTask)
	if refusal != "" {
		return NewTextErrorResponse(refusal), nil
	}
	toTask, refusal := resolveDependencyTask(rctx.Context, t.repo, t.plans, rctx.Thread, "to_task", params.ToTask)
	if refusal != "" {
		return NewTextErrorResponse(refusal), nil
	}
	fromID, toID := fromTask.ID, toTask.ID

	if fromID == toID {
		return NewTextErrorResponse("A task cannot depend on itself"), nil
	}

	// Verify both tasks belong to same plan
	if fromTask.PlanID != toTask.PlanID {
		return NewTextErrorResponse("Both tasks must belong to the same plan"), nil
	}

	dep := &core.TaskDependency{
		ID:             uuid.New().String(),
		FromTaskID:     fromID,
		ToTaskID:       toID,
		DependencyType: depType,
		CreatedAt:      time.Now(),
	}

	if err := t.plans.CreateTaskDependency(rctx.Context, dep); err != nil {
		logging.Error("Failed to create dependency", "error", err)
		return NewTextErrorResponse(fmt.Sprintf("Failed to create dependency: %v", err)), nil
	}

	responseText := fmt.Sprintf(`Dependency created successfully!

ID: %s
Type: %d
From: %s (%s)
To: %s (%s)`,
		dep.ID,
		dep.DependencyType,
		fromTask.Title, fromID,
		toTask.Title, toID,
	)

	if depType == core.DependencyTypeBlocks {
		responseText += fmt.Sprintf("\n\n\"%s\" must complete before \"%s\" can start.", fromTask.Title, toTask.Title)
	}

	if err := emitChatRefetch(t.refetch, rctx.Context, rctx.ChatID, core.RefetchPlanTasks); err != nil {
		logging.Warn("[AddDependencyTool] Failed to emit refetch", "error", err)
	}

	return NewTextResponse(responseText), nil
}

// dependencyTaskReads is what resolveDependencyTask reads.
type dependencyTaskReads interface {
	planByThread
	planReader
	taskReader
	GetTaskByPosition(ctx context.Context, planID string, position int) (*db.Task, error)
}

// resolveDependencyTask is the task ref names, by id or by its position on the
// thread's plan, when threadID may change its dependencies; otherwise it says
// why not. param is the parameter ref came in.
//
// Dependencies are part of a plan's shape, which only the thread that owns the
// plan changes (as for add_task and create_subtask). Ids resolve on the
// thread's chain of plans, as update_task's do.
func resolveDependencyTask(ctx context.Context, threads threadReader, plans dependencyTaskReads, threadID, param, ref string) (*db.Task, string) {
	fail := func(err error) (*db.Task, string) {
		return nil, fmt.Sprintf("Failed to resolve %s: %v", param, err)
	}
	notFound := fmt.Errorf("task %s not found", ref)

	var task *db.Task
	position := 0
	extra := ""
	if n, _ := fmt.Sscanf(ref, "%d%s", &position, &extra); n == 1 && extra == "" {
		resolved, err := resolvePlanForRead(ctx, plans, threads, threadID)
		if err != nil {
			return fail(err)
		}
		// 1-indexed, as list_tasks displays and create_plan documents;
		// GetTaskByPosition slices 0-indexed.
		if position < 1 {
			return fail(fmt.Errorf("task position %d is out of range: task numbering starts at 1", position))
		}
		if task, err = plans.GetTaskByPosition(ctx, resolved.plan.ID, position-1); err != nil {
			return fail(err)
		}
	} else {
		var err error
		task, err = plans.GetTask(ctx, ref)
		if svcerr.IsNotFound(err) {
			return fail(notFound)
		}
		if err != nil {
			return fail(err)
		}
	}

	scope, ownerThreadID, err := scopeTaskForThread(ctx, threads, plans, threadID, task)
	if err != nil {
		return fail(err)
	}
	switch scope {
	case taskPlanOwn:
		return task, ""
	case taskPlanBranchedFrom:
		return nil, branchedTaskRefusal
	case taskPlanInherited:
		return nil, inheritedPlanWriteRefusal(ownerThreadID)
	default:
		return fail(notFound)
	}
}

// RemoveDependencyTool allows agents to remove dependencies between tasks
type RemoveDependencyTool struct {
	repo    removeDependencyStore
	refetch Refetcher
	plans   removeDependencyPlanning
}

func NewRemoveDependencyTool(repo removeDependencyStore, plans removeDependencyPlanning, refetch Refetcher) Tool {
	return NewToolWrapper(&RemoveDependencyTool{repo: repo, refetch: refetch, plans: plans})
}

func (t *RemoveDependencyTool) Name() string { return "remove_dependency" }

func (t *RemoveDependencyTool) Description() string {
	return `Remove a dependency between two tasks in the current plan.

Specify from_task (task ID or position), to_task (task ID or position), and type
to identify which dependency to remove.

Only the thread that owns a plan changes its dependencies. On a plan you were
spawned from they are read-only, as with create_subtask.`
}

type RemoveDependencyParams struct {
	FromTask string `json:"from_task"` // Task ID (or ordinal) that is the source
	ToTask   string `json:"to_task"`   // Task ID (or ordinal) that is the target
	Type     string `json:"type"`
}

func (t *RemoveDependencyTool) RequiresPermission(params RemoveDependencyParams) (bool, error) {
	return false, nil
}

func (t *RemoveDependencyTool) Execute(rctx *rctx.ToolContext, params RemoveDependencyParams) (ToolResponse, error) {
	if t.repo == nil || t.plans == nil {
		return NewTextErrorResponse("This tool requires a database connection and is not available in daemon-only mode"), nil
	}

	if params.FromTask == "" || params.ToTask == "" || params.Type == "" {
		return NewTextErrorResponse("from_task, to_task, and type are all required"), nil
	}

	removeDepType, ok := parseDependencyType(params.Type)
	if !ok {
		return NewTextErrorResponse(fmt.Sprintf("Invalid dependency type: %s. Must be one of: blocks, related, parallel_with", params.Type)), nil
	}

	if rctx.Thread == "" {
		return NewTextErrorResponse("No thread context available"), nil
	}

	fromTask, refusal := resolveDependencyTask(rctx.Context, t.repo, t.plans, rctx.Thread, "from_task", params.FromTask)
	if refusal != "" {
		return NewTextErrorResponse(refusal), nil
	}
	toTask, refusal := resolveDependencyTask(rctx.Context, t.repo, t.plans, rctx.Thread, "to_task", params.ToTask)
	if refusal != "" {
		return NewTextErrorResponse(refusal), nil
	}

	if err := t.plans.DeleteTaskDependencyByPair(rctx.Context, fromTask.ID, toTask.ID, removeDepType); err != nil {
		return NewTextErrorResponse(fmt.Sprintf("Failed to remove dependency: %v", err)), nil
	}

	if rctx.ChatID != "" {
		if err := emitChatRefetch(t.refetch, rctx.Context, rctx.ChatID, core.RefetchPlanTasks); err != nil {
			logging.Warn("[RemoveDependencyTool] Failed to emit refetch", "error", err)
		}
	}

	return NewTextResponse("Dependency removed successfully."), nil
}

// ListReadyTasksTool lists tasks that are ready to work on (no unresolved blockers)
type ListReadyTasksTool struct {
	repo  listReadyTasksStore
	plans listReadyTasksPlanning
}

func NewListReadyTasksTool(repo listReadyTasksStore, plans listReadyTasksPlanning) Tool {
	return NewToolWrapper(&ListReadyTasksTool{repo: repo, plans: plans})
}

func (t *ListReadyTasksTool) Name() string { return "list_ready_tasks" }

func (t *ListReadyTasksTool) Description() string {
	return `List tasks that are ready to work on — no unresolved blockers.

A task is "ready" when:
1. Its status is "pending" (not started yet)
2. All tasks that block it (via 'blocks' dependencies) have status "completed"

This is the deterministic way for agents to know what to pick up next.
Tasks with no blocking dependencies are always ready (if pending).

RETURNS:
- List of ready tasks with their details
- Total count of ready tasks vs total pending`
}

type ListReadyTasksParams struct{}

func (t *ListReadyTasksTool) RequiresPermission(params ListReadyTasksParams) (bool, error) {
	return false, nil
}

func (t *ListReadyTasksTool) Execute(rctx *rctx.ToolContext, params ListReadyTasksParams) (ToolResponse, error) {
	if t.repo == nil || t.plans == nil {
		return NewTextErrorResponse("This tool requires a database connection and is not available in daemon-only mode"), nil
	}

	threadID := rctx.Thread
	if threadID == "" {
		return NewTextErrorResponse("No thread context available"), nil
	}

	// A read: walk up to the ancestor's plan so a sub-agent can see what is
	// ready on the board it was spawned from.
	resolved, err := resolvePlanForRead(rctx.Context, t.plans, t.repo, threadID)
	if err != nil {
		if svcerr.IsNotFound(err) {
			return NewTextErrorResponse("No plan found for this thread."), nil
		}
		return NewTextErrorResponse(fmt.Sprintf("Failed to find plan: %v", err)), nil
	}
	plan := resolved.plan

	allTasks, err := t.plans.ListTasksByPlan(rctx.Context, plan.ID)
	if err != nil {
		return NewTextErrorResponse(fmt.Sprintf("Failed to list tasks: %v", err)), nil
	}

	// Build task status map
	taskStatus := make(map[string]int32)
	for _, task := range allTasks {
		taskStatus[task.ID] = task.Status
	}

	// Get all dependencies for the plan
	allDeps, err := t.plans.ListDependenciesByPlan(rctx.Context, plan.ID)
	if err != nil {
		return NewTextErrorResponse(fmt.Sprintf("Failed to list dependencies: %v", err)), nil
	}

	// Build blocker map: taskID -> list of blocking task IDs
	blockers := make(map[string][]string)
	for _, dep := range allDeps {
		if dep.DependencyType == core.DependencyTypeBlocks {
			blockers[dep.ToTaskID] = append(blockers[dep.ToTaskID], dep.FromTaskID)
		}
	}

	// Find ready tasks
	var readyTasks []*db.Task
	pendingCount := 0

	for _, task := range allTasks {
		if task.Status != int32(db.TaskStatusPending) {
			continue
		}
		pendingCount++

		// Check if all blockers are completed
		blockerIDs := blockers[task.ID]
		allBlockersComplete := true
		for _, blockerID := range blockerIDs {
			if status, ok := taskStatus[blockerID]; ok && status != int32(db.TaskStatusCompleted) {
				allBlockersComplete = false
				break
			}
		}

		if allBlockersComplete {
			readyTasks = append(readyTasks, task)
		}
	}

	if len(readyTasks) == 0 {
		if pendingCount == 0 {
			return NewTextResponse("No pending tasks. All tasks are either completed, in progress, or in another state."), nil
		}
		return NewTextResponse(fmt.Sprintf("No ready tasks. %d pending task(s) are blocked by incomplete dependencies.", pendingCount)), nil
	}

	responseText := fmt.Sprintf("Ready Tasks (%d ready / %d pending / %d total):\n\n", len(readyTasks), pendingCount, len(allTasks))

	for i, task := range readyTasks {
		responseText += fmt.Sprintf("%d. [%s] %s\n", i+1, task.ID, task.Title)
		if task.Description != nil && *task.Description != "" {
			responseText += fmt.Sprintf("   Description: %s\n", *task.Description)
		}
		if task.Assignee != nil && *task.Assignee != "" {
			responseText += fmt.Sprintf("   Assignee: %s\n", *task.Assignee)
		}
	}

	return NewTextResponse(responseText), nil
}
