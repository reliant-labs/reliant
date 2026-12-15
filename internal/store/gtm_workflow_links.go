package store

import (
	"context"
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

// ListOrgWorkflowDraftsByID is orgID's drafts among ids, in one read. A draft of
// another org, or none, is absent.
func ListOrgWorkflowDraftsByID(ctx context.Context, db orm.Context, orgID string, ids []string) ([]*core.WorkflowDraft, error) {
	if orgID == "" || len(ids) == 0 {
		return nil, nil
	}
	var rows []*WorkflowDraft
	if err := db.Bun().NewSelect().Model(&rows).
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
	TriggerID  string     `bun:"trigger_id"`
	UserID     string     `bun:"user_id"`
	Workflow   string     `bun:"workflow"`
	Enabled    bool       `bun:"enabled"`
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
       e.occurred_at AS fired_at, e.outcome, e.run_status, e.run_outcome, e.chat_id
FROM triggers t
LEFT JOIN LATERAL (
    SELECT ev.occurred_at, ev.outcome, ev.run_status, ev.run_outcome, ev.chat_id
    FROM trigger_events ev
    WHERE ev.trigger_id = t.id
    ORDER BY ev.occurred_at DESC, ev.id DESC
    LIMIT 1
) e ON true
WHERE t.org_id = ? AND t.user_id = ANY(?::text[])`, orgID, orm.Arg(owners)).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("list workflow activation firings: %w", err)
	}
	return rows, nil
}
