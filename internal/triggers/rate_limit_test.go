// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

const stormWorkflow = `name: storm
triggers:
  - name: issues
    integration:
      integration: github
      events: [issues.*]
    filter: "trigger.payload.data.action != 'ignored'"
    dedupe_key: "{{ trigger.payload.data.issue.id }}"
    dedupe_window: 24h
    rate_limit: {runs: 2, per: 1h}
  - name: limited
    webhook: {}
    rate_limit: {runs: 3, per: 10m}
entry: [a]
nodes:
  - id: a
    type: approval
    args: {title: ok}
`

func stormActivation(declared string, kind core.TriggerKind) *core.Trigger {
	cfg := json.RawMessage(`{}`)
	if kind == core.TriggerKindIntegration {
		cfg = json.RawMessage(`{"integration":"github","events":["issues.*"]}`)
	}
	return &core.Trigger{
		ID: "t-" + declared, UserID: "user-1", ProjectID: "project-1", Name: declared,
		Kind: kind, Enabled: true, Workflow: "storm", WorkflowTrigger: &declared,
		Message: "Look into it.", DaemonID: testDaemonID, Config: cfg,
	}
}

func newStormIntake(t *testing.T, trig *core.Trigger, now *time.Time) (*Intake, *recordingStarter, *fakeRepo) {
	t.Helper()
	repo := newFakeRepo()
	repo.triggers[trig.ID] = trig
	starter := &recordingStarter{}
	intake := NewIntake(repo, starter, "q").WithWorkflows(fakeWorkflows{yaml: map[string]string{"storm": stormWorkflow}})
	intake.now = func() time.Time { return *now }
	return intake, starter, repo
}

func issueEvent(trig *core.Trigger, delivery, issueID, action string) InboundEvent {
	return InboundEvent{
		Kind:      core.TriggerEventKindIntegration,
		DedupeKey: trig.ID + ":" + delivery,
		Payload: map[string]any{"integration": "github", "event": "issues." + action, "delivery_id": delivery,
			"data": map[string]any{"action": action, "issue": map[string]any{"id": issueID}}},
		Sender: &core.TriggerSender{Kind: core.TriggerSenderKindGitHub, ID: "7", Verified: true},
	}
}

func hookEvent(trig *core.Trigger, key string) InboundEvent {
	return InboundEvent{
		Kind: core.TriggerEventKindWebhook, DedupeKey: trig.ID + ":" + key,
		Payload: map[string]any{"body": map[string]any{}},
		Sender:  &core.TriggerSender{Kind: core.TriggerSenderKindWebhook, ID: trig.ID, Verified: true},
	}
}

