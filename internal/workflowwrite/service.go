// yours: scaffolded once, never touched again — forge will not overwrite this file
// Service implementation; canonical pattern in `forge skill load service-layer`.
//
// Package workflowwrite is the workflow row writes that change what a chat's
// activity reads, each announcing the chat's activity once it commits: a
// workflow's creation, a status compare-and-swap, a failed start's
// abandonment, a chat's pause and resume, and a stopped spawn's cancellation
// with its subtree.
//
// forge:provided because its roles are the repository's transactions and
// status cascades beside the generated stores: rowreads.WorkflowsPublishing
// builds it over an orm.Context for every consumer that takes rowreads.Repo.
//
//forge:provided
package workflowwrite

import (
	"context"
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

// Deps are the service's collaborators.
type Deps struct {
	Tx        Tx
	Workflows Workflows
	Activity  Activity
	Statuses  Statuses
	Mailboxes Mailboxes
	Refetch   Refetch
}

// statusWrite is the transaction a workflow status write runs in when its
// caller has none. READ COMMITTED is enough: each write is ONE UPDATE by id
// (or by chat) — a CAS keeps its expected status in the UPDATE's own WHERE,
// which Postgres re-checks against the row it waited for — and the read that
// follows only finds the chat to announce, after the commit. SERIALIZABLE made every status write a party to
// predicate-lock conflicts with whatever else was inserting workflows, so
// under load a run's status writes failed with SQLSTATE 40001. Called inside
// a caller's transaction, they join it.
var statusWrite = orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts).WithRetryOn(store.RetryTxAborted)

//forge:contract
type service struct {
	deps Deps
}

// New creates a new workflowwrite service instance.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	if deps.Tx == nil || deps.Workflows == nil || deps.Activity == nil || deps.Statuses == nil || deps.Mailboxes == nil || deps.Refetch == nil {
		return nil, errors.New("workflowwrite: Deps.Tx, Workflows, Activity, Statuses, Mailboxes and Refetch are required")
	}
	return &service{deps: deps}, nil
}

// CreateWorkflow inserts the workflow row unless its id is already recorded,
// and announces its chat's activity.
//
// READ COMMITTED: the write is one INSERT … ON CONFLICT DO NOTHING (the
// activity emit runs after commit), and its admission triggers are row-lock
// protocols that bump the chat's worktree rows. SERIALIZABLE failed every
// insert that waited on another run's admission in the same chat with
// SQLSTATE 40001 (threads.Service.CreateWorkflowWithThread).
func (s *service) CreateWorkflow(ctx context.Context, workflow *core.Workflow) error {
	if workflow == nil {
		return fmt.Errorf("workflow cannot be nil")
	}
	return s.deps.Tx.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts).WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		if err := s.deps.Workflows.InsertWorkflowIfAbsent(txCtx, workflow); err != nil {
			return err
		}
		if workflow.ChatID != "" {
			return s.deps.Activity.EmitChatActivityIfChanged(txCtx, workflow.ChatID)
		}
		return nil
	})
}

// StartCompaction records that a chat's compaction is starting (see
// store.StartCompactionWorkflow) and announces the chat's activity.
func (s *service) StartCompaction(ctx context.Context, workflow *core.Workflow) error {
	if workflow == nil || workflow.ChatID == "" {
		return fmt.Errorf("a compaction needs a workflow with a chat")
	}
	return s.deps.Tx.RunTx(ctx, statusWrite, func(txCtx context.Context) error {
		if err := s.deps.Workflows.StartCompactionWorkflow(txCtx, workflow); err != nil {
			return err
		}
		return s.deps.Activity.EmitChatActivityIfChanged(txCtx, workflow.ChatID)
	})
}

// AbandonFailedWorkflowStart moves a PENDING workflow whose start failed to
// STOPPED/FAILED, reporting whether it did (see
// store.AbandonFailedWorkflowStart). Inside a caller's transaction it joins
// it, and the chat's activity is announced after that commits.
func (s *service) AbandonFailedWorkflowStart(ctx context.Context, id string) (bool, error) {
	var abandoned bool
	err := s.deps.Tx.RunTx(ctx, statusWrite, func(txCtx context.Context) error {
		ok, err := s.deps.Workflows.AbandonFailedWorkflowStart(txCtx, id)
		abandoned = ok
		if err != nil || !ok {
			return err
		}
		wf, err := s.deps.Workflows.LoadWorkflow(txCtx, id)
		if err != nil {
			return err
		}
		if wf.ChatID == "" {
			return nil
		}
		return s.deps.Activity.EmitChatActivityIfChanged(txCtx, wf.ChatID)
	})
	return abandoned, err
}

// PauseRunningWorkflowsByChat pauses every running workflow of the chat and
// announces its activity.
func (s *service) PauseRunningWorkflowsByChat(ctx context.Context, chatID string) error {
	return s.deps.Tx.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		if err := s.deps.Workflows.PauseRunningWorkflowsByChat(txCtx, chatID); err != nil {
			return err
		}
		return s.deps.Activity.EmitChatActivityIfChanged(txCtx, chatID)
	})
}

// ResumeWorkflowsByChat resumes every paused workflow of the chat and
// announces its activity.
func (s *service) ResumeWorkflowsByChat(ctx context.Context, chatID string) error {
	return s.deps.Tx.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		if err := s.deps.Workflows.ResumeWorkflowsByChat(txCtx, chatID); err != nil {
			return err
		}
		return s.deps.Activity.EmitChatActivityIfChanged(txCtx, chatID)
	})
}

