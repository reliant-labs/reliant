package triggers

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// pinnedWorkflows is LaunchWorkflows over repo that pins its firings, as
// production's are.
func pinnedWorkflows(t testing.TB, repo *db.TestDB) LaunchWorkflows {
	r := catalogpintest.Repo(t, repo)
	return LaunchWorkflows{Repo: r, Pinner: r}
}
