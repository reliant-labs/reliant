package runtime

import (
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
)

// durableRepo is a real repository and its spawn tree as one durableResumeSource.
type durableRepo struct {
	*db.Repo
	store.ToolCallExtStore
	catalogpin.Service
}

func withSpawnTree(repo *db.Repo) durableRepo {
	pins, err := catalogpin.New(catalogpin.Deps{DB: repo.ORM()})
	if err != nil {
		panic(err)
	}
	return durableRepo{Repo: repo, ToolCallExtStore: store.NewToolCallExtStore(repo.ORM()), Service: pins}
}
