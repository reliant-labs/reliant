// Copyright (c) 2026 Reliant Labs
package triggers

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/logging"
	wfmodel "github.com/reliant-labs/reliant/internal/workflow/model"
)

// BriefWorkflow is the daily brief's workflow (handlers/trigger daily_brief.go).
const BriefWorkflow = "builtin://daily-brief"

// briefSkipNoticePrefix keys the inbox notice of a brief skipped for want of
// a model: one per trigger per ISO week, so a person with no credit hears of
// it, not every weekday.
const briefSkipNoticePrefix = "daily_brief_skipped:"

// NoticeWriter writes an inbox notice. store.InboxNoticeExtStore satisfies it.
type NoticeWriter interface {
	InsertInboxNotice(ctx context.Context, n *core.InboxNotice) (id string, created bool, err error)
}

// briefPreflight is the daily brief's check before a scheduled fire: a brief
// the person cannot pay for is skipped with one clear line, not launched to
// fail at its first model call. The daily brief is on by default for every
// person, so this is the common case of a brief nobody chose that cannot run.
type briefPreflight struct {
	lookup  func(ctx context.Context, scope drivers.Scope) (models.AvailableDrivers, error)
	notices NoticeWriter
	now     func() time.Time
}

// WithBriefPreflight makes the firer skip a scheduled daily brief whose model
// none of its owner's sources can run (launch.UnservedModel: no AI account
// and no Reliant credit, or a spend cap's org with none), recording the
// skip's reason on the firing and telling the owner in their Inbox (notices
// may be nil). lookup is drivers.LookupAvailableDrivers in production.
func (f *Firer) WithBriefPreflight(lookup func(ctx context.Context, scope drivers.Scope) (models.AvailableDrivers, error), notices NoticeWriter) *Firer {
	f.brief = &briefPreflight{lookup: lookup, notices: notices, now: time.Now}
	return f
}

// BriefNoModelDetail is the skip's reason, and the notice's first line.
func BriefNoModelDetail(model string) string {
	return fmt.Sprintf("Skipped: none of your AI accounts or Reliant credit can run the daily brief's model (%s). "+
		"Add one in Settings › AI providers or Billing, or turn the brief off in Settings › Daily brief.", model)
}

// skipReason is why trigger's brief cannot run, or "" when it can, or when
// that cannot be told (a failed read is never a verdict: the run decides).
func (p *briefPreflight) skipReason(ctx context.Context, workflows WorkflowResolver, trigger *core.Trigger) string {
	if p == nil || p.lookup == nil || trigger.Workflow != BriefWorkflow {
		return ""
	}
	// With synthesis off the brief is the plain list: no model call.
	if on, ok := trigger.Params["synthesis"].(bool); ok && !on {
		return ""
	}
	selector := trigger.Params["model"]
	if selector == nil && workflows != nil {
		if wf, err := resolveTriggerWorkflow(ctx, workflows, trigger); err == nil {
			selector = wfmodel.GetInputDefault(wf.GetInputs()["model"])
		}
	}
	scope := drivers.Scope{UserID: trigger.UserID, UnattendedAnySource: !trigger.UnattendedFunding.OrgOnly()}
	if trigger.OrgID != nil {
		scope.OrgID = *trigger.OrgID
	}
	model, unserved, err := launch.UnservedModel(ctx, p.lookup, scope, selector)
	if err != nil {
		logging.WarnContext(ctx, "daily brief: could not read the owner's AI accounts; firing it anyway", "trigger_id", trigger.ID, "error", err)
		return ""
	}
	if !unserved {
		return ""
	}
	return BriefNoModelDetail(model)
}

// notify tells trigger's owner their brief was skipped, at most once a week.
func (p *briefPreflight) notify(ctx context.Context, trigger *core.Trigger, detail string) {
	if p.notices == nil {
		return
	}
	now := p.now().UTC()
	year, week := now.ISOWeek()
	n := &core.InboxNotice{
		ID: uuid.NewString(), UserID: trigger.UserID, SenderUserID: trigger.UserID, OrgID: trigger.OrgID,
		ProjectID: trigger.ProjectID, WorkflowName: "daily-brief",
		Title:     "Your daily brief was skipped",
		BodyMD:    detail,
		Link:      "/settings/daily-brief",
		DedupeKey: fmt.Sprintf("%s%s:%d-W%02d", briefSkipNoticePrefix, trigger.ID, year, week),
		CreatedAt: now,
		ExpiresAt: now.Add(7 * 24 * time.Hour),
	}
	if _, _, err := p.notices.InsertInboxNotice(ctx, n); err != nil {
		logging.WarnContext(ctx, "daily brief: could not tell the owner it was skipped", "trigger_id", trigger.ID, "error", err)
	}
}
