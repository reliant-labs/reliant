// yours: scaffolded once, never touched again — forge will not overwrite this file
// Service implementation; canonical pattern in `forge skill load service-layer`.
//
// Package statuswrite is the status writes of a run's workflow and thread
// rows: a workflow's own status, its subtree's terminal cascades and their
// reapers, and the revivals that bring a subtree back. A write that finishes
// a thread closes the questions that thread leaves pending in the same
// transaction, and a workflow status write announces its chat's activity.
//
// forge:provided because its roles are the repository's transactions beside
// the generated stores: rowreads.Publishing builds it over an orm.Context for
// every consumer that takes rowreads.Repo.
//
//forge:provided
package statuswrite

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

// Deps are the service's collaborators.
type Deps struct {
	Tx        Tx
	Workflows Workflows
	Threads   Threads
	Questions Questions
	Activity  Activity
	Updates   Updates
}

// statusWrite is the transaction a workflow status write runs in when its
// caller has none. READ COMMITTED is enough: the write is ONE UPDATE by id,
// and the read that follows only finds the chat to announce, after the
// commit. SERIALIZABLE made every status write a party to predicate-lock
// conflicts with whatever else was inserting workflows, so under load a
// run's status writes failed with SQLSTATE 40001. Called inside a caller's
// transaction, it joins it.
var statusWrite = orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts).WithRetryOn(store.RetryTxAborted)

//forge:contract
type service struct {
	deps Deps
}

// New creates a new statuswrite service instance.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	if deps.Tx == nil || deps.Workflows == nil || deps.Threads == nil || deps.Questions == nil || deps.Activity == nil || deps.Updates == nil {
		return nil, errors.New("statuswrite: Deps.Tx, Workflows, Threads, Questions, Activity and Updates are required")
	}
	return &service{deps: deps}, nil
}

// UpdateWorkflowStatus moves a workflow to status and announces its chat's
// activity once that commits.
func (s *service) UpdateWorkflowStatus(ctx context.Context, id string, status core.WorkflowStatus) error {
	return s.deps.Tx.RunTx(ctx, statusWrite, func(txCtx context.Context) error {
		if err := s.deps.Workflows.UpdateWorkflowStatus(txCtx, id, status); err != nil {
			return err
		}
		wf, err := s.deps.Workflows.LoadWorkflow(txCtx, id)
		if err != nil {
			return err
		}
		if wf.ChatID == "" {
			return nil // no chat association
		}
		return s.deps.Activity.EmitChatActivityIfChanged(txCtx, wf.ChatID)
	})
}

// EnsureWorkflowRunning is a lightweight idempotent check: if the workflow
// is not already Running, transition it to Running and emit an activity event.
// Designed to be called from the activity wrapper so that any Temporal activity
// execution automatically flips the chat into the active state.
// Returns quickly with no DB writes when the workflow is already Running. A
// status written between the read and the write wins: it is newer than what
// was corrected here.
func (s *service) EnsureWorkflowRunning(ctx context.Context, workflowID, chatID string) {
	if workflowID == "" {
		return
	}
	wf, err := s.deps.Workflows.LoadWorkflow(ctx, workflowID)
	if err != nil || wf == nil {
		return // Workflow not tracked yet (WorkflowStatus "started" hasn't fired)
	}
	if wf.Status.State == core.WorkflowStateActive {
		return // Fast path — already active, nothing to do
	}
	if wf.Status.StopReason == core.StopReasonPaused {
		return // Paused is a deliberate user action — don't override it
	}

	logging.InfoContext(ctx, "[EnsureWorkflowRunning] Workflow not marked active, correcting",
		"workflowID", workflowID,
		"chatID", chatID,
		"currentStatus", wf.Status.Label(),
	)
	err = s.deps.Tx.RunTx(ctx, statusWrite, func(txCtx context.Context) error {
		swapped, err := s.deps.Workflows.CompareAndSwapWorkflowStatus(txCtx, workflowID, core.Active(), wf.Status)
		if err != nil || !swapped || wf.ChatID == "" {
			return err
		}
		return s.deps.Activity.EmitChatActivityIfChanged(txCtx, wf.ChatID)
	})
	if err != nil {
		logging.WarnContext(ctx, "[EnsureWorkflowRunning] Failed to update workflow status",
			"workflowID", workflowID,
			"error", err,
		)
	}
}

