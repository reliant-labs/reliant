// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowdrafts"
)

// ==================== Chats ====================

func (r *Repo) CreateChat(ctx context.Context, chat *Chat) error {
	if chat == nil {
		return fmt.Errorf("chat cannot be nil")
	}
	return store.InsertChat(ctx, r.ORM(), chat)
}

func (r *Repo) UpdateChat(ctx context.Context, chat *Chat) error {
	if chat == nil {
		return fmt.Errorf("chat cannot be nil")
	}
	if chat.ID == "" {
		return fmt.Errorf("chat ID cannot be empty")
	}
	return store.SaveChat(ctx, r.ORM(), chat)
}

func (r *Repo) DeleteChat(ctx context.Context, id string) error {
	if id == "" {
		return fmt.Errorf("chat ID cannot be empty")
	}
	return store.RemoveChat(ctx, r.ORM(), id)
}

// ==================== Messages ====================

// CreateMessage creates a message record in the database.
//
// WARNING: Prefer messagewrite.Service.SaveMessageToThread for most use cases outside workflow activities,
// and CreateNumberedMessage for a message you build yourself. This low-level
// function writes the Ordinal and Seq you set, which must come from
// AllocateMessageOrder (never from the highest number already written); it
// raises the counters to them, so a counter is never behind a row.
func (r *Repo) CreateMessage(ctx context.Context, msg *Message) error {
	if msg == nil {
		return fmt.Errorf("message cannot be nil")
	}
	if msg.ID == "" {
		return fmt.Errorf("message ID cannot be empty")
	}
	if msg.ChatID == "" {
		return fmt.Errorf("message ChatID cannot be empty")
	}
	// One transaction: the insert raises the ordinal and seq counters to the
	// row's numbers, and the two must not land apart.
	return r.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		return store.InsertMessage(ctx, r.ORM(), msg)
	})
}

// CreateMessageOnce creates a message record unless a row already holds its id,
// and reports which happened. Unlike CreateMessageIfNotExists the caller is
// told, because a caller that lost the race must not go on to write the rest
// of the message (content blocks, the chat_update) a second time.
//
// WARNING: Same caveats as CreateMessage - prefer messagewrite.Service.SaveMessageToThreadOnce.
func (r *Repo) CreateMessageOnce(ctx context.Context, msg *Message) (bool, error) {
	if msg == nil {
		return false, fmt.Errorf("message cannot be nil")
	}
	if msg.ID == "" {
		return false, fmt.Errorf("message ID cannot be empty")
	}
	if msg.ChatID == "" {
		return false, fmt.Errorf("message ChatID cannot be empty")
	}
	var created bool
	err := r.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		var err error
		created, err = store.InsertMessageOnce(ctx, r.ORM(), msg)
		return err
	})
	return created, err
}

// AllocateMessageOrder takes the next ordinal of threadID and the next seq of
// chatID from their counters (store.AllocateMessageOrder), for a message the
// caller writes with CreateMessage. In the caller's transaction the numbers
// follow commit order and a rollback returns them; outside one they are spent
// as soon as they are taken.
func (r *Repo) AllocateMessageOrder(ctx context.Context, threadID, chatID string) (ordinal, seq int64, err error) {
	if threadID == "" {
		return 0, 0, fmt.Errorf("thread ID cannot be empty")
	}
	if chatID == "" {
		return 0, 0, fmt.Errorf("chat ID cannot be empty")
	}
	err = r.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		ordinal, seq, err = store.AllocateMessageOrder(ctx, r.ORM(), threadID, chatID)
		return err
	})
	return ordinal, seq, err
}

// CreateNumberedMessage writes msg as the next message of its thread and chat:
// it allocates msg.Ordinal and msg.Seq (AllocateMessageOrder) and inserts the
// row in one transaction, joining the caller's when ctx carries one. It is
// how a writer outside SaveMessageAtomic and SaveMessageToThread (a repair, a
// denial) appends a message it builds itself.
func (r *Repo) CreateNumberedMessage(ctx context.Context, msg *Message) error {
	if msg == nil {
		return fmt.Errorf("message cannot be nil")
	}
	return r.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		ordinal, seq, err := r.AllocateMessageOrder(ctx, msg.ThreadID, msg.ChatID)
		if err != nil {
			return err
		}
		msg.Ordinal, msg.Seq = ordinal, seq
		return r.CreateMessage(ctx, msg)
	})
}

// ==================== Content Blocks ====================

func (r *Repo) CreateContentBlock(ctx context.Context, block *MessageContentBlock) error {
	if block == nil {
		return fmt.Errorf("content block cannot be nil")
	}
	if block.ID == "" {
		return fmt.Errorf("content block ID cannot be empty")
	}
	if block.MessageID == "" {
		return fmt.Errorf("content block MessageID cannot be empty")
	}
	return store.InsertContentBlock(ctx, r.ORM(), block)
}

