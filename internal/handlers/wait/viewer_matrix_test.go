package wait

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// The viewer matrix for WaitService (control-plane docs/design/org-sharing.md
// §4): every rpc that takes a chat answers a viewer of a shared one per
// viewertest.Matrix.
func TestWaitServiceViewerMatrix(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	viewertest.RunService(t, f, NewTestWait(t), "reliant.v1.WaitService", nil)
}
