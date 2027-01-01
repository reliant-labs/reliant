// yours: scaffolded once, never touched again — forge will not overwrite this file
// Service implementation; canonical pattern in `forge skill load service-layer`.

// Package catalogpin pins the workflow catalog a run resolves against, and
// reads a pin back: the project's synced workflows and presets and the
// owner's account workflows, as one content-addressed snapshot
// (workflow_catalog_snapshots). It owns the process's cache of pinned
// catalogs, so construct one per process and hand it to every reader.
package catalogpin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/store"
)

// Deps holds dependencies for the catalogpin package.
type Deps struct {
	// DB is the database the pins are stored in. Every read and write joins
	// the transaction ctx carries on it. New refuses a nil one.
	//
	// Marked optional only because forge's generated test helper builds the
	// package with empty Deps; there is no nil path past New.
	// forge:optional-dep
	DB DB
}

//forge:contract
type service struct {
	deps Deps
	// pinned is the catalogs this service has read, by pin.
	pinned *pinnedCatalogCache
}

// New creates a new catalogpin service instance.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	if deps.DB == nil {
		return nil, errors.New("catalogpin: New requires Deps.DB")
	}
	return newService(deps), nil
}

func newService(deps Deps) *service {
	return &service{deps: deps, pinned: newPinnedCatalogCache(pinnedCatalogCacheBytes, pinnedCatalogTouchEvery)}
}

// PinProjectCatalog stores the catalog a run resolves against right now and
// returns its pin: the id every later load of the run reads it back by
// (GetPinnedProjectCatalog). Identical catalogs share one pin.
//
// The catalog is everything a workflow ref or preset name can resolve to:
// the project's workflows and presets as scope.DaemonID synced them (or the
// union of every machine's when it is empty or has never synced the
// project), and the owner's account workflows. A run that pins it executes
// one definition tree from start to finish: a child workflow or preset loaded
// an hour in is the one that existed when the run started, not whatever a
// machine pushed, or the owner saved, since.
func (s *service) PinProjectCatalog(ctx context.Context, scope db.CatalogPinScope) (string, error) {
	if scope.ProjectID == "" {
		return "", fmt.Errorf("project ID cannot be empty")
	}
	var workflows, presets, repoStates *string
	var machine *string
	synced := false
	if scope.DaemonID != "" {
		// One row read: the machine's catalog and the git state it was
		// synced from, so the pin's provenance is the catalog's.
		row, err := store.GetProjectMachineCatalog(ctx, s.deps.DB, scope.ProjectID, scope.DaemonID)
		if err != nil {
			return "", err
		}
		if row != nil {
			workflows, presets, repoStates, synced = row.WorkflowsJSON, row.PresetsJSON, row.RepoStatesJSON, true
			daemonID := scope.DaemonID
			machine = &daemonID
		}
	}
	if !synced {
		// One statement: the union's workflows and presets from one sync.
		var err error
		if workflows, presets, err = store.GetProjectCatalogJSON(ctx, s.deps.DB, scope.ProjectID); err != nil {
			return "", err
		}
	}
	userWorkflows, err := s.pinnableUserWorkflows(ctx, scope)
	if err != nil {
		return "", err
	}
	// The machine and its git state are part of the content address: two
	// machines (or two commits) holding the same bytes are two snapshots,
	// each naming its own provenance.
	pin := catalogPin(scope.ProjectID, workflows, presets, userWorkflows, machine, repoStates)
	now := time.Now().UTC()
	inTx := s.deps.DB.InTx(ctx)
	if _, touchDue, ok := s.pinned.get(pin, now); ok && !touchDue && !inTx {
		// Content is cached, but another process may have pruned the row.
		stored, err := store.HasWorkflowCatalogSnapshot(ctx, s.deps.DB, pin)
		if err != nil {
			return "", err
		}
		if stored {
			return pin, nil
		}
		s.pinned.remove(pin)
	}
	row := &store.WorkflowCatalogSnapshot{
		ID: pin, ProjectID: scope.ProjectID, DaemonID: machine,
		WorkflowsJSON: workflows, PresetsJSON: presets, UserWorkflowsJSON: userWorkflows, RepoStatesJSON: repoStates,
	}
	if err := store.PutWorkflowCatalogSnapshot(ctx, s.deps.DB, row, now); err != nil {
		return "", err
	}
	// The run reads it back next. Kept only when committed: a pin stored in a
	// transaction that rolls back was never stored.
	if !inTx {
		if catalog, err := pinnedCatalogOf(row); err == nil {
			s.pinned.add(pin, catalog, now)
		}
	}
	return pin, nil
}