// CascadeTerminalStatusToDescendants moves every running/paused descendant
// workflow record owned by a parent to the terminal status the parent itself
// reached. Called when a workflow ends, to drain the children (spawn
// children, thread records, etc.) that are still running or paused. The
// caller passes what actually happened: a descendant of a cancelled run is
// cancelled, not completed, and a supervision surface that counts completed
// units must not be handed a terminated subtree to count.
func (s *service) CascadeTerminalStatusToDescendants(ctx context.Context, parentWorkflowID string, reason core.WorkflowStopReason) error {
	return s.deps.Workflows.CascadeTerminalStatusToDescendants(ctx, parentWorkflowID, reason)
}

// ReapOrphanedWorkflowDescendants ends every running/paused workflow whose
// parent is already terminal — at the terminal ancestor's own status — and
// returns the rows it moved. The backstop for a write path that reached
// a terminal status without cascading (every TerminateWorkflow path does: a
// hard kill skips the workflow's own completion handler). Nothing else
// revisits those rows — the reconciler skips workflows with a parent_id — so
// without this they are reported as running forever.
func (s *service) ReapOrphanedWorkflowDescendants(ctx context.Context) ([]core.ReapedWorkflow, error) {
	return s.deps.Workflows.ReapOrphanedWorkflowDescendants(ctx)
}

// ReviveSubtreeLiveAt is the inverse of the two terminal cascades for a
// subtree that is coming BACK: after a reset-and-replay, every descendant
// workflow row that was live at the reset point returns to active, along with
// the threads those rows own and the root's own thread. Returns how many of
// each it moved.
//
// A resume must revive what it resumes. Sub-agents run INLINE in the root's
// single Temporal execution but own their own rows, so killing the root
// stamped them failed — and replay rebuilds those same sub-agents WITHOUT
// re-running the "started" activity that is the only other write which moves
// a row back to running (it is in the replayed history). Without this call
// the chat resumes with live agents whose rows read failed, and the
// reconciler's stranded-spawn sweep then writes false "the parent had already
// exited" reports against them. Measured: six of each,
// dev-docs/incidents/2026-09-29-reconciler-false-wedge.md.
//
// `at` is the reset point's event time; it is what separates work the new run
// will redo from work it will only replay. Paused rows are out of scope
// (ResumeWorkflowsByChat owns those). See internal/store/workflow_repo_ext.go
// (reviveSubtreeLiveAtSQL) for the predicate and for why both halves are a
// single atomic statement.
func (s *service) ReviveSubtreeLiveAt(ctx context.Context, rootWorkflowID string, at time.Time) (workflowsRevived, threadsRevived int64, err error) {
	if rootWorkflowID == "" {
		return 0, 0, fmt.Errorf("root workflow ID cannot be empty")
	}
	return s.deps.Workflows.ReviveSubtreeLiveAt(ctx, rootWorkflowID, at)
}

// UpdateThreadStatus moves a thread to status. A thread that finished closes
// its pending questions in the same write (see threadEndClosesQuestions).
func (s *service) UpdateThreadStatus(ctx context.Context, threadID string, status core.ThreadStatus, completedAt *time.Time) (*core.Thread, error) {
	if threadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}
	updated, err := s.deps.Threads.UpdateThreadStatus(ctx, threadID, status, completedAt)
	if err != nil || !threadEndClosesQuestions(status) {
		return updated, err
	}
	// A thread that finished has no pending question.
	if err := s.closePendingQuestionsOfThreads(ctx, threadID); err != nil {
		return updated, err
	}
	return updated, nil
}

