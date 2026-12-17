// Copyright (c) 2025 Reliant Labs
package db

import (
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowwrite"
)

// workflowWrites is the workflow writes over repo, built as
// rowreads.WorkflowsOf builds them for production (which this package's tests
// cannot import): the repository is the transaction runner and the status
// cascades, and announces through its own activity and update writers.
func workflowWrites(repo *Repo) workflowwrite.Service {
	svc, err := workflowwrite.New(workflowwrite.Deps{
		Tx:        repo,
		Workflows: store.NewWorkflowExtStore(repo.ORM()),
		Activity:  ChatActivity(repo),
		Statuses:  repo,
		Mailboxes: store.NewAgentMessageExtStore(repo.ORM()),
		Refetch:   repo.UpdateWriter(),
	})
	if err != nil {
		panic(err)
	}
	return svc
}