// pinnableUserWorkflows is the owner's account workflows as a ref resolves
// them (workflowsource's user lookup), encoded: every complete, visible one;
// every visible unfinished one as not runnable; and the draft root's draft.
// nil when the owner has none.
func (s *service) pinnableUserWorkflows(ctx context.Context, scope db.CatalogPinScope) (*string, error) {
	if scope.UserID == "" {
		return nil, nil
	}
	drafts, err := store.ListUserWorkflowDrafts(ctx, s.deps.DB, scope.UserID)
	if err != nil {
		return nil, fmt.Errorf("read the account workflows to pin: %w", err)
	}
	pinned := map[string]db.PinnedUserWorkflow{}
	for _, d := range drafts {
		switch {
		case d.IsHidden:
		case d.Slug == scope.DraftRoot, d.Status == db.WorkflowDraftStatusComplete:
			pinned[d.Slug] = db.PinnedUserWorkflow{Definition: d.Definition}
		default:
			pinned[d.Slug] = db.PinnedUserWorkflow{NotRunnable: true}
		}
	}
	if len(pinned) == 0 {
		return nil, nil
	}
	// json.Marshal orders map keys, so equal sets encode, and pin, equally.
	encoded, err := json.Marshal(pinned)
	if err != nil {
		return nil, err
	}
	out := string(encoded)
	return &out, nil
}

// GetPinnedProjectCatalog reads a pinned catalog; found is false when the pin
// is unknown (never stored, or pruned).
//
// A pin names its content (catalogPin), so a catalog read once is served from
// this service's cache after (pinnedCatalogCache), with existence checked on
// every read. Its last_used_at, which only the retention prune reads, is
// bumped at most hourly outside transactions. Transactional reads use
// storage directly. The returned catalog's strings, map and slice are shared:
// read them, never write them.
func (s *service) GetPinnedProjectCatalog(ctx context.Context, pin string) (*db.PinnedCatalog, bool, error) {
	if versionID, ok := db.PublishedVersionOfPin(pin); ok {
		return s.getPublishedCatalog(ctx, versionID)
	}
	if pin == "" {
		return nil, false, fmt.Errorf("catalog pin cannot be empty")
	}
	now := time.Now().UTC()
	cache := s.pinned
	// A transaction must read its own storage view, including local deletes,
	// and must not publish a last-used bump that can still roll back.
	inTx := s.deps.DB.InTx(ctx)
	if catalog, touchDue, ok := cache.get(pin, now); ok && !inTx {
		var stored bool
		var err error
		if touchDue {
			stored, err = store.TouchWorkflowCatalogSnapshot(ctx, s.deps.DB, pin, now)
		} else {
			stored, err = store.HasWorkflowCatalogSnapshot(ctx, s.deps.DB, pin)
		}
		if err != nil {
			return nil, false, err
		}
		if !stored {
			cache.remove(pin)
			countPinnedRead(ctx, "miss")
			return nil, false, nil
		}
		if touchDue {
			cache.touched(pin, now)
		}
		countPinnedRead(ctx, "hit")
		return sharedPinnedCatalog(catalog), true, nil
	}
	countPinnedRead(ctx, "miss")
	row, err := store.UseWorkflowCatalogSnapshot(ctx, s.deps.DB, pin, now)
	if err != nil || row == nil {
		return nil, false, err
	}
	catalog, err := pinnedCatalogOf(row)
	if err != nil {
		return nil, false, err
	}
	// Kept only when read outside a transaction: one could be reading a pin
	// it stored itself and may yet roll back.
	if !inTx {
		cache.add(pin, catalog, now)
		return sharedPinnedCatalog(catalog), true, nil
	}
	return catalog, true, nil
}

// pinnedCatalogOf decodes a stored pinned catalog.
func pinnedCatalogOf(row *store.WorkflowCatalogSnapshot) (*db.PinnedCatalog, error) {
	catalog := &db.PinnedCatalog{Workflows: row.WorkflowsJSON, Presets: row.PresetsJSON}
	if row.DaemonID != nil {
		catalog.DaemonID = *row.DaemonID
	}
	var err error
	if catalog.RepoStates, err = projectconfig.ParseSyncedRepoStates(row.RepoStatesJSON); err != nil {
		return nil, fmt.Errorf("read the git state of catalog %s: %w", row.ID, err)
	}
	if row.UserWorkflowsJSON != nil {
		if err := json.Unmarshal([]byte(*row.UserWorkflowsJSON), &catalog.UserWorkflows); err != nil {
			return nil, fmt.Errorf("read the account workflows of catalog %s: %w", row.ID, err)
		}
	}
	return catalog, nil
}

// catalogPin is a catalog's content address within its project.
func catalogPin(projectID string, parts ...*string) string {
	h := sha256.New()
	for _, part := range append([]*string{&projectID}, parts...) {
		if part != nil {
			h.Write([]byte(*part))
		}
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
