package wait

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/viewertest"
)

// The viewer matrix for WaitService (control-plane docs/design/org-sharing.md
// §4): ListWaits answers a viewer of a shared chat its waits, read-only.
// GetWait and CancelWait take a wait id, not a chat's; access_test.go holds
// their rules (viewers read, only the owner and reply-capable members cancel).
func TestWaitServiceViewerMatrix(t *testing.T) {
	f := newWaitFixture(t)
	f.seedWait(t, f.ChatID)
	viewertest.RunService(t, f.Fixture, f.svc, "reliant.v1.WaitService", nil)
}
