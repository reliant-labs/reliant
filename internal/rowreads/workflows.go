// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowwrite"
)

// Workflows is the workflow rows, their resume checkpoints, and the workflow
// writes that announce a chat's activity. The chat, run, trigger, runs,
// pause, thread, spawn-stop and reconciler store roles all name them beside
// forge's handle (orm.Context). The reads run on the ctx they are given, so a read
// inside a transaction joins it; the writes are internal/workflowwrite's, over
// the repository's transactions, status cascades and update publishers. The
// zero value reads and writes nothing.
type Workflows struct {
	workflows   store.WorkflowExtStore
	checkpoints store.WorkflowCheckpointExtStore
	writes      workflowwrite.Service
	writesErr   error
}

// WorkflowsOf is the workflow rows over repo, publishing through the
// test database's publisher (db.TestDB.Pub): the tests' form (production:
// WorkflowsPublishing, or Publishing for the whole Repo).
func WorkflowsOf(repo *db.TestDB) Workflows {
	if repo == nil {
		return Workflows{}
	}
	return WorkflowsPublishing(repo, repoPublisher(repo))
}

// WorkflowsPublishing is the workflow rows over db, announcing through pub.
// A nil db yields a Workflows whose every call fails with ErrNoDatabase.
func WorkflowsPublishing(db orm.Context, pub core.UpdatePublisher) Workflows {
	if noHandle(db) {
		return Workflows{}
	}
	writes, err := workflowwrite.NewInstrumented(workflowwrite.Deps{
		Tx:        db,
		Workflows: store.NewWorkflowExtStore(db),
		Activity:  activityOver(db, pub),
		Statuses:  statusesOf(db, pub),
		Mailboxes: store.NewAgentMessageExtStore(db),
		Refetch:   updatesOver(db, pub),
	})
	return Workflows{
		workflows:   store.NewWorkflowExtStore(db),
		checkpoints: store.NewWorkflowCheckpointExtStore(db),
		writes:      writes,
		writesErr:   err,
	}
}

// GetWorkflowByThread is the chat's workflow that runs thread, or nil.
func (w Workflows) GetWorkflowByThread(ctx context.Context, chatID, thread string) (*core.Workflow, error) {
	if w.workflows == nil {
		return nil, ErrNoDatabase
	}
	return w.workflows.FindWorkflowByThread(ctx, chatID, thread)
}

// ListWorkflowsByChat lists every workflow of the chat.
func (w Workflows) ListWorkflowsByChat(ctx context.Context, chatID string) ([]*core.Workflow, error) {
	if w.workflows == nil {
		return nil, ErrNoDatabase
	}
	return w.workflows.ListChatWorkflows(ctx, chatID)
}

// ListChildWorkflows lists the workflows whose parent is parentID.
func (w Workflows) ListChildWorkflows(ctx context.Context, parentID string) ([]*core.Workflow, error) {
	if w.workflows == nil {
		return nil, ErrNoDatabase
	}
	return w.workflows.ListChildWorkflows(ctx, parentID)
}

// ListRootWorkflows is a chat's root workflows, newest first.
func (w Workflows) ListRootWorkflows(ctx context.Context, chatID string) ([]*core.Workflow, error) {
	if w.workflows == nil {
		return nil, ErrNoDatabase
	}
	return w.workflows.ListRootWorkflows(ctx, chatID)
}

// ListStrandedWorkflowStarts is the PENDING roots whose launch committed
// before cutoff and whose start was never recorded as failed (see
// store.ListStrandedWorkflowStarts).
func (w Workflows) ListStrandedWorkflowStarts(ctx context.Context, cutoff time.Time, limit int) ([]*core.Workflow, error) {
	if w.workflows == nil {
		return nil, ErrNoDatabase
	}
	return w.workflows.ListStrandedWorkflowStarts(ctx, cutoff, limit)
}

// ListWorkflowsByStatus lists every workflow in status.
func (w Workflows) ListWorkflowsByStatus(ctx context.Context, status core.WorkflowStatus) ([]*core.Workflow, error) {
	if w.workflows == nil {
		return nil, ErrNoDatabase
	}
	return w.workflows.ListWorkflowsByStatus(ctx, status)
}

// GetWorkflowCheckpoint returns the recorded resume position for a workflow
// ID (the last top-level node entered, and the loop iteration for a loop
// node), or (nil, nil) when no checkpoint exists.
func (w Workflows) GetWorkflowCheckpoint(ctx context.Context, workflowID string) (*core.WorkflowCheckpoint, error) {
	if w.checkpoints == nil {
		return nil, ErrNoDatabase
	}
	return w.checkpoints.LoadWorkflowCheckpoint(ctx, workflowID)
}

