package workflowevent

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// pinnedWorkflows is triggers.LaunchWorkflows over repo that pins its
// firings, as production's are.
func pinnedWorkflows(t testing.TB, repo *db.TestDB) triggers.LaunchWorkflows {
	r := catalogpintest.Repo(t, repo)
	return triggers.LaunchWorkflows{Repo: r, Pinner: r}
}
