package writeledger_test

import (
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
	"github.com/reliant-labs/reliant/internal/store"
)

// ledgerOf is the write ledger over repo's database.
func ledgerOf(repo *db.TestDB) *writeledger.Ledger {
	return writeledger.NewLedger(store.NewIntegrationWriteExtStore(repo.ORM()))
}

// workflowsOf is the run reader over repo's database.
func workflowsOf(repo *db.TestDB) store.WorkflowExtStore {
	return store.NewWorkflowExtStore(repo.ORM())
}