// The window is sliding and counts only firings that launched or are about
// to: each step is (minutes since the first firing, the outcome wanted).
func TestRateLimit_SlidingWindowAccounting(t *testing.T) {
	type step struct {
		at      int // minutes after 10:00
		want    core.TriggerEventOutcome
		because string
	}
	for _, tc := range []struct {
		name  string
		steps []step
		// failAfter settles the firing at this index failed (its launch
		// failed) before the next step, so it stops counting.
		failAfter int
	}{
		{name: "a burst stops at the cap", failAfter: -1, steps: []step{
			{0, core.TriggerEventPending, "1 of 3"},
			{1, core.TriggerEventPending, "2 of 3"},
			{2, core.TriggerEventPending, "3 of 3"},
			{3, core.TriggerEventSkipped, "a 4th in 10m"},
			{9, core.TriggerEventSkipped, "the first is still in the window"},
		}},
		{name: "the window slides", failAfter: -1, steps: []step{
			{0, core.TriggerEventPending, "1 of 3"},
			{4, core.TriggerEventPending, "2 of 3"},
			{8, core.TriggerEventPending, "3 of 3"},
			{9, core.TriggerEventSkipped, "all three in the last 10m"},
			{11, core.TriggerEventPending, "the 10:00 firing left the window"},
			{12, core.TriggerEventSkipped, "10:04, 10:08 and 10:11 are in it"},
			{15, core.TriggerEventPending, "10:04 left it"},
		}},
		{name: "a firing that failed to launch does not count", failAfter: 1, steps: []step{
			{0, core.TriggerEventPending, "1 of 3"},
			{1, core.TriggerEventPending, "2 of 3, then its launch fails"},
			{2, core.TriggerEventPending, "the failed one freed its slot"},
			{3, core.TriggerEventPending, "3 of 3"},
			{4, core.TriggerEventSkipped, "a 4th"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trig := stormActivation("limited", core.TriggerKindWebhook)
			start := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
			now := start
			intake, starter, repo := newStormIntake(t, trig, &now)
			launched := 0
			for i, st := range tc.steps {
				now = start.Add(time.Duration(st.at) * time.Minute)
				res, err := intake.Accept(context.Background(), trig, hookEvent(trig, fmt.Sprint("d", i)), AcceptOptions{})
				require.NoError(t, err)
				require.Equal(t, st.want, res.Outcome, "step %d at +%dm: %s (%s)", i, st.at, st.because, res.Detail)
				require.False(t, res.Duplicate)
				if st.want == core.TriggerEventSkipped {
					assert.Equal(t, core.RateLimitedDetail(3, 10*time.Minute), res.Detail)
				} else {
					launched++
				}
				if i == tc.failAfter {
					settled, err := repo.SettlePendingTriggerEvent(context.Background(), res.EventID, core.TriggerEventFailed, "could not launch", nil)
					require.NoError(t, err)
					require.True(t, settled)
				}
			}
			assert.Equal(t, launched, distinctFires(starter), "a rate-limited firing starts no fire")
			assert.Len(t, repo.eventsFor(trig.ID), len(tc.steps), "every firing is in the history")
		})
	}
}

// An integration trigger's dedupe_key makes one issue one run however many
// events it sends, and its rate_limit bounds runs across issues; both are
// recorded skipped with the reason, and the filter runs before either.
func TestRateLimit_IntegrationDedupeThenLimit(t *testing.T) {
	trig := stormActivation("issues", core.TriggerKindIntegration)
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	intake, starter, repo := newStormIntake(t, trig, &now)
	ctx := context.Background()
	accept := func(delivery, issue, action string) *AcceptResult {
		t.Helper()
		now = now.Add(time.Minute)
		res, err := intake.Accept(ctx, trig, issueEvent(trig, delivery, issue, action), AcceptOptions{})
		require.NoError(t, err)
		return res
	}

	first := accept("d1", "101", "opened")
	require.Equal(t, core.TriggerEventPending, first.Outcome, first.Detail)
	replay := accept("d1", "101", "opened")
	assert.Equal(t, first.EventID, replay.EventID)
	assert.Equal(t, first.Outcome, replay.Outcome)
	assert.True(t, replay.Duplicate)

	for _, d := range []string{"d2", "d3"} {
		repeat := accept(d, "101", "labeled")
		assert.Equal(t, core.TriggerEventSkipped, repeat.Outcome)
		assert.Equal(t, core.DeduplicatedDetail(first.EventID), repeat.Detail, "a repeat names the event that ran")
	}

	ignored := accept("d4", "102", "ignored")
	assert.Equal(t, core.TriggerEventSkipped, ignored.Outcome)
	assert.Contains(t, ignored.Detail, "filter did not match", "the filter runs first, and its verdict is the reason")

	second := accept("d5", "102", "opened")
	require.Equal(t, core.TriggerEventPending, second.Outcome, "the filtered event did not claim issue 102: %s", second.Detail)

	third := accept("d6", "103", "opened")
	assert.Equal(t, core.TriggerEventSkipped, third.Outcome)
	assert.True(t, strings.HasPrefix(third.Detail, core.TriggerSkipRateLimited+":"), third.Detail)

	// Issue 103 was turned away by the limit, not run: once the window has
	// room it runs, rather than being deduplicated against the skip.
	now = now.Add(time.Hour)
	rejectedReplay := accept("d6", "103", "opened")
	assert.Equal(t, third.EventID, rejectedReplay.EventID)
	assert.Equal(t, third.Outcome, rejectedReplay.Outcome)
	assert.True(t, rejectedReplay.Duplicate)
	later := accept("d7", "103", "edited")
	assert.Equal(t, core.TriggerEventPending, later.Outcome, later.Detail)

	assert.Equal(t, 3, distinctFires(starter), "issues 101, 102 and 103 each ran once")
	assert.Len(t, repo.eventsFor(trig.ID), 7, "nothing was dropped")
}

// A person's run now is never deduplicated against or limited.
func TestRateLimit_ManualRunsAreNotLimited(t *testing.T) {
	trig := stormActivation("limited", core.TriggerKindWebhook)
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	intake, _, _ := newStormIntake(t, trig, &now)
	for i := range 3 {
		res, err := intake.Accept(context.Background(), trig, hookEvent(trig, fmt.Sprint("auto", i)), AcceptOptions{})
		require.NoError(t, err)
		require.Equal(t, core.TriggerEventPending, res.Outcome)
	}
	manual, err := intake.Accept(context.Background(), trig, hookEvent(trig, "by-hand"), AcceptOptions{Manual: true})
	require.NoError(t, err)
	assert.Equal(t, core.TriggerEventPending, manual.Outcome, manual.Detail)

	over, err := intake.Accept(context.Background(), trig, hookEvent(trig, "auto-4"), AcceptOptions{})
	require.NoError(t, err)
	assert.Equal(t, core.TriggerEventSkipped, over.Outcome, "the manual run counted")
}

// A declaration with no rate_limit and no dedupe_key keeps today's plain
// insert: no admission at all.
func TestAdmissionFor(t *testing.T) {
	ev := InboundEvent{DedupeKey: "t:delivery"}
	assert.False(t, admissionFor(nil, nil, ev, ev.DedupeKey, false).Active())
	assert.False(t, admissionFor(&core.Trigger{}, &Declaration{}, ev, ev.DedupeKey, false).Active())

	decl := &Declaration{}
	adm := admissionFor(&core.Trigger{}, decl, ev, "t:dk:1:abc", false)
	assert.Equal(t, core.TriggerEventAdmission{DeliveryKey: "t:delivery"}, adm, "a declared key keeps the receiver's to fall back on")
	assert.False(t, admissionFor(&core.Trigger{}, decl, ev, "t:dk:1:abc", true).Active(), "a manual run is admitted plainly")

	// A trigger's own rate_limit replaces its declaration's whole, and
	// limits an ad hoc trigger (no declaration) too.
	declared := &Declaration{RateLimit: &triggerspec.RateLimit{Runs: 6, Per: time.Hour}}
	own := &core.Trigger{RateLimit: &core.TriggerRateLimit{Runs: 2, Per: 10 * time.Minute}}
	for _, tc := range []struct {
		name    string
		trigger *core.Trigger
		decl    *Declaration
		want    core.TriggerEventAdmission
	}{
		{"the declaration's", &core.Trigger{}, declared, core.TriggerEventAdmission{MaxRuns: 6, Window: time.Hour}},
		{"the trigger's over the declaration's", own, declared, core.TriggerEventAdmission{MaxRuns: 2, Window: 10 * time.Minute}},
		{"the trigger's where none is declared", own, &Declaration{}, core.TriggerEventAdmission{MaxRuns: 2, Window: 10 * time.Minute}},
		{"an ad hoc trigger's", own, nil, core.TriggerEventAdmission{MaxRuns: 2, Window: 10 * time.Minute}},
	} {
		assert.Equal(t, tc.want, admissionFor(tc.trigger, tc.decl, ev, ev.DedupeKey, false), tc.name)
		assert.False(t, admissionFor(tc.trigger, tc.decl, ev, ev.DedupeKey, true).Active(), "%s: a manual run is admitted plainly", tc.name)
	}
}

// An activation's own rate_limit replaces the declared one in the intake:
// narrower stops a burst sooner, wider lets more through. The declaration
// (`limited`) allows 3 runs per 10m.
func TestRateLimit_ActivationOverride(t *testing.T) {
	for _, tc := range []struct {
		name    string
		own     *core.TriggerRateLimit
		pending int
		detail  string
	}{
		{"declared", nil, 3, core.RateLimitedDetail(3, 10*time.Minute)},
		{"narrowed", &core.TriggerRateLimit{Runs: 1, Per: 10 * time.Minute}, 1, core.RateLimitedDetail(1, 10*time.Minute)},
		{"widened", &core.TriggerRateLimit{Runs: 5, Per: time.Hour}, 5, core.RateLimitedDetail(5, time.Hour)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trig := stormActivation("limited", core.TriggerKindWebhook)
			trig.RateLimit = tc.own
			now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
			intake, starter, _ := newStormIntake(t, trig, &now)
			pending := 0
			for i := range 8 {
				now = now.Add(time.Minute)
				res, err := intake.Accept(context.Background(), trig, hookEvent(trig, fmt.Sprint("d", i)), AcceptOptions{})
				require.NoError(t, err)
				if res.Outcome == core.TriggerEventPending {
					pending++
					continue
				}
				require.Equal(t, core.TriggerEventSkipped, res.Outcome)
				assert.Equal(t, tc.detail, res.Detail)
			}
			assert.Equal(t, tc.pending, pending)
			assert.Equal(t, tc.pending, distinctFires(starter))
		})
	}
}

