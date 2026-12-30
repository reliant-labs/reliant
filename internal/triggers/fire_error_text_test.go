// Copyright (c) 2026 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/telemetry"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

const theirWords = "please cancel my order"

const textLeftOut = "its text is left out, because it can quote what an end user wrote"

// quotingCEL fails to evaluate with an error that quotes the run's summary.
const quotingCEL = `timestamp(trigger.payload.summary) > timestamp("2020-01-01T00:00:00Z")`

func runPayload(marked bool) map[string]any {
	payload := map[string]any{"workflow_name": "support", "outcome": "failed", "chat_id": "run", "summary": theirWords}
	runevents.MarkEndUserRun(payload, marked)
	return payload
}

// captureLog collects the process's log for the rest of t, which must not be
// parallel.
func captureLog(t *testing.T) *strings.Builder {
	var logs strings.Builder
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logs
}

func assertLeftOut(t *testing.T, marked bool, said string, logs *strings.Builder) {
	t.Helper()
	if marked {
		assert.Contains(t, said, textLeftOut)
		assert.NotContains(t, said, theirWords)
		assert.NotContains(t, logs.String(), theirWords)
		return
	}
	assert.Contains(t, said, theirWords)
	assert.NotContains(t, said, textLeftOut)
}

// A workflow-event firing that was queued is launched by the event firer, from
// its row.
func TestEventFirer_ErrorTextOfAnEndUsersRunIsLeftOut(t *testing.T) {
	quotedReason := `invalid value "` + theirWords + `"`
	for name, site := range map[string]struct {
		launchErr error
		mapped    bool
		retried   bool
	}{
		"the input mapping":       {mapped: true},
		"the launch's validation": {launchErr: &launch.ValidationError{Reason: quotedReason}},
		"a launch to retry":       {launchErr: errors.New("start refused: " + theirWords), retried: true},
	} {
		for whose, marked := range map[string]bool{"an end user's run": true, "the owner's run": false} {
			t.Run(name+"/"+whose, func(t *testing.T) {
				logs := captureLog(t)
				repo := newFakeRepo()
				trig := &core.Trigger{ID: "t-run", UserID: "user-1", ProjectID: "project-1", Name: "reactor",
					Kind: core.TriggerKindWorkflowEvent, Enabled: true, Workflow: "reactor", Message: "look",
					DaemonID: testDaemonID, Config: json.RawMessage(`{"end_user_runs":true}`)}
				if site.mapped {
					declared := "on-run"
					trig.WorkflowTrigger = &declared
				}
				repo.triggers[trig.ID] = trig
				_, err := repo.CreateTriggerEvent(context.Background(), &core.TriggerEvent{ID: "e1", TriggerID: &trig.ID,
					UserID: trig.UserID, Kind: core.TriggerEventKindWorkflowEvent, DedupeKey: "t-run:r1",
					Outcome: core.TriggerEventPending, Payload: runPayload(marked)})
				require.NoError(t, err)
				workflows := fakeWorkflows{yaml: map[string]string{"reactor": `name: reactor
inputs:
  when:
    type: string
    default: ""
triggers:
  - name: on-run
    workflow_event: {}
    inputs:
      when: "{{ timestamp(trigger.payload.summary) }}"
entry: [a]
nodes:
  - id: a
    type: call_llm
`}}

				_, err = NewEventFirer(repo, &fakeLauncher{err: site.launchErr}).WithWorkflows(workflows).Fire(context.Background(),
					EventFireInput{TriggerID: trig.ID, Kind: core.TriggerEventKindWorkflowEvent, DedupeKey: "t-run:r1"})

				require.Error(t, err)
				assertLeftOut(t, marked, err.Error(), logs)
				row, getErr := repo.GetTriggerEventByDedupe(context.Background(), core.TriggerEventKindWorkflowEvent, "t-run:r1")
				require.NoError(t, getErr)
				if site.retried {
					assert.Equal(t, core.TriggerEventPending, row.Outcome)
					return
				}
				require.Equal(t, core.TriggerEventFailed, row.Outcome, row.OutcomeDetail)
				assertLeftOut(t, marked, row.OutcomeDetail, logs)
			})
		}
	}
}

