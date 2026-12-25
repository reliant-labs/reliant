package runtime

import (
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
)

// durableRepo is a real repository and its spawn tree as one durableResumeSource.
type durableRepo struct {
	*db.TestDB
	store.ToolCallExtStore
	store.ToolCallResultExtStore
	catalogpin.Service
	rowreads.Workflows
}

func withSpawnTree(repo *db.TestDB) durableRepo {
	pins, err := catalogpin.New(catalogpin.Deps{DB: repo.ORM()})
	if err != nil {
		panic(err)
	}
	return durableRepo{TestDB: repo, ToolCallExtStore: store.NewToolCallExtStore(repo.ORM()), ToolCallResultExtStore: store.NewToolCallResultExtStore(repo.ORM()), Service: pins, Workflows: rowreads.WorkflowsOf(repo)}
}
