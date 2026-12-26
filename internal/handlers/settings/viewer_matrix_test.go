package settings

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/db"

	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// The viewer matrix for SettingsService (control-plane docs/design/org-sharing.md
// §4): every rpc that takes a chat or a project answers a viewer of a shared
// one per viewertest.Matrix.
func TestSettingsServiceViewerMatrix(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	svc := NewTestSettings(t, WithSettingsDeps(Deps{Timezones: &MockTimezones{}, Repo: rowreads.WithRepo(repo)}), WithPlaceholderDeps())
	viewertest.RunService(t, f, svc, "reliant.v1.SettingsService", nil)
}
