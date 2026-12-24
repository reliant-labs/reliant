package db

import (
	"strings"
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
