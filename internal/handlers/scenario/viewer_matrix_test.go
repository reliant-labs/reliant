package scenario

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/rowreads"

	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// The viewer matrix for ScenarioService (control-plane docs/design/org-sharing.md
// §4): every rpc that takes a chat or a project answers a viewer of a shared
// one per viewertest.Matrix.
func TestScenarioServiceViewerMatrix(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	svc := NewTestScenario(t, WithScenarioDeps(Deps{Repo: rowreads.WithRepo(repo), Scenarios: store.NewWorkflowScenarioExtStore(repo.ORM()), Drafts: workflowdraftstest.New(t, repo), Projects: projectaccesstest.For(repo), ProjectConfigs: store.NewProjectConfigExtStore(repo.ORM())}))
	viewertest.RunService(t, f, svc, "reliant.v1.ScenarioService", nil)
}
