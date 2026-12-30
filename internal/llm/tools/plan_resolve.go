// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
)

// maxPlanAncestorWalk bounds the parent walk. Spawn depth is capped at 2
// (MaxSpawnDepth), so a sub-agent's plan is at most two hops up —
// but thread parentage is a general tree and this must not become a way for a
// cycle in the data to hang a tool call.
const maxPlanAncestorWalk = 8

// errNoPlanInChain is the sentinel every plan tool branches on. It is a
// svcerr NotFound, like core.ErrPlanNotFound, so a walk that ends without
// finding a plan is indistinguishable from a thread that never had one: both
// mean "call create_plan".
var errNoPlanInChain = svcerr.WithMessage(svcerr.NotFound("plan"), "no plan for this thread or any ancestor")

// resolvedPlan is a plan together with where it was found.
type resolvedPlan struct {
	plan *db.Plan
	// inherited reports that the plan belongs to an ANCESTOR thread rather
	// than the calling one. Writers must refuse these; readers should say so,
	// because "no tasks assigned to me" and "I am looking at my parent's
	// board" are different situations for the agent to be in.
	inherited bool
	// ownerThreadID is the thread that actually owns the plan.
	ownerThreadID string
	// branchedFrom reports that the plan belongs to the chat the caller's
	// chat was branched from.
	branchedFrom bool
}

// writeRefusal is what a writer of an inherited plan's shape says.
func (r *resolvedPlan) writeRefusal() string {
	if r.branchedFrom {
		return branchedPlanWriteRefusal
	}
	return inheritedPlanWriteRefusal(r.ownerThreadID)
}

// planParent is the thread whose plans threadID reads next ("" at the end of
// its chain), and whether that step leaves the chat.
//
// A branch's thread continues from one in the chat it was taken from. That
// step is taken under the rule the history walk takes it by
// (threads.Service.parentWindow), and opens the plans there for reading only.
func planParent(ctx context.Context, threads threadReader, threadID string) (string, bool, error) {
	read := func(id string) (*db.Thread, error) {
		thread, err := threads.GetThread(ctx, id)
		if err != nil && !svcerr.IsNotFound(err) {
			return nil, err
		}
		return thread, nil
	}
	thread, err := read(threadID)
	if err != nil || thread == nil || thread.ParentThreadID == nil ||
		*thread.ParentThreadID == "" || *thread.ParentThreadID == threadID {
		// A self-parent is a corrupt row, not a hierarchy: stop, do not spin.
		return "", false, err
	}
	parent, err := read(*thread.ParentThreadID)
	if err != nil || parent == nil {
		return "", false, err
	}
	if parent.ChatID == thread.ChatID {
		return *thread.ParentThreadID, false, nil
	}
	chat, err := threads.GetChat(ctx, thread.ChatID)
	if err != nil {
		return "", false, err
	}
	parentChat, err := threads.GetChat(ctx, parent.ChatID)
	if err != nil {
		return "", false, err
	}
	if !authz.SameChatOwner(chat, parentChat) {
		return "", false, nil
	}
	return *thread.ParentThreadID, true, nil
}

// resolvePlanForRead finds the plan governing a thread, walking up through
// parent threads when the thread has none of its own.
//
// A spawned sub-agent gets a fresh thread, and plans are keyed by thread, so
// before this the orchestrator's plan became invisible at exactly the moment it
// delegated — create_plan's own description had to warn "Any spawned workflows,
// agents, or sub threads will not see the plan or any associated tasks." The
// observable result over one long run: sub-agents created 9 private plans of
// their own while the root thread that did the delegating had none, and the
// parallelism the plan encoded never reached the agents doing the work.
//
// Reads walk the tree (planParent); WRITES DO NOT (see resolvePlanForWrite). A sub-agent
// editing its parent's plan concurrently with its siblings is a shared-memory
// problem — several agents mutating one task list with no conflict resolution —
// and nothing here needs it. Seeing the board is the part that was missing.
func resolvePlanForRead(ctx context.Context, plans planByThread, repo threadReader, threadID string) (*resolvedPlan, error) {
	if threadID == "" {
		return nil, fmt.Errorf("no thread context available")
	}

	// The calling thread's own plan always wins: a sub-agent that made a plan
	// is working to that one, not its parent's.
	plan, err := plans.GetPlanByThreadID(ctx, threadID)
	if err == nil {
		return &resolvedPlan{plan: plan, ownerThreadID: threadID}, nil
	}
	if !svcerr.IsNotFound(err) {
		return nil, err
	}

	currentID, branchedFrom := threadID, false
	for hop := 0; hop < maxPlanAncestorWalk; hop++ {
		parentID, leavesChat, err := planParent(ctx, repo, currentID)
		if err != nil || parentID == "" {
			// A link that cannot be read ends the chain. Report "no plan
			// here", which is actionable (create_plan), rather than an
			// infrastructure error that is not.
			return nil, errNoPlanInChain
		}
		branchedFrom = branchedFrom || leavesChat

		parentPlan, planErr := plans.GetPlanByThreadID(ctx, parentID)
		if planErr == nil {
			return &resolvedPlan{plan: parentPlan, inherited: true, ownerThreadID: parentID, branchedFrom: branchedFrom}, nil
		}
		if !svcerr.IsNotFound(planErr) {
			return nil, planErr
		}
		currentID = parentID
	}

	return nil, errNoPlanInChain
}

