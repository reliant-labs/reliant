package package_commands

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"

	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// The viewer matrix for PackageCommandsService (control-plane docs/design/org-sharing.md
// §4): every rpc that takes a chat or a project answers a viewer of a shared
// one per viewertest.Matrix.
func TestPackageCommandsServiceViewerMatrix(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	svc := NewTestPackageCommands(t, WithPackageCommandsDeps(Deps{Repo: rowreads.Of(repo), Placement: daemonplacement.NewRecords(repo.ORM()), Projects: projectaccesstest.For(repo)}))
	viewertest.RunService(t, f, svc, "reliant.v1.PackageCommandsService", nil)
}
