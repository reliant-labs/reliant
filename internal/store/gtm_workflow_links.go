package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// The reads GTM's linked workflows make of the workflows and trigger
// domains (internal/app's gtmWorkflowCatalog and gtmTriggerStatus): an org's
// linked workflows, and their owners' activations with each one's latest
// firing. No run content is read. Stamping an org-less workflow's org is the
// workflows domain's own write (workflowdrafts.AssignOrg).

// ListGTMWorkflowDrafts is, in one read of at most limit, orgID's drafts among
// linked, and those whose YAML mentions a GTM tool (their names all hold
// "_gtm_", their tag is tag:gtm) that are userID's own or shared with the org
// and not hidden: the linked ones first, then the most recently changed. The caller decides
// each row's read (authz) and whether the mention is a tool it uses.
func ListGTMWorkflowDrafts(ctx context.Context, db orm.Context, orgID, userID string, linked []string, limit int) ([]*core.WorkflowDraft, error) {
	if orgID == "" || userID == "" {
		return nil, nil
	}
	if linked == nil {
		linked = []string{}
	}
	var rows []*WorkflowDraft
	if err := db.Bun().NewSelect().Model(&rows).
		Where("org_id = ?", orgID).
		Where(`(id = ANY(?::text[]) OR
			(NOT is_hidden AND (user_id = ? OR visibility = ?) AND
			 (strpos(definition, '_gtm_') > 0 OR strpos(definition, 'tag:gtm') > 0)))`,
			orm.Arg(linked), userID, string(core.VisibilityOrg)).
		OrderExpr("(id = ANY(?::text[])) DESC, updated_at DESC, id ASC", orm.Arg(linked)).
		Limit(int64(limit)).
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("list gtm workflow drafts: %w", err)
	}
	out := make([]*core.WorkflowDraft, 0, len(rows))
	for _, r := range rows {
		out = append(out, workflowDraftToCore(r))
	}
	return out, nil
}

// ListOrgWorkflowDraftsByID is orgID's drafts among ids, in one read, without
// their definitions (which can be large). A draft of another org, or none, is
// absent.
func ListOrgWorkflowDraftsByID(ctx context.Context, db orm.Context, orgID string, ids []string) ([]*core.WorkflowDraft, error) {
	if orgID == "" || len(ids) == 0 {
		return nil, nil
	}
	var rows []*WorkflowDraft
	if err := db.Bun().NewSelect().Model(&rows).
		ExcludeColumn(WorkflowDraftFieldDefinition).
		Where("org_id = ?", orgID).
		Where("id = ANY(?::text[])", orm.Arg(ids)).
		Scan(ctx); err != nil {
		return nil, fmt.Errorf("list org workflow drafts: %w", err)
	}
	out := make([]*core.WorkflowDraft, 0, len(rows))
	for _, r := range rows {
		out = append(out, workflowDraftToCore(r))
	}
	return out, nil
}

// WorkflowActivationFiring is one of a user's activations and its latest
// firing (Fired* zero when it never fired).
type WorkflowActivationFiring struct {
	TriggerID string           `bun:"trigger_id"`
	UserID    string           `bun:"user_id"`
	Workflow  string           `bun:"workflow"`
	Enabled   bool             `bun:"enabled"`
	Kind      core.TriggerKind `bun:"kind"`
	Config    json.RawMessage  `bun:"config"`
	// OwnSchedule is the owner's own schedule over Config's (null for none).
	OwnSchedule json.RawMessage `bun:"own_schedule"`
	// CampaignID is its campaign_id input, "" when it sets none.
	CampaignID string     `bun:"campaign_id"`
	FiredAt    *time.Time `bun:"fired_at"`
	Outcome    *string    `bun:"outcome"`
	RunStatus  *string    `bun:"run_status"`
	RunOutcome *string    `bun:"run_outcome"`
	ChatID     *string    `bun:"chat_id"`
}

// ListWorkflowActivationFirings is every trigger of owners in orgID with its
// latest firing (idx_trigger_events_trigger_occurred_id). The caller matches
// each trigger's workflow ref to the drafts it describes.
func ListWorkflowActivationFirings(ctx context.Context, db orm.Context, orgID string, owners []string) ([]WorkflowActivationFiring, error) {
	if orgID == "" || len(owners) == 0 {
		return nil, nil
	}
	var rows []WorkflowActivationFiring
	err := db.Bun().NewRaw(`
SELECT t.id AS trigger_id, t.user_id, t.workflow, t.enabled,
       t.kind, t.config, t.own_schedule, COALESCE(t.params->>'campaign_id', '') AS campaign_id,
       e.occurred_at AS fired_at, e.outcome, e.run_status, e.run_outcome, e.chat_id
FROM triggers t
LEFT JOIN LATERAL (
    SELECT ev.occurred_at, ev.outcome, ev.run_status, ev.run_outcome, ev.chat_id
    FROM trigger_events ev
    WHERE ev.trigger_id = t.id
    ORDER BY ev.occurred_at DESC, ev.id DESC
    LIMIT 1
) e ON true
WHERE t.org_id = ? AND t.user_id = ANY(?::text[])
ORDER BY t.created_at, t.id`, orgID, orm.Arg(owners)).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("list workflow activation firings: %w", err)
	}
	return rows, nil
}