// ReviveThread moves a terminal thread back to running because a new run has
// started on it, and clears the completed_at of the turn that ended. The
// inverse of CascadeTerminalStatusToThreadSubtree, and the missing half of
// the thread lifecycle: a chat's main thread is reused for every turn, so the
// "started" write that revives the WORKFLOW row must revive the THREAD row
// with it. Without this, every chat from its second turn onward ran with a
// live workflow behind a thread still reading completed — which is what made
// SendAgentMessage refuse a working agent with "This agent has already
// finished". Returns the number of rows moved; 0 means the thread was not
// terminal (a no-op, not an error).
func (s *service) ReviveThread(ctx context.Context, threadID string) (int64, error) {
	if threadID == "" {
		return 0, fmt.Errorf("thread ID cannot be empty")
	}
	return s.deps.Threads.ReviveThread(ctx, threadID)
}

// CascadeTerminalStatusToThreadSubtree closes every thread owned by
// workflowID or any of its descendants to the terminal status the workflow
// subtree just reached — the thread-lifecycle counterpart of
// CascadeTerminalStatusToDescendants. threads.status is otherwise written
// ONLY by ThreadStatusActivity on the live path, so a workflow ending
// abnormally (terminate, reap, any write path that forgets this call) leaves
// its thread at running (2) forever. Measured on the live DB: 288 threads
// stranded this way (see dev-docs/incidents/2026-08-12-spawn-history-cap.md),
// which also makes their own orphaned mailboxes invisible to
// ListThreadsWithOrphanedAgentMessages (it only matches threads already in a
// terminal status). A subtree that completed or was cancelled has its pending
// questions closed with its threads, as UpdateThreadStatus and
// ReapOrphanedThreads do for the same statuses.
//
// It takes the same stop reason the callers pass to
// CascadeTerminalStatusToDescendants — the two calls are meant to travel
// together at every site.
//
// A non-terminal reason (PAUSED) is a no-op: a parked run's threads must keep
// reading as live, or message delivery into them starts being refused.
func (s *service) CascadeTerminalStatusToThreadSubtree(ctx context.Context, workflowID string, reason core.WorkflowStopReason) error {
	if workflowID == "" {
		return fmt.Errorf("workflow ID cannot be empty")
	}
	threadStatus, terminal := core.ThreadStatusForStopReason(reason)
	if !terminal {
		return nil
	}
	if err := s.deps.Threads.CascadeTerminalStatusToThreadSubtree(ctx, workflowID, threadStatus); err != nil {
		return err
	}
	// A subtree that finished closes its questions with its threads.
	if !threadEndClosesQuestions(threadStatus) {
		return nil
	}
	if _, err := s.closePendingQuestionsInWorkflowSubtree(ctx, workflowID); err != nil {
		return err
	}
	return nil
}

// ReapOrphanedThreads ends every running/paused thread whose workflow is
// already terminal, at the workflow's own status, and returns the rows it
// moved. The backstop for a write path that reached a terminal workflow
// status without cascading to the thread — it mirrors
// ReapOrphanedWorkflowDescendants for the same reason.
func (s *service) ReapOrphanedThreads(ctx context.Context) ([]core.ReapedThread, error) {
	reaped, err := s.deps.Threads.ReapOrphanedThreads(ctx)
	if err != nil || len(reaped) == 0 {
		return reaped, err
	}
	// A reaped thread that finished closes its questions with it.
	var threadIDs []string
	for _, t := range reaped {
		if threadEndClosesQuestions(t.Status) {
			threadIDs = append(threadIDs, t.ThreadID)
		}
	}
	if err := s.closePendingQuestionsOfThreads(ctx, threadIDs...); err != nil {
		return reaped, err
	}
	return reaped, nil
}