// DeleteMessage deletes a message and cascades to content blocks (ON DELETE CASCADE)
func (r *Repo) DeleteMessage(ctx context.Context, messageID string) error {
	if messageID == "" {
		return fmt.Errorf("message ID cannot be empty")
	}
	return store.RemoveMessage(ctx, r.ORM(), messageID)
}

// ==================== Approval Methods ====================

// ErrDaemonOwnedByAnotherUser is returned when a daemon write names an id whose
// row (or attachment) already belongs to a different user. Ownership is
// immutable once the row exists.
var ErrDaemonOwnedByAnotherUser = svcerr.PermissionDenied("daemon is owned by another user")

// ErrDaemonRequiresBoundToken is returned when an unbound write (a daemon
// connecting with a login token) names an id its owner's row reserves for
// daemon-bound credentials (Daemon.RequiresBoundToken).
var ErrDaemonRequiresBoundToken = svcerr.PermissionDenied("daemon id is reserved for daemon-bound credentials")

// TryAdvisoryLock takes dblock's session-level lock on key from the session
// pool (SessionPool).
//
// Only worktreesweep still reaches it through the repository, as its Store's
// leader election; every other job takes its lock from a dblock.Locker. It goes
// when the sweeper takes a Locker of its own.
func (r *Repo) TryAdvisoryLock(ctx context.Context, key int64) (func(), bool, error) {
	locker, err := dblock.NewInstrumented(dblock.Deps{Sessions: r.sessionPool()})
	if err != nil {
		return nil, false, err
	}
	return locker.TryLock(ctx, dblock.Key(key))
}

// SessionPool is the pool a caller that needs a Postgres session to itself
// takes its connection from: DatabaseConfig.DirectURL's pool when the main pool
// is transaction-pooled, the main pool otherwise.
func (r *Repo) SessionPool() *sql.DB { return r.sessionPool() }

// ==================== Background Process Output ====================

// ==================== Workflows ====================

// workflowStatusWrite is the transaction a workflow status write runs in when
// its caller has none. READ COMMITTED is enough: each write is ONE UPDATE of
// one row by id, and the read that follows only finds the chat to announce,
// after the commit. SERIALIZABLE
// added nothing to that and made every status write a party to predicate-lock
// conflicts with whatever else was inserting workflows, so under load a run's
// status writes (its launch's mark-active, its terminal status) failed with
// SQLSTATE 40001. Called inside a caller's transaction, they join it.
var workflowStatusWrite = orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts)

func (r *Repo) UpdateWorkflowStatus(ctx context.Context, id string, status WorkflowStatus) error {
	return r.RunTx(ctx, workflowStatusWrite, func(txCtx context.Context) error {
		if err := store.UpdateWorkflowStatus(txCtx, r.ORM(), id, status); err != nil {
			return err
		}
		wf, err := store.LoadWorkflow(txCtx, r.ORM(), id)
		if err != nil {
			return err
		}
		if wf.ChatID == "" {
			return nil // no chat association
		}
		return r.emitChatActivityIfChanged(txCtx, wf.ChatID)
	})
}

// HandledNodeFailure is a node of an ended run whose last attempt failed.
type HandledNodeFailure = store.HandledNodeFailure

