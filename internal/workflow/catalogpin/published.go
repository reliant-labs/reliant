package catalogpin

import (
	"context"
	"fmt"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

// getPublishedCatalog reads the catalog a published pin names: the version's
// bundle, as a pinned catalog with no account workflows (a published run
// resolves the bundle and the builtins, never its owner's own workflows) and
// no machine. found is false when no version has that id.
//
// A version is immutable, so there is nothing to cache against or touch: the
// read is one primary-key lookup, and the run-time resolver memoizes the
// index it builds by the bundle's content (workflowsource's index cache).
func (s *service) getPublishedCatalog(ctx context.Context, versionID string) (*db.PinnedCatalog, bool, error) {
	row, err := store.GetPublishedWorkflowVersionRow(ctx, s.deps.DB, versionID)
	if err != nil {
		return nil, false, fmt.Errorf("read published workflow version %s: %w", versionID, err)
	}
	if row == nil {
		return nil, false, nil
	}
	workflows := row.WorkflowsJSON
	return &db.PinnedCatalog{
		Workflows: &workflows,
		Presets:   row.PresetsJSON,
		Published: &db.PublishedCatalogVersion{
			VersionID: row.ID, OrgID: row.OrgID, Name: row.Name, Version: int(row.Version), BundleHash: row.BundleHash,
		},
	}, true, nil
}
