// Copyright (c) 2025 Reliant Labs

package rowreads

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowdrafts"
)

// Drafts is the saved-workflow reads that the launch, trigger, chat and
// streaming store roles name beside the shared row reads, served by
// workflowdrafts over the repository's database and transactions. Unlike
// Reads, each is scoped to what the caller may see, exactly as the deleted
// facade's reads were: they are the drafts service's own. The zero value reads nothing.
type Drafts struct {
	svc workflowdrafts.Service
	err error
}

// DraftsOf is the drafts reads over repo, publishing through the
// test database's publisher (db.TestDB.Pub): the tests' form (production: Publishing).
func DraftsOf(repo *db.TestDB) Drafts { return draftsOf(repo, repoPublisher(repo)) }

// draftsOf is the drafts reads over repo: the Repo is the drafts service's
// transaction runner, locks supplies its org locker, and pub is its user-update
// publisher. A nil repo yields reads that all fail with ErrNoDatabase.
func draftsOf(repo orm.Context, pub core.UpdatePublisher) Drafts {
	if noHandle(repo) {
		return Drafts{}
	}
	svc, err := workflowdrafts.NewInstrumented(workflowdrafts.Deps{
		Tx:      repo,
		Locks:   locks.NewFromORM(repo),
		Updates: updatesOver(repo, pub),
		Drafts:  store.NewWorkflowDraftExtStore(repo),
	})
	return Drafts{svc: svc, err: err}
}

func (d Drafts) service() (workflowdrafts.Service, error) {
	if d.err != nil {
		return nil, d.err
	}
	if d.svc == nil {
		return nil, ErrNoDatabase
	}
	return d.svc, nil
}

// GetWorkflowDraft is the draft by id, when the caller may see it.
func (d Drafts) GetWorkflowDraft(ctx context.Context, id string) (*core.WorkflowDraft, error) {
	svc, err := d.service()
	if err != nil {
		return nil, err
	}
	return svc.GetWorkflowDraft(ctx, id)
}

// GetWorkflowDraftBySlug is userID's draft of slug, when the caller may see it.
func (d Drafts) GetWorkflowDraftBySlug(ctx context.Context, userID, slug string) (*core.WorkflowDraft, error) {
	svc, err := d.service()
	if err != nil {
		return nil, err
	}
	return svc.GetWorkflowDraftBySlug(ctx, userID, slug)
}

// GetUsableWorkflowBySlug is userID's complete draft of slug, when the caller
// may see it: nil when there is none, a WorkflowDraftNotRunnableError when it
// is unfinished.
func (d Drafts) GetUsableWorkflowBySlug(ctx context.Context, userID, slug string) (*core.WorkflowDraft, error) {
	svc, err := d.service()
	if err != nil {
		return nil, err
	}
	return svc.GetUsableWorkflowBySlug(ctx, userID, slug)
}

// GetWorkflowDraftsBySlugs reads userID's drafts of slugs in one query
// (launch.PrefetchWorkflowDrafts asserts a resolver's store for it).
func (d Drafts) GetWorkflowDraftsBySlugs(ctx context.Context, userID string, slugs []string) (*workflowdrafts.DraftsBySlug, error) {
	svc, err := d.service()
	if err != nil {
		return nil, err
	}
	return svc.GetWorkflowDraftsBySlugs(ctx, userID, slugs)
}