// EnsureWorkflowRunning is a lightweight idempotent check: if the workflow
// is not already Running, transition it to Running and emit an activity event.
// Designed to be called from the activity wrapper so that any Temporal activity
// execution automatically flips the chat into the active state.
// Returns quickly with no DB writes when the workflow is already Running.
func (r *Repo) EnsureWorkflowRunning(ctx context.Context, workflowID, chatID string) {
	if workflowID == "" {
		return
	}
	wf, err := store.LoadWorkflow(ctx, r.ORM(), workflowID)
	if err != nil || wf == nil {
		return // Workflow not tracked yet (WorkflowStatus "started" hasn't fired)
	}
	if wf.Status.State == WorkflowStateActive {
		return // Fast path — already active, nothing to do
	}
	if wf.Status.StopReason == StopReasonPaused {
		return // Paused is a deliberate user action — don't override it
	}

	logging.InfoContext(ctx, "[EnsureWorkflowRunning] Workflow not marked active, correcting",
		"workflowID", workflowID,
		"chatID", chatID,
		"currentStatus", wf.Status.Label(),
	)
	if err := r.UpdateWorkflowStatus(ctx, workflowID, Active()); err != nil {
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
func (r *Repo) CascadeTerminalStatusToDescendants(ctx context.Context, parentWorkflowID string, reason WorkflowStopReason) error {
	return store.CascadeTerminalStatusToDescendants(ctx, r.ORM(), parentWorkflowID, reason)
}

// ReapOrphanedWorkflowDescendants ends every running/paused workflow whose
// parent is already terminal — at the terminal ancestor's own status — and
// returns the rows it moved. The backstop for a write path that reached
// a terminal status without cascading (every TerminateWorkflow path does: a
// hard kill skips the workflow's own completion handler). Nothing else
// revisits those rows — the reconciler skips workflows with a parent_id — so
// without this they are reported as running forever.
func (r *Repo) ReapOrphanedWorkflowDescendants(ctx context.Context) ([]ReapedWorkflow, error) {
	return store.ReapOrphanedWorkflowDescendants(ctx, r.ORM())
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
func (r *Repo) ReviveSubtreeLiveAt(ctx context.Context, rootWorkflowID string, at time.Time) (workflowsRevived, threadsRevived int64, err error) {
	if rootWorkflowID == "" {
		return 0, 0, fmt.Errorf("root workflow ID cannot be empty")
	}
	return store.ReviveSubtreeLiveAt(ctx, r.ORM(), rootWorkflowID, at)
}

// ==================== Triggers ====================
//
// Every method here delegates to internal/store over r.ORM(), which joins the
// transaction ctx carries — so they pick up an ambient RunTx transaction
// automatically. That is what lets the launcher write the trigger event row in
// the SAME transaction as the chat it launches: either both commit or neither
// does, and there is no window where a chat exists with nothing recording why.

// OrgRead is the org a write's decision read from one row (store.OrgRead):
// the write re-checks it under its owner's org lock.
type OrgRead = store.OrgRead

// ErrOrgChanged refuses a write whose org decision a backfill changed before
// it committed (store.ErrOrgChanged).
var ErrOrgChanged = store.ErrOrgChanged

// LockUserOrgs takes userID's org lock for the rest of the surrounding
// transaction and re-checks each read (store.LockUserOrgs). Call it inside a
// transaction, before any row lock of it.
func (r *Repo) LockUserOrgs(ctx context.Context, userID string, reads ...OrgRead) error {
	return store.LockUserOrgs(ctx, r.ORM(), userID, reads...)
}

// LockUserOrgsShared is LockUserOrgs in shared mode
// (store.LockUserOrgsShared): it excludes the backfill, the moves and every
// exclusive holder, but not another shared one.
func (r *Repo) LockUserOrgsShared(ctx context.Context, userID string, reads ...OrgRead) error {
	return store.LockUserOrgsShared(ctx, r.ORM(), userID, reads...)
}

// ==================== Threads ====================
// First-class entity for thread hierarchy and fork relationships

// CreateThread inserts the thread. Thread.Origin (main/spawn/fork/node) is a
// stored column, not re-derived
// at read time from a workflow row's spawned_by_node_id sentinel -- see
// core.ThreadOrigin and 20260729000000_add_origin_to_threads.sql.
func (r *Repo) CreateThread(ctx context.Context, thread *Thread) (*Thread, error) {
	if thread == nil {
		return nil, fmt.Errorf("thread cannot be nil")
	}
	if thread.ID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}
	if thread.ChatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	return store.InsertThread(ctx, r.ORM(), thread)
}

func (r *Repo) GetRootThread(ctx context.Context, chatID string) (*Thread, error) {
	if chatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	return store.GetRootThread(ctx, r.ORM(), chatID)
}

func (r *Repo) GetThreadWithParent(ctx context.Context, id string) (*Thread, *string, error) {
	if id == "" {
		return nil, nil, fmt.Errorf("thread ID cannot be empty")
	}
	return store.GetThreadWithParent(ctx, r.ORM(), id)
}

func (r *Repo) ListThreadsByConversation(ctx context.Context, chatID string) ([]*Thread, error) {
	if chatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	return store.ListThreadsByConversation(ctx, r.ORM(), chatID)
}

func (r *Repo) UpdateThreadWorkflow(ctx context.Context, threadID, workflowID string) (*Thread, error) {
	if threadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}
	return store.UpdateThreadWorkflow(ctx, r.ORM(), threadID, workflowID)
}

func (r *Repo) UpdateThreadStatus(ctx context.Context, threadID string, status ThreadStatus, completedAt *time.Time) (*Thread, error) {
	if threadID == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}
	updated, err := store.UpdateThreadStatus(ctx, r.ORM(), threadID, status, completedAt)
	if err != nil || !threadEndClosesQuestions(status) {
		return updated, err
	}
	// A thread that finished has no pending question (question_close.go).
	if err := r.closePendingQuestionsOfThreads(ctx, threadID); err != nil {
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
func (r *Repo) ReviveThread(ctx context.Context, threadID string) (int64, error) {
	if threadID == "" {
		return 0, fmt.Errorf("thread ID cannot be empty")
	}
	return store.ReviveThread(ctx, r.ORM(), threadID)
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
// questions closed with its threads (question_close.go), as
// UpdateThreadStatus and ReapOrphanedThreads do for the same statuses.
//
// It takes the same stop reason the callers pass to
// CascadeTerminalStatusToDescendants — the two calls are meant to travel
// together at every site.
//
// A non-terminal reason (PAUSED) is a no-op: a parked run's threads must keep
// reading as live, or message delivery into them starts being refused.
func (r *Repo) CascadeTerminalStatusToThreadSubtree(ctx context.Context, workflowID string, reason WorkflowStopReason) error {
	if workflowID == "" {
		return fmt.Errorf("workflow ID cannot be empty")
	}
	threadStatus, terminal := core.ThreadStatusForStopReason(reason)
	if !terminal {
		return nil
	}
	if err := store.CascadeTerminalStatusToThreadSubtree(ctx, r.ORM(), workflowID, threadStatus); err != nil {
		return err
	}
	// A subtree that finished closes its questions with its threads
	// (question_close.go).
	if !threadEndClosesQuestions(threadStatus) {
		return nil
	}
	if _, err := r.closePendingQuestionsInWorkflowSubtree(ctx, workflowID); err != nil {
		return err
	}
	return nil
}

// ReapOrphanedThreads ends every running/paused thread whose workflow is
// already terminal, at the workflow's own status, and returns the rows it
// moved. The backstop for a write path that reached a terminal workflow
// status without cascading to the thread — it mirrors
// ReapOrphanedWorkflowDescendants for the same reason.
func (r *Repo) ReapOrphanedThreads(ctx context.Context) ([]ReapedThread, error) {
	reaped, err := store.ReapOrphanedThreads(ctx, r.ORM())
	if err != nil || len(reaped) == 0 {
		return reaped, err
	}
	// A reaped thread that finished closes its questions with it
	// (question_close.go).
	var threadIDs []string
	for _, t := range reaped {
		if threadEndClosesQuestions(t.Status) {
			threadIDs = append(threadIDs, t.ThreadID)
		}
	}
	if err := r.closePendingQuestionsOfThreads(ctx, threadIDs...); err != nil {
		return reaped, err
	}
	return reaped, nil
}

// ==================== Workflow Drafts ==
// User-owned workflows available across all projects. Every write and every
// scoped read lives in internal/workflowdrafts; the methods below are the few
// that code outside this package's migration still calls through the Repo.

// ErrWorkflowSlugTaken reports that the owner already has a workflow with the
// slug (workflowdrafts.ErrSlugTaken).
var ErrWorkflowSlugTaken = workflowdrafts.ErrSlugTaken

// ErrWorkflowDraftVersionConflict reports that a draft was written since the
// version the caller read (workflowdrafts.ErrVersionConflict).
var ErrWorkflowDraftVersionConflict = workflowdrafts.ErrVersionConflict

// WorkflowDraftsBySlug is one user's drafts of a set of slugs
// (workflowdrafts.DraftsBySlug).
type WorkflowDraftsBySlug = workflowdrafts.DraftsBySlug

// ==================== Workflow Scenario Repository ====================

func (r *Repo) CreateWorkflowScenario(ctx context.Context, scenario *WorkflowScenario) error {
	if scenario == nil {
		return fmt.Errorf("scenario cannot be nil")
	}
	return store.InsertWorkflowScenario(ctx, r.ORM(), scenario)
}

func (r *Repo) GetWorkflowScenario(ctx context.Context, id string) (*WorkflowScenario, error) {
	return store.FindWorkflowScenario(ctx, r.ORM(), id)
}

func (r *Repo) ListWorkflowScenariosByDraft(ctx context.Context, workflowDraftID string) ([]*WorkflowScenario, error) {
	return store.ListDraftWorkflowScenarios(ctx, r.ORM(), workflowDraftID)
}

func (r *Repo) UpdateWorkflowScenarioResult(ctx context.Context, id string, status string, result string) error {
	return store.RecordWorkflowScenarioResult(ctx, r.ORM(), id, status, result)
}

func (r *Repo) DeleteWorkflowScenario(ctx context.Context, id string) error {
	return store.RemoveWorkflowScenario(ctx, r.ORM(), id)
}

// ==================== Helper Functions ====================

// generateID generates a new UUID string
func generateID() string {
	return uuid.New().String()
}