// The detail that names a run's model names none for an end user's run, and
// keeps the reason it is recognised by.
func TestEventFirer_NoOrgAccountDetailOfAnEndUsersRun(t *testing.T) {
	for whose, marked := range map[string]bool{"an end user's run": true, "the owner's run": false} {
		t.Run(whose, func(t *testing.T) {
			logs := captureLog(t)
			repo := newFakeRepo()
			trig := &core.Trigger{ID: "t-run", UserID: "user-1", ProjectID: "project-1", Name: "reactor",
				Kind: core.TriggerKindWorkflowEvent, Enabled: true, Workflow: "reactor", Message: "look", DaemonID: testDaemonID}
			repo.triggers[trig.ID] = trig
			_, err := repo.CreateTriggerEvent(context.Background(), &core.TriggerEvent{ID: "e1", TriggerID: &trig.ID,
				UserID: trig.UserID, Kind: core.TriggerEventKindWorkflowEvent, DedupeKey: "t-run:r1",
				Outcome: core.TriggerEventPending, Payload: runPayload(marked)})
			require.NoError(t, err)

			_, err = NewEventFirer(repo, &fakeLauncher{err: &launch.NoOrgAccountError{Model: theirWords}}).Fire(context.Background(),
				EventFireInput{TriggerID: trig.ID, Kind: core.TriggerEventKindWorkflowEvent, DedupeKey: "t-run:r1"})

			require.Error(t, err)
			row, err := repo.GetTriggerEventByDedupe(context.Background(), core.TriggerEventKindWorkflowEvent, "t-run:r1")
			require.NoError(t, err)
			assert.Equal(t, telemetry.TriggerReasonNoOrgAccount, fireReason(row.OutcomeDetail))
			if marked {
				assert.NotContains(t, row.OutcomeDetail, theirWords)
				assert.NotContains(t, logs.String(), theirWords)
				return
			}
			assert.Contains(t, row.OutcomeDetail, theirWords)
		})
	}
}

func TestFireReason_OfALeftOutFilterError(t *testing.T) {
	t.Parallel()
	kept := runevents.ErrorFor(runPayload(true), "filter error", errors.New("boom"))
	assert.Equal(t, telemetry.TriggerReasonFilterError, fireReason(kept.Error()))
}

// What a queued or pool-placed firing evaluates for itself logs no end user's
// words when it fails.
func TestFiringEvaluationLogsOfAnEndUsersRun(t *testing.T) {
	const number = `int(timestamp(trigger.payload.summary))`
	for name, evaluate := range map[string]func(context.Context, map[string]any){
		"the concurrency key and priority": func(ctx context.Context, payload map[string]any) {
			capacityAdmission(ctx, &reliantv1.WorkflowConcurrency{Key: "{{ timestamp(trigger.payload.summary) }}",
				MaxRunningPerKey: 1, Priority: number}, &core.TriggerEvent{ID: "e", Payload: payload}, func() triggerspec.Scope {
				return triggerspec.Scope{Trigger: map[string]any{"payload": payload}}
			})
		},
		"the placement priority": func(ctx context.Context, payload map[string]any) {
			wf := capacityResolver{wf: &reliantv1.Workflow{Placement: &reliantv1.WorkflowPlacement{Priority: number}}}
			placementPriority(ctx, wf, nil, &core.Trigger{ID: "t"}, func() triggerspec.Scope {
				return triggerspec.Scope{Trigger: map[string]any{"payload": payload}}
			})
		},
		"the placement disk": func(ctx context.Context, payload map[string]any) {
			wf := capacityResolver{wf: &reliantv1.Workflow{Placement: &reliantv1.WorkflowPlacement{
				MinFreeDisk: quotingCEL + ` ? "1GB" : "2GB"`}}}
			placementDisk(ctx, wf, &core.Trigger{ID: "t"}, func() triggerspec.Scope {
				return triggerspec.Scope{Trigger: map[string]any{"payload": payload}}
			})
		},
	} {
		for whose, marked := range map[string]bool{"an end user's run": true, "the owner's run": false} {
			t.Run(name+"/"+whose, func(t *testing.T) {
				logs := captureLog(t)
				evaluate(context.Background(), runPayload(marked))
				require.NotEmpty(t, logs.String(), "the failure is logged")
				assertLeftOut(t, marked, logs.String(), logs)
			})
		}
	}
}