// CompareAndSwapWorkflowStatus moves a workflow to newStatus only while it is
// in expectedStatus, reporting whether it moved, and announces its chat's
// activity when it did. Inside a caller's transaction it joins it, and the
// announcement follows that commit.
func (s *service) CompareAndSwapWorkflowStatus(ctx context.Context, id string, newStatus, expectedStatus core.WorkflowStatus) (bool, error) {
	var swapped bool
	err := s.deps.Tx.RunTx(ctx, statusWrite, func(txCtx context.Context) error {
		ok, err := s.swapStatus(txCtx, id, newStatus, expectedStatus)
		swapped = ok
		return err
	})
	return swapped, err
}

// swapStatus is CompareAndSwapWorkflowStatus on the transaction txCtx already
// carries: the CAS, then the chat's activity when the row moved.
func (s *service) swapStatus(txCtx context.Context, id string, newStatus, expectedStatus core.WorkflowStatus) (bool, error) {
	ok, err := s.deps.Workflows.CompareAndSwapWorkflowStatus(txCtx, id, newStatus, expectedStatus)
	if err != nil || !ok {
		return false, err
	}
	wf, err := s.deps.Workflows.LoadWorkflow(txCtx, id)
	if err != nil {
		return true, err
	}
	if wf.ChatID == "" {
		return true, nil
	}
	return true, s.deps.Activity.EmitChatActivityIfChanged(txCtx, wf.ChatID)
}

// CancelStoppedSpawn records that a spawn was told to stop: its workflow row
// moves from active or paused (an explicit stop overrides a pause) to
// cancelled, and its descendants and the threads of its whole subtree end with
// it, in ONE commit. It reports whether the row moved; a spawn that already
// settled on its own is left as it ended.
//
// The thread half is what makes this one call rather than a bare CAS. The
// spawn's own loop cancels its thread when it unwinds, seconds later; a row
// written cancelled before that left a terminal workflow over a running
// thread, which the reconciler's ReapOrphanedThreads repaired and paged on as
// a missed cascade (prod, 2026-10-30..11-04: every reap was a stopped spawn,
// its thread reaped 1-60s before the loop's own write).
//
// The subtree's still-queued mail is resolved in the same commit, for the
// same reason: a stopped agent takes no further turn, so what it had not read
// is undelivered as of the stop. Left queued under a cancelled thread, the
// reconciler's orphaned-mailbox sweep found it and reported it at ERROR as a
// broken loop invariant (reliant #2394: three spawn_send rows to a sub-agent
// parked on a question, which its parent then stopped). It is the stop's
// expected outcome, recorded by the rows themselves.
func (s *service) CancelStoppedSpawn(ctx context.Context, workflowID string) (bool, error) {
	if workflowID == "" {
		return false, fmt.Errorf("workflow ID cannot be empty")
	}
	var swapped bool
	err := s.deps.Tx.RunTx(ctx, statusWrite, func(txCtx context.Context) error {
		swapped = false
		for _, from := range []core.WorkflowStatus{core.Active(), core.Paused()} {
			ok, err := s.swapStatus(txCtx, workflowID, core.Cancelled(), from)
			if err != nil {
				return err
			}
			if ok {
				swapped = true
				break
			}
		}
		if !swapped {
			return nil
		}
		if err := s.deps.Statuses.CascadeTerminalStatusToDescendants(txCtx, workflowID, core.StopReasonCancelled); err != nil {
			return fmt.Errorf("cascade cancel to the descendants of spawn %s: %w", workflowID, err)
		}
		if err := s.deps.Statuses.CascadeTerminalStatusToThreadSubtree(txCtx, workflowID, core.StopReasonCancelled); err != nil {
			return fmt.Errorf("cascade cancel to the threads of spawn %s: %w", workflowID, err)
		}
		resolved, err := s.deps.Mailboxes.MarkQueuedAgentMessagesUndeliveredForWorkflowSubtree(txCtx, workflowID)
		if err != nil {
			return fmt.Errorf("resolve the mailboxes of stopped spawn %s: %w", workflowID, err)
		}
		if resolved > 0 {
			if wf, err := s.deps.Workflows.LoadWorkflow(txCtx, workflowID); err == nil && wf != nil && wf.ChatID != "" {
				s.announceAgentMailboxChanged(txCtx, wf.ChatID)
			}
		}
		return nil
	})
	return swapped, err
}

// ResolveUnreadMail marks what is still queued for threadID undelivered,
// because its run was cancelled and no other will read it, and tells the
// chat's open clients. It resolves this one thread, not the run's subtree: a
// sub-agent that stopped on an error keeps its mail, since a message still
// resumes it. Inside a caller's transaction it joins it.
func (s *service) ResolveUnreadMail(ctx context.Context, chatID, threadID string) error {
	return s.deps.Tx.RunTx(ctx, statusWrite, func(txCtx context.Context) error {
		resolved, err := s.deps.Mailboxes.MarkQueuedAgentMessagesUndeliveredForThread(txCtx, threadID)
		if err != nil {
			return fmt.Errorf("resolve the unread mail of thread %s: %w", threadID, err)
		}
		if resolved > 0 {
			s.announceAgentMailboxChanged(txCtx, chatID)
		}
		return nil
	})
}

// announceAgentMailboxChanged tells the chat's open clients that one of its
// threads changed its mailbox, so the pending-queue strip re-reads it instead
// of polling. It is best-effort: the row is the source of truth and the client
// keeps a fallback poll, so a failed announcement degrades latency, not
// correctness. The enqueue paths announce through agentmailbox.Mailbox; this is
// the stop path's, which resolves rows inside its own transaction.
func (s *service) announceAgentMailboxChanged(ctx context.Context, chatID string) {
	if err := s.deps.Refetch.EmitChatRefetch(ctx, chatID, core.RefetchAgentMailbox); err != nil {
		logging.WarnContext(ctx, "failed to announce agent mailbox change", "chatID", chatID, "error", err)
	}
}
