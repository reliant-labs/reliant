// Copyright (c) 2025 Reliant Labs
package launch

import (
	"context"
	"sync"

	"github.com/reliant-labs/reliant/internal/catalogreads"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/projectconfig"
)

// NewRequestResolver wraps repo for one request that resolves many workflows:
// each distinct read is made once and its answer, error included, reused for
// the rest of the request.
//
// A list of activations resolves every one of them, then each one's children
// and presets, and each resolution reads the same machine catalog row (often
// hundreds of KB) and the owner's same account drafts again. Prod ListTriggers
// for a user with 20 activations made 41 catalog reads and 70 draft reads, p50
// 4.9s (trace d16638c2…, 2026-11-01). Through this, a list reads each catalog
// and each draft once.
//
// Use it for one request only: it never sees a write made after its first
// read, which is the consistent snapshot one response should render, and the
// wrong thing for anything that lives longer.
func NewRequestResolver(repo WorkflowResolver) WorkflowResolver {
	return &requestResolver{inner: repo}
}

type requestResolver struct {
	inner WorkflowResolver

	usable, drafts     memo[[2]string, *db.WorkflowDraft]
	presets            memo[[2]string, *db.Preset]
	projectPresets     memo[[3]string, *db.Preset]
	projectWorkflows   memo[string, *string]
	projectPresetsJSON memo[string, *string]
	machineWorkflows   memo[[2]string, syncedJSON]
	machinePresets     memo[[2]string, syncedJSON]
	diagnostics        memo[[3]string, string]
	pinnedCatalogs     memo[string, pinnedResult]
	provenance         memo[string, []projectconfig.WorkflowProvenance]
	workflowFiles      memo[string, *catalogreads.WorkflowFiles]
	machineNames       memo[string, string]

	// prefetched is the batch each prefetched (user, slug) was read in
	// (PrefetchWorkflowDrafts). It holds the raw rows, never an answer:
	// each lookup authorizes the row under its own context.
	prefetchMu sync.Mutex
	prefetched map[[2]string]*db.WorkflowDraftsBySlug
}

type syncedJSON struct {
	json   *string
	synced bool
}

type pinnedResult struct {
	catalog *db.PinnedCatalog
	found   bool
}

// workflowDraftsReader reads many of a user's drafts in one query
// (rowreads.Repo.GetWorkflowDraftsBySlugs).
type workflowDraftsReader interface {
	GetWorkflowDraftsBySlugs(ctx context.Context, userID string, slugs []string) (*db.WorkflowDraftsBySlug, error)
}

// PrefetchWorkflowDrafts reads userID's drafts of slugs in ONE query, when
// resolver is a NewRequestResolver over a store that can, and answers every
// later GetWorkflowDraftBySlug and GetUsableWorkflowBySlug of those slugs
// through resolver from it; any other resolver is left as it is. A list that
// knows up front which workflows it resolves (each activation's) asks for
// them together instead of reading each name's draft one round trip at a
// time: ListInbox made 32 such reads a call in prod (trace ed2301a0…,
// 2026-11-18), almost all of them misses, because automations run project
// workflows. A slug nobody prefetched (a child a workflow runs) is still read
// on its own, once.
//
// It keeps the rows, not the answers: visibility depends on the caller's
// context (org membership), so each lookup decides it under its own context,
// as the single read would, rather than reusing one made under prefetch's.
//
// A failed read seeds nothing, so each lookup then reads, and fails, on its
// own as before.
func PrefetchWorkflowDrafts(ctx context.Context, resolver WorkflowResolver, userID string, slugs []string) error {
	r, ok := resolver.(*requestResolver)
	if !ok || len(slugs) == 0 {
		return nil
	}
	batch, ok := r.inner.(workflowDraftsReader)
	if !ok {
		return nil
	}
	got, err := batch.GetWorkflowDraftsBySlugs(ctx, userID, slugs)
	if err != nil {
		return err
	}
	r.prefetchMu.Lock()
	defer r.prefetchMu.Unlock()
	if r.prefetched == nil {
		r.prefetched = map[[2]string]*db.WorkflowDraftsBySlug{}
	}
	for _, slug := range slugs {
		key := [2]string{userID, slug}
		if _, ok := r.prefetched[key]; !ok {
			r.prefetched[key] = got
		}
	}
	return nil
}

// prefetchedDrafts is the batch (userID, slug) was prefetched in, or nil.
func (r *requestResolver) prefetchedDrafts(userID, slug string) *db.WorkflowDraftsBySlug {
	r.prefetchMu.Lock()
	defer r.prefetchMu.Unlock()
	return r.prefetched[[2]string{userID, slug}]
}

func (r *requestResolver) GetWorkflowDraftBySlug(ctx context.Context, userID, slug string) (*db.WorkflowDraft, error) {
	if got := r.prefetchedDrafts(userID, slug); got != nil {
		return got.Draft(ctx, slug)
	}
	return r.drafts.get([2]string{userID, slug}, func() (*db.WorkflowDraft, error) {
		return r.inner.GetWorkflowDraftBySlug(ctx, userID, slug)
	})
}

func (r *requestResolver) GetUsableWorkflowBySlug(ctx context.Context, userID, slug string) (*db.WorkflowDraft, error) {
	if got := r.prefetchedDrafts(userID, slug); got != nil {
		return got.Usable(ctx, slug)
	}
	return r.usable.get([2]string{userID, slug}, func() (*db.WorkflowDraft, error) {
		return r.inner.GetUsableWorkflowBySlug(ctx, userID, slug)
	})
}

func (r *requestResolver) GetPresetBySlug(ctx context.Context, userID, slug string) (*db.Preset, error) {
	return r.presets.get([2]string{userID, slug}, func() (*db.Preset, error) {
		return r.inner.GetPresetBySlug(ctx, userID, slug)
	})
}

