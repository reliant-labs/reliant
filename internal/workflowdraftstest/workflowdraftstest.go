// Package workflowdraftstest builds the workflow-drafts service over a test
// database.
package workflowdraftstest

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowdrafts"
)

// New is the workflow-drafts service over repo's database, transactions and
// user updates.
func New(t testing.TB, repo *db.Repo) workflowdrafts.Service {
	t.Helper()
	return NewWithTx(t, repo, repo)
}

// NewWithTx is New opening its transactions through tx, for a test that
// counts them (dbtest.CountTx).
func NewWithTx(t testing.TB, repo *db.Repo, tx workflowdrafts.TxRunner) workflowdrafts.Service {
	t.Helper()
	svc, err := workflowdrafts.NewInstrumented(workflowdrafts.Deps{
		Tx:      tx,
		Locks:   locks.NewFromORM(repo.ORM()),
		Updates: chatupdates.Over(repo),
		Drafts:  store.NewWorkflowDraftExtStore(repo.ORM()),
	})
	if err != nil {
		t.Fatalf("workflowdraftstest.New: %v", err)
	}
	return svc
}
