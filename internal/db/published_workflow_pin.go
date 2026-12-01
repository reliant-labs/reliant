package db

import (
	"context"
	"fmt"
	"strings"

	"github.com/reliant-labs/reliant/internal/store"
)

// publishedPinPrefix marks a catalog pin that names a published workflow
// version (the published workflow catalog, internal/workflowcatalog) rather
// than a workflow_catalog_snapshots row.
const publishedPinPrefix = "published:"

// PublishedCatalogPin is the catalog pin of a published workflow version: a
// run launched on it (launch.Spec.CatalogPin) resolves its root, children and
// presets from that version's bundle, and nothing else, for its whole life.
func PublishedCatalogPin(versionID string) string {
	return publishedPinPrefix + versionID
}

// PublishedVersionOfPin is the published version a catalog pin names; ok is
// false for any other pin (a catalog snapshot's content hash, or "").
func PublishedVersionOfPin(pin string) (versionID string, ok bool) {
	id, ok := strings.CutPrefix(pin, publishedPinPrefix)
	if !ok || id == "" {
		return "", false
	}
	return id, true
}

// IsPublishedPin reports whether a catalog pin names a published version.
func IsPublishedPin(pin string) bool {
	_, ok := PublishedVersionOfPin(pin)
	return ok
}

// PublishedCatalogVersion is the published workflow version a pinned catalog
// is: which org's workflow, which version, and the bundle's content hash.
type PublishedCatalogVersion struct {
	VersionID  string
	OrgID      string
	Name       string
	Version    int
	BundleHash string
}

// getPublishedCatalog reads the catalog a published pin names: the version's
// bundle, as a pinned catalog with no account workflows (a published run
// resolves the bundle and the builtins, never its owner's own workflows) and
// no machine. found is false when no version has that id.
//
// A version is immutable, so there is nothing to cache against or touch: the
// read is one primary-key lookup, and the run-time resolver memoizes the
// index it builds by the bundle's content (workflowsource's index cache).
func (r *Repo) getPublishedCatalog(ctx context.Context, versionID string) (*PinnedCatalog, bool, error) {
	row, err := store.GetPublishedWorkflowVersionRow(ctx, r.ORM(), versionID)
	if err != nil {
		return nil, false, fmt.Errorf("read published workflow version %s: %w", versionID, err)
	}
	if row == nil {
		return nil, false, nil
	}
	workflows := row.WorkflowsJSON
	return &PinnedCatalog{
		Workflows: &workflows,
		Presets:   row.PresetsJSON,
		Published: &PublishedCatalogVersion{
			VersionID: row.ID, OrgID: row.OrgID, Name: row.Name, Version: int(row.Version), BundleHash: row.BundleHash,
		},
	}, true, nil
}