// resolvePlanForWrite finds the plan a thread may MUTATE, which is only ever
// its own.
//
// Kept separate from resolvePlanForRead so the read-through can never silently
// become a write-through: an inherited plan is returned to readers and refused
// here, with a message that says which thread owns it.
func resolvePlanForWrite(ctx context.Context, plans planByThread, threadID string) (*db.Plan, error) {
	if threadID == "" {
		return nil, fmt.Errorf("no thread context available")
	}
	return plans.GetPlanByThreadID(ctx, threadID)
}

// taskPlanScope is how a calling thread relates to the plan a task is on.
type taskPlanScope int

const (
	// taskPlanForeign: the task is on no plan of this thread or of any thread
	// it was spawned from. Nothing here may write it.
	taskPlanForeign taskPlanScope = iota
	// taskPlanOwn: the task is on a plan this thread created.
	taskPlanOwn
	// taskPlanInherited: the task is on an ancestor thread's plan, the board
	// this thread was spawned from.
	taskPlanInherited
	// taskPlanBranchedFrom: the task is on a plan of the chat this thread's
	// chat was branched from. Nothing here may write it.
	taskPlanBranchedFrom
)

// scopeTaskForThread reports how threadID relates to task's plan, and the
// thread that owns that plan.
//
// Task ids reach the task tools from the model, and a task row is readable by
// id alone, so a writer that trusted the id updated whatever task it named:
// one on a sibling's plan, or on a plan in another chat. The plan the task is
// on must be the caller's own or one of its ancestors' (the read-through
// boundary, resolvePlanForRead); anything else is foreign.
//
// The plan is compared by its owning thread, not by id: a thread may have made
// more than one plan, and every one of them is its own.
func scopeTaskForThread(ctx context.Context, threads threadReader, plans planReader, threadID string, task *db.Task) (taskPlanScope, string, error) {
	if threadID == "" || task == nil {
		return taskPlanForeign, "", nil
	}
	plan, err := plans.GetPlan(ctx, task.PlanID)
	if err != nil {
		if svcerr.IsNotFound(err) {
			return taskPlanForeign, "", nil
		}
		return taskPlanForeign, "", err
	}
	if plan == nil {
		return taskPlanForeign, "", nil
	}
	if plan.ThreadID == threadID {
		return taskPlanOwn, plan.ThreadID, nil
	}
	currentID, branchedFrom := threadID, false
	for hop := 0; hop < maxPlanAncestorWalk; hop++ {
		// A failed read is not an answer: returned, so the write fails (and
		// a transaction retries) rather than being refused as if the task
		// were someone else's.
		parentID, leavesChat, err := planParent(ctx, threads, currentID)
		if err != nil {
			return taskPlanForeign, "", err
		}
		if parentID == "" {
			// What the caller cannot prove is on its chain is foreign (fail
			// closed).
			return taskPlanForeign, "", nil
		}
		branchedFrom = branchedFrom || leavesChat
		if parentID == plan.ThreadID {
			if branchedFrom {
				return taskPlanBranchedFrom, plan.ThreadID, nil
			}
			return taskPlanInherited, plan.ThreadID, nil
		}
		currentID = parentID
	}
	return taskPlanForeign, "", nil
}

// foreignTaskRefusal is what a task writer says about a task on no plan the
// caller can see.
func foreignTaskRefusal(taskID string) string {
	return fmt.Sprintf(
		"Task %s is not on this thread's plan or on the plan it was spawned from, so it cannot be changed here.\n"+
			"Use list_tasks to see the tasks you can update.", taskID)
}

// What a writer says about the plans of the chat this one was branched from,
// which it can read and not change.
const (
	branchedPlanWriteRefusal = "This plan belongs to the chat this one was branched from and is read-only here.\n" +
		"Use create_plan to plan work of your own."
	branchedTaskRefusal = "This task is on a plan of the chat this one was branched from, which is read-only here.\n" +
		"Use list_tasks to see the tasks you can update, or create_plan to plan work of your own."
	branchedPlanNote = "This plan belongs to the chat this one was branched from: you can read it, not change it.\n" +
		"Use create_plan for a plan of this chat."
)

// claimedByThreadKey is the task-metadata key recording which thread claimed
// a task on an inherited plan (see UpdateTaskTool). The assignee is
// free-form text any agent can type, so it cannot say who holds a task; the
// thread id can. Tools never let params write it.
const claimedByThreadKey = "claimed_by_thread"

// inheritedPlanWriteRefusal is the message a writer returns when the only plan
// in scope belongs to an ancestor. It names the owner and the two legitimate
// moves, so a sub-agent that tried to edit its parent's board is not left
// guessing why nothing happened.
//
// Returned INSTEAD of "no plan found, use create_plan": that advice is wrong
// here and would make a sub-agent create a private plan that fragments the
// parent's board — the exact behaviour observed before read-through existed,
// where sub-agents built 9 plans of their own.
func inheritedPlanWriteRefusal(ownerThreadID string) string {
	return fmt.Sprintf(
		"This plan belongs to an ancestor thread (%s) and is read-only here — several sub-agents share it, so it has one writer.\n"+
			"Use update_task to report progress on the task you were given, or create_plan to plan work of your own.",
		ownerThreadID)
}
