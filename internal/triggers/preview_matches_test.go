// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// previewItems are one of each fate a polled item can meet, oldest first.
func previewItems(at time.Time) []PollItem {
	item := func(id, typ string, attrs map[string]string, data map[string]any) PollItem {
		return PollItem{ID: id, Type: typ, OccurredAt: at, Attributes: attrs, Data: data}
	}
	prod := func(project string) map[string]string { return map[string]string{"env": "prod", "project": project} }
	return []PollItem{
		item("not-ours", "comment.created", prod("shop"), map[string]any{"severity": "high"}),
		item("staging", "item.created", map[string]string{"env": "staging", "project": "shop"}, map[string]any{"severity": "high"}),
		item("no-env", "item.created", map[string]string{"project": "shop"}, map[string]any{"severity": "high"}),
		item("other-project", "item.created", prod("blog"), map[string]any{"severity": "high"}),
		item("low", "item.created", prod("shop"), map[string]any{"severity": "low"}),
		item("high", "item.updated", prod("shop"), map[string]any{"severity": "high"}),
		item("no-severity", "item.created", prod("shop"), map[string]any{}),
	}
}

// configurePreviewTrigger is a polled trigger on item.*, in prod, scoped to
// the projects input, filtered on severity: every stage has something to
// decide.
func configurePreviewTrigger(t *testing.T, trigger *core.Trigger) {
	t.Helper()
	raw, err := json.Marshal(core.IntegrationConfig{
		Integration: "feed", Events: []string{"item.*"},
		Match:      map[string]string{"env": "prod"},
		MatchInput: map[string]string{"project": "projects"},
		MatchAny:   map[string][]string{"project": {"shop"}},
	})
	require.NoError(t, err)
	trigger.Config = raw
	trigger.Filter = `trigger.payload.data.severity == "high"`
}

// A preview is the poll's routing and Accept's judgement, and nothing else:
// every item a poll would record gets the outcome and detail the poll's row
// does, every item a poll would drop is reported with the stage that dropped
// it, and the preview itself records and starts nothing.
func TestPreviewPolledDecidesExactlyWhatAPollRecords(t *testing.T) {
	t.Parallel()
	repo, trigger, poller, starter, p := newPollEnv(t)
	configurePreviewTrigger(t, trigger)
	ctx := context.Background()
	at := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	items := previewItems(at)
	for i := range items {
		items[i].Sender = feedSender
	}
	unsent := PollItem{ID: "unsent", Type: "item.created", OccurredAt: at, Attributes: map[string]string{"env": "prod", "project": "shop"}, Data: map[string]any{"severity": "high"}}
	items = append(items, unsent)

	conn := repo.accounts["conn-1"]
	verdicts, err := NewIntake(repo, starter, "").PreviewPolled(ctx, trigger, conn, items)
	require.NoError(t, err)
	assert.Empty(t, repo.eventsFor(trigger.ID), "a preview records nothing")
	assert.Empty(t, starter.starts, "a preview starts nothing")

	type fate struct {
		stage   MatchStage
		outcome core.TriggerEventOutcome
	}
	got := map[string]fate{}
	for _, v := range verdicts {
		got[v.Item.ID] = fate{v.Stage, v.Outcome}
	}
	assert.Equal(t, map[string]fate{
		"not-ours":      {MatchStageType, ""},
		"staging":       {MatchStageMatch, ""},
		"no-env":        {MatchStageMatch, ""},
		"other-project": {MatchStageScope, ""},
		"low":           {MatchStageFilter, core.TriggerEventSkipped},
		"high":          {"", core.TriggerEventPending},
		"no-severity":   {MatchStageFilter, core.TriggerEventFailed},
		"unsent":        {MatchStageSender, ""},
	}, got)

	// Now the same items through a real poll: the baseline, then the feed.
	_, err = p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)
	for _, item := range items {
		poller.addRaw(item)
	}
	_, err = p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)

	recorded := map[string]*core.TriggerEvent{}
	for _, ev := range repo.eventsFor(trigger.ID) {
		recorded[ev.DedupeKey] = ev
	}
	for _, v := range verdicts {
		row, ok := recorded[trigger.ID+":"+v.Item.ID]
		if !v.Stage.Routed() {
			assert.False(t, ok, "%s: the preview says a poll drops it, and the poll recorded it", v.Item.ID)
			continue
		}
		require.True(t, ok, "%s: the preview judged it, and the poll recorded nothing", v.Item.ID)
		assert.Equal(t, row.DedupeKey, v.DedupeKey, v.Item.ID)
		assert.Equal(t, row.Outcome, v.Outcome, v.Item.ID)
		assert.Equal(t, row.OutcomeDetail, v.Reason, v.Item.ID)
		assert.Equal(t, row.Payload, v.Payload, "%s: the filter read the payload the row records", v.Item.ID)
	}
}

// Every routing miss says which attribute and why, in words a person can act
// on in the trigger editor.
func TestPreviewPolledExplainsRoutingMisses(t *testing.T) {
	t.Parallel()
	repo, trigger, _, starter, _ := newPollEnv(t)
	configurePreviewTrigger(t, trigger)
	items := previewItems(time.Now())
	for i := range items {
		items[i].Sender = feedSender
	}
	verdicts, err := NewIntake(repo, starter, "").PreviewPolled(context.Background(), trigger, repo.accounts["conn-1"], items)
	require.NoError(t, err)
	reasons := map[string]string{}
	for _, v := range verdicts {
		reasons[v.Item.ID] = v.Reason
	}
	assert.Equal(t, "comment.created is not one of the trigger's events (item.*)", reasons["not-ours"])
	assert.Equal(t, `env is "staging", not "prod"`, reasons["staging"])
	assert.Equal(t, `the event has no env; the trigger matches env "prod"`, reasons["no-env"])
	assert.Equal(t, `project "blog" is not one of the projects input's values`, reasons["other-project"])
	assert.Contains(t, reasons["low"], "filter did not match")
	assert.Empty(t, reasons["high"])
}

// IntegrationEventMatches and IntegrationScopeMiss, which the live routers
// call, are IntegrationRouteMiss's answer: the explanation cannot drift from
// the decision.
func TestRouteMissAgreesWithTheRouters(t *testing.T) {
	t.Parallel()
	trigger := pollTrigger(t)
	configurePreviewTrigger(t, trigger)
	cfg, err := IntegrationConfigFor(trigger)
	require.NoError(t, err)
	for _, item := range previewItems(time.Now()) {
		miss := IntegrationRouteMiss(cfg, item.Type, item.Attributes)
		assert.Equal(t, miss == nil, IntegrationEventMatches(cfg, item.Type, item.Attributes), item.ID)
		scope := ""
		if miss != nil && miss.Stage == MatchStageScope {
			scope = miss.Attribute
		}
		assert.Equal(t, scope, IntegrationScopeMiss(cfg, item.Type, item.Attributes), item.ID)
	}
}