// DeleteWorkflowCheckpoint drops a workflow's resume position.
func (w Workflows) DeleteWorkflowCheckpoint(ctx context.Context, workflowID string) error {
	if w.checkpoints == nil {
		return ErrNoDatabase
	}
	return w.checkpoints.ClearWorkflowCheckpoint(ctx, workflowID)
}

func (w Workflows) service() (workflowwrite.Service, error) {
	if w.writesErr != nil {
		return nil, w.writesErr
	}
	if w.writes == nil {
		return nil, ErrNoDatabase
	}
	return w.writes, nil
}

// CreateWorkflow inserts the workflow row unless its id is already recorded,
// and announces its chat's activity.
func (w Workflows) CreateWorkflow(ctx context.Context, workflow *core.Workflow) error {
	svc, err := w.service()
	if err != nil {
		return err
	}
	return svc.CreateWorkflow(ctx, workflow)
}

// StartCompaction records that a chat's compaction is starting.
func (w Workflows) StartCompaction(ctx context.Context, workflow *core.Workflow) error {
	svc, err := w.service()
	if err != nil {
		return err
	}
	return svc.StartCompaction(ctx, workflow)
}

// AbandonFailedWorkflowStart stops a PENDING root whose start is recorded as
// failed; false means it is not stranded (any more).
func (w Workflows) AbandonFailedWorkflowStart(ctx context.Context, id string) (bool, error) {
	svc, err := w.service()
	if err != nil {
		return false, err
	}
	return svc.AbandonFailedWorkflowStart(ctx, id)
}

// PauseRunningWorkflowsByChat pauses the chat's running workflows.
func (w Workflows) PauseRunningWorkflowsByChat(ctx context.Context, chatID string) error {
	svc, err := w.service()
	if err != nil {
		return err
	}
	return svc.PauseRunningWorkflowsByChat(ctx, chatID)
}

// ResumeWorkflowsByChat resumes the chat's paused workflows.
func (w Workflows) ResumeWorkflowsByChat(ctx context.Context, chatID string) error {
	svc, err := w.service()
	if err != nil {
		return err
	}
	return svc.ResumeWorkflowsByChat(ctx, chatID)
}

// CompareAndSwapWorkflowStatus moves a workflow to newStatus only while it is
// in expectedStatus, reporting whether it moved, and announces its chat's
// activity when it did.
func (w Workflows) CompareAndSwapWorkflowStatus(ctx context.Context, id string, newStatus, expectedStatus core.WorkflowStatus) (bool, error) {
	svc, err := w.service()
	if err != nil {
		return false, err
	}
	return svc.CompareAndSwapWorkflowStatus(ctx, id, newStatus, expectedStatus)
}

// MarkWorkflowStartFailed records that a PENDING workflow's start attempt
// failed (Workflow.StartFailedAt). It announces nothing: the row is still
// PENDING, so whether the chat is busy has not changed.
func (w Workflows) MarkWorkflowStartFailed(ctx context.Context, id string) (bool, error) {
	if w.workflows == nil {
		return false, ErrNoDatabase
	}
	return w.workflows.MarkWorkflowStartFailed(ctx, id)
}

// ClaimWorkflowStart clears a PENDING workflow's failed-start stamp before a
// retry of its start, reporting whether it is still PENDING (see
// store.ClaimWorkflowStart).
func (w Workflows) ClaimWorkflowStart(ctx context.Context, id string) (bool, error) {
	if w.workflows == nil {
		return false, ErrNoDatabase
	}
	return w.workflows.ClaimWorkflowStart(ctx, id)
}

// UpdateWorkflowName renames a workflow that has not started yet; it fails
// when the workflow does not exist or has left PENDING
// (store.RenamePendingWorkflow).
func (w Workflows) UpdateWorkflowName(ctx context.Context, id string, workflowName string) error {
	if w.workflows == nil {
		return ErrNoDatabase
	}
	return w.workflows.RenamePendingWorkflow(ctx, id, workflowName)
}

// ResolveUnreadMail marks what is still queued for a cancelled run's thread
// undelivered and tells the chat's clients.
func (w Workflows) ResolveUnreadMail(ctx context.Context, chatID, threadID string) error {
	svc, err := w.service()
	if err != nil {
		return err
	}
	return svc.ResolveUnreadMail(ctx, chatID, threadID)
}

// CancelStoppedSpawn cancels a stopped spawn's workflow with its subtree in
// one commit, reporting whether the row moved.
func (w Workflows) CancelStoppedSpawn(ctx context.Context, workflowID string) (bool, error) {
	svc, err := w.service()
	if err != nil {
		return false, err
	}
	return svc.CancelStoppedSpawn(ctx, workflowID)
}