func (r *requestResolver) GetPresetBySlugAndProject(ctx context.Context, userID, slug, projectID string) (*db.Preset, error) {
	return r.projectPresets.get([3]string{userID, slug, projectID}, func() (*db.Preset, error) {
		return r.inner.GetPresetBySlugAndProject(ctx, userID, slug, projectID)
	})
}

func (r *requestResolver) GetProjectWorkflowsJSON(ctx context.Context, projectID string) (*string, error) {
	return r.projectWorkflows.get(projectID, func() (*string, error) {
		return r.inner.GetProjectWorkflowsJSON(ctx, projectID)
	})
}

func (r *requestResolver) GetProjectPresetsJSON(ctx context.Context, projectID string) (*string, error) {
	return r.projectPresetsJSON.get(projectID, func() (*string, error) {
		return r.inner.GetProjectPresetsJSON(ctx, projectID)
	})
}

func (r *requestResolver) GetProjectMachineWorkflowsJSON(ctx context.Context, projectID, daemonID string) (*string, bool, error) {
	got, err := r.machineWorkflows.get([2]string{projectID, daemonID}, func() (syncedJSON, error) {
		j, synced, err := r.inner.GetProjectMachineWorkflowsJSON(ctx, projectID, daemonID)
		return syncedJSON{j, synced}, err
	})
	return got.json, got.synced, err
}

func (r *requestResolver) GetProjectMachinePresetsJSON(ctx context.Context, projectID, daemonID string) (*string, bool, error) {
	got, err := r.machinePresets.get([2]string{projectID, daemonID}, func() (syncedJSON, error) {
		j, synced, err := r.inner.GetProjectMachinePresetsJSON(ctx, projectID, daemonID)
		return syncedJSON{j, synced}, err
	})
	return got.json, got.synced, err
}

// workflowFilesReader reads every machine's workflow files of a project once
// for any number of misses (catalogreads.Catalog.ProjectWorkflowFiles).
type workflowFilesReader interface {
	ProjectWorkflowFiles(ctx context.Context, projectID string) (*catalogreads.WorkflowFiles, error)
}

// projectWorkflowFiles is the wrapped store's workflow files of a project,
// read once per project, or nil from a store that has no such read.
func (r *requestResolver) projectWorkflowFiles(ctx context.Context, projectID string) (*catalogreads.WorkflowFiles, error) {
	store, ok := r.inner.(workflowFilesReader)
	if !ok || projectID == "" {
		return nil, nil
	}
	return r.workflowFiles.get(projectID, func() (*catalogreads.WorkflowFiles, error) {
		return store.ProjectWorkflowFiles(ctx, projectID)
	})
}

// WorkflowSourceDiagnostic answers every miss of a project from one read of
// its machines' workflow files. The answer differs by ref, but the files do
// not, and they are every machine's whole workflows: memoized by ref alone, a
// list read them again for each workflow it could not find. One prod
// ListTriggers over 3 projects made 11 such reads (trace f7be4804…,
// 2026-12-22).
func (r *requestResolver) WorkflowSourceDiagnostic(ctx context.Context, projectID, daemonID, ref string) (string, error) {
	return r.diagnostics.get([3]string{projectID, daemonID, ref}, func() (string, error) {
		files, err := r.projectWorkflowFiles(ctx, projectID)
		if err != nil {
			return "", err
		}
		if files == nil {
			return r.inner.WorkflowSourceDiagnostic(ctx, projectID, daemonID, ref)
		}
		return files.Diagnostic(ctx, daemonID, ref), nil
	})
}

// GetPinnedProjectCatalog serves the wrapped store's pinned scope, once per
// pin.
func (r *requestResolver) GetPinnedProjectCatalog(ctx context.Context, pin string) (*db.PinnedCatalog, bool, error) {
	got, err := r.pinnedCatalogs.get(pin, func() (pinnedResult, error) {
		c, found, err := r.inner.GetPinnedProjectCatalog(ctx, pin)
		return pinnedResult{c, found}, err
	})
	return got.catalog, got.found, err
}

// ProjectWorkflowProvenance serves the wrapped store's, once per project. A
// store without it has no provenance: nil, as attribution reads a store that
// cannot say.
func (r *requestResolver) ProjectWorkflowProvenance(ctx context.Context, projectID string) ([]projectconfig.WorkflowProvenance, error) {
	p, ok := r.inner.(WorkflowProvenanceReader)
	if !ok {
		return nil, nil
	}
	return r.provenance.get(projectID, func() ([]projectconfig.WorkflowProvenance, error) {
		return p.ProjectWorkflowProvenance(ctx, projectID)
	})
}

// MachineDisplayName serves the wrapped store's, once per machine; "" (no
// name) from a store without it.
func (r *requestResolver) MachineDisplayName(ctx context.Context, daemonID string) string {
	n, ok := r.inner.(MachineNamer)
	if !ok {
		return ""
	}
	name, _ := r.machineNames.get(daemonID, func() (string, error) {
		return n.MachineDisplayName(ctx, daemonID), nil
	})
	return name
}

// memo is one read's answers by argument. The zero value is ready to use.
type memo[K comparable, V any] struct {
	mu   sync.Mutex
	seen map[K]memoAnswer[V]
}

type memoAnswer[V any] struct {
	v   V
	err error
}

// get returns key's answer, reading it with load the first time. The lock is
// held across load so concurrent askers of one key read it once.
func (m *memo[K, V]) get(key K, load func() (V, error)) (V, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.seen[key]; ok {
		return a.v, a.err
	}
	v, err := load()
	if m.seen == nil {
		m.seen = map[K]memoAnswer[V]{}
	}
	m.seen[key] = memoAnswer[V]{v, err}
	return v, err
}
