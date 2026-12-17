// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/statuswrite"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowwrite"
)

// workflowWrites is the workflow writes over repo, built as
// rowreads.WorkflowsOf builds them for production (which this package's tests
// cannot import): the repository is the transaction runner and the status
// CAS, statusWrites the subtree cascades, and it announces through the
// repository's own activity and update writers.
func workflowWrites(repo *Repo) workflowwrite.Service {
	svc, err := workflowwrite.New(workflowwrite.Deps{
		Tx:        repo,
		Workflows: store.NewWorkflowExtStore(repo.ORM()),
		Activity:  ChatActivity(repo),
		Statuses:  workflowStatuses{repo: repo, Service: statusWrites(repo)},
		Mailboxes: store.NewAgentMessageExtStore(repo.ORM()),
		Refetch:   repo.UpdateWriter(),
	})
	if err != nil {
		panic(err)
	}
	return svc
}

// workflowStatuses is workflowwrite's Statuses role over repo, as
// rowreads.WorkflowsOf builds it.
type workflowStatuses struct {
	repo *Repo
	statuswrite.Service
}

func (w workflowStatuses) CompareAndSwapWorkflowStatus(ctx context.Context, id string, newStatus, expectedStatus core.WorkflowStatus) (bool, error) {
	return w.repo.CompareAndSwapWorkflowStatus(ctx, id, newStatus, expectedStatus)
}

// statusWrites is the workflow and thread status writes over repo, built as
// rowreads.StatusesOf builds them for production.
func statusWrites(repo *Repo) statuswrite.Service {
	svc, err := statuswrite.New(statuswrite.Deps{
		Tx:        repo,
		Workflows: store.NewWorkflowExtStore(repo.ORM()),
		Threads:   store.NewThreadExtStore(repo.ORM()),
		Questions: store.NewQuestionExtStore(repo.ORM()),
		Activity:  ChatActivity(repo),
		Updates:   repo.UpdateWriter(),
	})
	if err != nil {
		panic(err)
	}
	return svc
}
