// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/statuswrite"
	"github.com/reliant-labs/reliant/internal/store"
)

// Statuses is the status writes of a run's workflow and thread rows
// (internal/statuswrite): a workflow's status, its subtree's terminal
// cascades and reapers, the revivals, and a thread's own status. The run,
// pause, reconciler, chat and workflow-status store roles all name them
// beside forge's handle (orm.Context). Each write runs on the ctx it is given, so
// one inside a transaction joins it; a thread that finishes closes its
// pending questions in the same write. The zero value writes nothing.
type Statuses struct {
	writes    statuswrite.Service
	writesErr error
}

// StatusesOf is the status writes over repo, publishing through the
// test database's publisher (db.TestDB.Pub): the tests' form (production: Publishing).
func StatusesOf(repo *db.TestDB) Statuses {
	if repo == nil {
		return Statuses{}
	}
	return statusesOf(repo, repoPublisher(repo))
}

// statusesOf is the status writes over repo, announcing through activity and
// update writers that publish through pub. A nil repo yields Statuses whose
// every call fails with ErrNoDatabase.
func statusesOf(db orm.Context, pub core.UpdatePublisher) Statuses {
	if noHandle(db) {
		return Statuses{}
	}
	writes, err := statuswrite.NewInstrumented(statuswrite.Deps{
		Tx:        db,
		Workflows: store.NewWorkflowExtStore(db),
		Threads:   store.NewThreadExtStore(db),
		Questions: store.NewQuestionExtStore(db),
		Activity:  activityOver(db, pub),
		Updates:   updatesOver(db, pub),
	})
	return Statuses{writes: writes, writesErr: err}
}

func (s Statuses) service() (statuswrite.Service, error) {
	if s.writesErr != nil {
		return nil, s.writesErr
	}
	if s.writes == nil {
		return nil, ErrNoDatabase
	}
	return s.writes, nil
}

// UpdateWorkflowStatus moves a workflow to status and announces its chat's
// activity.
func (s Statuses) UpdateWorkflowStatus(ctx context.Context, id string, status core.WorkflowStatus) error {
	svc, err := s.service()
	if err != nil {
		return err
	}
	return svc.UpdateWorkflowStatus(ctx, id, status)
}

// EnsureWorkflowRunning moves a workflow that is neither active nor paused
// to active; it does nothing for one already active or paused, or without a
// database.
func (s Statuses) EnsureWorkflowRunning(ctx context.Context, workflowID, chatID string) {
	svc, err := s.service()
	if err != nil {
		return
	}
	svc.EnsureWorkflowRunning(ctx, workflowID, chatID)
}

// CascadeTerminalStatusToDescendants ends a workflow's live descendants at
// the status reason names.
func (s Statuses) CascadeTerminalStatusToDescendants(ctx context.Context, parentWorkflowID string, reason core.WorkflowStopReason) error {
	svc, err := s.service()
	if err != nil {
		return err
	}
	return svc.CascadeTerminalStatusToDescendants(ctx, parentWorkflowID, reason)
}

// ReapOrphanedWorkflowDescendants ends the live workflows whose parent is
// already terminal and returns them.
func (s Statuses) ReapOrphanedWorkflowDescendants(ctx context.Context) ([]core.ReapedWorkflow, error) {
	svc, err := s.service()
	if err != nil {
		return nil, err
	}
	return svc.ReapOrphanedWorkflowDescendants(ctx)
}

// ReviveSubtreeLiveAt returns a subtree's rows that were live at `at` to
// active, reporting how many workflows and threads it moved.
func (s Statuses) ReviveSubtreeLiveAt(ctx context.Context, rootWorkflowID string, at time.Time) (workflowsRevived, threadsRevived int64, err error) {
	svc, err := s.service()
	if err != nil {
		return 0, 0, err
	}
	return svc.ReviveSubtreeLiveAt(ctx, rootWorkflowID, at)
}

// UpdateThreadStatus moves a thread to status, closing its pending questions
// when it finished.
func (s Statuses) UpdateThreadStatus(ctx context.Context, threadID string, status core.ThreadStatus, completedAt *time.Time) (*core.Thread, error) {
	svc, err := s.service()
	if err != nil {
		return nil, err
	}
	return svc.UpdateThreadStatus(ctx, threadID, status, completedAt)
}

// ReviveThread moves a terminal thread back to running; 0 means it was not
// terminal.
func (s Statuses) ReviveThread(ctx context.Context, threadID string) (int64, error) {
	svc, err := s.service()
	if err != nil {
		return 0, err
	}
	return svc.ReviveThread(ctx, threadID)
}

// CascadeTerminalStatusToThreadSubtree ends the threads of a workflow's
// subtree at the status reason names, closing their pending questions when
// they finished.
func (s Statuses) CascadeTerminalStatusToThreadSubtree(ctx context.Context, workflowID string, reason core.WorkflowStopReason) error {
	svc, err := s.service()
	if err != nil {
		return err
	}
	return svc.CascadeTerminalStatusToThreadSubtree(ctx, workflowID, reason)
}

// ReapOrphanedThreads ends the live threads whose workflow is already
// terminal and returns them.
func (s Statuses) ReapOrphanedThreads(ctx context.Context) ([]core.ReapedThread, error) {
	svc, err := s.service()
	if err != nil {
		return nil, err
	}
	return svc.ReapOrphanedThreads(ctx)
}
