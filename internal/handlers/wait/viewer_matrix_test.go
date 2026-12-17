package wait

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// The viewer matrix for WaitService: every rpc that takes a chat answers a
// viewer of a shared one per viewertest.Matrix. The unavailable wait read
// refuses viewers just as it refuses outsiders.
func TestWaitServiceViewerMatrix(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	svc := NewTestWait(t)
	viewertest.RunService(t, f, svc, "reliant.v1.WaitService", nil)
}
