// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"errors"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// Previewing a polled trigger against its source's recent events: "matches
// 12 of the last 50 events" (TriggerService.PreviewTriggerMatches).
//
// There is no second implementation of matching. An item is routed by
// IntegrationRouteMiss, the explanation of the poll's own IntegrationEventMatches,
// turned into the event the poll would accept (pollEvent), and judged by
// decide, the body of Accept: the definition, the setup, the origin guards
// and the filter, through the same enrichers and the same CEL. Nothing is
// recorded and nothing starts.
//
// What a preview of the past cannot judge is left out and said so: whether
// the event repeats one already recorded (its dedupe key), and the rate limit
// and concurrency caps, which depend on what else was running at the time.

// MatchStage is the step of the intake that decided an event's fate; "" when
// none refused it and it starts a run.
type MatchStage string

const (
	// MatchStageType: the event is not one of the trigger's events.
	MatchStageType MatchStage = "type"
	// MatchStageMatch: a literal `match` attribute differs, or is absent.
	MatchStageMatch MatchStage = "match"
	// MatchStageScope: a `match: {attr: {input: ...}}` attribute is not one
	// of the activation's input values.
	MatchStageScope MatchStage = "scope"
	// MatchStageSender: the source said nobody sent it, so it is dropped.
	MatchStageSender MatchStage = "sender"
	// MatchStageDefinition: the workflow definition cannot run (it does not
	// parse, or a pool has no agreed catalog).
	MatchStageDefinition MatchStage = "definition"
	// MatchStageSetup: the activation is missing a required input.
	MatchStageSetup MatchStage = "setup"
	// MatchStageOrigin: the lineage cap or origin_filter (who caused it).
	MatchStageOrigin MatchStage = "origin"
	// MatchStageFilter: the trigger's CEL filter.
	MatchStageFilter MatchStage = "filter"
)

// Routed reports whether an event a stage decided reached the trigger at all:
// a routing miss writes no row, every later stage records the event.
func (s MatchStage) Routed() bool {
	switch s {
	case MatchStageType, MatchStageMatch, MatchStageScope, MatchStageSender:
		return false
	}
	return true
}

// RecentEventsReader is the optional capability of a Poller that can read the
// newest events its source keeps, whatever any trigger's cursor: the sample a
// match preview judges. reliant_cloud's poller has it.
type RecentEventsReader interface {
	RecentEvents(ctx context.Context, req RecentEventsRequest) (*RecentEventsResult, error)
}

// ErrRecentEventsUnsupported is a RecentEventsReader's answer for a trigger
// whose events its source keeps no readable history of.
var ErrRecentEventsUnsupported = errors.New("this trigger's events cannot be previewed: the source keeps no history of them to read")

// RecentEventsRequest is one read of a source's recent events.
type RecentEventsRequest struct {
	// Credential authenticates the read, as a poll's does.
	Credential httpaction.Credential
	// Config is the trigger's source. Only its event types narrow the read:
	// match and scope are the preview's to judge, so it can say which one
	// kept an event out.
	Config core.IntegrationConfig
	// Limit is how many of the newest events to return.
	Limit int
}

// RecentEventsResult is the newest events, oldest first, as poll items.
type RecentEventsResult struct {
	Items []PollItem
	// Complete is true when Items is every event the source keeps of the
	// trigger's types (fewer than Limit were there).
	Complete bool
	// Note says what the read could not do, e.g. reach the newest events of
	// a log too long to read; "" when it read what was asked.
	Note string
}

// PolledVerdict is what a poll and the intake would do with one item.
type PolledVerdict struct {
	Item PollItem
	// Outcome is what the event row would record: pending (it starts a
	// run), skipped or failed. "" when the item never reaches the trigger
	// (Stage.Routed() is false), which records nothing.
	Outcome core.TriggerEventOutcome
	// Stage decided it; "" when the event starts a run.
	Stage MatchStage
	// Reason is the detail the row would record, or why routing missed.
	Reason string
	// DedupeKey is the key a poll records the event under, "" when it is
	// not routed: how the row a real poll wrote for it is found.
	DedupeKey string
	// Payload is trigger.payload as the filter read it; nil when not routed.
	Payload map[string]any
}

// PreviewPolled decides, recording nothing and starting nothing, what a poll
// of trigger would do with each of items: TriggerPoller.Poll's routing, then
// Accept's judgement, through the same code (see the top of this file). conn
// is the connection the trigger listens through: its account is
// trigger.payload.account. The verdicts are in items' order; an item with no
// id, which a poll skips, has none.
func (in *Intake) PreviewPolled(ctx context.Context, trigger *core.Trigger, conn *core.Connection, items []PollItem) ([]PolledVerdict, error) {
	if trigger == nil || conn == nil {
		return nil, errors.New("triggers: a match preview needs a trigger and its connection")
	}
	cfg, err := IntegrationConfigFor(trigger)
	if err != nil {
		return nil, err
	}
	// One preview is one arrival's worth of reads: the trigger's catalog and
	// owner are read once, not once per event.
	batch := NewBatch()
	in = in.inBatch(batch)
	out := make([]PolledVerdict, 0, len(items))
	for _, item := range items {
		if item.ID == "" {
			continue
		}
		v := PolledVerdict{Item: item}
		if miss := IntegrationRouteMiss(cfg, item.Type, item.Attributes); miss != nil {
			v.Stage, v.Reason = miss.Stage, miss.Reason
			out = append(out, v)
			continue
		}
		if item.Sender == nil {
			v.Stage, v.Reason = MatchStageSender, "the source named no sender for it, so a poll drops it"
			out = append(out, v)
			continue
		}
		ev := pollEvent(trigger, cfg.Integration, conn, item)
		v.DedupeKey, v.Payload = ev.DedupeKey, ev.Payload
		occurredAt := ev.OccurredAt
		if occurredAt.IsZero() {
			occurredAt = in.now().UTC()
		}
		d, err := in.decide(ctx, trigger, &ev, occurredAt, AcceptOptions{Batch: batch})
		if err != nil {
			return nil, err
		}
		v.Outcome, v.Stage, v.Reason = d.outcome, d.stage, d.detail
		out = append(out, v)
	}
	return out, nil
}