func TestApplyRateLimit(t *testing.T) {
	stored := &core.TriggerRateLimit{Runs: 6, Per: time.Hour}
	for _, tc := range []struct {
		name    string
		patch   *reliantv1.TriggerRateLimit
		want    *core.TriggerRateLimit
		wantErr string
	}{
		{name: "absent keeps", patch: nil, want: stored},
		{name: "zero clears", patch: &reliantv1.TriggerRateLimit{}, want: nil},
		{name: "a limit replaces", patch: &reliantv1.TriggerRateLimit{Runs: 20, Per: "24h"}, want: &core.TriggerRateLimit{Runs: 20, Per: 24 * time.Hour}},
		{name: "runs 0 with a window", patch: &reliantv1.TriggerRateLimit{Per: "1h"}, wantErr: "rate_limit: runs is 0"},
		{name: "runs over 1000", patch: &reliantv1.TriggerRateLimit{Runs: 1001, Per: "1h"}, wantErr: "runs is 1001"},
		{name: "no window", patch: &reliantv1.TriggerRateLimit{Runs: 3}, wantErr: "per is required"},
		{name: "a window under a minute", patch: &reliantv1.TriggerRateLimit{Runs: 3, Per: "30s"}, wantErr: "outside"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ApplyRateLimit(stored, tc.patch)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				var ce *ConfigError
				require.ErrorAs(t, err, &ce)
				assert.Equal(t, stored, got, "a refused patch keeps the stored limit")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
	assert.Equal(t, &reliantv1.TriggerRateLimit{Runs: 6, Per: "1h"}, RateLimitToProto(stored))
	assert.Equal(t, &reliantv1.TriggerRateLimit{Runs: 2, Per: "1h30m"}, RateLimitToProto(&core.TriggerRateLimit{Runs: 2, Per: 90 * time.Minute}))
	assert.Nil(t, RateLimitToProto(nil))
}
