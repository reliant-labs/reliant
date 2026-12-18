// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/dblock"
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

// HandledNodeFailure is a node of an ended run whose last attempt failed.
type HandledNodeFailure = store.HandledNodeFailure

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
