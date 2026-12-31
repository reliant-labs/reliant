package db

import (
	"github.com/reliant-labs/reliant/internal/projectconfig"
)

// CatalogPinScope is what a run's catalog is pinned for: the project and the
// machine whose synced workflows and presets it resolves against, and the
// owner whose account workflows a ref may resolve to before the project's.
// DraftRoot is the slug of the workflow a builder test runs as a draft (its
// unfinished definition, not its usable one); empty for every other run.
type CatalogPinScope struct {
	ProjectID string
	DaemonID  string
	UserID    string
	DraftRoot string
}

// PinnedCatalog is the catalog a run started with (catalogpin.Service).
type PinnedCatalog struct {
	// Workflows and Presets are the project's synced catalog, as stored.
	Workflows, Presets *string
	// UserWorkflows is how each of the owner's account workflows resolved
	// at the pin, by slug. A slug absent here resolved to nothing.
	UserWorkflows map[string]PinnedUserWorkflow
	// DaemonID is the machine whose catalog was pinned, "" for the union of
	// every machine's (no one machine's copy can be named).
	DaemonID string
	// RepoStates is the git state DaemonID's files were synced from, read in
	// the same row read as Workflows; nil when none was reported.
	RepoStates []projectconfig.SyncedRepoState
	// Published is the published workflow version the pin names
	// (PublishedCatalogPin); nil for a catalog snapshot.
	Published *PublishedCatalogVersion
}

// PinnedUserWorkflow is one account workflow as a ref resolved it at the pin.
type PinnedUserWorkflow struct {
	// Definition is the YAML a ref ran: the complete workflow, or, for the
	// draft root, its draft.
	Definition string `json:"definition,omitempty"`
	// NotRunnable marks an unfinished, visible workflow: a ref to it is an
	// error rather than a fall-through to a project workflow of the name.
	NotRunnable bool `json:"not_runnable,omitempty"`
}
