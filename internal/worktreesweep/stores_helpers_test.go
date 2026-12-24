package worktreesweep

import (
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// stores is the sweep's store over a real repository, as the composition root
// wires it: the shared row reads (rowreads) and the worktree rows' ext store.
func stores(repo *db.TestDB) Stores {
	return NewStores(rowreads.WithRepo(repo), store.NewWorktreeExtStore(repo.ORM()))
}
