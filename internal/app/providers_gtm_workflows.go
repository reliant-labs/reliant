// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"
	"errors"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/llm/tools/toolcatalog"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	"github.com/reliant-labs/reliant/internal/workflowdrafts"
)

// GTM's linked workflows over the workflows and trigger domains
// (gtm.WorkflowCatalog, gtm.TriggerStatus, gtm.MachinePools), built by both
// GTM domains over their database.

// gtmWorkflowCatalog is gtm.WorkflowCatalog over workflow_drafts: reads
// from the store, and the one write (an org-less workflow's org) through the
// workflows domain, which takes the owner's org lock.
type gtmWorkflowCatalog struct {
	db     orm.Context
	drafts workflowdrafts.Service
}

// Get reads a saved workflow as userID may: its owner, or a live member of
// the org its owner shared it with (authz.ReadWorkflowAccess, viewer reads
// on). Anything else, a missing one included, is gtm.ErrNotFound.
func (c gtmWorkflowCatalog) Get(ctx context.Context, userID, id string) (gtmsvc.WorkflowInfo, error) {
	d, err := store.LoadWorkflowDraft(ctx, c.db, id)
	switch {
	case svcerr.IsNotFound(err):
		return gtmsvc.WorkflowInfo{}, gtmsvc.ErrNotFound
	case err != nil:
		return gtmsvc.WorkflowInfo{}, err
	}
	// Decided once (authz.Access): a viewer is answered the redacted
	// WorkflowInfo (name, slug, owner, org; never the definition) and is
	// not its owner, so its link never stamps the workflow's org.
	access, denied := authz.ReadWorkflowAccess(authz.WithViewerReads(ctx), userID, d)
	if denied != nil {
		return gtmsvc.WorkflowInfo{}, gtmsvc.ErrNotFound
	}
	info := workflowInfo(d)
	info.CallerOwns = access == authz.AccessOwner
	return info, nil
}

func (c gtmWorkflowCatalog) AssignOrg(ctx context.Context, ownerID, id, orgID string) (string, error) {
	if c.drafts == nil {
		return "", gtmsvc.ErrWorkflowsUnavailable
	}
	org, err := c.drafts.AssignOrg(ctx, ownerID, id, orgID)
	if svcerr.IsNotFound(err) {
		return "", gtmsvc.ErrNotFound
	}
	return org, err
}

func (c gtmWorkflowCatalog) Describe(ctx context.Context, orgID string, ids []string) (map[string]gtmsvc.WorkflowInfo, error) {
	drafts, err := store.ListOrgWorkflowDraftsByID(ctx, c.db, orgID, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]gtmsvc.WorkflowInfo, len(drafts))
	for _, d := range drafts {
		out[d.ID] = workflowInfo(d)
	}
	return out, nil
}

func workflowInfo(d *core.WorkflowDraft) gtmsvc.WorkflowInfo {
	info := gtmsvc.WorkflowInfo{
		ID:       d.ID,
		Name:     d.Name,
		Slug:     d.Slug,
		OwnerID:  d.UserID,
		Complete: d.Status == core.WorkflowDraftStatusComplete,
	}
	if d.OrgID != nil {
		info.OrgID = *d.OrgID
	}
	return info
}

// gtmTriggerStatus is gtm.TriggerStatus over the trigger store. An
// activation runs a saved workflow when it is its owner's and its ref names
// the workflow's slug: a ref resolves among its owner's own workflows first
// (workflowref), so that is the workflow it runs.
type gtmTriggerStatus struct{ db orm.Context }

func (t gtmTriggerStatus) ForWorkflows(ctx context.Context, orgID, viewerID string, ids []string) (map[string]gtmsvc.WorkflowActivity, error) {
	drafts, err := store.ListOrgWorkflowDraftsByID(ctx, t.db, orgID, ids)
	if err != nil || len(drafts) == 0 {
		return nil, err
	}
	type ownerSlug struct{ owner, slug string }
	byRef := make(map[ownerSlug]string, len(drafts))
	owners := make([]string, 0, len(drafts))
	seen := map[string]bool{}
	for _, d := range drafts {
		byRef[ownerSlug{d.UserID, d.Slug}] = d.ID
		if !seen[d.UserID] {
			seen[d.UserID] = true
			owners = append(owners, d.UserID)
		}
	}
	rows, err := store.ListWorkflowActivationFirings(ctx, t.db, orgID, owners)
	if err != nil {
		return nil, err
	}
	out := map[string]gtmsvc.WorkflowActivity{}
	for _, r := range rows {
		id, ok := byRef[ownerSlug{r.UserID, workflowref.ProjectSlug(r.Workflow)}]
		if !ok {
			continue
		}
		act := out[id]
		act.Activations++
		act.Enabled = act.Enabled || r.Enabled
		if r.FiredAt != nil && (act.LastFiredAt == nil || r.FiredAt.After(*act.LastFiredAt)) {
			fired := r.FiredAt.UTC()
			act.LastFiredAt = &fired
			act.LastRunState = gtmRunState(ptr.From(r.Outcome), ptr.From(r.RunStatus), ptr.From(r.RunOutcome))
			act.LastRunChatID = ""
			// The run is linked only for a reader of the activation: its
			// owner, while a live member of the org.
			if authz.CanReadTrigger(ctx, viewerID, &core.Trigger{ID: r.TriggerID, UserID: r.UserID, OrgID: &orgID}) {
				act.LastRunChatID = ptr.From(r.ChatID)
			}
		}
		out[id] = act
	}
	return out, nil
}

// gtmRunState is a firing's outcome and its run's end as one state.
func gtmRunState(outcome, runStatus, runOutcome string) gtmsvc.WorkflowRunState {
	switch core.TriggerEventOutcome(outcome) {
	case core.TriggerEventPending:
		return gtmsvc.WorkflowRunPending
	case core.TriggerEventSkipped:
		return gtmsvc.WorkflowRunSkipped
	case core.TriggerEventFailed:
		return gtmsvc.WorkflowRunLaunchFailed
	case core.TriggerEventLaunched:
	default:
		return ""
	}
	switch runStatus {
	case "":
		return gtmsvc.WorkflowRunRunning
	case core.TriggerRunCancelled:
		return gtmsvc.WorkflowRunCancelled
	case core.TriggerRunFailed:
		return gtmsvc.WorkflowRunFailed
	}
	switch runOutcome {
	case core.RunOutcomeFailed, core.RunOutcomeFailureHandled:
		return gtmsvc.WorkflowRunFailed
	case core.RunOutcomeSkipped:
		return gtmsvc.WorkflowRunSkipped
	}
	return gtmsvc.WorkflowRunSucceeded
}

// gtmToolCatalog is gtm.ToolCatalog over the tool registry, as the workflow
// validator reads it (toolcatalog, projected from tools.GetToolRegistry).
type gtmToolCatalog struct{}

func (gtmToolCatalog) Has(name string) bool {
	_, ok := toolcatalog.Lookup(name)
	return ok
}

// gtmMachinePools is gtm.MachinePools over machine_pools: a pool is named
// only for its owner.
type gtmMachinePools struct{ db orm.Context }

func (p gtmMachinePools) Name(ctx context.Context, userID, poolID string) (string, error) {
	pool, err := store.GetMachinePoolForUser(ctx, p.db, userID, poolID)
	switch {
	case errors.Is(err, core.ErrMachinePoolNotFound):
		return "", nil
	case err != nil:
		return "", err
	}
	return pool.Name, nil
}
