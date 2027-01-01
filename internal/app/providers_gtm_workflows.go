// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/llm/tools/toolcatalog"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers"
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

// ListGTM decides each row once (authz.ReadWorkflowAccess, viewer reads on):
// one the user may not read stays only when a campaign links it, without its
// definition.
func (c gtmWorkflowCatalog) ListGTM(ctx context.Context, orgID, userID string, linked []string, limit int) ([]gtmsvc.WorkflowSource, error) {
	drafts, err := store.ListGTMWorkflowDrafts(ctx, c.db, orgID, userID, linked, limit)
	if err != nil {
		return nil, err
	}
	isLinked := make(map[string]bool, len(linked))
	for _, id := range linked {
		isLinked[id] = true
	}
	ctx = authz.WithViewerReads(ctx)
	out := make([]gtmsvc.WorkflowSource, 0, len(drafts))
	for _, d := range drafts {
		src := gtmsvc.WorkflowSource{WorkflowInfo: workflowInfo(d)}
		access, denied := authz.ReadWorkflowAccess(ctx, userID, d)
		switch {
		case denied == nil:
			src.Definition, src.CallerOwns = d.Definition, access == authz.AccessOwner
		case !isLinked[d.ID]:
			continue
		}
		out = append(out, src)
	}
	return out, nil
}

// OfChat resolves the chat's workflow ref as a run does: among its owner's own
// usable workflows (workflowref).
func (c gtmWorkflowCatalog) OfChat(ctx context.Context, chatID string) (string, error) {
	chat, err := store.GetChatRow(ctx, c.db, chatID)
	switch {
	case errors.Is(err, core.ErrChatNotFound):
		return "", nil
	case err != nil:
		return "", err
	}
	slug := workflowref.ProjectSlug(ptr.From(chat.WorkflowName))
	if slug == "" {
		return "", nil
	}
	d, err := store.FindUsableWorkflowBySlug(ctx, c.db, chat.UserID, slug)
	if err != nil || d == nil {
		return "", err
	}
	return d.ID, nil
}

// CanOpenChat is the chat's own read decision (authz.ReadChatAccess, viewer
// reads on): only its answer leaves here, never the chat.
func (c gtmWorkflowCatalog) CanOpenChat(ctx context.Context, userID, chatID string) (bool, error) {
	chat, err := store.GetChatRow(ctx, c.db, chatID)
	switch {
	case errors.Is(err, core.ErrChatNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	_, denied := authz.ReadChatAccess(authz.WithViewerReads(ctx), userID, chat)
	return denied == nil, nil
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
		// The run and the activation are named only for a reader of the
		// activation: its owner, while a live member of the org.
		mine := authz.CanReadTrigger(ctx, viewerID, &core.Trigger{ID: r.TriggerID, UserID: r.UserID, OrgID: &orgID})
		trigger, err := gtmTrigger(r)
		if err != nil {
			return nil, err
		}
		if mine {
			trigger.ID = r.TriggerID
		}
		act.Triggers = append(act.Triggers, trigger)
		if r.CampaignID != "" && !slices.Contains(act.CampaignIDs, r.CampaignID) {
			act.CampaignIDs = append(act.CampaignIDs, r.CampaignID)
		}
		if r.FiredAt != nil && (act.LastFiredAt == nil || r.FiredAt.After(*act.LastFiredAt)) {
			fired := r.FiredAt.UTC()
			act.LastFiredAt = &fired
			act.LastRunState = gtmRunState(ptr.From(r.Outcome), ptr.From(r.RunStatus), ptr.From(r.RunOutcome))
			act.LastRunChatID = ""
			if mine {
				act.LastRunChatID = ptr.From(r.ChatID)
			}
		}
		out[id] = act
	}
	return out, nil
}

// gtmTrigger is what starts the activation, on the schedule it runs on: the
// owner's own over the declared one (core.Trigger.ScheduleConfig).
func gtmTrigger(r store.WorkflowActivationFiring) (gtmsvc.WorkflowTrigger, error) {
	out := gtmsvc.WorkflowTrigger{Kind: gtmsvc.WorkflowTriggerOther, Enabled: r.Enabled}
	t := core.Trigger{ID: r.TriggerID, Kind: r.Kind, Config: r.Config}
	switch r.Kind {
	case core.TriggerKindSchedule:
		if len(r.OwnSchedule) > 0 {
			if err := json.Unmarshal(r.OwnSchedule, &t.OwnSchedule); err != nil {
				return out, fmt.Errorf("trigger %s own schedule: %w", r.TriggerID, err)
			}
		}
		cfg, err := t.ScheduleConfig()
		if err != nil {
			return out, fmt.Errorf("trigger %s config: %w", r.TriggerID, err)
		}
		out.Kind = gtmsvc.WorkflowTriggerSchedule
		out.Schedule = &gtmsvc.WorkflowSchedule{Cron: cfg.Cron, Interval: cfg.Interval, Timezone: cfg.Timezone, Own: t.OwnSchedule != nil}
	case core.TriggerKindIntegration:
		cfg, err := triggers.IntegrationConfigFor(&t)
		if err != nil {
			return out, err
		}
		out.Kind, out.Integration, out.Events = gtmsvc.WorkflowTriggerIntegration, cfg.Integration, cfg.Events
	case core.TriggerKindWebhook:
		out.Kind = gtmsvc.WorkflowTriggerWebhook
	case core.TriggerKindWorkflowEvent:
		out.Kind = gtmsvc.WorkflowTriggerWorkflowEvent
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