// A THREAD THAT FINISHED HAS NO PENDING QUESTION.
//
// An ask_user (or ask_question) wait lives in the asking thread's run, so a
// question outlives a thread that finished only as a gate nothing is behind:
// the composer keeps offering it, the chat reads as awaiting input, and an
// answer is signalled into a channel no one reads. The run-end cleanup denied
// the chat's pending approvals but left its questions alone.
//
// So every write that finishes a thread closes the thread's pending questions
// with it — UpdateThreadStatus (the thread's own end), the terminal cascade
// (CascadeTerminalStatusToThreadSubtree), and the reaper's repair
// (ReapOrphanedThreads) — the way the cascade closes the threads themselves:
// in the write, so no write path can forget. Closing is resolving with no
// answer, guarded by status = pending (an answer that got there first is
// kept), and announced on the chat's feed so clients drop the gate.
//
// FAILED is deliberately not an end here (threadEndClosesQuestions). A failed
// run is resumable, and its resume puts the wait back: reset-and-replay
// rebuilds the run parked on the same question, and SendMessage's precise
// resume of a run that died on an unanswered question (resumeFailedQuestion
// Workflow) delivers the user's message as that question's answer — both need
// the row still pending. A stopped sub-agent resumed by a message is the same
// shape. The operator terminate, which starts the chat fresh, voids every
// pending question explicitly (runs.Service.voidPendingQuestions).
//
// An async question (ask_user without blocking: true) is none of this: no wait is behind
// it, so a thread's end leaves it pending. It is an item in the user's inbox,
// and its answer is delivered to the thread as a message, which resumes or
// restarts what it must (research/ASYNC_ASK_USER.md).

// threadEndClosesQuestions reports whether a thread reaching status has
// finished for good, so its pending questions can never be answered.
func threadEndClosesQuestions(status core.ThreadStatus) bool {
	return status == core.ThreadStatusCompleted || status == core.ThreadStatusCancelled
}

// closePendingQuestionsInWorkflowSubtree closes the pending questions of a
// workflow subtree that finished.
func (s *service) closePendingQuestionsInWorkflowSubtree(ctx context.Context, workflowID string) (int, error) {
	closed, err := s.deps.Questions.ClosePendingQuestionsInWorkflowSubtree(ctx, workflowID, nil)
	if err != nil {
		return 0, fmt.Errorf("close pending questions of workflow %s: %w", workflowID, err)
	}
	s.announceClosedQuestions(ctx, closed)
	return len(closed), nil
}

// closePendingQuestionsOfThreads closes the pending questions of threads
// that finished. It returns the error for callers inside a transaction, whose
// statement failure must abort it.
func (s *service) closePendingQuestionsOfThreads(ctx context.Context, threadIDs ...string) error {
	closed, err := s.deps.Questions.ClosePendingQuestionsForThreads(ctx, threadIDs, nil)
	if err != nil {
		return fmt.Errorf("close pending questions of finished threads: %w", err)
	}
	s.announceClosedQuestions(ctx, closed)
	return nil
}

// announceClosedQuestions tells each closed question's chat it is resolved.
// Best-effort: the row is what the gates read; the feed is what clients
// render, and a missed update costs a stale prompt, not a stuck run.
func (s *service) announceClosedQuestions(ctx context.Context, closed []store.ClosedQuestion) {
	chats := make(map[string]bool)
	for _, q := range closed {
		if err := s.deps.Updates.EmitQuestionUpdate(ctx, q.ChatID, core.QuestionUpdate{
			QuestionID: q.ID,
			ChatID:     q.ChatID,
			WorkflowID: q.WorkflowID,
			ThreadID:   q.ThreadID,
			StepID:     q.StepID,
			Status:     "resolved",
		}); err != nil {
			logging.WarnContext(ctx, "Failed to announce a closed question", "questionID", q.ID, "chatID", q.ChatID, "error", err)
		}
		chats[q.ChatID] = true
	}
	for chatID := range chats {
		_ = s.deps.Activity.EmitChatActivityIfChanged(ctx, chatID)
	}
}
