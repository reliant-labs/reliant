// Copyright (c) 2025 Reliant Labs
package db

import (
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/statuswrite"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowwrite"
)

// workflowWrites is the workflow writes over repo, built as
// rowreads.WorkflowsOf builds them for production (which this package's tests
// cannot import): the repository is the transaction runner, statusWrites the
// subtree cascades, and it announces through the repository's own activity
// and update writers.
func workflowWrites(repo *TestDB) workflowwrite.Service {
	svc, err := workflowwrite.New(workflowwrite.Deps{
		Tx:        repo,
		Workflows: store.NewWorkflowExtStore(repo.ORM()),
		Activity:  ChatActivity(repo),
		Statuses:  statusWrites(repo),
		Mailboxes: store.NewAgentMessageExtStore(repo.ORM()),
		Refetch:   chatupdates.Over(repo),
	})
	if err != nil {
		panic(err)
	}
	return svc
}

// statusWrites is the workflow and thread status writes over repo, built as
// rowreads.StatusesOf builds them for production.
func statusWrites(repo *TestDB) statuswrite.Service {
	svc, err := statuswrite.New(statuswrite.Deps{
		Tx:        repo,
		Workflows: store.NewWorkflowExtStore(repo.ORM()),
		Threads:   store.NewThreadExtStore(repo.ORM()),
		Questions: store.NewQuestionExtStore(repo.ORM()),
		Activity:  ChatActivity(repo),
		Updates:   chatupdates.Over(repo),
	})
	if err != nil {
		panic(err)
	}
	return svc
}
